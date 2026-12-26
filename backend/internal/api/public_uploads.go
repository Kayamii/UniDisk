package api

import (
	"crypto/sha256"
	_ "embed" // the page's script
	"encoding/base64"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/store"
)

// Upload requests, for people without an account: a page like those of public
// links, with a script that sends files in chunks as the app does. Nothing they
// get tells more than the request itself: not where files go, what's there, or
// why storing one failed.

//go:embed public/upload.js
var uploadJS string

var uploadCSP = strings.Replace(publicCSP, "style-src", func() string {
	sum := sha256.Sum256([]byte(uploadJS))
	return "script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; connect-src 'self'; style-src"
}(), 1)

const (
	// maxStartsPerClient is how many files one client can begin to send within
	// failWindow.
	maxStartsPerClient = 600
	maxSenderName      = 100
	maxSenderEmail     = 200
	maxClientKey       = 64
)

// uploadPage is what the page of a request says, and its script needs.
type uploadPage struct {
	Limits   string
	MaxBytes int64
	Ext      string // separated by commas, with dots
	JS       template.JS
}

func (s *Server) requestPath(r *http.Request, token string) string {
	return s.publicPath(r, "/u/"+token)
}

// takesFiles reports whether a request can still put files where it should: its
// maker may upload, and add to the folder.
func (s *Server) takesFiles(r *http.Request, q *store.UploadRequest) (maker, bool, error) {
	m, err := s.linkMaker(r.Context(), q.CreatedBy)
	if err != nil || !m.uploads || q.FolderID == nil {
		return m, false, err
	}
	level, err := s.store.Access(r.Context(), m.Caller, *q.FolderID)
	if errors.Is(err, store.ErrNotFound) {
		return m, false, nil // in the recycle bin
	}
	return m, level >= store.AccessEdit, err
}

// findRequest resolves a request that takes files, whatever its password.
func (s *Server) findRequest(w http.ResponseWriter, r *http.Request) (*store.UploadRequest, maker, bool) {
	q, err := s.store.UploadRequestByToken(r.Context(), r.PathValue("token"))
	var m maker
	ok := false
	if err == nil {
		m, ok, err = s.takesFiles(r, q)
	}
	switch {
	case err != nil && !errors.Is(err, store.ErrNotFound):
		log.Printf("upload request: %v", err)
		linkProblem(w, r, http.StatusInternalServerError, "Something went wrong", "try again in a moment.")
	case !ok:
		linkProblem(w, r, http.StatusNotFound, "Link not found or expired", "ask whoever sent it to you for a new one.")
		ok = false
	}
	return q, m, ok && err == nil
}

// openRequest is findRequest for a visitor who gave the password, if it has one.
func (s *Server) openRequest(w http.ResponseWriter, r *http.Request) (*store.UploadRequest, maker, bool) {
	q, m, ok := s.findRequest(w, r)
	if !ok {
		return nil, m, false
	}
	if q.HasPassword && !s.unlocked(r, q.ID, q.PasswordHash) {
		if strings.Contains(r.Header.Get("Accept"), "text/html") {
			askPassword(w, http.StatusUnauthorized, s.requestPath(r, q.Token), "")
		} else {
			writeError(w, http.StatusUnauthorized, "this link has a password: send it as the form field password in a POST to the link, and keep the cookie")
		}
		return nil, m, false
	}
	return q, m, true
}

func (s *Server) handleRequestPassword(w http.ResponseWriter, r *http.Request) {
	if q, _, ok := s.findRequest(w, r); ok {
		s.checkPassword(w, r, "request:", q.ID, q.PasswordHash, s.requestPath(r, q.Token))
	}
}

