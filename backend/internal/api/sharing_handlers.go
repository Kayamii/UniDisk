package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/unidisk/unidisk/internal/store"
)

// Sharing API (v1.3.0, UD-013). Only an item's owner (the owner of its
// top-level folder) or a files.all user manages who it's shared with.

// visibility is who should see a newly created item, as requested on upload
// or folder creation.
type visibility struct {
	Mode       string  `json:"visibility"` // "", private, everyone, custom
	Roles      []int64 `json:"roles"`
	Users      []int64 `json:"users"`
	Permission string  `json:"permission"` // view (default) or edit
}

// visibilityFromQuery reads ?visibility=&roles=1,2&users=5&permission= (uploads).
func visibilityFromQuery(r *http.Request) (visibility, bool) {
	q := r.URL.Query()
	v := visibility{Mode: q.Get("visibility"), Permission: q.Get("permission")}
	for _, f := range []struct {
		key string
		dst *[]int64
	}{{"roles", &v.Roles}, {"users", &v.Users}} {
		for _, part := range strings.Split(q.Get(f.key), ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			id, err := strconv.ParseInt(part, 10, 64)
			if err != nil {
				return v, false
			}
			*f.dst = append(*f.dst, id)
		}
	}
	return v, true
}

// planVisibility turns a request into the entries to create, checking them
// before anything is created. Without a mode, items at the root follow the
// instance default and items inside a folder inherit its audience (no
// entries). Choosing an audience inside a folder is for the folder's owner.
// It writes the error response and returns ok=false when the request can't
// be honoured.
func (s *Server) planVisibility(w http.ResponseWriter, r *http.Request, parent *int64, v visibility) ([]store.ShareChange, bool) {
	mode := v.Mode
	if mode == "" {
		if parent != nil {
			return nil, true
		}
		set, err := s.store.GetSettings(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not load settings")
			return nil, false
		}
		mode = set.DefaultUploadVisibility
	}
	perm := v.Permission
	if perm == "" {
		perm = store.PermissionView
	}
	if perm != store.PermissionView && perm != store.PermissionEdit {
		writeError(w, http.StatusBadRequest, "permission must be view or edit")
		return nil, false
	}
	if parent != nil && mode == store.VisibilityPrivate {
		// Items inside a folder are always seen by the folder's audience;
		// entries only add to it, so "private" can't be honoured here.
		writeError(w, http.StatusBadRequest,
			"items inside a folder follow the folder's sharing; to keep something private, put it outside shared folders")
		return nil, false
	}
	var add []store.ShareChange
	switch mode {
	case store.VisibilityPrivate:
		return nil, true
	case store.VisibilityEveryone:
		add = []store.ShareChange{{PrincipalKind: store.PrincipalEveryone, Permission: perm}}
	case store.VisibilityCustom:
		for _, id := range v.Roles {
			add = append(add, store.ShareChange{PrincipalKind: store.PrincipalRole, PrincipalID: id, Permission: perm})
		}
		for _, id := range v.Users {
			add = append(add, store.ShareChange{PrincipalKind: store.PrincipalUser, PrincipalID: id, Permission: perm})
		}
		if len(add) == 0 {
			writeError(w, http.StatusBadRequest, "custom visibility needs at least one role or user")
			return nil, false
		}
	default:
		writeError(w, http.StatusBadRequest, "visibility must be private, everyone or custom")
		return nil, false
	}
	if parent != nil {
		level, err := s.store.Access(r.Context(), s.caller(r), *parent)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusInternalServerError, "could not check access")
			return nil, false
		}
		if level < store.AccessFull {
			writeError(w, http.StatusForbidden, "only the folder's owner can choose who sees items inside it")
			return nil, false
		}
	}
	if err := s.store.ValidateShares(r.Context(), add); err != nil {
		writeError(w, http.StatusBadRequest, "unknown role or user")
		return nil, false
	}
	return add, true
}

// requireFull loads an item the caller can manage shares of. Not visible →
// 404; visible but not theirs → 403.
func (s *Server) requireFull(w http.ResponseWriter, r *http.Request, id int64) (*store.File, bool) {
	f, level, ok := s.loadVisible(w, r, id)
	if !ok {
		return nil, false
	}
	if level < store.AccessFull {
		writeError(w, http.StatusForbidden, "only the owner can change who this is shared with")
		return nil, false
	}
	return f, true
}

type accessResponse struct {
	Owner   string             `json:"owner,omitempty"` // email; empty for indexed content
	Entries []store.ShareEntry `json:"entries"`
}

