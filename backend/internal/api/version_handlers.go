package api

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"

	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/store"
)

// Older versions of files. They're for people who can change the file: an
// older version may hold what was taken out on purpose, so those it's shared
// with to view don't learn that there are any.

// loadVersioned loads the file in the path if the caller may see its versions.
// It writes the error response and returns false otherwise.
func (s *Server) loadVersioned(w http.ResponseWriter, r *http.Request) (*store.File, store.AccessLevel, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return nil, store.AccessNone, false
	}
	f, level, ok := s.loadMutable(w, r, id)
	if ok && f.IsDir {
		writeError(w, http.StatusBadRequest, "folders don't have versions")
		return nil, level, false
	}
	return f, level, ok
}

// loadVersion is loadVersioned that also reads the version's id.
func (s *Server) loadVersion(w http.ResponseWriter, r *http.Request) (*store.File, int64, store.AccessLevel, bool) {
	version, err := strconv.ParseInt(r.PathValue("version"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid version id in path")
		return nil, 0, store.AccessNone, false
	}
	f, level, ok := s.loadVersioned(w, r)
	return f, version, level, ok
}

type fileVersions struct {
	Current  *store.Version   `json:"current"`
	Versions []*store.Version `json:"versions"` // the last replaced first
	// CanDelete: the caller may delete versions for good.
	CanDelete bool `json:"can_delete"`
	// How many are kept and for how many days (0: no limit).
	Keep       int `json:"keep"`
	MaxAgeDays int `json:"max_age_days"`
}

// handleListVersions lists a file's current content and its older versions.
func (s *Server) handleListVersions(w http.ResponseWriter, r *http.Request) {
	f, level, ok := s.loadVersioned(w, r)
	if !ok {
		return
	}
	set, err := s.store.GetSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load settings")
		return
	}
	out := fileVersions{
		CanDelete: level == store.AccessFull && effectiveHas(r, store.PrivFilesDelete),
		Keep:      set.VersionsKeep, MaxAgeDays: set.VersionsMaxAgeDays,
	}
	if out.Current, err = s.store.CurrentVersion(r.Context(), f); err == nil {
		out.Versions, err = s.store.Versions(r.Context(), f.ID)
	}
	if errors.Is(err, store.ErrNotFound) {
		fileNotFound(w)
		return
	}
	if err != nil {
		log.Printf("list the versions of file %d: %v", f.ID, err)
		writeError(w, http.StatusInternalServerError, "could not list the versions")
		return
	}
	// An edit share doesn't tell who else works on the file.
	if level < store.AccessFull {
		for _, v := range append(out.Versions, out.Current) {
			if v.UploaderID != userID(r) {
				v.UploadedBy = ""
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleReplaceContent gives a file new content (body = bytes). What it had
// becomes a version. Its name, id and shares stay.
func (s *Server) handleReplaceContent(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	s.replaceContent(w, r, id)
}

func (s *Server) replaceContent(w http.ResponseWriter, r *http.Request, id int64) {
	f, _, ok := s.loadMutable(w, r, id)
	if !ok {
		// As in refuseUpload; an answer this short isn't sent before returning.
		_, _ = io.Copy(io.Discard, r.Body)
		return
	}
	if f.IsDir {
		refuseUpload(w, r, http.StatusBadRequest, store.ErrNotAFile.Error())
		return
	}
	updated, err := s.pool.Replace(r.Context(), s.caller(r), f, uploadSize(r), uploadType(r, f.Name), r.Body)
	if err != nil {
		uploadFailed(w, f.Name, err)
		return
	}
	s.recordUse(r, id, store.UsedUploaded)
	writeJSON(w, http.StatusOK, updated)
}

// handleDownloadVersion streams an older version of a file.
func (s *Server) handleDownloadVersion(w http.ResponseWriter, r *http.Request) {
	f, version, _, ok := s.loadVersion(w, r)
	if !ok {
		return
	}
	v, content, err := s.pool.DownloadVersion(r.Context(), f.ID, version)
	if errors.Is(err, store.ErrNotFound) {
		noVersion(w)
		return
	}
	if err != nil {
		log.Printf("download of version %d of file %d failed: %v", version, f.ID, err)
		writeError(w, http.StatusBadGateway, "download failed: the storage provider returned an error")
		return
	}
	defer func() { _ = content.Close() }()
	serveContent(w, r, f, v.MimeType, v.SizeBytes, content)
}

// handleRestoreVersion makes a version the file's current content again. What
// it replaces becomes a version.
func (s *Server) handleRestoreVersion(w http.ResponseWriter, r *http.Request) {
	f, version, _, ok := s.loadVersion(w, r)
	if !ok {
		return
	}
	updated, err := s.pool.RestoreVersion(r.Context(), s.caller(r), f.ID, version)
	switch {
	case errors.Is(err, store.ErrNotFound):
		noVersion(w)
	case errors.Is(err, store.ErrBeingDeleted):
		writeError(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrCantChange):
		writeError(w, http.StatusForbidden, err.Error())
	case err != nil:
		log.Printf("restore version %d of file %d: %v", version, f.ID, err)
		writeError(w, http.StatusInternalServerError, "could not restore this version")
	default:
		writeJSON(w, http.StatusOK, updated)
	}
}

// handleDeleteVersion deletes an older version for good. Like skipping the
// recycle bin, that's for the owner and files.all.
func (s *Server) handleDeleteVersion(w http.ResponseWriter, r *http.Request) {
	f, version, level, ok := s.loadVersion(w, r)
	if !ok {
		return
	}
	if level < store.AccessFull {
		writeError(w, http.StatusForbidden, "only the owner can delete older versions")
		return
	}
	err := s.pool.DeleteVersion(r.Context(), f.ID, version)
	var failed *pool.DeleteError
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, store.ErrNotFound):
		noVersion(w)
	case errors.Is(err, pool.ErrDeleting):
		writeError(w, http.StatusConflict, "this version is already being deleted")
	case errors.As(err, &failed):
		writeError(w, http.StatusBadGateway, "the version couldn't be deleted from its storage provider, so it's still there; try again later")
	default:
		log.Printf("delete version %d of file %d: %v", version, f.ID, err)
		writeError(w, http.StatusInternalServerError, "could not delete this version")
	}
}

func noVersion(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "this version doesn't exist any more")
}

// maxConflictNames bounds one check; the app sends more in several.
const maxConflictNames = 500

// handleConflicts says which of the names to upload are taken in a folder, or
// at the caller's own top level, so they can choose before sending anything.
func (s *Server) handleConflicts(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ParentID *int64   `json:"parent_id"`
		Names    []string `json:"names"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if len(body.Names) == 0 || len(body.Names) > maxConflictNames {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("names must list 1-%d names", maxConflictNames))
		return
	}
	if !s.checkParent(w, r, body.ParentID) {
		return
	}
	taken, err := s.store.NameConflicts(r.Context(), userID(r), body.ParentID, body.Names)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not check the names")
		return
	}
	writeJSON(w, http.StatusOK, taken)
}