// handleUploadPage is what an upload request leads to.
func (s *Server) handleUploadPage(w http.ResponseWriter, r *http.Request) {
	q, _, ok := s.openRequest(w, r)
	if !ok {
		return
	}
	if q.Full() {
		linkProblem(w, r, http.StatusGone, "All files have been sent", "no more can be sent with this link. Ask whoever sent it to you if something is missing.")
		return
	}
	limits := fmt.Sprintf("Up to %d file%s, %s each.", q.MaxFiles-q.Received, plural(int(q.MaxFiles-q.Received)), formatBytes(q.MaxFileBytes))
	if q.MaxFiles-q.Received == 1 {
		limits = "One file, up to " + formatBytes(q.MaxFileBytes) + "."
	}
	ext := make([]string, len(q.AllowedExt))
	for i, e := range q.AllowedExt {
		ext[i] = "." + e
	}
	if len(ext) > 0 {
		limits += " Only " + strings.Join(ext, ", ") + "."
	}
	sendPage(w, http.StatusOK, linkPage{Kind: "upload", Name: q.Title, Text: q.Message, Until: untilText(q.ExpiresAt), Action: s.requestPath(r, q.Token),
		Upload: &uploadPage{Limits: limits, MaxBytes: q.MaxFileBytes, Ext: strings.Join(ext, ","), JS: template.JS(uploadJS)}}) //nolint:gosec // ours
}

// sentView is an upload as a visitor sees it.
type sentView struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
	ChunkSize int64  `json:"chunk_size"`
	Offset    int64  `json:"offset"`
	Status    string `json:"status"`
	Busy      bool   `json:"busy,omitempty"`
	Error     string `json:"error,omitempty"`
}

func answerVisitor(w http.ResponseWriter, status int, u *store.UploadSession, busy bool, problem string) {
	v := sentView{ID: u.ID, Name: u.Name, SizeBytes: u.SizeBytes, ChunkSize: u.ChunkSize, Offset: u.Offset, Status: u.Status}
	switch u.Status {
	case store.UploadFailed:
		v.Error = "this file couldn't be stored; send it again"
	case store.UploadActive:
		v.Busy = busy
		if problem != "" || u.Error != "" {
			v.Error = "this part wasn't stored; ask for the upload and go on from its offset"
		}
	}
	writeJSON(w, status, v)
}

// plainText reports whether a text from a visitor has nothing in it that could
// make it look like another one, or break a line.
func plainText(s string) bool {
	return utf8.ValidString(s) && !strings.ContainsFunc(s, func(c rune) bool {
		return unicode.IsControl(c) || unicode.Is(unicode.Bidi_Control, c) || c == 0x2028 || c == 0x2029
	})
}

// handleStartSending begins to send a file.
func (s *Server) handleStartSending(w http.ResponseWriter, r *http.Request) {
	q, _, ok := s.openRequest(w, r)
	if !ok {
		return
	}
	client := s.clientKey(r)
	if ok, wait := s.limiter.admit(map[string]int{"send:" + client: maxStartsPerClient}); !ok {
		w.Header().Set(retryAfterHeader, strconv.Itoa(int((wait+time.Second-1)/time.Second)))
		writeError(w, http.StatusTooManyRequests, "too many files in a short time; try again later")
		return
	}
	var body struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
		// Key is random, and the same when a client tries again: then it gets
		// the upload it began, if there is one.
		Key string `json:"key"`
		store.Sender
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	body.Sender.Name, body.Email = strings.TrimSpace(body.Sender.Name), strings.TrimSpace(body.Email)
	if err := validateName(body.Name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid file name: "+err.Error())
		return
	}
	switch {
	case !plainText(body.Name):
		writeError(w, http.StatusBadRequest, "invalid file name: it has characters that can't be seen")
	case !plainText(body.Sender.Name) || !plainText(body.Email) ||
		utf8.RuneCountInString(body.Sender.Name) > maxSenderName || len(body.Email) > maxSenderEmail:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("sender_name can have up to %d characters, and sender_email %d", maxSenderName, maxSenderEmail))
	case len(body.Key) > maxClientKey:
		writeError(w, http.StatusBadRequest, fmt.Sprintf("key can have up to %d characters", maxClientKey))
	case body.Size < 1:
		writeError(w, http.StatusBadRequest, "this file is empty")
	case body.Size > q.MaxFileBytes:
		writeError(w, http.StatusRequestEntityTooLarge, "this file is too large: up to "+formatBytes(q.MaxFileBytes))
	case !q.Allows(body.Name):
		writeError(w, http.StatusUnsupportedMediaType, "files of this type aren't taken: only ."+strings.Join(q.AllowedExt, ", ."))
	default:
		s.startSending(w, r, &store.UploadSession{UserID: q.CreatedBy, RequestID: &q.ID, ParentID: q.FolderID,
			Name: body.Name, SizeBytes: body.Size, MimeType: fileType(body.Name, ""), Sender: body.Sender, ClientKey: body.Key,
			Visitor: s.tokens.Fingerprint("sender", strconv.FormatInt(q.ID, 10), client)[:16]})
	}
}

