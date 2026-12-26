package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/store"
)

// everyonesTrash reads the optional ?owner=all, which only counts with
// files.all. Unlike in folder listings it must be asked for, because emptying
// the bin takes the same parameter.
func (s *Server) everyonesTrash(w http.ResponseWriter, r *http.Request) (everyones, ok bool) {
	switch r.URL.Query().Get("owner") {
	case "", "me":
		return false, true
	case "all":
		if s.caller(r).All {
			return true, true
		}
		writeError(w, http.StatusForbidden, "only people who manage all files can see everyone's recycle bin")
	default:
		writeError(w, http.StatusBadRequest, "owner must be me or all")
	}
	return false, false
}

// handleListTrash lists the recycle bin (GET /api/trash?owner=&limit=&offset=).
func (s *Server) handleListTrash(w http.ResponseWriter, r *http.Request) {
	everyones, ok := s.everyonesTrash(w, r)
	if !ok {
		return
	}
	limit, offset, ok := parseListWindow(r)
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("limit must be 1-%d and offset >= 0", maxListLimit))
		return
	}
	items, err := s.store.Trash(r.Context(), s.caller(r), everyones, limit, offset)
	if err != nil {
		log.Printf("list the recycle bin: %v", err)
		writeError(w, http.StatusInternalServerError, "could not list the recycle bin")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

type restored struct {
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	ParentID *int64 `json:"parent_id"` // null: the owner's top level
	Folder   string `json:"folder,omitempty"`
}

// handleRestore takes an item out of the recycle bin and says where it is now.
func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	t, err := s.pool.Restore(r.Context(), s.caller(r), id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		notInTrash(w)
	case errors.Is(err, pool.ErrDeleting):
		writeError(w, http.StatusConflict, "this item is being deleted for good")
	case errors.Is(err, store.ErrBeingDeleted):
		writeError(w, http.StatusConflict, "the folder it goes back to is being deleted for good; once that's done, it can be restored to the top level")
	case err != nil:
		log.Printf("restore file %d: %v", id, err)
		writeError(w, http.StatusInternalServerError, "could not restore this item")
	default:
		writeJSON(w, http.StatusOK, restored{ID: t.ID, Name: t.Name, ParentID: t.FolderID, Folder: t.Folder})
	}
}

// handlePurge deletes an item in the recycle bin for good.
func (s *Server) handlePurge(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	t, err := s.store.TrashItem(r.Context(), s.caller(r), id)
	if errors.Is(err, store.ErrNotFound) {
		notInTrash(w)
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not check access")
		return
	}
	if !t.CanPurge {
		writeError(w, http.StatusForbidden, "only the owner can delete this for good")
		return
	}
	s.purge(w, r, []store.Trashed{{ID: id, DeletedAt: t.DeletedAt.Unix()}})
}

// handleEmptyTrash deletes for good what the caller has in the recycle bin,
// or with ?owner=all what anyone has. What they deleted in other people's
// folders stays: that belongs to its owner.
func (s *Server) handleEmptyTrash(w http.ResponseWriter, r *http.Request) {
	everyones, ok := s.everyonesTrash(w, r)
	if !ok {
		return
	}
	var items []store.Trashed
	var err error
	if everyones {
		items, err = s.store.AllTrash(r.Context())
	} else {
		items, err = s.store.TrashOf(r.Context(), userID(r))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list the recycle bin")
		return
	}
	s.purge(w, r, items)
}

func (s *Server) purge(w http.ResponseWriter, r *http.Request, items []store.Trashed) {
	// Finished even if the client leaves.
	err := s.pool.Purge(context.WithoutCancel(r.Context()), items)
	var failed *pool.DeleteError
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.As(err, &failed):
		what := "the file couldn't be deleted from its storage provider, so it's still in the recycle bin"
		if failed.Failed > 1 {
			what = fmt.Sprintf("%d files couldn't be deleted from their storage provider and are still in the recycle bin", failed.Failed)
		}
		writeError(w, http.StatusBadGateway, what+"; UniDisk will try again when their time is up")
	case errors.Is(err, pool.ErrDeleting):
		what := "this item is already being deleted for good"
		if len(items) > 1 {
			what = "some items are already being deleted for good; that can take a while"
		}
		writeError(w, http.StatusConflict, what)
	default:
		log.Printf("empty the recycle bin: %v", err)
		writeError(w, http.StatusInternalServerError, "could not delete everything")
	}
}

func notInTrash(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "this item isn't in the recycle bin")
}
