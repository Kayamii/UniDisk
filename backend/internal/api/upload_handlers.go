package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/store"
)

// Uploads in chunks: POST starts one, PUT sends the next chunk, GET says how
// far it got, DELETE gives it up. See pool/uploads.go.

// uploadView is an upload session as its user sees it.
type uploadView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	ParentID  *int64 `json:"parent_id"`
	SizeBytes int64  `json:"size_bytes"`
	ChunkSize int64  `json:"chunk_size"`
	Offset    int64  `json:"offset"` // how much is stored
	Status    string `json:"status"` // active, completed or failed
	// Busy: the last chunk sent is still being stored. Ask again.
	Busy bool `json:"busy,omitempty"`
	// Sending: a part is on its way, or came in just now.
	Sending bool `json:"sending,omitempty"`
	// Error: why it failed, or while it's active, why the last part wasn't stored.
	Error string `json:"error,omitempty"`
	// What it became, unless that's gone by now.
	File     *store.File `json:"file,omitempty"`
	Replaced bool        `json:"replaced,omitempty"` // as a new version of it

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"` // the last part, or the end
	ExpiresAt time.Time `json:"expires_at"`
}

// betweenParts is how long a client may take from one part to the next.
const betweenParts = 15 * time.Second

func (s *Server) describeUpload(u *store.UploadSession, busy bool) uploadView {
	v := uploadView{ID: u.ID, Name: u.Name, ParentID: u.ParentID, SizeBytes: u.SizeBytes, ChunkSize: u.ChunkSize, Offset: u.Offset,
		Status: u.Status, Error: u.Error, Replaced: u.Replaced, CreatedAt: u.CreatedAt, UpdatedAt: u.UpdatedAt, ExpiresAt: u.ExpiresAt}
	if u.Status == store.UploadActive {
		v.Busy = busy
		v.Sending = busy || s.receiving.active(u.ID) || time.Since(u.UpdatedAt) < betweenParts
	}
	return v
}

// viewUpload is describeUpload with the file that it became.
func (s *Server) viewUpload(r *http.Request, u *store.UploadSession, busy bool) uploadView {
	v := s.describeUpload(u, busy)
	if u.FileID != nil {
		if level, err := s.store.Access(r.Context(), s.caller(r), *u.FileID); err == nil && level != store.AccessNone {
			v.File, _ = s.store.FileByID(r.Context(), *u.FileID)
		}
	}
	return v
}

type startUploadBody struct {
	Name     string `json:"name"`
	ParentID *int64 `json:"parent_id"`
	Size     int64  `json:"size"`
	Mime     string `json:"mime"`
	// OnConflict is as for POST /api/files/upload.
	OnConflict string `json:"on_conflict"`
	// ReplaceID: this is new content for a file. Name and folder are ignored.
	ReplaceID *int64 `json:"replace_id"`
	visibility
}

func (s *Server) handleStartUpload(w http.ResponseWriter, r *http.Request) {
	var body startUploadBody
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Size < 1 {
		writeError(w, http.StatusBadRequest, "size must be the file's size in bytes; an empty file goes to /api/files/upload")
		return
	}
	u := &store.UploadSession{UserID: userID(r), SizeBytes: body.Size}
	if body.ReplaceID == nil {
		if err := validateName(body.Name); err != nil {
			writeError(w, http.StatusBadRequest, "invalid file name: "+err.Error())
			return
		}
		if !s.checkParent(w, r, body.ParentID) {
			return
		}
		shares, ok := s.planVisibility(w, r, body.ParentID, body.visibility)
		if !ok {
			return
		}
		replace, status, msg := s.planConflict(r, body.ParentID, body.Name, body.OnConflict)
		if status != 0 {
			writeError(w, status, msg)
			return
		}
		u.ParentID, u.Name, u.OnConflict, u.Shares, u.ReplaceID = body.ParentID, body.Name, body.OnConflict, shares, replace
	} else {
		u.ReplaceID = body.ReplaceID
	}
	if u.ReplaceID != nil {
		f, _, ok := s.loadMutable(w, r, *u.ReplaceID)
		if !ok {
			return
		}
		if f.IsDir {
			writeError(w, http.StatusBadRequest, store.ErrNotAFile.Error())
			return
		}
		u.ParentID, u.Name, u.Shares = f.ParentID, f.Name, nil
	}
	u.MimeType = fileType(u.Name, body.Mime)
	switch err := s.pool.StartUpload(r.Context(), u); {
	case errors.Is(err, pool.ErrNoSessions):
		// The client's cue to send it in one request.
		writeError(w, http.StatusNotImplemented, "this file can't be uploaded in parts; send it to /api/files/upload")
	case errors.Is(err, pool.ErrTooManyUploads):
		writeError(w, http.StatusConflict, "you have too many unfinished uploads; finish or cancel some first")
	case err != nil:
		uploadFailed(w, u.Name, err)
	default:
		writeJSON(w, http.StatusCreated, s.viewUpload(r, u, false))
	}
}

