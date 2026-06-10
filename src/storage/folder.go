package storage

import (
	"database/sql"
	"log"
)

type Folder struct {
	Id         int64  `json:"id"`
	ListId     *int64 `json:"list_id"`
	Title      string `json:"title"`
	IsExpanded bool   `json:"is_expanded"`
}

func (s *Storage) CreateFolder(title string) *Folder {
	expanded := true
	row := s.db.QueryRow(`
		insert into folders (title, is_expanded) values (:title, :is_expanded)
		on conflict (title) where list_id is null do update set title = :title
        returning id`,
		sql.Named("title", title),
		sql.Named("is_expanded", expanded),
	)
	var id int64
	err := row.Scan(&id)

	if err != nil {
		log.Print(err)
		return nil
	}
	return &Folder{Id: id, Title: title, IsExpanded: expanded}
}

func (s *Storage) UpsertManagedFolder(listId int64, title string) *Folder {
	expanded := true
	row := s.db.QueryRow(`
		insert into folders (list_id, title, is_expanded)
		values (:list_id, :title, :is_expanded)
		on conflict (list_id, title) where list_id is not null
		do update set title = excluded.title
		returning id`,
		sql.Named("list_id", listId),
		sql.Named("title", title),
		sql.Named("is_expanded", expanded),
	)
	var id int64
	if err := row.Scan(&id); err != nil {
		log.Print(err)
		return nil
	}
	return &Folder{Id: id, ListId: &listId, Title: title, IsExpanded: expanded}
}

func (s *Storage) DeleteListFoldersExcept(listId int64, keepTitles []string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`create temp table if not exists _keep_folders (title text primary key)`); err != nil {
		return err
	}
	if _, err = tx.Exec(`delete from _keep_folders`); err != nil {
		return err
	}
	stmt, err := tx.Prepare(`insert or ignore into _keep_folders(title) values (?)`)
	if err != nil {
		return err
	}
	for _, t := range keepTitles {
		if _, err = stmt.Exec(t); err != nil {
			stmt.Close()
			return err
		}
	}
	stmt.Close()
	if _, err = tx.Exec(`
		delete from folders
		where list_id = :list_id
		and title not in (select title from _keep_folders)
	`, sql.Named("list_id", listId)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Storage) DeleteFolder(folderId int64) bool {
	_, err := s.db.Exec(`delete from folders where id = :id`, sql.Named("id", folderId))
	if err != nil {
		log.Print(err)
	}
	return err == nil
}

func (s *Storage) RenameFolder(folderId int64, newTitle string) bool {
	_, err := s.db.Exec(`update folders set title = :title where id = :id`,
		sql.Named("title", newTitle),
		sql.Named("id", folderId),
	)
	return err == nil
}

func (s *Storage) ToggleFolderExpanded(folderId int64, isExpanded bool) bool {
	_, err := s.db.Exec(`update folders set is_expanded = :is_expanded where id = :id`,
		sql.Named("is_expanded", isExpanded),
		sql.Named("id", folderId),
	)
	return err == nil
}

func (s *Storage) ListFolders() []Folder {
	result := make([]Folder, 0)
	rows, err := s.db.Query(`
		select id, list_id, title, is_expanded
		from folders
		order by title collate nocase
	`)
	if err != nil {
		log.Print(err)
		return result
	}
	for rows.Next() {
		var f Folder
		err = rows.Scan(&f.Id, &f.ListId, &f.Title, &f.IsExpanded)
		if err != nil {
			log.Print(err)
			return result
		}
		result = append(result, f)
	}
	return result
}

func (s *Storage) ListFoldersByList(listId int64) []Folder {
	result := make([]Folder, 0)
	rows, err := s.db.Query(`
		select id, list_id, title, is_expanded
		from folders
		where list_id = :list_id
		order by title collate nocase
	`, sql.Named("list_id", listId))
	if err != nil {
		log.Print(err)
		return result
	}
	for rows.Next() {
		var f Folder
		if err = rows.Scan(&f.Id, &f.ListId, &f.Title, &f.IsExpanded); err != nil {
			log.Print(err)
			return result
		}
		result = append(result, f)
	}
	return result
}