func (s *Server) startSending(w http.ResponseWriter, r *http.Request, u *store.UploadSession) {
	switch err := s.pool.StartUpload(r.Context(), u); {
	case err == nil:
		answerVisitor(w, http.StatusCreated, u, false, "")
	case errors.Is(err, store.ErrRequestFull):
		writeError(w, http.StatusGone, "no more files can be sent with this link")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "this link doesn't work any more")
	case errors.Is(err, pool.ErrTooManyUploads):
		w.Header().Set(retryAfterHeader, "60")
		writeError(w, http.StatusConflict, "too many unfinished files; finish or remove some first")
	case errors.Is(err, pool.ErrNoCapacity), errors.Is(err, pool.ErrNoSessions):
		log.Printf("upload request %d: %q (%d bytes): %v", *u.RequestID, u.Name, u.SizeBytes, err)
		writeError(w, http.StatusInsufficientStorage, "there's no room for this file; tell whoever sent you the link")
	default:
		log.Printf("upload request %d: %q: %v", *u.RequestID, u.Name, err)
		writeError(w, http.StatusBadGateway, "this file couldn't be stored; try again later")
	}
}

// loadSending loads an upload of a request. Who knows its id began it.
func (s *Server) loadSending(w http.ResponseWriter, r *http.Request, q *store.UploadRequest) (*store.UploadSession, bool, bool) {
	u, busy, err := s.pool.UploadSession(r.Context(), q.CreatedBy, r.PathValue("id"))
	if err == nil && (u.RequestID == nil || *u.RequestID != q.ID) {
		err = store.ErrNotFound
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "this upload doesn't exist or has expired")
	} else if err != nil {
		log.Printf("upload request: load upload: %v", err)
		writeError(w, http.StatusInternalServerError, "could not load the upload")
	}
	return u, busy, err == nil
}

func (s *Server) handleGetSending(w http.ResponseWriter, r *http.Request) {
	if q, _, ok := s.openRequest(w, r); ok {
		if u, busy, ok := s.loadSending(w, r, q); ok {
			answerVisitor(w, http.StatusOK, u, busy, "")
		}
	}
}

func (s *Server) handleSendPart(w http.ResponseWriter, r *http.Request) {
	q, m, ok := s.openRequest(w, r)
	if !ok {
		return
	}
	s.sendChunk(w, r, uploadScope{by: m.Caller, places: -q.ID, // no user has that id
		load: func() (*store.UploadSession, bool, bool) { return s.loadSending(w, r, q) },
		// Again, as receiving the chunk can take long.
		allowed: func(*store.UploadSession) bool {
			now, _, ok := s.findRequest(w, r)
			if ok && now.PasswordHash != q.PasswordHash {
				writeError(w, http.StatusUnauthorized, "this link has another password now")
				return false
			}
			return ok
		},
		answer: func(status int, u *store.UploadSession, busy bool, problem string) {
			answerVisitor(w, status, u, busy, problem)
		}})
}

func (s *Server) handleCancelSending(w http.ResponseWriter, r *http.Request) {
	if q, _, ok := s.openRequest(w, r); ok {
		if u, _, ok := s.loadSending(w, r, q); ok {
			s.cancelUpload(w, r, u)
		}
	}
}

// parseExtensions reads extensions as people write them: "PDF", ".jpg".
func parseExtensions(raw []string) (out []string, ok bool) {
	for _, e := range raw {
		e = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(e), "."))
		if e == "" || len(e) > 20 || strings.Trim(e, "abcdefghijklmnopqrstuvwxyz0123456789") != "" {
			return nil, false
		}
		if !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out, len(out) <= 50
}