func (s *Server) loadUpload(w http.ResponseWriter, r *http.Request) (*store.UploadSession, bool, bool) {
	u, busy, err := s.pool.UploadSession(r.Context(), userID(r), r.PathValue("id"))
	if err == nil && u.RequestID != nil { // a visitor's; public_uploads.go
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "this upload doesn't exist or has expired")
		return nil, false, false
	}
	if err != nil {
		log.Printf("load upload: %v", err)
		writeError(w, http.StatusInternalServerError, "could not load the upload")
		return nil, false, false
	}
	return u, busy, true
}

func (s *Server) handleGetUpload(w http.ResponseWriter, r *http.Request) {
	if u, busy, ok := s.loadUpload(w, r); ok {
		writeJSON(w, http.StatusOK, s.viewUpload(r, u, busy))
	}
}

// parseContentRange reads "bytes a-b/size".
func parseContentRange(h string) (first, last, size int64, ok bool) {
	span, total, ok1 := strings.Cut(strings.TrimPrefix(h, "bytes "), "/")
	a, b, ok2 := strings.Cut(span, "-")
	if !strings.HasPrefix(h, "bytes ") || !ok1 || !ok2 {
		return 0, 0, 0, false
	}
	var err [3]error
	for i, n := range []struct {
		dst *int64
		raw string
	}{{&first, a}, {&last, b}, {&size, total}} {
		var u uint64
		u, err[i] = strconv.ParseUint(n.raw, 10, 63) // no signs, and no overflow
		*n.dst = int64(u)
	}
	return first, last, size, errors.Join(err[:]...) == nil && first <= last && last < size && size < math.MaxInt64
}

// uploadScope is whose upload a chunk is for: a user's, or that of a visitor
// for an upload request. All but the plain values answer if they return false.
type uploadScope struct {
	by      store.Caller // whose file it becomes
	places  int64        // among whose uploads at a time it counts
	note    bool         // list the file as recently used
	load    func() (u *store.UploadSession, busy, ok bool)
	allowed func(u *store.UploadSession) bool
	// answer sends the upload. problem, if any, is about this chunk.
	answer func(status int, u *store.UploadSession, busy bool, problem string)
}

func (s *Server) handleSendChunk(w http.ResponseWriter, r *http.Request) {
	s.sendChunk(w, r, uploadScope{by: s.caller(r), places: userID(r), note: !isAPIKeyRequest(r),
		load: func() (*store.UploadSession, bool, bool) { return s.loadUpload(w, r) },
		allowed: func(u *store.UploadSession) bool {
			return u.ReplaceID != nil || s.checkParent(w, r, u.ParentID)
		},
		answer: func(status int, u *store.UploadSession, busy bool, problem string) {
			view := s.viewUpload(r, u, busy)
			if problem != "" {
				view.Error = problem
			}
			writeJSON(w, status, view)
		}})
}

