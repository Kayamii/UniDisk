package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"

	"github.com/unidisk/unidisk/internal/store"
)

// maxMoveItems caps the items in one move.
const maxMoveItems = 1000

type moveBody struct {
	IDs []int64 `json:"ids"`
	// Raw, to tell null (the top level) from a forgotten parent_id.
	ParentID json.RawMessage `json:"parent_id"`
}

// handleMoveFiles moves items to a folder, or to the top level: all or none.
func (s *Server) handleMoveFiles(w http.ResponseWriter, r *http.Request) {
	var body moveBody
	if !decodeJSON(w, r, &body) {
		return
	}
	if len(body.IDs) == 0 || len(body.IDs) > maxMoveItems {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("ids must list 1-%d items", maxMoveItems))
		return
	}
	var parent *int64
	if body.ParentID == nil || json.Unmarshal(body.ParentID, &parent) != nil {
		writeError(w, http.StatusBadRequest, "parent_id must be a folder's id, or null for the top level")
		return
	}
	err := s.pool.Move(r.Context(), s.caller(r), dedupe(body.IDs), parent)
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrNotFound):
		fileNotFound(w)
	case errors.Is(err, store.ErrFolderNotFound), errors.Is(err, store.ErrNotAFolder), errors.Is(err, store.ErrIntoItself):
		writeError(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, store.ErrReadOnlyItem), errors.Is(err, store.ErrFolderViewOnly),
		errors.Is(err, store.ErrCantChange), errors.Is(err, store.ErrNotYoursToMove):
		writeError(w, http.StatusForbidden, err.Error())
	case errors.Is(err, store.ErrNameTaken), errors.Is(err, store.ErrBeingDeleted):
		writeError(w, http.StatusConflict, err.Error())
	default:
		log.Printf("move of %d items failed: %v", len(body.IDs), err)
		writeError(w, http.StatusInternalServerError, "could not move")
	}
}
