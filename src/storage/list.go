package storage

import (
	"database/sql"
	"log"
	"time"
)

type List struct {
	Id              int64      `json:"id"`
	Slug            string     `json:"slug"`
	Title           string     `json:"title"`
	GitURL          string     `json:"git_url"`
	GitRef          string     `json:"git_ref"`
	JSONPath        string     `json:"json_path"`
	SyncIntervalSec int        `json:"sync_interval_sec"`
	LastSyncAt      *time.Time `json:"last_sync_at"`
	LastSyncError   *string    `json:"last_sync_error"`
}

// UpsertList inserts a new list or updates the config of an existing one
// (matched by slug). Sync status fields are left untouched.
func (s *Storage) UpsertList(slug, title, gitURL, gitRef, jsonPath string, syncIntervalSec int) *List {
	row := s.db.QueryRow(`
		insert into lists (slug, title, git_url, git_ref, json_path, sync_interval_sec)
		values (:slug, :title, :git_url, :git_ref, :json_path, :sync_interval_sec)
		on conflict (slug) do update set
			title             = excluded.title,
			git_url           = excluded.git_url,
			git_ref           = excluded.git_ref,
			json_path         = excluded.json_path,
			sync_interval_sec = excluded.sync_interval_sec
		returning id`,
		sql.Named("slug", slug),
		sql.Named("title", title),
		sql.Named("git_url", gitURL),
		sql.Named("git_ref", gitRef),
		sql.Named("json_path", jsonPath),
		sql.Named("sync_interval_sec", syncIntervalSec),
	)
	var id int64
	if err := row.Scan(&id); err != nil {
		log.Print(err)
		return nil
	}
	return s.GetList(id)
}

func (s *Storage) GetList(id int64) *List {
	var l List
	err := s.db.QueryRow(`
		select id, slug, title, git_url, git_ref, json_path,
		       sync_interval_sec, last_sync_at, last_sync_error
		from lists where id = :id
	`, sql.Named("id", id)).Scan(
		&l.Id, &l.Slug, &l.Title, &l.GitURL, &l.GitRef, &l.JSONPath,
		&l.SyncIntervalSec, &l.LastSyncAt, &l.LastSyncError,
	)
	if err != nil {
		if err != sql.ErrNoRows {
			log.Print(err)
		}
		return nil
	}
	return &l
}

func (s *Storage) GetListBySlug(slug string) *List {
	var l List
	err := s.db.QueryRow(`
		select id, slug, title, git_url, git_ref, json_path,
		       sync_interval_sec, last_sync_at, last_sync_error
		from lists where slug = :slug
	`, sql.Named("slug", slug)).Scan(
		&l.Id, &l.Slug, &l.Title, &l.GitURL, &l.GitRef, &l.JSONPath,
		&l.SyncIntervalSec, &l.LastSyncAt, &l.LastSyncError,
	)
	if err != nil {
		if err != sql.ErrNoRows {
			log.Print(err)
		}
		return nil
	}
	return &l
}

func (s *Storage) ListLists() []List {
	result := make([]List, 0)
	rows, err := s.db.Query(`
		select id, slug, title, git_url, git_ref, json_path,
		       sync_interval_sec, last_sync_at, last_sync_error
		from lists
		order by title collate nocase
	`)
	if err != nil {
		log.Print(err)
		return result
	}
	for rows.Next() {
		var l List
		if err = rows.Scan(
			&l.Id, &l.Slug, &l.Title, &l.GitURL, &l.GitRef, &l.JSONPath,
			&l.SyncIntervalSec, &l.LastSyncAt, &l.LastSyncError,
		); err != nil {
			log.Print(err)
			return result
		}
		result = append(result, l)
	}
	return result
}

func (s *Storage) SetListSyncStatus(id int64, at time.Time, syncErr error) {
	var errStr *string
	if syncErr != nil {
		msg := syncErr.Error()
		errStr = &msg
	}
	_, err := s.db.Exec(`
		update lists set last_sync_at = :at, last_sync_error = :err where id = :id
	`,
		sql.Named("id", id),
		sql.Named("at", at.UTC()),
		sql.Named("err", errStr),
	)
	if err != nil {
		log.Print(err)
	}
}

// DeleteListsExcept removes any list whose slug is not in keepSlugs, along
// with its feeds, folders, items, http_states, and feed_errors. Cascade is
// performed explicitly because FK enforcement is off on this connection.
func (s *Storage) DeleteListsExcept(keepSlugs []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`create temp table if not exists _keep_lists (slug text primary key)`); err != nil {
		return err
	}
	if _, err = tx.Exec(`delete from _keep_lists`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`insert or ignore into _keep_lists(slug) values (?)`)
	if err != nil {
		return err
	}
	for _, sl := range keepSlugs {
		if _, err = stmt.Exec(sl); err != nil {
			stmt.Close()
			return err
		}
	}
	stmt.Close()

	const doomedFeedIds = `
		select id from feeds where list_id in (
			select id from lists where slug not in (select slug from _keep_lists)
		)
	`
	for _, stmt := range []string{
		`delete from items        where feed_id in (` + doomedFeedIds + `)`,
		`delete from http_states  where feed_id in (` + doomedFeedIds + `)`,
		`delete from feed_errors  where feed_id in (` + doomedFeedIds + `)`,
		`delete from feeds   where list_id in (select id from lists where slug not in (select slug from _keep_lists))`,
		`delete from folders where list_id in (select id from lists where slug not in (select slug from _keep_lists))`,
		`delete from lists   where slug    not in (select slug from _keep_lists)`,
	} {
		if _, err = tx.Exec(stmt); err != nil {
			return err
		}
	}
	return tx.Commit()
}
