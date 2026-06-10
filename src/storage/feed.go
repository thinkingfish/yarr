package storage

import (
	"database/sql"
	"log"
)

type Feed struct {
	Id          int64   `json:"id"`
	ListId      *int64  `json:"list_id"`
	FolderId    *int64  `json:"folder_id"`
	Title       string  `json:"title"`
	Description string  `json:"description"`
	Link        string  `json:"link"`
	FeedLink    string  `json:"feed_link"`
	Icon        *[]byte `json:"icon,omitempty"`
	HasIcon     bool    `json:"has_icon"`
}

func (s *Storage) CreateFeed(title, description, link, feedLink string, folderId *int64) *Feed {
	if title == "" {
		title = feedLink
	}
	row := s.db.QueryRow(`
		insert into feeds (title, description, link, feed_link, folder_id)
		values (:title, :description, :link, :feed_link, :folder_id)
		on conflict (feed_link) where list_id is null do update set folder_id = :folder_id
        returning id`,
		sql.Named("title", title),
		sql.Named("description", description),
		sql.Named("link", link),
		sql.Named("feed_link", feedLink),
		sql.Named("folder_id", folderId),
	)

	var id int64
	err := row.Scan(&id)
	if err != nil {
		log.Print(err)
		return nil
	}
	return &Feed{
		Id:          id,
		Title:       title,
		Description: description,
		Link:        link,
		FeedLink:    feedLink,
		FolderId:    folderId,
	}
}

func (s *Storage) UpsertManagedFeed(listId int64, title, description, link, feedLink string, folderId *int64) *Feed {
	if title == "" {
		title = feedLink
	}
	row := s.db.QueryRow(`
		insert into feeds (list_id, title, description, link, feed_link, folder_id)
		values (:list_id, :title, :description, :link, :feed_link, :folder_id)
		on conflict (list_id, feed_link) where list_id is not null do update set
			title       = excluded.title,
			description = excluded.description,
			link        = excluded.link,
			folder_id   = excluded.folder_id
        returning id`,
		sql.Named("list_id", listId),
		sql.Named("title", title),
		sql.Named("description", description),
		sql.Named("link", link),
		sql.Named("feed_link", feedLink),
		sql.Named("folder_id", folderId),
	)
	var id int64
	if err := row.Scan(&id); err != nil {
		log.Print(err)
		return nil
	}
	return &Feed{
		Id:          id,
		ListId:      &listId,
		FolderId:    folderId,
		Title:       title,
		Description: description,
		Link:        link,
		FeedLink:    feedLink,
	}
}

