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
//  2. the owner of the item's top-level folder (or of the item itself, at the
//     root) has full access to everything in that tree, including what
//     others add to it. Creating something inside someone else's folder
//     doesn't make it yours: it belongs to that tree's owner;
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
	AccessFull // the tree's owner or files.all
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

// String names a level as the API reports it.
func (l AccessLevel) String() string {
	switch l {
	case AccessView:
		return "view"
	case AccessEdit:
		return "edit"
	case AccessFull:
		return "full"
	}
	return "none"
}

// Caller is who is asking, as far as file access is concerned.
type Caller struct {
	UserID int64
	RoleID int64 // 0 when the user has no role
	// All is true when the caller's effective privileges include files.all
	// (for an API key, both the key and its user must have it).
	All bool
}

// ancestorsCTE lists an item and every folder above it, as anc(id, parent_id,
// user_id, origin). UNION (not UNION ALL) makes the walk stop if the parent
// links ever form a cycle (a rescan racing with moves in the provider could
// create one), so a bad row can't make a query run forever. The single bound
// parameter is the item's id.
const ancestorsCTE = `WITH RECURSIVE anc(id, parent_id, user_id, origin) AS (
	SELECT id, parent_id, user_id, origin FROM files WHERE id = ?
	UNION
	SELECT f.id, f.parent_id, f.user_id, f.origin FROM files f JOIN anc ON f.id = anc.parent_id
)`

// matchesCaller is the file_access condition for entries that apply to the
// caller; its parameters are the user id then the role id. Role id 0 means
// "no role" and never matches (the table also forbids such entries).
const matchesCaller = `(a.principal_kind = 'everyone'
	OR (a.principal_kind = 'user' AND a.principal_id = ?)
	OR (a.principal_kind = 'role' AND a.principal_id = ? AND a.principal_id <> 0))`

// Access returns the caller's access to a file. A missing file is
// ErrNotFound; an existing file the caller can't reach is AccessNone (the
// API reports both as 404).
func (s *Store) Access(ctx context.Context, c Caller, fileID int64) (AccessLevel, error) {
	var exists, owned bool
	var best sql.NullInt64
	err := s.db.QueryRowContext(ctx, ancestorsCTE+`
		SELECT
			EXISTS (SELECT 1 FROM anc WHERE id = ?),
			EXISTS (SELECT 1 FROM anc WHERE parent_id IS NULL AND origin = 'managed' AND user_id = ?),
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

// Unshare removes one access entry (principalID 0 for everyone).
func (s *Store) Unshare(ctx context.Context, fileID int64, kind string, principalID int64) error {
	if kind == PrincipalEveryone {
		principalID = 0
	}
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM file_access WHERE file_id = ? AND principal_kind = ? AND principal_id = ?`,
		fileID, kind, principalID)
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

// Search limits for callers without files.all: name matches are checked
// against Access newest first, in batches, until limit results are found or
// searchScanCap candidates have been checked. A search therefore never
// walks a whole tree, and its cost is bounded however much is shared.
const (
	searchBatch   = 200
	searchScanCap = 5000
)

// SearchVisibleFiles is SearchFiles limited to what the caller can reach.
func (s *Store) SearchVisibleFiles(ctx context.Context, c Caller, query string, limit int) ([]*File, error) {
	if c.All {
		return s.SearchFiles(ctx, query, limit)
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	var out []*File
	for offset := 0; offset < searchScanCap && len(out) < limit; offset += searchBatch {
		rows, err := s.db.QueryContext(ctx,
			`SELECT `+fileCols+` FROM files
			 WHERE is_dir = 0 AND name LIKE ? ESCAPE '\'
			 ORDER BY updated_at DESC, id DESC LIMIT ? OFFSET ?`,
			"%"+escapeLike(query)+"%", searchBatch, offset)
		if err != nil {
			return nil, err
		}
		batch, err := collectFiles(rows)
		if err != nil {
			return nil, err
		}
		for _, f := range batch {
			level, err := s.Access(ctx, c, f.ID)
			if err == ErrNotFound {
				continue // deleted meanwhile
			}
			if err != nil {
				return nil, err
			}
			if level >= AccessView {
				out = append(out, f)
				if len(out) == limit {
					break
				}
			}
		}
		if len(batch) < searchBatch {
			break
		}
	}
	return out, nil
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
//
// The cleanup triggers live on users and roles: a future migration that
// rebuilds either table must recreate them.
func migrateFileAccess(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		// principal_id is 0 for 'everyone' and only for it (not NULL), so
		// the UNIQUE constraint also covers everyone-entries (SQLite treats
		// NULLs as distinct) and no user or role entry can use id 0.
		`CREATE TABLE file_access (
			file_id        INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
			principal_kind TEXT    NOT NULL CHECK (principal_kind IN ('user', 'role', 'everyone')),
			principal_id   INTEGER NOT NULL DEFAULT 0,
			permission     TEXT    NOT NULL CHECK (permission IN ('view', 'edit')),
			created_by     INTEGER REFERENCES users(id) ON DELETE SET NULL,
			created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			UNIQUE (file_id, principal_kind, principal_id),
			CHECK ((principal_kind = 'everyone') = (principal_id = 0))
		)`,
		`CREATE INDEX idx_file_access_principal ON file_access(principal_kind, principal_id)`,
		// Homes list the root items a user owns.
		`CREATE INDEX idx_files_root_owner ON files(user_id) WHERE parent_id IS NULL`,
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
