package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/unidisk/unidisk/internal/store"
)

// Managing upload requests: whoever made one, and whoever has full access to its
// folder. For people who are signed in only.

const (
	maxRequestTitle   = 100
	maxRequestMessage = 1000
	maxRequestFiles   = 10_000
	maxRequestBytes   = 5 << 40 // 5 TB
	maxReceivedListed = 500
)

// requestOptions are what can be chosen for a request, and changed later. What's
// left out stays as it is.
type requestOptions struct {
	Title          *string   `json:"title"`
	Message        *string   `json:"message"`
	Password       *string   `json:"password"`         // "" for none
	ExpiresInHours *int      `json:"expires_in_hours"` // 0 for never
	MaxFiles       *int64    `json:"max_files"`
	MaxFileBytes   *int64    `json:"max_file_bytes"`
	AllowedExt     *[]string `json:"allowed_ext"` // empty: any
	RequireReview  *bool     `json:"require_review"`
}

// apply checks the options and puts them into a request. msg says what's wrong.
func (o requestOptions) apply(q *store.UploadRequest) (msg string, err error) {
	if o.Title != nil {
		q.Title = strings.TrimSpace(*o.Title)
	}
	if o.Message != nil {
		q.Message = strings.TrimSpace(*o.Message)
	}
	if q.Title == "" || !utf8.ValidString(q.Title) || utf8.RuneCountInString(q.Title) > maxRequestTitle {
		return fmt.Sprintf("title must have 1 to %d characters", maxRequestTitle), nil
	}
	if !utf8.ValidString(q.Message) || utf8.RuneCountInString(q.Message) > maxRequestMessage {
		return fmt.Sprintf("message can have up to %d characters", maxRequestMessage), nil
	}
	if o.MaxFiles != nil {
		q.MaxFiles = *o.MaxFiles
	}
	if q.MaxFiles < 1 || q.MaxFiles > maxRequestFiles {
		return fmt.Sprintf("max_files must be 1 to %d", maxRequestFiles), nil
	}
	if o.MaxFileBytes != nil {
		q.MaxFileBytes = *o.MaxFileBytes
	}
	if q.MaxFileBytes < 1 || q.MaxFileBytes > maxRequestBytes {
		return fmt.Sprintf("max_file_bytes must be 1 to %d", int64(maxRequestBytes)), nil
	}
	if o.AllowedExt != nil {
		ext, ok := parseExtensions(*o.AllowedExt)
		if !ok {
			return "allowed_ext can have up to 50 extensions of letters and digits, like pdf", nil
		}
		q.AllowedExt = ext
	}
	if o.RequireReview != nil {
		q.RequireReview = *o.RequireReview
	}
	// Passwords and times are the same as for public links.
	c, msg, err := linkOptions{Password: o.Password, ExpiresInHours: o.ExpiresInHours}.change()
	if c.PasswordHash != nil {
		q.PasswordHash = *c.PasswordHash
	}
	if c.ExpiresAt != nil {
		q.ExpiresAt = *c.ExpiresAt
	}
	return msg, err
}

type requestView struct {
	store.UploadRequest
	// FolderName is empty if the caller can't see the folder.
	FolderName string `json:"folder_name"`
	URL        string `json:"url"`
	// Status: working, unavailable (its folder is gone, or its maker can't add
	// to it), full, expired or revoked.
	Status    string `json:"status"`
	Mine      bool   `json:"mine"`
	CreatedBy string `json:"created_by,omitempty"` // email, unless it's the caller's
}

