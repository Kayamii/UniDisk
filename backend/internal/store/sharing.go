package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Sharing (v1.3.0, UD-013): the entries of one item, replacing them, the
// "Shared with me" and "Shared by me" lists, and the directory the share
// picker searches. Access decisions stay in access.go.

// ShareEntry is one file_access row, with a readable name for its principal.
type ShareEntry struct {
	PrincipalKind string    `json:"principal_kind"`
	PrincipalID   int64     `json:"principal_id"` // 0 for everyone
	Name          string    `json:"name"`         // email, role name or "Everyone"
	Permission    string    `json:"permission"`
	CreatedAt     time.Time `json:"created_at"`
}

// ErrInvalidShare is returned for entries naming an unknown user or role, an
// unknown kind or permission, or edit on discovered (read-only) content.
var ErrInvalidShare = errors.New("invalid share")

// shareEntrySelect reads entries with their principal's name.
const shareEntrySelect = `SELECT a.principal_kind, a.principal_id,
	CASE a.principal_kind
		WHEN 'user' THEN COALESCE((SELECT email FROM users WHERE id = a.principal_id), '')
		WHEN 'role' THEN COALESCE((SELECT name FROM roles WHERE id = a.principal_id), '')
		ELSE 'Everyone' END,
	a.permission, a.created_at
	FROM file_access a`

