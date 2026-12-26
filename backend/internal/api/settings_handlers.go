package api

import (
	"fmt"
	"net/http"

	"github.com/unidisk/unidisk/internal/store"
)

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	set, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load settings")
		return
	}
	writeJSON(w, http.StatusOK, set)
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		FillThresholdPct        *int    `json:"fill_threshold_pct"`
		DefaultUploadVisibility *string `json:"default_upload_visibility"`
		TrashRetentionDays      *int    `json:"trash_retention_days"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if v := body.DefaultUploadVisibility; v != nil && *v != store.VisibilityPrivate && *v != store.VisibilityEveryone {
		writeError(w, http.StatusBadRequest, "default_upload_visibility must be private or everyone")
		return
	}
	if d := body.TrashRetentionDays; d != nil && (*d < 0 || *d > store.MaxTrashDays) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("trash_retention_days must be 0 (off) to %d", store.MaxTrashDays))
		return
	}
	// Clamp to a sane range. 100 effectively disables the soft cap (always
	// round-robin); a tiny value pushes everything to the fallback.
	if p := body.FillThresholdPct; p != nil {
		*p = min(max(*p, 1), 100)
	}
	// Only the fields given change, in one statement (an older client
	// sends only the threshold; two admins can't overwrite each other).
	if err := s.store.UpdateSettingsFields(r.Context(), body.FillThresholdPct, body.DefaultUploadVisibility, body.TrashRetentionDays); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save settings")
		return
	}
	s.handleGetSettings(w, r)
}
