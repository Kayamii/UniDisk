package api

import (
	"fmt"
	"log"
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
	var body store.SettingsChange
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
	if n := body.VersionsKeep; n != nil && (*n < 1 || *n > store.MaxVersionsKeep) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("versions_keep must be 1 to %d", store.MaxVersionsKeep))
		return
	}
	if d := body.VersionsMaxAgeDays; d != nil && (*d < 0 || *d > store.MaxVersionsDays) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("versions_max_age_days must be 0 (no limit) to %d", store.MaxVersionsDays))
		return
	}
	if n := body.UploadChunkMB; n != nil && (*n < store.MinUploadChunkMB || *n > store.MaxUploadChunkMB) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("upload_chunk_mb must be %d to %d", store.MinUploadChunkMB, store.MaxUploadChunkMB))
		return
	}
	if h := body.UploadTTLHours; h != nil && (*h < 1 || *h > store.MaxUploadTTLHours) {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("upload_session_ttl_hours must be 1 to %d", store.MaxUploadTTLHours))
		return
	}
	for name, limit := range map[string]struct {
		n    *int
		most int
	}{
		"max_concurrent_uploads_per_user": {body.MaxUploadsPerUser, store.MaxUploadsPerUser},
		"max_concurrent_uploads":          {body.MaxUploads, store.MaxUploads},
		"zip_max_files":                   {body.ZipMaxFiles, store.MaxZipFiles},
		"zip_max_gb":                      {body.ZipMaxGB, store.MaxZipGB},
	} {
		if limit.n != nil && (*limit.n < 1 || *limit.n > limit.most) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("%s must be 1 to %d", name, limit.most))
			return
		}
	}
	// Clamp to a sane range. 100 effectively disables the soft cap (always
	// round-robin); a tiny value pushes everything to the fallback.
	if p := body.FillThresholdPct; p != nil {
		*p = min(max(*p, 1), 100)
	}
	// Only the fields given change, in one statement (an older client
	// sends only the threshold; two admins can't overwrite each other).
	if err := s.store.ChangeSettings(r.Context(), body); err != nil {
		writeError(w, http.StatusInternalServerError, "could not save settings")
		return
	}
	if body.CompressionAuto != nil && *body.CompressionAuto {
		if err := s.pool.CompressNow(r.Context()); err != nil {
			log.Printf("compression: %v", err) // it begins within the hour
		}
	}
	s.handleGetSettings(w, r)
}
