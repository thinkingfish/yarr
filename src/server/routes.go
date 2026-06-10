package server

import (
	"crypto/md5"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nkanaev/yarr/src/assets"
	"github.com/nkanaev/yarr/src/content/htmlutil"
	"github.com/nkanaev/yarr/src/content/readability"
	"github.com/nkanaev/yarr/src/content/sanitizer"
	"github.com/nkanaev/yarr/src/content/silo"
	"github.com/nkanaev/yarr/src/server/auth"
	"github.com/nkanaev/yarr/src/server/gzip"
	"github.com/nkanaev/yarr/src/server/opml"
	"github.com/nkanaev/yarr/src/server/router"
	"github.com/nkanaev/yarr/src/storage"
	"github.com/nkanaev/yarr/src/worker"
)

func (s *Server) handler() http.Handler {
	r := router.NewRouter(s.BasePath)

	r.Use(gzip.Middleware)

	if s.Username != "" && s.Password != "" {
		a := &auth.Middleware{
			BasePath: s.BasePath,
			Username: s.Username,
			Password: s.Password,
			Public:   []string{"/static", "/fever", "/manifest.json"},
			DB:       s.db,
		}
		r.Use(a.Handler)
	}

	r.For("/", s.handleIndex)
	r.For("/manifest.json", s.handleManifest)
	r.For("/static/*path", s.handleStatic)
	r.For("/api/status", s.handleStatus)

	// List-scoped routes (the primary surface).
	r.For("/api/lists", s.handleListIndex)
	r.For("/api/lists/:slug", s.handleList)
	r.For("/api/lists/:slug/sync", s.handleListSync)
	r.For("/api/lists/:slug/folders", s.handleListFolders)
	r.For("/api/lists/:slug/feeds", s.handleListFeeds)
	r.For("/api/lists/:slug/feeds/errors", s.handleListFeedErrors)
	r.For("/api/lists/:slug/items", s.handleListItems)
	r.For("/api/lists/:slug/stats", s.handleListStats)
	r.For("/api/lists/:slug/opml", s.handleListOPMLExport)

	// Item-scoped routes (items are addressed by their global id).
	r.For("/api/items/:id", s.handleItem)

	// Folder state toggle (UI-only is_expanded).
	r.For("/api/folders/:id", s.handleFolderState)

	// Feed icon by id (caches across lists).
	r.For("/api/feeds/:id/icon", s.handleFeedIcon)

	r.For("/api/settings", s.handleSettings)
	r.For("/page", s.handlePageCrawl)
	r.For("/logout", s.handleLogout)
	r.For("/fever/", s.handleFever)

	return r
}

func (s *Server) handleIndex(c *router.Context) {
	c.HTML(http.StatusOK, assets.Template("index.html"), map[string]any{
		"settings":      s.db.GetSettings(),
		"authenticated": s.Username != "" && s.Password != "",
	})
}

func (s *Server) handleStatic(c *router.Context) {
	dir, name := filepath.Split(c.Vars["path"])
	if dir == "" && strings.HasSuffix(name, ".html") {
		c.Out.WriteHeader(http.StatusNotFound)
		return
	}
	http.StripPrefix(s.BasePath+"/static/", http.FileServer(http.FS(assets.FS))).
		ServeHTTP(c.Out, c.Req)
}

func (s *Server) handleManifest(c *router.Context) {
	c.JSON(http.StatusOK, map[string]any{
		"$schema":     "https://json.schemastore.org/web-manifest-combined.json",
		"name":        "yarr!",
		"short_name":  "yarr",
		"description": "yet another rss reader",
		"display":     "standalone",
		"start_url":   "/" + strings.TrimPrefix(s.BasePath, "/"),
		"icons": []map[string]any{
			{
				"src":   s.BasePath + "/static/graphicarts/favicon.png",
				"sizes": "64x64",
				"type":  "image/png",
			},
		},
	})
}

func (s *Server) handleStatus(c *router.Context) {
	c.JSON(http.StatusOK, map[string]any{
		"running": s.worker.FeedsPending(),
		"stats":   s.db.FeedStats(),
	})
}