func (s *Server) viewRequest(r *http.Request, q *store.UploadRequest) (*requestView, error) {
	v := &requestView{UploadRequest: *q, URL: s.baseURL(r) + "/u/" + q.Token, Status: "working", Mine: q.CreatedBy == userID(r)}
	if v.AllowedExt == nil {
		v.AllowedExt = []string{}
	}
	if q.FolderID != nil {
		level, err := s.store.Access(r.Context(), s.caller(r), *q.FolderID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if level >= store.AccessView {
			v.FolderName = q.FolderName
		}
	}
	_, takes, err := s.takesFiles(r, q)
	switch {
	case err != nil:
		return nil, err
	case q.RevokedAt != nil:
		v.Status = "revoked"
	case q.Expired(time.Now()):
		v.Status = "expired"
	case q.Full():
		v.Status = "full"
	case !takes:
		v.Status = "unavailable"
	}
	return v, nil
}

func (s *Server) answerRequest(w http.ResponseWriter, r *http.Request, status int, q *store.UploadRequest) {
	v, err := s.viewRequest(r, q)
	if err != nil {
		log.Printf("upload request %d: %v", q.ID, err)
		writeError(w, http.StatusInternalServerError, "could not load the request")
		return
	}
	writeJSON(w, status, v)
}

// managesRequest reports whether the caller made a request, or has full access
// to its folder.
func (s *Server) managesRequest(r *http.Request, q *store.UploadRequest) (bool, error) {
	c := s.caller(r)
	if q.CreatedBy == c.UserID || c.All {
		return true, nil
	}
	if q.FolderID == nil {
		return false, nil
	}
	level, err := s.store.Access(r.Context(), c, *q.FolderID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return level == store.AccessFull, err
}

// handleListRequests lists the requests that the caller manages.
func (s *Server) handleListRequests(w http.ResponseWriter, r *http.Request) {
	fail := func(err error) {
		log.Printf("list upload requests: %v", err)
		writeError(w, http.StatusInternalServerError, "could not list the requests")
	}
	all, err := s.store.UploadRequests(r.Context())
	if err != nil {
		fail(err)
		return
	}
	out, makers := []*requestView{}, []int64{}
	for _, q := range all {
		ok, err := s.managesRequest(r, q)
		if err != nil {
			fail(err)
			return
		}
		if !ok {
			continue
		}
		v, err := s.viewRequest(r, q)
		if err != nil {
			fail(err)
			return
		}
		out, makers = append(out, v), append(makers, q.CreatedBy)
	}
	emails, err := s.store.OwnerEmails(r.Context(), dedupe(makers))
	if err != nil {
		fail(err)
		return
	}
	for _, v := range out {
		if !v.Mine {
			v.CreatedBy = emails[v.UploadRequest.CreatedBy]
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// handleRequestsWaiting says how many files wait for the caller's review: those
// sent for requests they made.
func (s *Server) handleRequestsWaiting(w http.ResponseWriter, r *http.Request) {
	n, err := s.store.WaitingForReview(r.Context(), userID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not count the files")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"waiting": n})
}

func (s *Server) handleCreateRequest(w http.ResponseWriter, r *http.Request) {
	var body struct {
		FolderID int64 `json:"folder_id"`
		requestOptions
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.FolderID == 0 {
		writeError(w, http.StatusBadRequest, "folder_id must be the folder that files go to")
		return
	}
	if !s.checkParent(w, r, &body.FolderID) {
		return
	}
	q := &store.UploadRequest{CreatedBy: userID(r), FolderID: &body.FolderID, MaxFiles: 50, MaxFileBytes: 1 << 30, RequireReview: true}
	msg, err := body.apply(q)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if err == nil {
		q.Token, err = randomToken()
	}
	if err == nil {
		q, err = s.store.CreateUploadRequest(r.Context(), q)
	}
	if err != nil {
		log.Printf("create upload request: %v", err)
		writeError(w, http.StatusInternalServerError, "could not save the request")
		return
	}
	s.answerRequest(w, r, http.StatusCreated, q)
}

// loadRequest loads a request that the caller manages. Others don't exist, as far
// as they're told.
func (s *Server) loadRequest(w http.ResponseWriter, r *http.Request) (*store.UploadRequest, bool) {
	id, ok := pathID(w, r)
	if !ok {
		return nil, false
	}
	q, err := s.store.UploadRequestByID(r.Context(), id)
	if err == nil {
		if ok, err = s.managesRequest(r, q); err == nil && !ok {
			err = store.ErrNotFound
		}
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "upload request not found")
	} else if err != nil {
		log.Printf("upload request %d: %v", id, err)
		writeError(w, http.StatusInternalServerError, "could not load the request")
	}
	return q, err == nil
}

func (s *Server) handleChangeRequest(w http.ResponseWriter, r *http.Request) {
	var body requestOptions
	if !decodeJSON(w, r, &body) {
		return
	}
	q, ok := s.loadRequest(w, r)
	if !ok {
		return
	}
	msg, err := body.apply(q)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if err == nil {
		err = s.store.ChangeUploadRequest(r.Context(), q)
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusConflict, "this request was closed; make a new one")
		return
	}
	if err == nil {
		q, err = s.store.UploadRequestByID(r.Context(), q.ID)
	}
	if err != nil {
		log.Printf("change upload request: %v", err)
		writeError(w, http.StatusInternalServerError, "could not change the request")
		return
	}
	s.answerRequest(w, r, http.StatusOK, q)
}

// handleCloseRequest ends a request for good, with what's being sent for it. What
// was received stays.
func (s *Server) handleCloseRequest(w http.ResponseWriter, r *http.Request) {
	q, ok := s.loadRequest(w, r)
	if !ok {
		return
	}
	if err := s.pool.CloseRequest(r.Context(), q.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusInternalServerError, "could not close the request")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleReceivedFiles lists what was sent for a request, what waits first.
func (s *Server) handleReceivedFiles(w http.ResponseWriter, r *http.Request) {
	q, ok := s.loadRequest(w, r)
	if !ok {
		return
	}
	files, err := s.store.ReceivedFiles(r.Context(), q.ID, maxReceivedListed)
	if err != nil {
		log.Printf("upload request %d: %v", q.ID, err)
		writeError(w, http.StatusInternalServerError, "could not list the files")
		return
	}
	if files == nil {
		files = []*store.ReceivedFile{}
	}
	writeJSON(w, http.StatusOK, files)
}

// handleDownloadReceived sends a file that waits for review, never to be shown
// in the browser: nobody has looked at it yet.
func (s *Server) handleDownloadReceived(w http.ResponseWriter, r *http.Request) {
	q, ok := s.loadRequest(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("file"), 10, 64)
	var f *store.ReceivedFile
	if err != nil {
		err = store.ErrNotFound
	} else {
		f, err = s.store.WaitingFile(r.Context(), q.ID, id)
	}
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "this file doesn't wait for review any more")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load the file")
		return
	}
	serveContent(w, r, f.Name, false, s.pool.ReceivedContent(f), nil, failWith(w))
}

// handleReview adds files that were sent to the request's folder, or deletes
// them.
func (s *Server) handleReview(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Accept []int64 `json:"accept"`
		Reject []int64 `json:"reject"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if n := len(body.Accept) + len(body.Reject); n == 0 || n > maxReceivedListed {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("accept and reject must have 1 to %d ids of files together", maxReceivedListed))
		return
	}
	q, ok := s.loadRequest(w, r)
	if !ok {
		return
	}
	var out struct {
		Added    int `json:"added"`
		Rejected int `json:"rejected"`
		// Failed ones still wait: a provider didn't delete them.
		Failed int `json:"failed"`
		// TopLevel: they were added to the caller's top level, as the folder
		// was deleted.
		TopLevel bool `json:"top_level"`
	}
	if len(body.Accept) > 0 {
		if q.FolderID != nil {
			if _, err := s.store.Access(r.Context(), s.caller(r), *q.FolderID); errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusConflict, "the folder for these files is in the recycle bin; restore it first")
				return
			}
			if !s.checkParent(w, r, q.FolderID) {
				return
			}
		}
		for _, id := range body.Accept {
			_, err := s.pool.AcceptReceived(r.Context(), s.caller(r), q, id)
			if errors.Is(err, store.ErrNotFound) { // reviewed meanwhile
				continue
			}
			if err != nil {
				log.Printf("upload request %d: accept a file: %v", q.ID, err)
				writeError(w, http.StatusInternalServerError, fmt.Sprintf("could not add every file: %d of %d were added", out.Added, len(body.Accept)))
				return
			}
			out.Added++
		}
		out.TopLevel = q.FolderID == nil && out.Added > 0
	}
	if len(body.Reject) > 0 {
		var err error
		out.Rejected, out.Failed, err = s.pool.RejectReceived(r.Context(), q.ID, body.Reject)
		if err != nil {
			log.Printf("upload request %d: reject files: %v", q.ID, err)
			writeError(w, http.StatusInternalServerError, "could not delete every file; try again")
			return
		}
	}
	writeJSON(w, http.StatusOK, out)
}