func (s *Storage) DeleteListFeedsExcept(listId int64, keepFeedLinks []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`create temp table if not exists _keep_feeds (feed_link text primary key)`); err != nil {
		return err
	}
	if _, err = tx.Exec(`delete from _keep_feeds`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`insert or ignore into _keep_feeds(feed_link) values (?)`)
	if err != nil {
		return err
	}
	for _, fl := range keepFeedLinks {
		if _, err = stmt.Exec(fl); err != nil {
			stmt.Close()
			return err
		}
	}
	stmt.Close()
	const doomed = `
		select id from feeds
		where list_id = :list_id
		and feed_link not in (select feed_link from _keep_feeds)
	`
	for _, q := range []string{
		`delete from items       where feed_id in (` + doomed + `)`,
		`delete from http_states where feed_id in (` + doomed + `)`,
		`delete from feed_errors where feed_id in (` + doomed + `)`,
		`delete from feeds       where id      in (` + doomed + `)`,
	} {
		if _, err = tx.Exec(q, sql.Named("list_id", listId)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Storage) DeleteFeed(feedId int64) bool {
	result, err := s.db.Exec(`delete from feeds where id = :id`, sql.Named("id", feedId))
	if err != nil {
		log.Print(err)
		return false
	}
	nrows, err := result.RowsAffected()
	if err != nil {
		if err != sql.ErrNoRows {
			log.Print(err)
		}
		return false
	}
	return nrows == 1
}

type UpdateFeedParams struct {
	Title    *string
	FeedLink *string
	FolderID Nullable[int64]
	Icon     Nullable[[]byte]
}

func (s *Storage) UpdateFeed(feedId int64, params UpdateFeedParams) (bool, error) {
	_, err := s.db.Exec(`
		update feeds set
			title     = coalesce(:title, title),
			feed_link = coalesce(:feed_link, feed_link),
			folder_id = case when :update_folder_id then :folder_id else folder_id end,
			icon      = case when :update_icon then :icon else icon end
		where id = :id
	`,
		sql.Named("id", feedId),
		sql.Named("title", params.Title),
		sql.Named("feed_link", params.FeedLink),
		sql.Named("update_folder_id", params.FolderID.Set),
		sql.Named("folder_id", params.FolderID.Value),
		sql.Named("update_icon", params.Icon.Set),
		sql.Named("icon", params.Icon.Value),
	)
	if err != nil {
		log.Print(err)
		return false, err
	}
	return true, nil
}

func (s *Storage) ListFeeds() []Feed {
	result := make([]Feed, 0)
	rows, err := s.db.Query(`
		select id, list_id, folder_id, title, description, link, feed_link,
		       ifnull(length(icon), 0) > 0 as has_icon
		from feeds
		order by title collate nocase
	`)
	if err != nil {
		log.Print(err)
		return result
	}
	for rows.Next() {
		var f Feed
		err = rows.Scan(
			&f.Id,
			&f.ListId,
			&f.FolderId,
			&f.Title,
			&f.Description,
			&f.Link,
			&f.FeedLink,
			&f.HasIcon,
		)
		if err != nil {
			log.Print(err)
			return result
		}
		result = append(result, f)
	}
	return result
}

func (s *Storage) ListFeedsByList(listId int64) []Feed {
	result := make([]Feed, 0)
	rows, err := s.db.Query(`
		select id, list_id, folder_id, title, description, link, feed_link,
		       ifnull(length(icon), 0) > 0 as has_icon
		from feeds
		where list_id = :list_id
		order by title collate nocase
	`, sql.Named("list_id", listId))
	if err != nil {
		log.Print(err)
		return result
	}
	for rows.Next() {
		var f Feed
		if err = rows.Scan(
			&f.Id, &f.ListId, &f.FolderId, &f.Title, &f.Description,
			&f.Link, &f.FeedLink, &f.HasIcon,
		); err != nil {
			log.Print(err)
			return result
		}
		result = append(result, f)
	}
	return result
}

func (s *Storage) ListFeedsMissingIcons() []Feed {
	result := make([]Feed, 0)
	rows, err := s.db.Query(`
		select id, list_id, folder_id, title, description, link, feed_link
		from feeds
		where icon is null
	`)
	if err != nil {
		log.Print(err)
		return result
	}
	for rows.Next() {
		var f Feed
		err = rows.Scan(
			&f.Id,
			&f.ListId,
			&f.FolderId,
			&f.Title,
			&f.Description,
			&f.Link,
			&f.FeedLink,
		)
		if err != nil {
			log.Print(err)
			return result
		}
		result = append(result, f)
	}
	return result
}

func (s *Storage) GetFeed(id int64) *Feed {
	var f Feed
	err := s.db.QueryRow(`
		select
			id, list_id, folder_id, title, link, feed_link,
			icon, ifnull(icon, '') != '' as has_icon
		from feeds where id = :id
	`, sql.Named("id", id)).Scan(
		&f.Id, &f.ListId, &f.FolderId, &f.Title, &f.Link, &f.FeedLink,
		&f.Icon, &f.HasIcon,
	)
	if err != nil {
		if err != sql.ErrNoRows {
			log.Print(err)
		}
		return nil
	}
	return &f
}

func (s *Storage) ResetFeedErrors() {
	if _, err := s.db.Exec(`delete from feed_errors`); err != nil {
		log.Print(err)
	}
}

func (s *Storage) SetFeedError(feedID int64, lastError error) {
	_, err := s.db.Exec(`
		insert into feed_errors (feed_id, error)
		values (:feed_id, :error)
		on conflict (feed_id) do update set error = excluded.error`,
		sql.Named("feed_id", feedID),
		sql.Named("error", lastError.Error()),
	)
	if err != nil {
		log.Print(err)
	}
}

func (s *Storage) GetFeedErrors() map[int64]string {
	errors := make(map[int64]string)

	rows, err := s.db.Query(`select feed_id, error from feed_errors`)
	if err != nil {
		log.Print(err)
		return errors
	}

	for rows.Next() {
		var id int64
		var error string
		if err = rows.Scan(&id, &error); err != nil {
			log.Print(err)
		}
		errors[id] = error
	}
	return errors
}
