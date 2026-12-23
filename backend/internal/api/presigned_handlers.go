package api

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/store"
)

// handleListPresigned lists the caller's own links. With ?file_id= it lists
// the links to one file: all of them for its owner (and files.all), who must
// be able to see and stop every way into it, and otherwise the caller's own.
func (s *Server) handleListPresigned(w http.ResponseWriter, r *http.Request) {
	var all []*store.PresignedURL
	var err error
	manages := false // the caller owns the file asked about
	if v := r.URL.Query().Get("file_id"); v != "" {
		id, perr := strconv.ParseInt(v, 10, 64)
		if perr != nil {
			writeError(w, http.StatusBadRequest, "invalid file_id")
			return
		}
		_, level, ok := s.loadVisible(w, r, id)
		if !ok {
			return
		}
		manages = level == store.AccessFull
		if all, err = s.store.ListPresignedForFile(r.Context(), id); err == nil && !manages {
			own := all[:0]
			for _, l := range all {
				if l.CreatedBy == userID(r) {
					own = append(own, l)
				}
			}
			all = own
		}
	} else {
		all, err = s.store.ListPresignedByUser(r.Context(), userID(r))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list links")
		return
	}
	// Links whose creator can no longer see the file don't work (see
	// handlePublicDownload), and would reveal its name to them: leave them out.
	// The file's owner does see them: they'd work again if the file were
	// shared with their creator again.
	out := []presignedResponse{}
	creators := make([]int64, 0, len(all))
	for _, l := range all {
		works, err := s.creatorCanSee(r, l)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not list links")
			return
		}
		if works || manages {
			out = append(out, presignedResponse{PresignedURL: l, URL: s.shareURL(r, l.Token), Working: works})
			creators = append(creators, l.CreatedBy)
		}
	}
	emails, err := s.store.OwnerEmails(r.Context(), dedupe(creators))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list links")
		return
	}
	for i := range out {
		out[i].CreatedBy = emails[out[i].PresignedURL.CreatedBy]
	}
	writeJSON(w, http.StatusOK, out)
}

type createPresignedBody struct {
	FileID int64 `json:"file_id"`
	// ExpiresInHours of 0 means no expiry.
	ExpiresInHours int `json:"expires_in_hours"`
}

type presignedResponse struct {
	*store.PresignedURL
	URL       string `json:"url"`
	CreatedBy string `json:"created_by,omitempty"` // email, in lists
	Working   bool   `json:"working"`              // false while its creator can't see the file
}

// handleCreatePresigned creates a public download link for a single file.
func (s *Server) handleCreatePresigned(w http.ResponseWriter, r *http.Request) {
	var body createPresignedBody
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.ExpiresInHours < 0 {
		writeError(w, http.StatusBadRequest, "expires_in_hours must be 0 (never) or positive")
		return
	}
	// A public link can be made for any file the caller can see.
	file, _, ok := s.loadVisible(w, r, body.FileID)
	if !ok {
		return
	}
	if file.IsDir {
		writeError(w, http.StatusBadRequest, "presigned links support single files only")
		return
	}
	if !file.Downloadable {
		writeError(w, http.StatusConflict, pool.ErrNotDownloadable.Error())
		return
	}

	token, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not generate link")
		return
	}
	var expiresAt *time.Time
	if body.ExpiresInHours > 0 {
		t := time.Now().Add(time.Duration(body.ExpiresInHours) * time.Hour)
		expiresAt = &t
	}
	link, err := s.store.CreatePresignedURL(r.Context(), token, file.ID, userID(r), expiresAt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save link")
		return
	}
	writeJSON(w, http.StatusCreated, presignedResponse{PresignedURL: link, URL: s.shareURL(r, link.Token), Working: true})
}

// handleDeletePresigned revokes a link: one the caller made, or any link to a
// file they own. Other links are reported as not found.
func (s *Server) handleDeletePresigned(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	link, err := s.store.PresignedByID(r.Context(), id)
	allowed := err == nil && link.CreatedBy == userID(r)
	if err == nil && !allowed {
		var level store.AccessLevel
		level, err = s.store.Access(r.Context(), s.caller(r), link.FileID)
		allowed = level == store.AccessFull
	}
	if err == nil && allowed {
		err = s.store.DeletePresigned(r.Context(), id)
	}
	switch {
	case err != nil && !errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusInternalServerError, "could not remove the link")
	case err != nil || !allowed:
		writeError(w, http.StatusNotFound, "link not found")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// handlePublicDownload streams a file via a presigned token. It is UNAUTHEN-
// TICATED by design — the token is the credential. Expired/invalid tokens 404.
func (s *Server) handlePublicDownload(w http.ResponseWriter, r *http.Request) {
	token := r.PathValue("token")
	link, file, err := s.store.ResolvePresigned(r.Context(), token)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "link not found or expired")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not resolve link")
		return
	}
	// A link works only while its creator can still see the file: revoking
	// a share (or changing the creator's role) also stops their links.
	if ok, err := s.creatorCanSee(r, link); err != nil {
		writeError(w, http.StatusInternalServerError, "could not resolve link")
		return
	} else if !ok {
		writeError(w, http.StatusNotFound, "link not found or expired")
		return
	}
	s.store.CountPresignedDownload(r.Context(), link.ID)

	_, rc, err := s.pool.Download(r.Context(), file.ID)
	if err != nil {
		writeError(w, http.StatusBadGateway, "could not fetch file")
		return
	}
	defer rc.Close()

	setDownloadHeaders(w)
	w.Header().Set("Content-Type", file.MimeType)
	w.Header().Set("Content-Disposition",
		fmt.Sprintf("attachment; filename*=UTF-8''%s", url.PathEscape(file.Name)))
	if file.SizeBytes > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(file.SizeBytes, 10))
	}
	_, _ = io.Copy(w, rc)
}

// shareURL builds the absolute shareable URL using the request's base URL, so
// share links carry whatever host (IP or domain) the user accessed UniDisk at.
func (s *Server) shareURL(r *http.Request, token string) string {
	return fmt.Sprintf("%s/s/%s", s.baseURL(r), token)
}

func randomToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
