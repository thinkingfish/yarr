package sync

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "lists.toml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadConfigValid(t *testing.T) {
	path := writeConfig(t, `
[[list]]
slug = "ml"
title = "ML feeds"
git_url = "git://example/repo.git"
git_ref = "main"
json_path = "lists/ml.json"
sync_interval_sec = 600
`)
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Lists) != 1 {
		t.Fatalf("got %d lists", len(cfg.Lists))
	}
	l := cfg.Lists[0]
	if l.Slug != "ml" || l.Title != "ML feeds" || l.SyncIntervalSec != 600 {
		t.Fatalf("unexpected: %#v", l)
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	path := writeConfig(t, `
[[list]]
slug = "x"
git_url = "git://x"
json_path = "x.json"
`)
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	l := cfg.Lists[0]
	if l.Title != "x" {
		t.Fatalf("title should default to slug, got %q", l.Title)
	}
	if l.SyncIntervalSec != 900 {
		t.Fatalf("interval default = %d", l.SyncIntervalSec)
	}
}

func TestLoadConfigRejectsBadSlug(t *testing.T) {
	path := writeConfig(t, `
[[list]]
slug = "Bad Slug"
git_url = "git://x"
json_path = "x.json"
`)
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("expected slug validation error")
	}
}

func TestLoadConfigRejectsTraversal(t *testing.T) {
	path := writeConfig(t, `
[[list]]
slug = "ok"
git_url = "git://x"
json_path = "../etc/passwd"
`)
	_, err := LoadConfig(path)
	if err == nil || !strings.Contains(err.Error(), "json_path") {
		t.Fatalf("expected json_path validation error, got %v", err)
	}
}

func TestLoadConfigRejectsDuplicateSlug(t *testing.T) {
	path := writeConfig(t, `
[[list]]
slug = "x"
git_url = "git://x"
json_path = "x.json"

[[list]]
slug = "x"
git_url = "git://y"
json_path = "y.json"
`)
	if _, err := LoadConfig(path); err == nil {
		t.Fatal("expected duplicate slug error")
	}
}

func TestParseListDoc(t *testing.T) {
	raw := []byte(`{
	  "title": "T",
	  "folders": [
	    {"title": "A", "feeds": [
	      {"title": "f1", "feed": "http://a/1.xml"},
	      {"title": "dup", "feed": "http://a/1.xml"}
	    ]}
	  ],
	  "feeds": [
	    {"title": "f2", "feed": "http://b/2.xml"},
	    {"title": "should be dropped", "feed": "http://a/1.xml"}
	  ]
	}`)
	doc, err := ParseListDoc(raw)
	if err != nil {
		t.Fatal(err)
	}
	if len(doc.Folders) != 1 || len(doc.Folders[0].Feeds) != 1 {
		t.Fatalf("folders not deduped: %#v", doc.Folders)
	}
	if len(doc.Feeds) != 1 || doc.Feeds[0].Feed != "http://b/2.xml" {
		t.Fatalf("top-level not deduped against folders: %#v", doc.Feeds)
	}
}
