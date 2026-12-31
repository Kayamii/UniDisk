package api

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// Sending what files contain: whole, or the part a Range header asks for, so
// that downloads can be resumed and videos can be skipped through.

// byteRange is the part of the content to send.
type byteRange struct {
	offset, length int64
	partial        bool // 206 with this part, instead of 200 with everything
}

// errRange says that no part of the content is asked for (416).
var errRange = errors.New("range not satisfiable")

// requestedRange reads the Range header. What needn't be honoured is answered
// with the whole content, as RFC 9110 allows: several ranges at once, other
// units, bad syntax, and an If-Range that doesn't match.
func requestedRange(h http.Header, size int64, etag string) (byteRange, error) {
	all := byteRange{length: size}
	spec, ok := strings.CutPrefix(h.Get("Range"), "bytes=")
	if !ok || size <= 0 || strings.Contains(spec, ",") {
		return all, nil
	}
	if cond := h.Get("If-Range"); cond != "" && (cond != etag || strings.HasPrefix(etag, "W/")) {
		return all, nil
	}
	first, last, ok := strings.Cut(strings.TrimSpace(spec), "-")
	if !ok {
		return all, nil
	}
	from, okFrom := rangeNumber(first)
	to, okTo := rangeNumber(last)
	switch {
	case first == "" && okTo: // the last n bytes
		if to == 0 {
			return all, errRange
		}
		n := min(to, size)
		return byteRange{size - n, n, true}, nil
	case !okFrom || (last != "" && (!okTo || to < from)):
		return all, nil
	case from >= size:
		return all, errRange
	case last == "":
		to = size - 1
	}
	to = min(to, size-1)
	return byteRange{from, to - from + 1, true}, nil
}

// rangeNumber reads digits only: ParseInt would also take a sign. A number too
// large for an int64 is past the end of any file.
func rangeNumber(s string) (int64, bool) {
	if s == "" || strings.Trim(s, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		n = 1<<63 - 1
	}
	return n, true
}

// serveContent sends the content, or the part asked for. started, if not nil,
// is called with where it starts, once the provider has begun to send it. If it
// returns false it has answered instead, and nothing is sent. fail answers when
// that isn't possible.
func serveContent(w http.ResponseWriter, r *http.Request, name string, asInline bool, c *pool.Content, started func(offset int64) bool, fail func(status int, msg string)) {
	h := w.Header()
	part, err := byteRange{length: c.Size}, error(nil)
	if r.Method == http.MethodGet { // HTTP defines ranges for no other method
		part, err = requestedRange(r.Header, c.Size, c.ETag)
	}
	if err != nil {
		h.Set("Content-Range", fmt.Sprintf("bytes */%d", c.Size))
		fail(http.StatusRequestedRangeNotSatisfiable, "the file ends before the part you asked for")
		return
	}

	var body io.ReadCloser
	if r.Method != http.MethodHead {
		if part.partial {
			body, err = c.OpenRange(r.Context(), part.offset, part.length)
		} else {
			body, err = c.Open(r.Context())
		}
		if err != nil {
			fail(downloadProblem(name, err))
			return
		}
		defer func() { _ = body.Close() }()
		if started != nil && !started(part.offset) {
			return
		}
	}

	disposition := "attachment"
	if asInline {
		disposition = "inline"
	}
	setDownloadHeaders(w)
	h.Set("Content-Type", c.MimeType)
	h.Set("Content-Disposition", fmt.Sprintf("%s; filename*=UTF-8''%s", disposition, url.PathEscape(name)))
	h.Set("ETag", c.ETag)
	status := http.StatusOK
	if c.Size > 0 {
		h.Set("Accept-Ranges", "bytes")
		h.Set("Content-Length", strconv.FormatInt(part.length, 10))
	}
	if part.partial {
		status = http.StatusPartialContent
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", part.offset, part.offset+part.length-1, c.Size))
	}
	w.WriteHeader(status)
	if body == nil {
		return
	}
	if _, err := io.Copy(w, body); err != nil && r.Context().Err() == nil {
		// Headers are already sent, so the client can't be told.
		log.Printf("download of %q interrupted: %v", name, err)
	}
}