// sendChunk stores the next chunk (Content-Range says which, body = its
// bytes, Upload-Checksum: sha256=<hex> optional). It answers with the upload:
// 200, or 202 if storing it takes longer, or 409 if it isn't the next one.
func (s *Server) sendChunk(w http.ResponseWriter, r *http.Request, in uploadScope) {
	u, busy, ok := in.load()
	if !ok {
		return
	}
	first, last, size, ok := parseContentRange(r.Header.Get("Content-Range"))
	length := last - first + 1
	switch {
	case !ok || size != u.SizeBytes:
		refuseUpload(w, r, http.StatusBadRequest, "Content-Range must be: bytes <first>-<last>/<size of the file>")
		return
	case u.Status == store.UploadActive && first == u.Offset && (length > u.ChunkSize || r.ContentLength > length):
		// Not read to the end, as it could be anything.
		writeError(w, http.StatusRequestEntityTooLarge, "this part is larger than chunk_size")
		return
	case u.Status != store.UploadActive || first != u.Offset:
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, u.ChunkSize)) // as in refuseUpload
		answerChunk(r, in, store.ErrUploadOver)
		return
	case busy:
		_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, u.ChunkSize))
		answerChunk(r, in, pool.ErrUploadBusy)
		return
	}
	// Before waiting for a place, so that a connection that broke off gives
	// back its own.
	body, done := s.receiving.receive(w, r, u.ID)
	defer done()
	release, ok := s.uploadSlot(w, r, in.places, body)
	if !ok {
		return
	}
	passedOn := false
	defer func() {
		if !passedOn {
			release()
		}
	}()
	// All of it first: only a chunk that's complete goes to the provider.
	chunk := bytes.NewBuffer(make([]byte, 0, length))
	n, err := io.Copy(chunk, io.LimitReader(body, length+1))
	done()
	if err != nil || n != length {
		writeError(w, http.StatusBadRequest, "the body doesn't have the length that Content-Range says")
		return
	}
	if want := r.Header.Get("Upload-Checksum"); want != "" {
		sum := sha256.Sum256(chunk.Bytes())
		if !strings.EqualFold(want, "sha256="+hex.EncodeToString(sum[:])) {
			writeError(w, http.StatusUnprocessableEntity, "the checksum doesn't match: send this part again")
			return
		}
	}
	// Still allowed? The upload may have started a while ago. Not asked before
	// the body was read, as a browser would only see a broken connection.
	if !in.allowed(u) {
		return
	}
	passedOn = true
	err = s.pool.SendChunk(r.Context(), in.by, u.ID, first, chunk.Bytes(), in.note, release)
	answerChunk(r, in, err)
}

func answerChunk(r *http.Request, in uploadScope, err error) {
	if r.Context().Err() != nil {
		return // the client has left
	}
	u, busy, ok := in.load()
	if !ok {
		return
	}
	switch {
	case u.Status == store.UploadCompleted, err == nil:
		in.answer(http.StatusOK, u, busy, "") // also if this chunk was sent once more
	case u.Status == store.UploadFailed:
		status := http.StatusConflict // it had failed before
		if !errors.Is(err, store.ErrUploadOver) {
			status = uploadStatus(err)
		}
		in.answer(status, u, busy, "")
	case errors.Is(err, pool.ErrUploadBusy) && busy:
		in.answer(http.StatusAccepted, u, busy, "")
	case errors.Is(err, pool.ErrUploadBusy): // it's done just now
		in.answer(http.StatusOK, u, busy, "")
	case errors.Is(err, pool.ErrUploadChunk):
		in.answer(http.StatusBadRequest, u, busy, pool.ErrUploadChunk.Error())
	case errors.Is(err, pool.ErrUploadOffset), errors.Is(err, store.ErrUploadOver):
		in.answer(http.StatusConflict, u, busy, pool.ErrUploadOffset.Error())
	default:
		in.answer(http.StatusBadGateway, u, busy, pool.UploadProblem(err))
	}
}

func (s *Server) handleCancelUpload(w http.ResponseWriter, r *http.Request) {
	if u, _, ok := s.loadUpload(w, r); ok {
		s.cancelUpload(w, r, u)
	}
}

func (s *Server) cancelUpload(w http.ResponseWriter, r *http.Request, u *store.UploadSession) {
	switch err := s.pool.CancelUpload(r.Context(), u.UserID, u.ID); {
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "this upload doesn't exist or has expired")
	case errors.Is(err, store.ErrUploadOver):
		writeError(w, http.StatusConflict, "this upload is over already")
	case err != nil:
		log.Printf("cancel upload: %v", err)
		writeError(w, http.StatusInternalServerError, "could not cancel the upload")
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
