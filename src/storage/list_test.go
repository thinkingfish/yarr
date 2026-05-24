package storage

import (
	"errors"
	"testing"
	"time"
)

func TestUpsertListAndGet(t *testing.T) {
	db := testDB()

	l := db.UpsertList("ml", "ML feeds", "https://git.example/foo.git", "main", "feeds.json", 600)
	if l == nil || l.Id == 0 {
		t.Fatal("expected list to be created")
	}
	if l.Slug != "ml" || l.Title != "ML feeds" || l.GitURL != "https://git.example/foo.git" {
		t.Fatalf("unexpected list: %#v", l)
	}
	if l.SyncIntervalSec != 600 {
		t.Fatalf("interval = %d", l.SyncIntervalSec)
	}

	got := db.GetListBySlug("ml")
	if got == nil || got.Id != l.Id {
		t.Fatal("GetListBySlug round-trip failed")
	}

	// Upsert again with new title — same row.
	l2 := db.UpsertList("ml", "Renamed", "https://git.example/foo.git", "main", "feeds.json", 600)
	if l2.Id != l.Id || l2.Title != "Renamed" {
		t.Fatalf("upsert did not update in place: %#v", l2)
	}
}

func TestSetListSyncStatus(t *testing.T) {
	db := testDB()
	l := db.UpsertList("s", "S", "git://x", "main", "f.json", 60)

	now := time.Now()
	db.SetListSyncStatus(l.Id, now, nil)
	got := db.GetList(l.Id)
	if got.LastSyncAt == nil || got.LastSyncError != nil {
		t.Fatalf("expected success status, got: %#v", got)
	}

	db.SetListSyncStatus(l.Id, now, errors.New("kaboom"))
	got = db.GetList(l.Id)
	if got.LastSyncError == nil || *got.LastSyncError != "kaboom" {
		t.Fatalf("expected error stored, got: %#v", got.LastSyncError)
	}
}

func TestUpsertManagedFeedScopedByList(t *testing.T) {
	db := testDB()
	a := db.UpsertList("a", "A", "git://a", "main", "f.json", 60)
	b := db.UpsertList("b", "B", "git://b", "main", "f.json", 60)

	fa := db.UpsertManagedFeed(a.Id, "Title A", "", "http://site.example", "http://site.example/feed.xml", nil)
	fb := db.UpsertManagedFeed(b.Id, "Title B", "", "http://site.example", "http://site.example/feed.xml", nil)
	if fa == nil || fb == nil {
		t.Fatal("both upserts should succeed")
	}
	if fa.Id == fb.Id {
		t.Fatal("same feed_link in different lists must be distinct rows")
	}

	// Upserting the same (list, feed_link) returns the same id.
	fa2 := db.UpsertManagedFeed(a.Id, "Title A v2", "", "http://site.example", "http://site.example/feed.xml", nil)
	if fa2.Id != fa.Id {
		t.Fatalf("upsert within list should be idempotent: %d vs %d", fa.Id, fa2.Id)
	}
	if fa2.Title != "Title A v2" {
		t.Fatalf("expected title to be overwritten on upsert, got %q", fa2.Title)
	}
}

func TestUpsertManagedFolderScopedByList(t *testing.T) {
	db := testDB()
	a := db.UpsertList("a", "A", "git://a", "main", "f.json", 60)
	b := db.UpsertList("b", "B", "git://b", "main", "f.json", 60)

	fa := db.UpsertManagedFolder(a.Id, "Topic")
	fb := db.UpsertManagedFolder(b.Id, "Topic")
	if fa.Id == fb.Id {
		t.Fatal("same folder title in different lists must be distinct rows")
	}
	fa2 := db.UpsertManagedFolder(a.Id, "Topic")
	if fa2.Id != fa.Id {
		t.Fatalf("upsert within list should be idempotent: %d vs %d", fa.Id, fa2.Id)
	}
}

func TestLegacyAndManagedCoexist(t *testing.T) {
	db := testDB()

	// Legacy feed: list_id NULL, unique on feed_link.
	legacy := db.CreateFeed("Legacy", "", "http://x.example", "http://x.example/feed.xml", nil)
	if legacy == nil {
		t.Fatal("legacy feed create failed")
	}

	// A managed feed with the same feed_link in a list is allowed.
	l := db.UpsertList("lx", "Lx", "git://x", "main", "f.json", 60)
	managed := db.UpsertManagedFeed(l.Id, "Managed", "", "http://x.example", "http://x.example/feed.xml", nil)
	if managed == nil || managed.Id == legacy.Id {
		t.Fatalf("managed should be a distinct row: legacy=%v managed=%v", legacy, managed)
	}
}

func TestDeleteListFeedsExcept(t *testing.T) {
	db := testDB()
	l := db.UpsertList("l", "L", "git://l", "main", "f.json", 60)

	a := db.UpsertManagedFeed(l.Id, "A", "", "", "http://a/feed.xml", nil)
	b := db.UpsertManagedFeed(l.Id, "B", "", "", "http://b/feed.xml", nil)
	c := db.UpsertManagedFeed(l.Id, "C", "", "", "http://c/feed.xml", nil)
	if a == nil || b == nil || c == nil {
		t.Fatal("setup failed")
	}

	if err := db.DeleteListFeedsExcept(l.Id, []string{"http://a/feed.xml", "http://c/feed.xml"}); err != nil {
		t.Fatal(err)
	}
	feeds := db.ListFeedsByList(l.Id)
	if len(feeds) != 2 {
		t.Fatalf("expected 2 feeds, got %d", len(feeds))
	}
	for _, f := range feeds {
		if f.FeedLink == "http://b/feed.xml" {
			t.Fatal("feed B should have been deleted")
		}
	}
}

func TestDeleteListFoldersExcept(t *testing.T) {
	db := testDB()
	l := db.UpsertList("l", "L", "git://l", "main", "f.json", 60)

	db.UpsertManagedFolder(l.Id, "x")
	db.UpsertManagedFolder(l.Id, "y")
	db.UpsertManagedFolder(l.Id, "z")

	if err := db.DeleteListFoldersExcept(l.Id, []string{"x", "z"}); err != nil {
		t.Fatal(err)
	}
	folders := db.ListFoldersByList(l.Id)
	if len(folders) != 2 {
		t.Fatalf("expected 2 folders, got %d", len(folders))
	}
}

func TestDeleteListCascades(t *testing.T) {
	db := testDB()
	l := db.UpsertList("l", "L", "git://l", "main", "f.json", 60)
	folder := db.UpsertManagedFolder(l.Id, "F")
	db.UpsertManagedFeed(l.Id, "A", "", "", "http://a/feed.xml", &folder.Id)
	db.UpsertManagedFeed(l.Id, "B", "", "", "http://b/feed.xml", nil)

	if err := db.DeleteListsExcept([]string{}); err != nil {
		t.Fatal(err)
	}
	if db.GetList(l.Id) != nil {
		t.Fatal("list should be gone")
	}
	if len(db.ListFeedsByList(l.Id)) != 0 {
		t.Fatal("feeds should have cascaded")
	}
	if len(db.ListFoldersByList(l.Id)) != 0 {
		t.Fatal("folders should have cascaded")
	}
}
