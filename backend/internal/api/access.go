package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/unidisk/unidisk/internal/store"
)

// File access (v1.3.0): every file route resolves the caller's access with
// these helpers, which use store.Access, the one place the rules live.
// Privileges stay a ceiling: a route still needs its privilege (download,
// upload, delete) on top of access to the item.

// caller describes the request's user for access checks. files.all honours
// API key scoping like every privilege (key ∩ user).
func (s *Server) caller(r *http.Request) store.Caller {
	u := currentUser(r)
	c := store.Caller{UserID: u.ID, All: effectiveHas(r, store.PrivFilesAll)}
	if u.RoleID != nil {
		c.RoleID = *u.RoleID
	}
	return c
}

// maker is who made a public link or upload request, as far as that matters for it.
type maker struct {
	store.Caller
	downloads bool // may download files at all
	uploads   bool // and add some
}

// linkMaker loads who made a public link, with their current role and
// privileges. Links are made with a session, so there's no key scope.
func (s *Server) linkMaker(ctx context.Context, id int64) (m maker, err error) {
	u, err := s.store.UserByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return m, nil
	}
	if err != nil {
		return m, err
	}
	m = maker{store.Caller{UserID: u.ID, All: u.Has(store.PrivFilesAll)}, u.Has(store.PrivFilesDownload), u.Has(store.PrivFilesUpload)}
	if u.RoleID != nil {
		m.RoleID = *u.RoleID
	}
	return m, nil
}

// canOpen reports whether a link's maker could download its item themselves.
func (s *Server) canOpen(ctx context.Context, m maker, fileID int64) (bool, error) {
	if !m.downloads {
		return false, nil
	}
	level, err := s.store.Access(ctx, m.Caller, fileID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return level >= store.AccessView, err
}

// creatorCanSee is linkMaker and canOpen for one link.
func (s *Server) creatorCanSee(r *http.Request, link *store.PresignedURL) (bool, error) {
	m, err := s.linkMaker(r.Context(), link.CreatedBy)
	if err != nil {
		return false, err
	}
	return s.canOpen(r.Context(), m, link.FileID)
}

// fileNotFound is the answer for items that don't exist and for items the
// caller can't reach, so private items' existence isn't revealed.
func fileNotFound(w http.ResponseWriter) {
	writeError(w, http.StatusNotFound, "file not found")
}

// loadVisible loads a file the caller can at least view. Otherwise it
// writes 404 (or 500) and returns ok=false.
func (s *Server) loadVisible(w http.ResponseWriter, r *http.Request, id int64) (*store.File, store.AccessLevel, bool) {
	level, err := s.store.Access(r.Context(), s.caller(r), id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && level == store.AccessNone) {
		fileNotFound(w)
		return nil, store.AccessNone, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not check access")
		return nil, store.AccessNone, false
	}
	f, err := s.store.FileByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		fileNotFound(w)
		return nil, store.AccessNone, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load file")
		return nil, store.AccessNone, false
	}
	return f, level, true
}

// canModify reports whether the caller may rename or delete f: they have
// full access to it (owner, an ancestor's owner, or files.all), or edit
// access to the folder holding it. An edit share lets people manage what's
// inside a shared folder, not the shared item itself.
func (s *Server) canModify(r *http.Request, f *store.File, level store.AccessLevel) (bool, error) {
	if level == store.AccessFull {
		return true, nil
	}
	if f.ParentID == nil {
		return false, nil
	}
	parent, err := s.store.Access(r.Context(), s.caller(r), *f.ParentID)
	if err != nil {
		return false, err
	}
	return parent >= store.AccessEdit, nil
}

// noEditAccess is the 403 message for items the caller can see but not change.
const noEditAccess = "you can view this item but not change it"
