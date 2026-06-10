package sync

import (
	"io"
	"log"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nkanaev/yarr/src/storage"

	gogit "github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing/object"
)

type nopRefresher struct{}

func (nopRefresher) RefreshFeeds() {}
func (nopRefresher) FindFavicons() {}

func quietLog(t *testing.T) {
	t.Helper()
	log.SetOutput(io.Discard)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
}

func testStore(t *testing.T) *storage.Storage {
	t.Helper()
	quietLog(t)
	// File-backed so connections spawned by the manager's goroutines see the
	// same schema (:memory: is per-connection without URI/shared-cache).
	path := filepath.Join(t.TempDir(), "test.db")
	db, err := storage.New(path)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

// makeRepoWithFile initialises a non-bare repo at `path` with a single file
// at `filePath` containing `contents`, then commits it on main. Returns the
// commit hash.
func makeRepoWithFile(t *testing.T, path, filePath, contents string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	repo, err := gogit.PlainInit(path, false)
	if err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(path, filePath)
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(abs, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Add(filePath); err != nil {
		t.Fatal(err)
	}
	h, err := wt.Commit("init", &gogit.CommitOptions{
		Author: &object.Signature{Name: "t", Email: "t@e", When: time.Now()},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h.String()
}

func appendCommit(t *testing.T, path, filePath, contents string) string {
	t.Helper()
	repo, err := gogit.PlainOpen(path)
	if err != nil {
		t.Fatal(err)
	}
	abs := filepath.Join(path, filePath)
	if err := os.WriteFile(abs, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	wt, err := repo.Worktree()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wt.Add(filePath); err != nil {
		t.Fatal(err)
	}
	h, err := wt.Commit("update", &gogit.CommitOptions{
		Author: &object.Signature{Name: "t", Email: "t@e", When: time.Now()},
	})
	if err != nil {
		t.Fatal(err)
	}
	return h.String()
}

const manifestV1 = `{
  "title": "ML",
  "folders": [
    {"title": "core", "feeds": [
      {"title": "F1", "feed": "http://example/1.xml", "site": "http://example/1"}
    ]}
  ],
  "feeds": [
    {"title": "F2", "feed": "http://example/2.xml", "site": "http://example/2"}
  ]
}`

const manifestV2 = `{
  "title": "ML",
  "folders": [
    {"title": "core", "feeds": [
      {"title": "F1 renamed", "feed": "http://example/1.xml"}
    ]}
  ],
  "feeds": [
    {"title": "F3", "feed": "http://example/3.xml"}
  ]
}`

func writeListsCfg(t *testing.T, repoPath, jsonPath string) string {
	t.Helper()
	dir := t.TempDir()
	// Leave git_ref blank so the resolver falls through to HEAD; the default
	// branch differs across git-init defaults (master vs main).
	cfg := `
[[list]]
slug = "ml"
title = "ML"
git_url = "` + repoPath + `"
json_path = "` + jsonPath + `"
sync_interval_sec = 3600
`
	p := filepath.Join(dir, "lists.toml")
	if err := os.WriteFile(p, []byte(cfg), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestManagerSyncAndReconcile(t *testing.T) {
	tmp := t.TempDir()
	repoPath := filepath.Join(tmp, "src.git")
	jsonPath := "feeds.json"
	makeRepoWithFile(t, repoPath, jsonPath, manifestV1)

	cfgPath := writeListsCfg(t, repoPath, jsonPath)
	cacheDir := filepath.Join(tmp, "cache")

	db := testStore(t)
	mgr := NewManager(db, nopRefresher{}, cfgPath, cacheDir)
	defer mgr.Stop()

	if err := mgr.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if err := mgr.SyncOne("ml"); err != nil {
		t.Fatalf("sync: %v", err)
	}

	l := db.GetListBySlug("ml")
	if l == nil {
		t.Fatal("list row missing")
	}
	if l.LastSyncAt == nil || l.LastSyncError != nil {
		t.Fatalf("bad sync status: at=%v err=%v", l.LastSyncAt, l.LastSyncError)
	}

	folders := db.ListFoldersByList(l.Id)
	if len(folders) != 1 || folders[0].Title != "core" {
		t.Fatalf("folders: %#v", folders)
	}
	feeds := db.ListFeedsByList(l.Id)
	if len(feeds) != 2 {
		t.Fatalf("expected 2 feeds, got %d: %#v", len(feeds), feeds)
	}

	// Second sync against v2: F2 drops, F3 appears, F1 renamed.
	appendCommit(t, repoPath, jsonPath, manifestV2)
	if err := mgr.SyncOne("ml"); err != nil {
		t.Fatalf("sync2: %v", err)
	}
	feeds = db.ListFeedsByList(l.Id)
	titles := map[string]string{}
	for _, f := range feeds {
		titles[f.FeedLink] = f.Title
	}
	if titles["http://example/2.xml"] != "" {
		t.Fatalf("F2 should be removed; got %#v", titles)
	}
	if titles["http://example/3.xml"] == "" {
		t.Fatalf("F3 should be added; got %#v", titles)
	}
	if titles["http://example/1.xml"] != "F1 renamed" {
		t.Fatalf("F1 should be renamed; got %q", titles["http://example/1.xml"])
	}
}

func TestManagerReloadPrunesRemovedLists(t *testing.T) {
	tmp := t.TempDir()
	repoA := filepath.Join(tmp, "a.git")
	repoB := filepath.Join(tmp, "b.git")
	makeRepoWithFile(t, repoA, "f.json", manifestV1)
	makeRepoWithFile(t, repoB, "f.json", manifestV1)
	cacheDir := filepath.Join(tmp, "cache")

	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "lists.toml")
	bothCfg := `
[[list]]
slug = "a"
git_url = "` + repoA + `"
json_path = "f.json"
sync_interval_sec = 3600

[[list]]
slug = "b"
git_url = "` + repoB + `"
json_path = "f.json"
sync_interval_sec = 3600
`
	if err := os.WriteFile(cfgPath, []byte(bothCfg), 0o644); err != nil {
		t.Fatal(err)
	}
	db := testStore(t)
	mgr := NewManager(db, nopRefresher{}, cfgPath, cacheDir)
	defer mgr.Stop()
	if err := mgr.Reload(); err != nil {
		t.Fatal(err)
	}
	if got := len(db.ListLists()); got != 2 {
		t.Fatalf("after reload expected 2 lists, got %d", got)
	}
	mgr.SyncOne("a")
	mgr.SyncOne("b")
	if len(db.ListLists()) != 2 {
		t.Fatalf("expected 2 lists after reload, got %d", len(db.ListLists()))
	}

	// Rewrite config dropping "b" and reload.
	onlyA := `
[[list]]
slug = "a"
git_url = "` + repoA + `"
json_path = "f.json"
sync_interval_sec = 3600
`
	if err := os.WriteFile(cfgPath, []byte(onlyA), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Reload(); err != nil {
		t.Fatal(err)
	}
	lists := db.ListLists()
	if len(lists) != 1 || lists[0].Slug != "a" {
		t.Fatalf("expected only 'a' to remain, got %#v", lists)
	}
}
