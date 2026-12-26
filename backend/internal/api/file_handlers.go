package api

import (
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// pathID reads the {id} path value (Go 1.22 routing) and parses it as an int.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid id in path")
		return 0, false
	}
	return id, true
}

// maxNameBytes matches the common filesystem/provider limit for one name.
const maxNameBytes = 255

// validateName checks a user-supplied file or folder name. Names are single
// path segments: some providers build object paths or keys from them (e.g.
// S3's "<prefix>/<name>"), so a separator or ".." could escape the intended
// location and overwrite an unrelated object.
func validateName(name string) error {
	switch {
	case strings.TrimSpace(name) == "":
		return errors.New("name required")
	case len(name) > maxNameBytes:
		return fmt.Errorf("name must be at most %d bytes", maxNameBytes)
	case name == "." || name == "..":
		return errors.New(`name cannot be "." or ".."`)
	case strings.ContainsAny(name, `/\`):
		return errors.New("name cannot contain a slash or backslash")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return errors.New("name cannot contain control characters")
		}
	}
	return nil
}

// checkParent verifies that a parent id (nil = the caller's root) refers to
// a folder the caller can add to: one they own (or sit under) or that is
// shared with them with edit. A folder they can't see is reported as not
// found. It writes the error response and returns false if not.
func (s *Server) checkParent(w http.ResponseWriter, r *http.Request, parent *int64) bool {
	if parent == nil {
		return true
	}
	level, err := s.store.Access(r.Context(), s.caller(r), *parent)
	if errors.Is(err, store.ErrNotFound) || (err == nil && level == store.AccessNone) {
		writeError(w, http.StatusBadRequest, "parent folder not found")
		return false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not check access")
		return false
	}
	p, err := s.store.FileByID(r.Context(), *parent)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusBadRequest, "parent folder not found")
		return false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load parent folder")
		return false
	}
	if !p.IsDir {
		writeError(w, http.StatusBadRequest, "parent is not a folder")
		return false
	}
	if p.Discovered() {
		writeError(w, http.StatusForbidden, readOnlyMessage)
		return false
	}
	if level < store.AccessEdit {
		writeError(w, http.StatusForbidden, "this folder is shared with you to view only")
		return false
	}
	return true
}

// readOnlyMessage explains why discovered items can't be changed.
const readOnlyMessage = "this item was discovered in a storage provider and is read-only in UniDisk"

// maxListLimit caps an explicit ?limit= on folder listings.
const maxListLimit = 5000

// parseListWindow reads optional ?limit=&offset= paging. Without limit the
// whole folder is returned, as in v1.0.0.
func parseListWindow(r *http.Request) (limit, offset int, ok bool) {
	q := r.URL.Query()
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > maxListLimit {
			return 0, 0, false
		}
		limit = n
	}
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return 0, 0, false
		}
		offset = n
	}
	return limit, offset, true
}

// setDownloadHeaders hardens responses that carry file bytes. The content
// type is stored metadata (from an uploader or a provider), so it must never
// let a file render as active content on UniDisk's origin.
func setDownloadHeaders(w http.ResponseWriter) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
}

// checkMutable lets a rename or delete through only for an item the caller
// can see (else 404), that isn't discovered (403: read-only), and that they
// may change (403; see canModify). It writes the error response and returns
// false otherwise.
func (s *Server) checkMutable(w http.ResponseWriter, r *http.Request, id int64) bool {
	_, _, ok := s.loadMutable(w, r, id)
	return ok
}

// loadMutable is checkMutable that returns the item and the caller's access.
func (s *Server) loadMutable(w http.ResponseWriter, r *http.Request, id int64) (*store.File, store.AccessLevel, bool) {
	f, level, ok := s.loadVisible(w, r, id)
	if !ok {
		return nil, level, false
	}
	if f.Discovered() {
		writeError(w, http.StatusForbidden, readOnlyMessage)
		return nil, level, false
	}
	allowed, err := s.canModify(r, f, level)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not check access")
		return nil, level, false
	}
	if !allowed {
		writeError(w, http.StatusForbidden, noEditAccess)
		return nil, level, false
	}
	return f, level, true
}

// parseParentID reads an optional ?parent= query param. Absent/empty = root.
func parseParentID(r *http.Request) (*int64, bool) {
	raw := r.URL.Query().Get("parent")
	if raw == "" {
		return nil, true
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return nil, false
	}
	return &id, true
}

// parseListing reads the optional ?type=, ?sort= and ?order= of a folder.
func parseListing(r *http.Request) (store.Listing, error) {
	q := r.URL.Query()
	l := store.Listing{Type: q.Get("type"), Sort: q.Get("sort")}
	if l.Type == "" {
		l.Type = store.TypeAny
	}
	if l.Sort == "" {
		l.Sort = store.SortName
	}
	if !store.ValidListing(l.Type, l.Sort) {
		return l, errors.New("type must be any, file, folder, image, video, audio, document, archive or other, and sort name, size, modified or type")
	}
	switch q.Get("order") {
	case "": // the newest and the largest first
		l.Descending = l.Sort == store.SortModified || l.Sort == store.SortSize
	case "asc":
	case "desc":
		l.Descending = true
	default:
		return l, errors.New("order must be asc or desc")
	}
	return l, nil
}

func (s *Server) handleListFiles(w http.ResponseWriter, r *http.Request) {
	parent, ok := parseParentID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid parent id")
		return
	}
	limit, offset, ok := parseListWindow(r)
	if !ok {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("limit must be 1-%d and offset >= 0", maxListLimit))
		return
	}
	list, err := parseListing(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	list.Limit, list.Offset = limit, offset
	// The root is the caller's own items (everything for files.all); inside
	// a folder the caller can reach, everything in it is reachable too.
	// ?owner=me narrows a files.all user's root to their own items.
	var files []*store.File
	c := s.caller(r)
	folder := store.AccessFull
	everyones := parent == nil && c.All && r.URL.Query().Get("owner") != "me"
	switch {
	case everyones:
		files, err = s.store.ListChildren(r.Context(), nil, list)
	case parent == nil:
		files, err = s.store.ListRootOwnedBy(r.Context(), c.UserID, list)
	default:
		if _, folder, ok = s.loadVisible(w, r, *parent); !ok {
			return
		}
		files, err = s.store.ListChildren(r.Context(), parent, list)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list files")
		return
	}
	// Where every user's root items are listed, say whose each is.
	views, err := s.viewFolder(r, files, parent, folder, everyones)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list files")
		return
	}
	writeJSON(w, http.StatusOK, views)
}

type createFolderBody struct {
	Name     string `json:"name"`
	ParentID *int64 `json:"parent_id"`
	visibility
}

func (s *Server) handleCreateFolder(w http.ResponseWriter, r *http.Request) {
	var body createFolderBody
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := validateName(body.Name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid folder name: "+err.Error())
		return
	}
	if !s.checkParent(w, r, body.ParentID) {
		return
	}
	shares, ok := s.planVisibility(w, r, body.ParentID, body.visibility)
	if !ok {
		return
	}
	f, err := s.store.CreateFile(r.Context(), &store.File{
		UserID:   userID(r), // creator
		ParentID: body.ParentID,
		Name:     body.Name,
		IsDir:    true,
		MimeType: "inode/directory",
	})
	if err != nil {
		writeError(w, http.StatusConflict, "could not create folder (name may already exist)")
		return
	}
	s.applyVisibility(r, f, shares)
	writeJSON(w, http.StatusCreated, f)
}

// handleUpload streams the request body straight to a provider via the pool.
// The filename comes from the X-Filename header (URL-encoded) and the optional
// ?parent= query places it in a folder. Content-Length, if present, feeds the
// router's capacity check.
//
// ?on_conflict= says what to do if the name is taken: "error" (409, the
// default; at the top level names may repeat, so there it adds another item),
// "version" (it becomes that file's new content, and the old one a version),
// or "rename" ("name (2)").
func (s *Server) handleUpload(w http.ResponseWriter, r *http.Request) {
	parent, ok := parseParentID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid parent id")
		return
	}
	rawName := r.Header.Get("X-Filename")
	name, err := url.QueryUnescape(rawName)
	if err != nil || strings.TrimSpace(name) == "" {
		writeError(w, http.StatusBadRequest, "missing or invalid X-Filename header")
		return
	}
	if err := validateName(name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid file name: "+err.Error())
		return
	}
	// Check the destination and the requested audience before streaming
	// anything to a provider, so a bad request can't leave an orphaned
	// object behind.
	if !s.checkParent(w, r, parent) {
		return
	}
	vis, ok := visibilityFromQuery(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "roles and users must be comma-separated ids")
		return
	}
	shares, ok := s.planVisibility(w, r, parent, vis)
	if !ok {
		return
	}

	onConflict := r.URL.Query().Get("on_conflict")
	switch onConflict {
	case "", "error":
		if parent == nil {
			break
		}
		taken, err := s.store.NameTaken(r.Context(), *parent, name)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not check the name")
			return
		}
		if taken {
			refuseUpload(w, r, http.StatusConflict, store.ErrNameTaken.Error())
			return
		}
	case "version":
		taken, err := s.store.NameConflicts(r.Context(), userID(r), parent, []string{name})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not check the name")
			return
		}
		if len(taken) > 0 && !taken[0].IsDir {
			// Which also checks that they may change it.
			s.replaceContent(w, r, taken[0].ID)
			return
		}
		if len(taken) > 0 && parent != nil {
			refuseUpload(w, r, http.StatusConflict, "a folder with that name already exists here")
			return
		}
	case "rename":
	default:
		writeError(w, http.StatusBadRequest, "on_conflict must be error, version or rename")
		return
	}

	var f *store.File
	var replaced bool
	if onConflict == "version" || onConflict == "rename" {
		f, replaced, err = s.pool.UploadOver(r.Context(), s.caller(r), parent, name, uploadSize(r), uploadType(r, name), onConflict == "version", r.Body)
	} else {
		f, err = s.pool.Upload(r.Context(), userID(r), parent, name, uploadSize(r), uploadType(r, name), r.Body)
	}
	if err != nil {
		uploadFailed(w, name, err)
		return
	}
	if replaced { // by a file uploaded in the meantime
		s.recordUse(r, f.ID, store.UsedUploaded)
		writeJSON(w, http.StatusOK, f)
		return
	}
	s.applyVisibility(r, f, shares)
	s.recordUse(r, f.ID, store.UsedUploaded)
	writeJSON(w, http.StatusCreated, f)
}

// refuseUpload answers an upload that won't happen. It reads what's being sent
// first: answering while a browser is still sending shows up there as a
// network error instead.
func refuseUpload(w http.ResponseWriter, r *http.Request, status int, msg string) {
	_, _ = io.Copy(io.Discard, r.Body)
	writeError(w, status, msg)
}

// uploadSize is how much is being sent, or -1 if that's unknown.
func uploadSize(r *http.Request) int64 {
	if r.ContentLength > 0 {
		return r.ContentLength
	}
	return -1
}

// uploadType prefers the filename's extension for the MIME type — it's more
// reliable than the request Content-Type, which clients often omit or set to a
// generic value (e.g. application/x-www-form-urlencoded). It falls back to the
// request header, then to a generic binary type.
func uploadType(r *http.Request, name string) string {
	mime := provider.MimeByExtension(name)
	if mime == "" {
		mime = r.Header.Get("Content-Type")
	}
	if mime == "" || mime == "application/x-www-form-urlencoded" {
		mime = "application/octet-stream"
	}
	return mime
}

// uploadFailed answers an upload that failed.
func uploadFailed(w http.ResponseWriter, name string, err error) {
	switch {
	case errors.Is(err, pool.ErrNoCapacity):
		writeError(w, http.StatusInsufficientStorage, "no storage account has enough free space")
	case errors.Is(err, store.ErrNameTaken): // taken during the upload
		writeError(w, http.StatusConflict, store.ErrNameTaken.Error())
	case errors.Is(err, store.ErrFolderNotFound): // deleted during the upload
		writeError(w, http.StatusConflict, "the folder was deleted during the upload")
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrBeingDeleted): // the file to replace
		writeError(w, http.StatusConflict, "the file was deleted during the upload")
	case errors.Is(err, store.ErrCantChange): // no longer shared to edit
		writeError(w, http.StatusForbidden, noEditAccess)
	default:
		// Provider errors can include upstream response bodies and request
		// details; keep them in the server log rather than the response.
		log.Printf("upload %q failed: %v", name, err)
		writeError(w, http.StatusBadGateway, "upload failed: the storage provider returned an error")
	}
}

// handleDownload streams a stored file back to the client.
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, _, ok := s.loadVisible(w, r, id); !ok {
		return
	}
	f, rc, err := s.pool.Download(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "file not found")
		return
	}
	if errors.Is(err, pool.ErrNotDownloadable) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		log.Printf("download of file %d failed: %v", id, err)
		writeError(w, http.StatusBadGateway, "download failed: the storage provider returned an error")
		return
	}
	defer func() { _ = rc.Close() }()

	used := store.UsedDownloaded
	if inline(r) {
		used = store.UsedOpened
	}
	s.recordUse(r, id, used)
	serveContent(w, r, f, f.MimeType, f.SizeBytes, rc)
}

// inline reads ?inline=1, which serves a file for in-browser preview rather
// than forcing a save. The bytes are identical; only Content-Disposition
// differs.
func inline(r *http.Request) bool { return r.URL.Query().Get("inline") == "1" }

// serveContent sends the content of a file, or of an older version of it.
func serveContent(w http.ResponseWriter, r *http.Request, f *store.File, mime string, size int64, content io.Reader) {
	disposition := "attachment"
	if inline(r) {
		disposition = "inline"
	}
	setDownloadHeaders(w)
	w.Header().Set("Content-Type", mime)
	w.Header().Set("Content-Disposition", fmt.Sprintf("%s; filename*=UTF-8''%s", disposition, url.PathEscape(f.Name)))
	if size > 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	if _, err := io.Copy(w, content); err != nil {
		// Headers are already sent; just log it (client likely disconnected).
		log.Printf("download stream interrupted for file %d: %v", f.ID, err)
	}
}

type renameBody struct {
	Name string `json:"name"`
}

func (s *Server) handleRenameFile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body renameBody
	if !decodeJSON(w, r, &body) {
		return
	}
	if err := validateName(body.Name); err != nil {
		writeError(w, http.StatusBadRequest, "invalid name: "+err.Error())
		return
	}
	if !s.checkMutable(w, r, id) {
		return
	}
	err := s.store.RenameFile(r.Context(), id, body.Name)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "file not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusConflict, "could not rename (name may already exist)")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleDeleteFile moves an item to the recycle bin, or deletes it for good if
// the bin is off. With ?permanent=true it's deleted for good either way; with
// ?permanent=false never, so that nobody who counts on the bin loses a file.
func (s *Server) handleDeleteFile(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var permanent, only bool
	if raw := r.URL.Query().Get("permanent"); raw != "" {
		var err error
		if permanent, err = strconv.ParseBool(raw); err != nil {
			writeError(w, http.StatusBadRequest, "permanent must be true or false")
			return
		}
		only = !permanent
	}
	if !s.checkMutable(w, r, id) {
		return
	}
	if permanent {
		if ok, err := s.canDeleteForGood(r, id); err != nil {
			writeError(w, http.StatusInternalServerError, "could not check access")
			return
		} else if !ok {
			writeError(w, http.StatusForbidden, "only the owner can delete this for good; you can move it to the recycle bin")
			return
		}
	} else {
		err := s.pool.Trash(r.Context(), id, userID(r))
		if errors.Is(err, store.ErrTrashOff) {
			if only {
				writeError(w, http.StatusConflict, "the recycle bin was turned off: deleting this would be permanent")
				return
			}
			permanent = true
		} else if err != nil {
			s.deleteFailed(w, id, err)
			return
		}
	}
	if permanent {
		if err := s.pool.Delete(r.Context(), id); err != nil {
			s.deleteFailed(w, id, err)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// canDeleteForGood reports whether the caller may skip the recycle bin: with
// an edit share, only while there's no bin to skip.
func (s *Server) canDeleteForGood(r *http.Request, id int64) (bool, error) {
	level, err := s.store.Access(r.Context(), s.caller(r), id)
	if err != nil || level == store.AccessFull {
		return err == nil, err
	}
	set, err := s.store.GetSettings(r.Context())
	return err == nil && set.TrashRetentionDays == 0, err
}

// deleteFailed answers a delete that failed.
func (s *Server) deleteFailed(w http.ResponseWriter, id int64, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "file not found")
		return
	}
	if errors.Is(err, pool.ErrReadOnly) || errors.Is(err, store.ErrReadOnlyItem) {
		writeError(w, http.StatusForbidden, readOnlyMessage)
		return
	}
	if errors.Is(err, pool.ErrDeleting) || errors.Is(err, store.ErrBeingDeleted) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	var failed *pool.DeleteError
	if errors.As(err, &failed) {
		what := "the file couldn't be deleted from its storage provider, so it's still here"
		if failed.Total > 1 {
			what = fmt.Sprintf("%d of %d files couldn't be deleted from their storage provider and are still here", failed.Failed, failed.Total)
		}
		writeError(w, http.StatusBadGateway, what+"; try again, or ask an admin to check the storage accounts")
		return
	}
	log.Printf("delete of file %d failed: %v", id, err)
	writeError(w, http.StatusInternalServerError, "could not delete file")
}
