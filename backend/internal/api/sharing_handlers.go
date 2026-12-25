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
	// Inherited are the entries on folders above, which apply here too.
	Inherited []store.InheritedShare `json:"inherited"`
}

// handleGetAccess lists who an item is shared with: its own entries, and
// those it inherits from the folders above.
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
	inherited, err := s.store.InheritedShares(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load shares")
		return
	}
	resp := accessResponse{Entries: entries, Inherited: inherited}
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
	favorites, err := s.favorites(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list shared items")
		return
	}
	// Top-most items in someone else's tree: the share is all the caller has
	// (they can't reach the folder above), except with files.all.
	all := s.caller(r).All
	out := make([]sharedView, len(items))
	for i, it := range items {
		access := it.Permission
		if all {
			access = store.AccessFull.String()
		}
		out[i] = sharedView{SharedItem: it, Access: access, CanModify: all && !it.Discovered(), Shared: all, Favorite: favorites[it.ID]}
	}
	writeJSON(w, http.StatusOK, out)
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
	favorites, err := s.favorites(r)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list shared items")
		return
	}
	out := make([]sharedView, len(items))
	for i, it := range items {
		out[i] = sharedView{SharedItem: it, Access: store.AccessFull.String(), CanModify: true, Shared: true, Favorite: favorites[it.ID]}
	}
	writeJSON(w, http.StatusOK, out)
}

// sharedView is a shared-list row with the same "what can I do" fields as
// every listing (see fileView).
type sharedView struct {
	*store.SharedItem
	Access    string `json:"access"`
	CanModify bool   `json:"can_modify"`
	Shared    bool   `json:"shared,omitempty"`
	Favorite  bool   `json:"favorite,omitempty"`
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

// fileView is a listed file with what the caller can do with it, so a client
// offers only actions that will work. Privileges still apply on top.
type fileView struct {
	*store.File
	Access    string `json:"access"`             // view, edit or full
	CanModify bool   `json:"can_modify"`         // rename, move and delete
	Shared    bool   `json:"shared,omitempty"`   // itself or through a folder above; only told to who manages it
	Owner     string `json:"owner,omitempty"`    // email; root items listed for files.all
	Favorite  bool   `json:"favorite,omitempty"` // of whoever is signed in
}

func newFileView(f *store.File, level, parent store.AccessLevel, own store.EntrySummary, parentShared bool) fileView {
	level = max(level, own.Level)
	return fileView{
		File:      f,
		Access:    level.String(),
		CanModify: !f.Discovered() && (level == store.AccessFull || parent >= store.AccessEdit),
		Shared:    (own.Shared || parentShared) && level == store.AccessFull,
	}
}

func fileIDs(files []*store.File) []int64 {
	ids := make([]int64, len(files))
	for i, f := range files {
		ids[i] = f.ID
	}
	return ids
}

// viewFolder describes the items of one folder, all of which the caller has
// at least the folder's access to (AccessFull at the root: it lists what is
// theirs, or everything for files.all). parent is nil at the root.
func (s *Server) viewFolder(r *http.Request, files []*store.File, parent *int64, folder store.AccessLevel, owners bool) ([]fileView, error) {
	own, err := s.store.EntrySummaries(r.Context(), s.caller(r), fileIDs(files))
	if err != nil {
		return nil, err
	}
	favorites, err := s.favorites(r)
	if err != nil {
		return nil, err
	}
	parentShared := false
	if parent != nil && folder == store.AccessFull {
		if parentShared, err = s.store.HasShares(r.Context(), *parent); err != nil {
			return nil, err
		}
	}
	emails := map[int64]string{}
	if owners {
		var ids []int64
		for _, f := range files {
			if !f.Discovered() {
				ids = append(ids, f.UserID)
			}
		}
		if emails, err = s.store.OwnerEmails(r.Context(), dedupe(ids)); err != nil {
			return nil, err
		}
	}
	out := make([]fileView, len(files))
	for i, f := range files {
		out[i] = newFileView(f, folder, folder, own[f.ID], parentShared)
		out[i].Favorite = favorites[f.ID]
		if !f.Discovered() {
			out[i].Owner = emails[f.UserID]
		}
	}
	return out, nil
}

// viewScattered describes files from anywhere, such as search results.
func (s *Server) viewScattered(r *http.Request, files []*store.File) ([]fileView, error) {
	c := s.caller(r)
	own, err := s.store.EntrySummaries(r.Context(), c, fileIDs(files))
	if err != nil {
		return nil, err
	}
	favorites, err := s.favorites(r)
	if err != nil {
		return nil, err
	}
	out := make([]fileView, 0, len(files))
	parents := map[int64]store.AccessLevel{}
	sharedParents := map[int64]bool{}
	for _, f := range files {
		level, parent := store.AccessFull, store.AccessFull
		if !c.All {
			if level, err = s.store.Access(r.Context(), c, f.ID); errors.Is(err, store.ErrNotFound) {
				continue // deleted meanwhile
			} else if err != nil {
				return nil, err
			}
			parent = store.AccessNone
			if f.ParentID != nil {
				known, ok := parents[*f.ParentID]
				if !ok {
					if known, err = s.store.Access(r.Context(), c, *f.ParentID); err != nil && !errors.Is(err, store.ErrNotFound) {
						return nil, err
					}
					parents[*f.ParentID] = known
				}
				parent = known
			}
		}
		parentShared := false
		if level == store.AccessFull && f.ParentID != nil {
			known, ok := sharedParents[*f.ParentID]
			if !ok {
				if known, err = s.store.HasShares(r.Context(), *f.ParentID); err != nil {
					return nil, err
				}
				sharedParents[*f.ParentID] = known
			}
			parentShared = known
		}
		view := newFileView(f, level, parent, own[f.ID], parentShared)
		view.Favorite = favorites[f.ID]
		out = append(out, view)
	}
	return out, nil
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
