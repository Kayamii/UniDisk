package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// Folders as ZIP archives; see pool/zip.go. A browser saves one from an address
// of its own, as it can't send the session token along with a plain download,
// and an archive is too large to collect in the page first.

type zipContent struct {
	folder *store.File
	items  []*store.TreeItem
	files  int
	bytes  int64
}

// loadZip loads what's in a folder that the caller can open, unless it's more
// than one archive may hold. Otherwise it writes the error response.
func (s *Server) loadZip(w http.ResponseWriter, r *http.Request, id int64) (*zipContent, bool) {
	f, _, ok := s.loadVisible(w, r, id)
	if !ok {
		return nil, false
	}
	z, status, msg := s.zipOf(r, f)
	if z == nil {
		writeError(w, status, msg)
		return nil, false
	}
	return z, true
}

// zipOf lists what's in a folder. Without a result, the others say why.
func (s *Server) zipOf(r *http.Request, f *store.File) (z *zipContent, status int, msg string) {
	if !f.IsDir {
		return nil, http.StatusBadRequest, "only folders can be downloaded as a ZIP archive"
	}
	set, err := s.store.GetSettings(r.Context())
	if err != nil {
		return nil, http.StatusInternalServerError, "could not load settings"
	}
	items, err := s.store.Tree(r.Context(), f.ID, set.ZipMaxFiles)
	if errors.Is(err, store.ErrTooManyItems) {
		return nil, http.StatusRequestEntityTooLarge, fmt.Sprintf("this folder holds more than %d files and folders; download its folders one by one", set.ZipMaxFiles)
	}
	if errors.Is(err, store.ErrTooDeep) {
		return nil, http.StatusRequestEntityTooLarge, "this folder has too many folders in each other; download its folders one by one"
	}
	if err != nil {
		log.Printf("zip: list folder %d: %v", f.ID, err)
		return nil, http.StatusInternalServerError, "could not list the folder"
	}
	z = &zipContent{folder: f, items: items}
	for _, item := range items {
		if !item.IsDir {
			z.files++
			z.bytes += item.SizeBytes
		}
	}
	if z.bytes > int64(set.ZipMaxGB)<<30 {
		return nil, http.StatusRequestEntityTooLarge, fmt.Sprintf("this folder holds more than %d GB; download its folders one by one", set.ZipMaxGB)
	}
	return z, http.StatusOK, ""
}

// handleCreateZip makes the address to save a folder from.
func (s *Server) handleCreateZip(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	z, ok := s.loadZip(w, r, id)
	if !ok {
		return
	}
	// So that the page can say it, instead of a download that fails.
	if s.transfers.zipping(zipper(userID(r))) >= zipsAtOnce {
		tooManyZips(w)
		return
	}
	token, expires, err := s.tokens.IssueZip(userID(r), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not create the address")
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		URL       string    `json:"url"`
		ExpiresAt time.Time `json:"expires_at"`
		Files     int       `json:"files"`
		SizeBytes int64     `json:"size_bytes"` // of the files
	}{"/api/zip/" + token, expires, z.files, z.bytes})
}

// handleZipByToken sends the archive for such an address. What its user may do
// is checked again.
func (s *Server) handleZipByToken(w http.ResponseWriter, r *http.Request) {
	uid, id, err := s.tokens.ValidateZip(r.PathValue("token"))
	if err != nil {
		writeError(w, http.StatusNotFound, "this address has expired; start the download again")
		return
	}
	user, err := s.store.UserByID(r.Context(), uid)
	if err != nil || user.MustChangePassword || !user.Has(store.PrivFilesDownload) {
		fileNotFound(w)
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), userKey, user))
	if z, ok := s.loadZip(w, r, id); ok {
		s.sendZip(w, r, z)
	}
}

// handleZip is the same for programs.
func (s *Server) handleZip(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if z, ok := s.loadZip(w, r, id); ok {
		s.sendZip(w, r, z)
	}
}

// zipsAtOnce is how many archives each user can download at a time.
const zipsAtOnce = 3

func tooManyZips(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "60")
	writeError(w, http.StatusTooManyRequests, "you’re downloading several folders already; wait until one is done")
}

// sendZip answers a signed-in user.
func (s *Server) sendZip(w http.ResponseWriter, r *http.Request, z *zipContent) {
	user := userID(r)
	if r.Method != http.MethodHead {
		release, ok := s.transfers.startZip(zipper(user), zipsAtOnce)
		if !ok {
			tooManyZips(w)
			return
		}
		defer release()
	}
	zip := *z.folder
	zip.Name += ".zip"
	w, done := s.trackDownload(w, r, &zip, z.bytes)
	defer done()
	s.writeZip(w, r, z, func() error {
		u, err := s.store.UserByID(r.Context(), user)
		if err != nil {
			return err
		}
		now := r.WithContext(context.WithValue(r.Context(), userKey, u))
		level, err := s.store.Access(r.Context(), s.caller(now), z.folder.ID)
		if err == nil && (level == store.AccessNone || !effectiveHas(now, store.PrivFilesDownload)) {
			err = errors.New("the user can't open the folder any more")
		}
		return err
	})
}

// zipper is how archives of a user are counted.
func zipper(user int64) string { return "user:" + strconv.FormatInt(user, 10) }

// writeZip sends an archive. mayGoOn is asked now and then, as access may end
// while it's running.
func (s *Server) writeZip(w http.ResponseWriter, r *http.Request, z *zipContent, mayGoOn func() error) {
	setDownloadHeaders(w)
	h := w.Header()
	h.Set("Content-Type", "application/zip")
	h.Set("Content-Disposition", "attachment; filename*=UTF-8''"+url.PathEscape(z.folder.Name+".zip"))
	h.Set("Cache-Control", "private, no-store")
	if r.Method == http.MethodHead {
		return
	}
	if err := s.pool.WriteZip(r.Context(), w, z.folder.Name, z.items, mayGoOn); err != nil {
		if r.Context().Err() == nil {
			log.Printf("zip of %q broke off: %v", z.folder.Name, err)
		}
		// Ends the connection, so that the client sees it isn't complete.
		panic(http.ErrAbortHandler)
	}
}