// handleGetAccess lists who an item is shared with (its own entries).
func (s *Server) handleGetAccess(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if _, ok := s.requireFull(w, r, id); !ok {
		return
	}
	entries, err := s.store.ShareEntries(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load shares")
		return
	}
	resp := accessResponse{Entries: entries}
	if owner, err := s.store.TreeOwner(r.Context(), id); err == nil && owner > 0 {
		if emails, err := s.store.OwnerEmails(r.Context(), []int64{owner}); err == nil {
			resp.Owner = emails[owner]
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// handlePutAccess replaces who an item is shared with.
func (s *Server) handlePutAccess(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		Entries []store.ShareChange `json:"entries"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if len(body.Entries) > store.MaxShareChanges {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d entries", store.MaxShareChanges))
		return
	}
	if _, ok := s.requireFull(w, r, id); !ok {
		return
	}
	if !s.changeShares(w, r, []int64{id}, body.Entries, nil, true) {
		return
	}
	s.handleGetAccess(w, r)
}

// handleBulkAccess adds and removes entries on several items at once (e.g.
// "make private" or "share with a role"); all or nothing.
func (s *Server) handleBulkAccess(w http.ResponseWriter, r *http.Request) {
	var body struct {
		IDs    []int64             `json:"ids"`
		Add    []store.ShareChange `json:"add"`
		Remove []store.ShareChange `json:"remove"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	ids := dedupe(body.IDs)
	if len(ids) == 0 || len(ids) > 1000 {
		writeError(w, http.StatusBadRequest, "ids must list 1 to 1000 items")
		return
	}
	if len(body.Add) > store.MaxShareChanges || len(body.Remove) > store.MaxShareChanges {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d additions and %d removals", store.MaxShareChanges, store.MaxShareChanges))
		return
	}
	for _, id := range ids {
		if _, ok := s.requireFull(w, r, id); !ok {
			return
		}
	}
	if !s.changeShares(w, r, ids, body.Add, body.Remove, false) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) changeShares(w http.ResponseWriter, r *http.Request, ids []int64, add, remove []store.ShareChange, replace bool) bool {
	err := s.store.ChangeShares(r.Context(), ids, add, remove, replace, userID(r))
	switch {
	case errors.Is(err, store.ErrInvalidShare):
		writeError(w, http.StatusBadRequest,
			"invalid share: unknown user or role, bad permission, or edit on indexed (read-only) content")
		return false
	case errors.Is(err, store.ErrNotFound):
		fileNotFound(w)
		return false
	case err != nil:
		writeError(w, http.StatusInternalServerError, "could not save shares")
		return false
	}
	return true
}

func (s *Server) handleSharedWithMe(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := sharedPage(w, r)
	if !ok {
		return
	}
	items, err := s.store.SharedWithMe(r.Context(), s.caller(r), limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list shared items")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (s *Server) handleSharedByMe(w http.ResponseWriter, r *http.Request) {
	limit, offset, ok := sharedPage(w, r)
	if !ok {
		return
	}
	items, err := s.store.SharedByMe(r.Context(), s.caller(r), limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list shared items")
		return
	}
	writeJSON(w, http.StatusOK, items)
}

// handleDirectory lets the share picker find users (by email, ?q=) and roles.
func (s *Server) handleDirectory(w http.ResponseWriter, r *http.Request) {
	users, roles, err := s.store.Directory(r.Context(), r.URL.Query().Get("q"), userID(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not search the directory")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": users, "roles": roles})
}

// applyVisibility creates the entries planned for a new item. They were
// validated beforehand; if saving them fails now (say a user was deleted in
// between), the item stays private, which is the safe side, and it's logged.
func (s *Server) applyVisibility(r *http.Request, f *store.File, shares []store.ShareChange) {
	if len(shares) == 0 {
		return
	}
	if err := s.store.ChangeShares(r.Context(), []int64{f.ID}, shares, nil, false, userID(r)); err != nil {
		log.Printf("sharing new item %d: %v (it stays private)", f.ID, err)
	}
}

// fileWithOwner is a root item as files.all users see it, with its owner.
type fileWithOwner struct {
	*store.File
	Owner string `json:"owner,omitempty"` // email; empty for indexed content
}

func (s *Server) withOwners(r *http.Request, files []*store.File) []fileWithOwner {
	var ids []int64
	for _, f := range files {
		if !f.Discovered() {
			ids = append(ids, f.UserID)
		}
	}
	emails, err := s.store.OwnerEmails(r.Context(), ids)
	if err != nil {
		log.Printf("owner emails: %v", err)
	}
	out := make([]fileWithOwner, len(files))
	for i, f := range files {
		out[i] = fileWithOwner{File: f}
		if !f.Discovered() {
			out[i].Owner = emails[f.UserID]
		}
	}
	return out
}

// Shared lists are paged: ?limit= (default 200, at most 1000) and ?offset=.
const (
	sharedDefaultLimit = 200
	sharedMaxLimit     = 1000
)

func sharedPage(w http.ResponseWriter, r *http.Request) (limit, offset int, ok bool) {
	limit, offset, ok = parseListWindow(r)
	if !ok || limit > sharedMaxLimit {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("limit must be 1-%d and offset >= 0", sharedMaxLimit))
		return 0, 0, false
	}
	if limit == 0 {
		limit = sharedDefaultLimit
	}
	return limit, offset, true
}

func dedupe(ids []int64) []int64 {
	seen := make(map[int64]bool, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}
