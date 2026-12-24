package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// Recent files and favorites belong to the person signed in: the routes take
// no user, and API keys neither read nor change them.

const recentDefaultLimit = 100

// recordUse puts a file at the top of the user's recent files. What an API key
// does isn't the person's own activity, and HEAD gives no content. A failure must not fail the request.
func (s *Server) recordUse(r *http.Request, fileID int64, used string) {
	if isAPIKeyRequest(r) || r.Method == http.MethodHead {
		return
	}
	if err := s.store.RecordUse(context.WithoutCancel(r.Context()), userID(r), fileID, used); err != nil {
		log.Printf("recent files: %v", err)
	}
}

// favorites returns which items to mark as the user's favorites.
func (s *Server) favorites(r *http.Request) (map[int64]bool, error) {
	if isAPIKeyRequest(r) {
		return nil, nil
	}
	return s.store.FavoriteIDs(r.Context(), userID(r))
}

type recentItem struct {
	searchResult
	Used   string    `json:"used"` // opened, downloaded or uploaded
	UsedAt time.Time `json:"used_at"`
}

// handleRecent lists the files the user opened, downloaded or uploaded last
// (GET /api/files/recent?limit=).
func (s *Server) handleRecent(w http.ResponseWriter, r *http.Request) {
	limit := recentDefaultLimit
	if raw := r.URL.Query().Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > store.RecentKept {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("limit must be 1 to %d", store.RecentKept))
			return
		}
		limit = n
	}
	recent, err := s.store.RecentFiles(r.Context(), s.caller(r), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list recent files")
		return
	}
	files := make([]*store.File, len(recent))
	uses := make(map[int64]store.RecentFile, len(recent))
	for i, f := range recent {
		files[i], uses[f.ID] = f.File, f
	}
	found, err := s.viewWithPaths(r, files)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list recent files")
		return
	}
	out := make([]recentItem, len(found))
	for i, f := range found {
		out[i] = recentItem{searchResult: f, Used: uses[f.ID].Used, UsedAt: uses[f.ID].UsedAt}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleFavorites lists the user's favorites (GET /api/files/favorites, with
// the type, sort and order of a folder).
func (s *Server) handleFavorites(w http.ResponseWriter, r *http.Request) {
	list, err := parseListing(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	files, err := s.store.Favorites(r.Context(), s.caller(r), list)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list favorites")
		return
	}
	out, err := s.viewWithPaths(r, files)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list favorites")
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleAddFavorite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, _, ok := s.loadVisible(w, r, id); !ok {
		return
	}
	switch err := s.store.AddFavorite(r.Context(), s.caller(r), id); {
	case errors.Is(err, store.ErrNotFound):
		fileNotFound(w)
	case errors.Is(err, store.ErrTooManyFavorites):
		writeError(w, http.StatusConflict, fmt.Sprintf("you can have at most %d favorites", store.MaxFavorites))
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not add the favorite")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleRemoveFavorite answers the same whether or not the item exists or was
// a favorite.
func (s *Server) handleRemoveFavorite(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.store.RemoveFavorite(r.Context(), userID(r), id); err != nil {
		writeError(w, http.StatusInternalServerError, "could not remove the favorite")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