// requireList resolves the :slug path var to a stored list. Writes 404 and
// returns nil if the list is unknown.
func (s *Server) requireList(c *router.Context) *storage.List {
	slug := c.Vars["slug"]
	if slug == "" {
		c.Out.WriteHeader(http.StatusBadRequest)
		return nil
	}
	l := s.db.GetListBySlug(slug)
	if l == nil {
		c.Out.WriteHeader(http.StatusNotFound)
		return nil
	}
	return l
}

func (s *Server) handleListIndex(c *router.Context) {
	if c.Req.Method != "GET" {
		c.Out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	c.JSON(http.StatusOK, s.db.ListLists())
}

func (s *Server) handleList(c *router.Context) {
	if c.Req.Method != "GET" {
		c.Out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if l := s.requireList(c); l != nil {
		c.JSON(http.StatusOK, l)
	}
}

func (s *Server) handleListSync(c *router.Context) {
	if c.Req.Method != "POST" {
		c.Out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	l := s.requireList(c)
	if l == nil {
		return
	}
	if s.syncMgr == nil {
		c.JSON(http.StatusServiceUnavailable, map[string]string{"error": "sync manager not configured"})
		return
	}
	go func() {
		if err := s.syncMgr.SyncOne(l.Slug); err != nil {
			log.Printf("sync(%s) (on-demand): %v", l.Slug, err)
		}
	}()
	c.Out.WriteHeader(http.StatusAccepted)
}

func (s *Server) handleListFolders(c *router.Context) {
	if c.Req.Method != "GET" {
		c.Out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	l := s.requireList(c)
	if l == nil {
		return
	}
	c.JSON(http.StatusOK, s.db.ListFoldersByList(l.Id))
}

func (s *Server) handleListFeeds(c *router.Context) {
	if c.Req.Method != "GET" {
		c.Out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	l := s.requireList(c)
	if l == nil {
		return
	}
	c.JSON(http.StatusOK, s.db.ListFeedsByList(l.Id))
}

func (s *Server) handleListFeedErrors(c *router.Context) {
	if c.Req.Method != "GET" {
		c.Out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	l := s.requireList(c)
	if l == nil {
		return
	}
	// GetFeedErrors returns errors keyed by feed_id across all lists; filter
	// to those belonging to this list.
	feedIds := make(map[int64]bool)
	for _, f := range s.db.ListFeedsByList(l.Id) {
		feedIds[f.Id] = true
	}
	all := s.db.GetFeedErrors()
	out := make(map[int64]string, len(all))
	for id, msg := range all {
		if feedIds[id] {
			out[id] = msg
		}
	}
	c.JSON(http.StatusOK, out)
}

func (s *Server) handleListStats(c *router.Context) {
	if c.Req.Method != "GET" {
		c.Out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	l := s.requireList(c)
	if l == nil {
		return
	}
	c.JSON(http.StatusOK, s.db.FeedStatsByList(l.Id))
}

func (s *Server) handleListItems(c *router.Context) {
	l := s.requireList(c)
	if l == nil {
		return
	}
	listId := l.Id

	if c.Req.Method == "GET" {
		perPage := 20
		query := c.Req.URL.Query()

		filter := storage.ItemFilter{ListID: &listId}
		if folderID, err := c.QueryInt64("folder_id"); err == nil {
			filter.FolderID = &folderID
		}
		if feedID, err := c.QueryInt64("feed_id"); err == nil {
			filter.FeedID = &feedID
		}
		if after, err := c.QueryInt64("after"); err == nil {
			filter.After = &after
		}
		if status := query.Get("status"); len(status) != 0 {
			statusValue := storage.StatusValues[status]
			filter.Status = &statusValue
		}
		if search := query.Get("search"); len(search) != 0 {
			filter.Search = &search
		}
		newestFirst := query.Get("oldest_first") != "true"

		items := s.db.ListItems(filter, perPage+1, newestFirst, true)
		hasMore := false
		if len(items) == perPage+1 {
			hasMore = true
			items = items[:perPage]
		}

		for i, item := range items {
			if item.Title == "" {
				text := htmlutil.ExtractText(item.Content)
				items[i].Title = htmlutil.TruncateText(text, 140)
			}
		}
		c.JSON(http.StatusOK, map[string]any{
			"list":     items,
			"has_more": hasMore,
		})
		return
	}
	if c.Req.Method == "PUT" {
		filter := storage.MarkFilter{ListID: &listId}
		if folderID, err := c.QueryInt64("folder_id"); err == nil {
			filter.FolderID = &folderID
		}
		if feedID, err := c.QueryInt64("feed_id"); err == nil {
			filter.FeedID = &feedID
		}
		s.db.MarkItemsRead(filter)
		c.Out.WriteHeader(http.StatusOK)
		return
	}
	c.Out.WriteHeader(http.StatusMethodNotAllowed)
}

// handleFolderState handles the UI-only is_expanded toggle. Folder titles and
// list membership are git-managed and cannot be edited via the API.
func (s *Server) handleFolderState(c *router.Context) {
	id, err := c.VarInt64("id")
	if err != nil {
		c.Out.WriteHeader(http.StatusBadRequest)
		return
	}
	if c.Req.Method != "PUT" {
		c.Out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var body FolderUpdateForm
	if err := json.NewDecoder(c.Req.Body).Decode(&body); err != nil {
		log.Print(err)
		c.Out.WriteHeader(http.StatusBadRequest)
		return
	}
	if body.IsExpanded != nil {
		s.db.ToggleFolderExpanded(id, *body.IsExpanded)
	}
	c.Out.WriteHeader(http.StatusOK)
}

type feedicon struct {
	ctype string
	bytes []byte
	etag  string
}

func (s *Server) handleFeedIcon(c *router.Context) {
	id, err := c.VarInt64("id")
	if err != nil {
		c.Out.WriteHeader(http.StatusBadRequest)
		return
	}

	cachekey := "icon:" + strconv.FormatInt(id, 10)
	s.cache_mutex.Lock()
	cachedat := s.cache[cachekey]
	s.cache_mutex.Unlock()
	if cachedat == nil {
		feed := s.db.GetFeed(id)
		if feed == nil || feed.Icon == nil {
			c.Out.WriteHeader(http.StatusNotFound)
			return
		}

		hash := md5.New()
		hash.Write(*feed.Icon)

		etag := fmt.Sprintf("%x", hash.Sum(nil))[:16]

		cachedat = feedicon{
			ctype: http.DetectContentType(*feed.Icon),
			bytes: *(*feed).Icon,
			etag:  etag,
		}
		s.cache_mutex.Lock()
		s.cache[cachekey] = cachedat
		s.cache_mutex.Unlock()
	}

	icon := cachedat.(feedicon)

	if c.Req.Header.Get("If-None-Match") == icon.etag {
		c.Out.WriteHeader(http.StatusNotModified)
		return
	}

	c.Out.Header().Set("Content-Type", icon.ctype)
	c.Out.Header().Set("Etag", icon.etag)
	c.Out.Write(icon.bytes)
}

func (s *Server) handleItem(c *router.Context) {
	id, err := c.VarInt64("id")
	if err != nil {
		c.Out.WriteHeader(http.StatusBadRequest)
		return
	}
	if c.Req.Method == "GET" {
		item := s.db.GetItem(id)
		if item == nil {
			c.Out.WriteHeader(http.StatusBadRequest)
			return
		}

		if !htmlutil.IsAPossibleLink(item.Link) {
			if feed := s.db.GetFeed(item.FeedId); feed != nil {
				item.Link = htmlutil.AbsoluteUrl(item.Link, feed.Link)
			}
		}

		item.Content = sanitizer.Sanitize(item.Link, item.Content)
		for i, link := range item.MediaLinks {
			item.MediaLinks[i].Description = sanitizer.Sanitize(item.Link, link.Description)
		}

		c.JSON(http.StatusOK, item)
		return
	}
	if c.Req.Method == "PUT" {
		var body ItemUpdateForm
		if err := json.NewDecoder(c.Req.Body).Decode(&body); err != nil {
			log.Print(err)
			c.Out.WriteHeader(http.StatusBadRequest)
			return
		}
		if body.Status != nil {
			s.db.UpdateItemStatus(id, *body.Status)
		}
		c.Out.WriteHeader(http.StatusOK)
		return
	}
	c.Out.WriteHeader(http.StatusMethodNotAllowed)
}

func (s *Server) handleSettings(c *router.Context) {
	if c.Req.Method == "GET" {
		c.JSON(http.StatusOK, s.db.GetSettings())
		return
	}
	if c.Req.Method == "PUT" {
		settings := make(map[string]any)
		if err := json.NewDecoder(c.Req.Body).Decode(&settings); err != nil {
			c.Out.WriteHeader(http.StatusBadRequest)
			return
		}
		if s.db.UpdateSettings(settings) {
			if _, ok := settings["refresh_rate"]; ok {
				s.worker.SetRefreshRate(s.db.GetSettingsValueInt64("refresh_rate"))
			}
			c.Out.WriteHeader(http.StatusOK)
		} else {
			c.Out.WriteHeader(http.StatusBadRequest)
		}
	}
}

func (s *Server) handleListOPMLExport(c *router.Context) {
	if c.Req.Method != "GET" {
		c.Out.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	l := s.requireList(c)
	if l == nil {
		return
	}

	c.Out.Header().Set("Content-Type", "application/xml; charset=utf-8")
	c.Out.Header().Set("Content-Disposition",
		fmt.Sprintf(`attachment; filename="%s.opml"`, l.Slug))

	doc := opml.Folder{Title: l.Title}
	feedsByFolderID := make(map[int64][]*storage.Feed)
	for _, feed := range s.db.ListFeedsByList(l.Id) {
		if feed.FolderId == nil {
			f := feed
			doc.Feeds = append(doc.Feeds, opml.Feed{
				Title:   f.Title,
				FeedUrl: f.FeedLink,
				SiteUrl: f.Link,
			})
		} else {
			id := *feed.FolderId
			f := feed
			feedsByFolderID[id] = append(feedsByFolderID[id], &f)
		}
	}
	for _, folder := range s.db.ListFoldersByList(l.Id) {
		folderFeeds := feedsByFolderID[folder.Id]
		if len(folderFeeds) == 0 {
			continue
		}
		opmlfolder := opml.Folder{Title: folder.Title}
		for _, feed := range folderFeeds {
			opmlfolder.Feeds = append(opmlfolder.Feeds, opml.Feed{
				Title:   feed.Title,
				FeedUrl: feed.FeedLink,
				SiteUrl: feed.Link,
			})
		}
		doc.Folders = append(doc.Folders, opmlfolder)
	}
	c.Out.Write([]byte(doc.OPML()))
}

func (s *Server) handlePageCrawl(c *router.Context) {
	url := c.Req.URL.Query().Get("url")

	if newUrl := silo.RedirectURL(url); newUrl != "" {
		url = newUrl
	}
	if content := silo.VideoIFrame(url); content != "" {
		c.JSON(http.StatusOK, map[string]string{
			"content": sanitizer.Sanitize(url, content),
		})
		return
	}
	if isInternalFromURL(url) {
		log.Printf("attempt to access internal IP %s from %s", url, c.Req.RemoteAddr)
		return
	}

	body, err := worker.GetBody(url)
	if err != nil {
		log.Print(err)
		c.Out.WriteHeader(http.StatusBadRequest)
		return
	}
	content, err := readability.ExtractContent(strings.NewReader(body))
	if err != nil {
		c.JSON(http.StatusOK, map[string]string{
			"content": "error: " + err.Error(),
		})
		return
	}
	content = sanitizer.Sanitize(url, content)
	c.JSON(http.StatusOK, map[string]string{
		"content": content,
	})
}

func (s *Server) handleLogout(c *router.Context) {
	auth.Logout(c.Out, s.BasePath)
	c.Out.WriteHeader(http.StatusNoContent)
}
