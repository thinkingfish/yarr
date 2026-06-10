package sync

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/nkanaev/yarr/src/storage"
)

// FeedRefresher is the subset of worker.Worker we need to fetch items after
// the feed inventory changes. Defined as an interface so the sync package
// doesn't depend on worker (which depends on storage in awkward ways).
type FeedRefresher interface {
	RefreshFeeds()
	FindFavicons()
}

// Manager owns the in-process state for git-managed lists: per-list tickers,
// a shared cache directory, and the path to the config file. Reload() reads
// the config from disk and reconciles tickers + storage.
type Manager struct {
	db         *storage.Storage
	refresher  FeedRefresher
	configPath string
	cacheDir   string

	mu       sync.Mutex
	cfg      *Config
	cancels  map[string]context.CancelFunc
	slugLock map[string]*sync.Mutex
	wg       sync.WaitGroup
	ctx      context.Context
	stop     context.CancelFunc
}

func NewManager(db *storage.Storage, refresher FeedRefresher, configPath, cacheDir string) *Manager {
	ctx, stop := context.WithCancel(context.Background())
	return &Manager{
		db:         db,
		refresher:  refresher,
		configPath: configPath,
		cacheDir:   cacheDir,
		cancels:    make(map[string]context.CancelFunc),
		slugLock:   make(map[string]*sync.Mutex),
		ctx:        ctx,
		stop:       stop,
	}
}

// Stop tears down all per-list tickers and waits for any in-flight syncs.
func (m *Manager) Stop() {
	m.mu.Lock()
	for _, c := range m.cancels {
		c()
	}
	m.cancels = map[string]context.CancelFunc{}
	m.stop()
	m.mu.Unlock()
	m.wg.Wait()
}

// Reload parses the TOML config, updates `lists` rows in storage, prunes any
// list that's no longer configured, and (re)starts a ticker per list.
func (m *Manager) Reload() error {
	cfg, err := LoadConfig(m.configPath)
	if err != nil {
		return err
	}

	m.mu.Lock()
	for slug, cancel := range m.cancels {
		cancel()
		delete(m.cancels, slug)
	}
	m.cfg = cfg
	m.mu.Unlock()

	keep := make([]string, 0, len(cfg.Lists))
	for _, lc := range cfg.Lists {
		l := m.db.UpsertList(lc.Slug, lc.Title, lc.GitURL, lc.GitRef, lc.JSONPath, lc.SyncIntervalSec)
		if l == nil {
			return fmt.Errorf("storage: upsert list %q failed", lc.Slug)
		}
		keep = append(keep, lc.Slug)
		m.startTicker(lc)
	}
	if err := m.db.DeleteListsExcept(keep); err != nil {
		return fmt.Errorf("storage: prune lists: %w", err)
	}
	return nil
}

// SyncAll triggers a one-shot sync for every configured list.
func (m *Manager) SyncAll() {
	m.mu.Lock()
	cfg := m.cfg
	m.mu.Unlock()
	if cfg == nil {
		return
	}
	for _, lc := range cfg.Lists {
		go m.SyncOne(lc.Slug)
	}
}

// SyncOne runs a sync for the named slug. Concurrent calls for the same
// slug serialize on a per-slug mutex so the caller sees the final state.
func (m *Manager) SyncOne(slug string) error {
	m.mu.Lock()
	var lc *ListConfig
	if m.cfg != nil {
		for i := range m.cfg.Lists {
			if m.cfg.Lists[i].Slug == slug {
				lc = &m.cfg.Lists[i]
				break
			}
		}
	}
	if lc == nil {
		m.mu.Unlock()
		return fmt.Errorf("unknown list %q", slug)
	}
	lock, ok := m.slugLock[slug]
	if !ok {
		lock = &sync.Mutex{}
		m.slugLock[slug] = lock
	}
	cfg := *lc
	m.mu.Unlock()

	lock.Lock()
	defer lock.Unlock()
	return m.syncList(cfg)
}

func (m *Manager) startTicker(lc ListConfig) {
	ctx, cancel := context.WithCancel(m.ctx)
	m.mu.Lock()
	m.cancels[lc.Slug] = cancel
	m.mu.Unlock()

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		// Kick a sync immediately so a fresh start populates the list.
		if err := m.SyncOne(lc.Slug); err != nil {
			log.Printf("sync(%s): %v", lc.Slug, err)
		}
		t := time.NewTicker(time.Duration(lc.SyncIntervalSec) * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := m.SyncOne(lc.Slug); err != nil {
					log.Printf("sync(%s): %v", lc.Slug, err)
				}
			}
		}
	}()
}

func (m *Manager) syncList(lc ListConfig) error {
	log.Printf("sync(%s): fetching %s ref=%q path=%s", lc.Slug, lc.GitURL, lc.GitRef, lc.JSONPath)
	l := m.db.GetListBySlug(lc.Slug)
	if l == nil {
		err := fmt.Errorf("list row missing")
		return err
	}

	data, hash, err := FetchManifest(m.cacheDir, lc.Slug, lc.GitURL, lc.GitRef, lc.JSONPath)
	if err != nil {
		m.db.SetListSyncStatus(l.Id, time.Now(), err)
		return err
	}
	doc, err := ParseListDoc(data)
	if err != nil {
		m.db.SetListSyncStatus(l.Id, time.Now(), err)
		return err
	}

	keepFolders := make([]string, 0, len(doc.Folders))
	keepFeeds := make([]string, 0, len(doc.Feeds))

	for _, fd := range doc.Folders {
		folder := m.db.UpsertManagedFolder(l.Id, fd.Title)
		if folder == nil {
			err := fmt.Errorf("upsert folder %q", fd.Title)
			m.db.SetListSyncStatus(l.Id, time.Now(), err)
			return err
		}
		keepFolders = append(keepFolders, fd.Title)
		for _, f := range fd.Feeds {
			fid := folder.Id
			if m.db.UpsertManagedFeed(l.Id, f.Title, f.Description, f.Site, f.Feed, &fid) == nil {
				err := fmt.Errorf("upsert feed %q", f.Feed)
				m.db.SetListSyncStatus(l.Id, time.Now(), err)
				return err
			}
			keepFeeds = append(keepFeeds, f.Feed)
		}
	}
	for _, f := range doc.Feeds {
		if m.db.UpsertManagedFeed(l.Id, f.Title, f.Description, f.Site, f.Feed, nil) == nil {
			err := fmt.Errorf("upsert feed %q", f.Feed)
			m.db.SetListSyncStatus(l.Id, time.Now(), err)
			return err
		}
		keepFeeds = append(keepFeeds, f.Feed)
	}

	if err := m.db.DeleteListFeedsExcept(l.Id, keepFeeds); err != nil {
		m.db.SetListSyncStatus(l.Id, time.Now(), err)
		return err
	}
	if err := m.db.DeleteListFoldersExcept(l.Id, keepFolders); err != nil {
		m.db.SetListSyncStatus(l.Id, time.Now(), err)
		return err
	}

	m.db.SetListSyncStatus(l.Id, time.Now(), nil)
	log.Printf("sync(%s): ok at %s (%d folders, %d top-level feeds)", lc.Slug, hash, len(doc.Folders), len(doc.Feeds))

	if m.refresher != nil {
		go m.refresher.FindFavicons()
		go m.refresher.RefreshFeeds()
	}
	return nil
}