func downloadFailed(w http.ResponseWriter, name string, err error) {
	status, msg := downloadProblem(name, err)
	writeError(w, status, msg)
}

// downloadProblem says what to answer when a file can't be sent.
func downloadProblem(name string, err error) (status int, msg string) {
	switch {
	case errors.Is(err, store.ErrNotFound):
		return http.StatusNotFound, "file not found"
	case errors.Is(err, pool.ErrNotDownloadable):
		return http.StatusConflict, err.Error()
	case errors.Is(err, provider.ErrContentChanged):
		// Not a 5xx: trying again won't help.
		return http.StatusConflict, "the file was changed at its storage provider, so it can only be downloaded whole; if a scan found it there, scan the account again"
	}
	log.Printf("download of %q failed: %v", name, err)
	return http.StatusBadGateway, "download failed: the storage provider returned an error"
}

// failWith answers with an error as the API does.
func failWith(w http.ResponseWriter) func(status int, msg string) {
	return func(status int, msg string) { writeError(w, status, msg) }
}

// inline reads ?inline=1, which serves a file for in-browser preview rather
// than forcing a save. The bytes are identical; only Content-Disposition
// differs.
func inline(r *http.Request) bool { return r.URL.Query().Get("inline") == "1" }

// handleDownload streams a stored file back to the client.
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	f, _, ok := s.loadVisible(w, r, id)
	if !ok {
		return
	}
	content, err := s.pool.FileContent(r.Context(), f)
	if err != nil {
		downloadFailed(w, f.Name, err)
		return
	}
	used := store.UsedDownloaded
	if inline(r) {
		used = store.UsedOpened
	}
	w, done := s.trackDownload(w, r, f, content.Size)
	defer done()
	serveContent(w, r, f.Name, inline(r), content, func(offset int64) bool {
		if offset == 0 { // a download that goes on, or a player, is the same use
			s.recordUse(r, id, used)
		}
		return true
	}, failWith(w))
}

// playable says whether a browser's player may load a file by itself.
func playable(mimeType string) bool {
	return strings.HasPrefix(mimeType, "video/") || strings.HasPrefix(mimeType, "audio/")
}

// handleCreateStream makes an address for playing a video or audio file. A
// player loads it piece by piece and can't send the session token, so the
// address holds a token of its own, for this file and a few hours.
func (s *Server) handleCreateStream(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	f, _, ok := s.loadVisible(w, r, id)
	if !ok {
		return
	}
	content, err := s.pool.FileContent(r.Context(), f)
	if err != nil {
		downloadFailed(w, f.Name, err)
		return
	}
	if !playable(content.MimeType) {
		writeError(w, http.StatusBadRequest, "only video and audio files can be played")
		return
	}
	token, expires, err := s.tokens.IssueStream(userID(r), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create the address")
		return
	}
	s.recordUse(r, id, store.UsedOpened)
	writeJSON(w, http.StatusCreated, struct {
		URL       string    `json:"url"`
		ExpiresAt time.Time `json:"expires_at"`
	}{"/api/stream/" + token, expires})
}

// handleStream plays a file. The token in the address says whose request it
// is; what they may do is checked every time, as for any other request.
func (s *Server) handleStream(w http.ResponseWriter, r *http.Request) {
	uid, id, err := s.tokens.ValidateStream(r.PathValue("token"))
	if err != nil {
		fileNotFound(w)
		return
	}
	user, err := s.store.UserByID(r.Context(), uid)
	if err != nil || user.MustChangePassword || !user.Has(store.PrivFilesDownload) {
		fileNotFound(w)
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), userKey, user))
	f, _, ok := s.loadVisible(w, r, id)
	if !ok {
		return
	}
	content, err := s.pool.FileContent(r.Context(), f)
	if err != nil {
		downloadFailed(w, f.Name, err)
		return
	}
	if !playable(content.MimeType) {
		fileNotFound(w)
		return
	}
	// The address is a secret, so nothing in between should keep the answer.
	w.Header().Set("Cache-Control", "private")
	serveContent(w, r, f.Name, true, content, nil, failWith(w))
}