// ShareEntries lists a file's own entries (not inherited ones).
func (s *Store) ShareEntries(ctx context.Context, fileID int64) ([]ShareEntry, error) {
	rows, err := s.db.QueryContext(ctx, shareEntrySelect+`
		WHERE a.file_id = ?
		ORDER BY CASE a.principal_kind WHEN 'everyone' THEN 0 WHEN 'role' THEN 1 ELSE 2 END, 3`, fileID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []ShareEntry{}
	for rows.Next() {
		var e ShareEntry
		if err := rows.Scan(&e.PrincipalKind, &e.PrincipalID, &e.Name, &e.Permission, &e.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ShareChange names one entry to add or remove.
type ShareChange struct {
	PrincipalKind string `json:"principal_kind"`
	PrincipalID   int64  `json:"principal_id"`
	Permission    string `json:"permission,omitempty"` // for additions; default view
}

// validate normalizes a change and checks its principal exists. readOnly is
// true for discovered content, which can only be shared to view.
func (s *Store) validate(ctx context.Context, q queryer, c *ShareChange, adding, readOnly bool) error {
	switch c.PrincipalKind {
	case PrincipalEveryone:
		c.PrincipalID = 0
	case PrincipalUser, PrincipalRole:
		if c.PrincipalID <= 0 {
			return ErrInvalidShare
		}
		table := "users"
		if c.PrincipalKind == PrincipalRole {
			table = "roles"
		}
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+table+` WHERE id = ?`, c.PrincipalID).Scan(&n); err != nil {
			return err
		}
		if n == 0 {
			return ErrInvalidShare
		}
	default:
		return ErrInvalidShare
	}
	if !adding {
		return nil
	}
	if c.Permission == "" {
		c.Permission = PermissionView
	}
	if c.Permission != PermissionView && c.Permission != PermissionEdit {
		return ErrInvalidShare
	}
	if readOnly && c.Permission == PermissionEdit {
		return ErrInvalidShare
	}
	return nil
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// IsDiscoveredTree reports whether a file is discovered content (indexed
// items are read-only, so they can't be shared with edit).
func (s *Store) IsDiscoveredTree(ctx context.Context, fileID int64) (bool, error) {
	var origin string
	err := s.db.QueryRowContext(ctx, `SELECT origin FROM files WHERE id = ?`, fileID).Scan(&origin)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	return origin == OriginDiscovered, err
}

// ChangeShares applies additions and removals to several files at once, in
// one transaction. With replace, each file's existing entries are removed
// first (PUT semantics for one file). Any invalid change fails the whole
// call with ErrInvalidShare.
func (s *Store) ChangeShares(ctx context.Context, fileIDs []int64, add, remove []ShareChange, replace bool, by int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range fileIDs {
		var origin string
		if err := tx.QueryRowContext(ctx, `SELECT origin FROM files WHERE id = ?`, id).Scan(&origin); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		readOnly := origin == OriginDiscovered
		if replace {
			if _, err := tx.ExecContext(ctx, `DELETE FROM file_access WHERE file_id = ?`, id); err != nil {
				return err
			}
		}
		for _, c := range remove {
			if err := s.validate(ctx, tx, &c, false, readOnly); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM file_access WHERE file_id = ? AND principal_kind = ? AND principal_id = ?`,
				id, c.PrincipalKind, c.PrincipalID); err != nil {
				return err
			}
		}
		for _, c := range add {
			if err := s.validate(ctx, tx, &c, true, readOnly); err != nil {
				return err
			}
			var byArg any
			if by > 0 {
				byArg = by
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO file_access (file_id, principal_kind, principal_id, permission, created_by)
				 VALUES (?, ?, ?, ?, ?)
				 ON CONFLICT (file_id, principal_kind, principal_id) DO UPDATE SET permission = excluded.permission`,
				id, c.PrincipalKind, c.PrincipalID, c.Permission, byArg); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// TreeOwner returns the owner of a file's top-level folder (the file itself
// at the root): 0 for discovered content, which has no owner.
func (s *Store) TreeOwner(ctx context.Context, fileID int64) (int64, error) {
	var owner sql.NullInt64
	err := s.db.QueryRowContext(ctx, ancestorsCTE+`
		SELECT user_id FROM anc WHERE parent_id IS NULL AND origin = 'managed' LIMIT 1`, fileID).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return owner.Int64, err
}

// SharedItem is a file reached through a share, as listed in "Shared with
// me" or "Shared by me".
type SharedItem struct {
	*File
	Permission string       `json:"permission"`          // the caller's, for Shared with me
	SharedBy   string       `json:"shared_by,omitempty"` // email of who shared it (with me)
	SharedAt   time.Time    `json:"shared_at"`
	Entries    []ShareEntry `json:"entries,omitempty"` // Shared by me
}

// SharedWithMe lists the top-most items shared with the caller: items with
// an entry matching them, whose folder above (if any) they can't reach
// themselves, so a shared folder appears once, not each thing inside it.
// The caller's own trees and files.all don't count: this is about shares.
func (s *Store) SharedWithMe(ctx context.Context, c Caller) ([]*SharedItem, error) {
	plain := Caller{UserID: c.UserID, RoleID: c.RoleID}
	rows, err := s.db.QueryContext(ctx,
		`SELECT a.file_id,
		        MAX(CASE a.permission WHEN 'edit' THEN 2 ELSE 1 END),
		        MAX(a.created_at),
		        COALESCE(MAX(a.created_by), 0)
		   FROM file_access a WHERE `+matchesCaller+`
		  GROUP BY a.file_id
		  ORDER BY MAX(a.created_at) DESC
		  LIMIT 2000`, c.UserID, c.RoleID)
	if err != nil {
		return nil, err
	}
	type cand struct {
		id   int64
		perm int
		at   time.Time
		by   int64
	}
	var cands []cand
	for rows.Next() {
		var x cand
		var at any
		if err := rows.Scan(&x.id, &x.perm, &at, &x.by); err != nil {
			_ = rows.Close()
			return nil, err
		}
		x.at = sqlTime(at)
		cands = append(cands, x)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	byIDs := make([]int64, 0, len(cands))
	for _, x := range cands {
		if x.by > 0 {
			byIDs = append(byIDs, x.by)
		}
	}
	emails, err := s.OwnerEmails(ctx, byIDs)
	if err != nil {
		return nil, err
	}

	out := []*SharedItem{}
	for _, x := range cands {
		f, err := s.FileByID(ctx, x.id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		owner, err := s.TreeOwner(ctx, x.id)
		if err != nil {
			return nil, err
		}
		if owner == c.UserID {
			continue // in the caller's own tree
		}
		if f.ParentID != nil {
			above, err := s.Access(ctx, plain, *f.ParentID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
			if above >= AccessView {
				continue // reached through a share higher up
			}
		}
		// The caller's permission here includes shares on folders above.
		level, err := s.Access(ctx, plain, x.id)
		if err != nil {
			return nil, err
		}
		perm := PermissionView
		if level >= AccessEdit {
			perm = PermissionEdit
		}
		out = append(out, &SharedItem{File: f, Permission: perm, SharedBy: emails[x.by], SharedAt: x.at})
	}
	return out, nil
}

// SharedByMe lists the items in the caller's own trees that have entries,
// with those entries.
func (s *Store) SharedByMe(ctx context.Context, c Caller) ([]*SharedItem, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT file_id, MAX(created_at) FROM file_access GROUP BY file_id ORDER BY MAX(created_at) DESC LIMIT 5000`)
	if err != nil {
		return nil, err
	}
	type cand struct {
		id int64
		at time.Time
	}
	var cands []cand
	for rows.Next() {
		var x cand
		var at any
		if err := rows.Scan(&x.id, &at); err != nil {
			_ = rows.Close()
			return nil, err
		}
		x.at = sqlTime(at)
		cands = append(cands, x)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []*SharedItem{}
	for _, x := range cands {
		owner, err := s.TreeOwner(ctx, x.id)
		if err != nil {
			return nil, err
		}
		if owner != c.UserID || owner == 0 {
			continue
		}
		f, err := s.FileByID(ctx, x.id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		entries, err := s.ShareEntries(ctx, x.id)
		if err != nil {
			return nil, err
		}
		out = append(out, &SharedItem{File: f, SharedAt: x.at, Entries: entries})
	}
	return out, nil
}

// DirectoryUser is a user as the share picker shows them.
type DirectoryUser struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
}

// DirectoryRole is a role as the share picker shows it.
type DirectoryRole struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Directory finds users whose email contains q (at most 20, excluding
// exclude) and every role, for picking whom to share with.
func (s *Store) Directory(ctx context.Context, q string, exclude int64) ([]DirectoryUser, []DirectoryRole, error) {
	users := []DirectoryUser{}
	roles := []DirectoryRole{}
	q = strings.TrimSpace(q)
	if q != "" {
		rows, err := s.db.QueryContext(ctx,
			`SELECT id, email FROM users WHERE id <> ? AND email LIKE ? ESCAPE '\'
			 ORDER BY email COLLATE NOCASE LIMIT 20`, exclude, "%"+escapeLike(q)+"%")
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var u DirectoryUser
			if err := rows.Scan(&u.ID, &u.Email); err != nil {
				_ = rows.Close()
				return nil, nil, err
			}
			users = append(users, u)
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, name FROM roles ORDER BY name COLLATE NOCASE`)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var r DirectoryRole
		if err := rows.Scan(&r.ID, &r.Name); err != nil {
			return nil, nil, err
		}
		roles = append(roles, r)
	}
	return users, roles, rows.Err()
}

// OwnerEmails returns the email of each user id given (for the owner column
// files.all users see).
func (s *Store) OwnerEmails(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	marks := make([]string, len(ids))
	for i, id := range ids {
		args[i], marks[i] = id, "?"
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, email FROM users WHERE id IN (`+strings.Join(marks, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var email string
		if err := rows.Scan(&id, &email); err != nil {
			return nil, err
		}
		out[id] = email
	}
	return out, rows.Err()
}

// Upload visibility defaults (settings.default_upload_visibility).
const (
	VisibilityPrivate  = "private"
	VisibilityEveryone = "everyone"
	VisibilityCustom   = "custom"
)

// migrateUploadVisibility (schema v4) adds the instance's default visibility
// for items created at a user's root.
func migrateUploadVisibility(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx,
		`ALTER TABLE settings ADD COLUMN default_upload_visibility TEXT NOT NULL DEFAULT 'private'
		 CHECK (default_upload_visibility IN ('private', 'everyone'))`)
	return err
}

// ValidateShares checks additions before anything is created (e.g. before an
// upload streams to a provider), normalizing them in place.
func (s *Store) ValidateShares(ctx context.Context, add []ShareChange) error {
	for i := range add {
		if err := s.validate(ctx, s.db, &add[i], true, false); err != nil {
			return err
		}
	}
	return nil
}

// sqlTime reads a timestamp from an aggregate (MAX(created_at)): the driver
// converts declared TIMESTAMP columns to time.Time, but an aggregate's
// result has no declared type and can arrive as text.
func sqlTime(v any) time.Time {
	switch t := v.(type) {
	case time.Time:
		return t
	case []byte:
		return sqlTime(string(t))
	case string:
		for _, layout := range []string{"2006-01-02 15:04:05", time.RFC3339Nano, "2006-01-02 15:04:05.999999999-07:00"} {
			if p, err := time.Parse(layout, t); err == nil {
				return p
			}
		}
	}
	return time.Time{}
}
