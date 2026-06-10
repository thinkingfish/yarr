// Package sync owns the lifecycle of git-backed feed lists: load config,
// fetch JSON snapshots from each list's git repo, and reconcile them with
// the storage layer.
package sync

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is the top-level TOML structure read from disk.
type Config struct {
	Lists []ListConfig `toml:"list"`
}

// ListConfig describes a single git-managed feed list.
type ListConfig struct {
	Slug            string `toml:"slug"`
	Title           string `toml:"title"`
	GitURL          string `toml:"git_url"`
	GitRef          string `toml:"git_ref"`
	JSONPath        string `toml:"json_path"`
	SyncIntervalSec int    `toml:"sync_interval_sec"`
}

var slugRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// LoadConfig reads and validates a TOML config file.
func LoadConfig(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var cfg Config
	if err := toml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if err := cfg.normalize(); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func (c *Config) normalize() error {
	if len(c.Lists) == 0 {
		return errors.New("config has no [[list]] entries")
	}
	seen := make(map[string]bool, len(c.Lists))
	for i := range c.Lists {
		l := &c.Lists[i]
		l.Slug = strings.TrimSpace(l.Slug)
		l.Title = strings.TrimSpace(l.Title)
		l.GitURL = strings.TrimSpace(l.GitURL)
		l.GitRef = strings.TrimSpace(l.GitRef)
		l.JSONPath = filepath.ToSlash(strings.TrimSpace(l.JSONPath))

		if !slugRE.MatchString(l.Slug) {
			return fmt.Errorf("list %q: slug must match %s", l.Slug, slugRE)
		}
		if seen[l.Slug] {
			return fmt.Errorf("duplicate slug %q", l.Slug)
		}
		seen[l.Slug] = true
		if l.Title == "" {
			l.Title = l.Slug
		}
		if l.GitURL == "" {
			return fmt.Errorf("list %q: git_url is required", l.Slug)
		}
		if l.JSONPath == "" {
			return fmt.Errorf("list %q: json_path is required", l.Slug)
		}
		if strings.HasPrefix(l.JSONPath, "/") || strings.Contains(l.JSONPath, "..") {
			return fmt.Errorf("list %q: json_path must be a relative path inside the repo", l.Slug)
		}
		if l.SyncIntervalSec <= 0 {
			l.SyncIntervalSec = 900
		}
	}
	return nil
}

// ListDoc is the on-disk shape of the JSON feed manifest:
//
//	{
//	  "title": "...",
//	  "folders": [{"title": "...", "feeds": [...]}, ...],
//	  "feeds": [...]
//	}
type ListDoc struct {
	Title   string     `json:"title"`
	Folders []FolderDoc `json:"folders"`
	Feeds   []FeedDoc   `json:"feeds"`
}

type FolderDoc struct {
	Title string    `json:"title"`
	Feeds []FeedDoc `json:"feeds"`
}

// FeedDoc is one feed entry. The `feed` URL is the stable identity key.
type FeedDoc struct {
	Title       string `json:"title"`
	Feed        string `json:"feed"`
	Site        string `json:"site"`
	Description string `json:"description"`
}

// ParseListDoc reads, validates, and returns a list manifest.
func ParseListDoc(data []byte) (*ListDoc, error) {
	var d ListDoc
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, fmt.Errorf("parse manifest: %w", err)
	}
	// dedupe by feed URL: first occurrence wins, with folder feeds taking
	// precedence over top-level entries.
	seen := make(map[string]bool)
	for fi := range d.Folders {
		kept := d.Folders[fi].Feeds[:0]
		for _, f := range d.Folders[fi].Feeds {
			if f.Feed == "" || seen[f.Feed] {
				continue
			}
			seen[f.Feed] = true
			kept = append(kept, f)
		}
		d.Folders[fi].Feeds = kept
	}
	kept := d.Feeds[:0]
	for _, f := range d.Feeds {
		if f.Feed == "" || seen[f.Feed] {
			continue
		}
		seen[f.Feed] = true
		kept = append(kept, f)
	}
	d.Feeds = kept
	return &d, nil
}
