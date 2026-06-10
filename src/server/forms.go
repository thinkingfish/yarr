package server

import "github.com/nkanaev/yarr/src/storage"

type ItemUpdateForm struct {
	Status *storage.ItemStatus `json:"status,omitempty"`
}

type FolderUpdateForm struct {
	IsExpanded *bool `json:"is_expanded,omitempty"`
}
