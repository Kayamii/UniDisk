package store

import (
	"context"
	"database/sql"
)

// Access model (v1.3.0).
//
// Who can reach a file is decided here and nowhere else:
//
//  1. callers with the files.all privilege reach everything (full);
//  2. the owner of a managed item, or of any folder above it, has full
//     access (an item someone uploads into my folder stays mine to manage);
//  3. otherwise the highest permission among file_access entries on the item
//     or any folder above it that match the caller: the user, the user's
//     role, or everyone ("view" or "edit");
//  4. otherwise none. The API answers 404, so private items' existence isn't
//     revealed.
//
// Discovered (indexed) items have no owner: only files.all callers and
// shares reach them.

// AccessLevel is a caller's effective access to one item.
type AccessLevel int

const (
	AccessNone AccessLevel = iota
	AccessView
	AccessEdit
	AccessFull // owner (or an ancestor's owner) or files.all
)

// Share permissions stored in file_access.
const (
	PermissionView = "view"
	PermissionEdit = "edit"
)

// Principal kinds stored in file_access.
const (
	PrincipalUser     = "user"
	PrincipalRole     = "role"
	PrincipalEveryone = "everyone"
)

// Caller is who is asking, as far as file access is concerned.
type Caller struct {
	UserID int64
	RoleID int64 // 0 when the user has no role
	// All is true when the caller's effective privileges include files.all
	// (for an API key, both the key and its user must have it).
	All bool
}

// ancestorsCTE lists an item and every folder above it, as anc(id, parent_id,
// user_id, origin). The single bound parameter is the item's id.
const ancestorsCTE = `WITH RECURSIVE anc(id, parent_id, user_id, origin) AS (
	SELECT id, parent_id, user_id, origin FROM files WHERE id = ?
	UNION ALL
	SELECT f.id, f.parent_id, f.user_id, f.origin FROM files f JOIN anc ON f.id = anc.parent_id
)`

// matchesCaller is the file_access condition for entries that apply to the
// caller; its parameters are the user id then the role id.
const matchesCaller = `(a.principal_kind = 'everyone'
	OR (a.principal_kind = 'user' AND a.principal_id = ?)
	OR (a.principal_kind = 'role' AND a.principal_id = ?))`

// Access returns the caller's access to a file. A missing file is
// ErrNotFound; an existing file the caller can't reach is AccessNone (the
// API reports both as 404).
func (s *Store) Access(ctx context.Context, c Caller, fileID int64) (AccessLevel, error) {
	var exists, owned bool
	var best sql.NullInt64
	err := s.db.QueryRowContext(ctx, ancestorsCTE+`
		SELECT
			EXISTS (SELECT 1 FROM anc WHERE id = ?),
			EXISTS (SELECT 1 FROM anc WHERE origin = 'managed' AND user_id = ?),
			(SELECT MAX(CASE a.permission WHEN 'edit' THEN 2 ELSE 1 END)
			   FROM file_access a JOIN anc ON a.file_id = anc.id
			  WHERE `+matchesCaller+`)`,
		fileID, fileID, c.UserID, c.UserID, c.RoleID).Scan(&exists, &owned, &best)
	if err != nil {
		return AccessNone, err
	}
	switch {
	case !exists:
		return AccessNone, ErrNotFound
	case c.All, owned:
		return AccessFull, nil
	case best.Valid && best.Int64 >= 2:
		return AccessEdit, nil
	case best.Valid:
		return AccessView, nil
	}
	return AccessNone, nil
}

// Share gives a principal access to a file and everything under it, or
// changes the permission of an existing entry. principalID is a user or role
// id, and 0 for everyone.
func (s *Store) Share(ctx context.Context, fileID int64, kind string, principalID int64, permission string, createdBy int64) error {
	if kind == PrincipalEveryone {
		principalID = 0
	}
	var by any
	if createdBy > 0 {
		by = createdBy
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO file_access (file_id, principal_kind, principal_id, permission, created_by)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT (file_id, principal_kind, principal_id) DO UPDATE SET permission = excluded.permission`,
		fileID, kind, principalID, permission, by)
	return err
}

// ListRootOwnedBy returns the root items a user owns: a non-files.all user's
// home. Paging as in ListChildren.
func (s *Store) ListRootOwnedBy(ctx context.Context, userID int64, limit, offset int) ([]*File, error) {
	if limit <= 0 {
		limit, offset = -1, 0
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+fileCols+` FROM files
		 WHERE parent_id IS NULL AND origin = 'managed' AND user_id = ?
		 ORDER BY is_dir DESC, name COLLATE NOCASE ASC, id ASC LIMIT ? OFFSET ?`,
		userID, limit, offset)
	if err != nil {
		return nil, err
	}
	return collectFiles(rows)
}

// SearchVisibleFiles is SearchFiles limited to what the caller can reach:
// items under something the caller owns or that is shared with them.
func (s *Store) SearchVisibleFiles(ctx context.Context, c Caller, query string, limit int) ([]*File, error) {
	if c.All {
		return s.SearchFiles(ctx, query, limit)
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	// granted: the tops the caller reaches (owned managed items and items
	// with a matching entry); visible: everything below them.
	rows, err := s.db.QueryContext(ctx,
		`WITH RECURSIVE granted(id) AS (
			SELECT id FROM files WHERE origin = 'managed' AND user_id = ?
			UNION
			SELECT a.file_id FROM file_access a WHERE `+matchesCaller+`
		), visible(id) AS (
			SELECT id FROM granted
			UNION
			SELECT f.id FROM files f JOIN visible v ON f.parent_id = v.id
		)
		SELECT `+fileCols+` FROM files
		 WHERE is_dir = 0 AND name LIKE ? ESCAPE '\'
		   AND id IN (SELECT id FROM visible)
		 ORDER BY updated_at DESC LIMIT ?`,
		c.UserID, c.UserID, c.RoleID, "%"+escapeLike(query)+"%", limit)
	if err != nil {
		return nil, err
	}
	return collectFiles(rows)
}

func collectFiles(rows *sql.Rows) ([]*File, error) {
	defer func() { _ = rows.Close() }()
	var out []*File
	for rows.Next() {
		f, err := scanFileRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

func scanFileRow(rows *sql.Rows) (*File, error) {
	var f File
	if err := rows.Scan(f.scanDest()...); err != nil {
		return nil, err
	}
	return &f, nil
}

// migrateFileAccess (schema v3) adds sharing. Existing top-level items get an
// "everyone: view" entry (decision D-7, option A), so after the upgrade every
// user still sees what they saw before; only changing other people's files
// now needs ownership or an edit share. New uploads are private.
func migrateFileAccess(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		// principal_id is 0 for 'everyone' (not NULL) so the UNIQUE
		// constraint also covers it: SQLite treats NULLs as distinct.
		`CREATE TABLE file_access (
			file_id        INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
			principal_kind TEXT    NOT NULL CHECK (principal_kind IN ('user', 'role', 'everyone')),
			principal_id   INTEGER NOT NULL DEFAULT 0,
			permission     TEXT    NOT NULL CHECK (permission IN ('view', 'edit')),
			created_by     INTEGER REFERENCES users(id) ON DELETE SET NULL,
			created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE (file_id, principal_kind, principal_id)
		)`,
		`CREATE INDEX idx_file_access_principal ON file_access(principal_kind, principal_id)`,
		// principal_id points at users or roles depending on the kind, so
		// there's no foreign key; these keep entries from outliving them.
		`CREATE TRIGGER file_access_user_deleted AFTER DELETE ON users BEGIN
			DELETE FROM file_access WHERE principal_kind = 'user' AND principal_id = OLD.id;
		END`,
		`CREATE TRIGGER file_access_role_deleted AFTER DELETE ON roles BEGIN
			DELETE FROM file_access WHERE principal_kind = 'role' AND principal_id = OLD.id;
		END`,
		`INSERT INTO file_access (file_id, principal_kind, principal_id, permission)
		 SELECT id, 'everyone', 0, 'view' FROM files WHERE parent_id IS NULL`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}
