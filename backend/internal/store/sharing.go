package store

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"strings"
	"time"
)

// Sharing (v1.3.0, UD-013): the entries of one item, changing them, the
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

// MaxShareChanges caps the additions and removals in one request.
const MaxShareChanges = 100

// shareEntrySelect reads entries with their principal's name.
const shareEntrySelect = `SELECT a.file_id, a.principal_kind, a.principal_id,
	CASE a.principal_kind
		WHEN 'user' THEN COALESCE((SELECT email FROM users WHERE id = a.principal_id), '')
		WHEN 'role' THEN COALESCE((SELECT name FROM roles WHERE id = a.principal_id), '')
		ELSE 'Everyone' END,
	a.permission, strftime('%Y-%m-%dT%H:%M:%SZ', a.created_at)
	FROM file_access a`

// shareEntries lists the entries of the given files (not inherited ones),
// by file id.
func (s *Store) shareEntries(ctx context.Context, fileIDs []int64) (map[int64][]ShareEntry, error) {
	out := map[int64][]ShareEntry{}
	if len(fileIDs) == 0 {
		return out, nil
	}
	marks, args := inList(fileIDs)
	rows, err := s.db.QueryContext(ctx, shareEntrySelect+`
		WHERE a.file_id IN (`+marks+`)
		ORDER BY a.file_id, CASE a.principal_kind WHEN 'everyone' THEN 0 WHEN 'role' THEN 1 ELSE 2 END, 4`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var e ShareEntry
		var at string
		if err := rows.Scan(&id, &e.PrincipalKind, &e.PrincipalID, &e.Name, &e.Permission, &at); err != nil {
			return nil, err
		}
		e.CreatedAt = parseUTC(at)
		out[id] = append(out[id], e)
	}
	return out, rows.Err()
}

// ShareEntries lists one file's own entries (not inherited ones).
func (s *Store) ShareEntries(ctx context.Context, fileID int64) ([]ShareEntry, error) {
	m, err := s.shareEntries(ctx, []int64{fileID})
	if err != nil {
		return nil, err
	}
	if m[fileID] == nil {
		return []ShareEntry{}, nil
	}
	return m[fileID], nil
}

// ShareChange names one entry to add or remove.
type ShareChange struct {
	PrincipalKind string `json:"principal_kind"`
	PrincipalID   int64  `json:"principal_id"`
	Permission    string `json:"permission,omitempty"` // for additions; default view
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// validate normalizes a change and checks its principal exists.
func validate(ctx context.Context, q queryer, c *ShareChange, adding bool) error {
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
	return nil
}

// ValidateShares checks additions before anything is created (e.g. before an
// upload streams to a provider), normalizing them in place.
func (s *Store) ValidateShares(ctx context.Context, add []ShareChange) error {
	if len(add) > MaxShareChanges {
		return ErrInvalidShare
	}
	for i := range add {
		if err := validate(ctx, s.db, &add[i], true); err != nil {
			return err
		}
	}
	return nil
}

// ChangeShares applies additions and removals to several files at once, in
// one transaction. With replace, each file ends up with exactly the given
// additions (entries not listed are removed; unchanged ones keep their date).
// Changes are validated once, up front; any invalid change, or edit on
// discovered (read-only) content, fails the whole call with ErrInvalidShare.
func (s *Store) ChangeShares(ctx context.Context, fileIDs []int64, add, remove []ShareChange, replace bool, by int64) error {
	if len(add) > MaxShareChanges || len(remove) > MaxShareChanges {
		return ErrInvalidShare
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	hasEdit := false
	for i := range add {
		if err := validate(ctx, tx, &add[i], true); err != nil {
			return err
		}
		hasEdit = hasEdit || add[i].Permission == PermissionEdit
	}
	for i := range remove {
		if err := validate(ctx, tx, &remove[i], false); err != nil {
			return err
		}
	}
	var byArg any
	if by > 0 {
		byArg = by
	}
	for _, id := range fileIDs {
		var origin string
		if err := tx.QueryRowContext(ctx, `SELECT origin FROM files WHERE id = ? AND trash_id IS NULL`, id).Scan(&origin); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if hasEdit && origin == OriginDiscovered {
			return ErrInvalidShare // indexed content is read-only: view shares only
		}
		rm := remove
		if replace {
			keep := map[[2]any]bool{}
			for _, c := range add {
				keep[[2]any{c.PrincipalKind, c.PrincipalID}] = true
			}
			existing, err := tx.QueryContext(ctx, `SELECT principal_kind, principal_id FROM file_access WHERE file_id = ?`, id)
			if err != nil {
				return err
			}
			var drop []ShareChange
			for existing.Next() {
				var c ShareChange
				if err := existing.Scan(&c.PrincipalKind, &c.PrincipalID); err != nil {
					_ = existing.Close()
					return err
				}
				if !keep[[2]any{c.PrincipalKind, c.PrincipalID}] {
					drop = append(drop, c)
				}
			}
			_ = existing.Close()
			rm = append(drop, remove...)
		}
		for _, c := range rm {
			if _, err := tx.ExecContext(ctx,
				`DELETE FROM file_access WHERE file_id = ? AND principal_kind = ? AND principal_id = ?`,
				id, c.PrincipalKind, c.PrincipalID); err != nil {
				return err
			}
		}
		for _, c := range add {
			// A changed permission is a new grant: who and when follow it.
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO file_access (file_id, principal_kind, principal_id, permission, created_by)
				 VALUES (?, ?, ?, ?, ?)
				 ON CONFLICT (file_id, principal_kind, principal_id) DO UPDATE SET
				   created_by = CASE WHEN permission <> excluded.permission THEN excluded.created_by ELSE created_by END,
				   created_at = CASE WHEN permission <> excluded.permission THEN CURRENT_TIMESTAMP ELSE created_at END,
				   permission = excluded.permission`,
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
	return treeOwner(ctx, s.db, fileID)
}

func treeOwner(ctx context.Context, q queryer, fileID int64) (int64, error) {
	var owner sql.NullInt64
	err := q.QueryRowContext(ctx, ancestorsCTE+`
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
	Permission string       `json:"permission,omitempty"` // the caller's (Shared with me)
	SharedBy   string       `json:"shared_by,omitempty"`  // who made the newest share (Shared with me)
	SharedAt   time.Time    `json:"shared_at"`
	Entries    []ShareEntry `json:"entries,omitempty"` // Shared by me
}

// matchingEntriesCTE: up(cand, id, parent_id, user_id, origin, depth) walks
// from every item with an entry matching the caller up to its top-level
// folder (depth capped, so a parent cycle can't loop), and hits(...) are the
// matching entries on each item or a folder above it. Parameters: user id,
// role id (for cand), then user id, role id (for hits).
const matchingEntriesCTE = `WITH RECURSIVE
	cand(id) AS (SELECT DISTINCT a.file_id FROM file_access a WHERE ` + matchesCaller + `),
	up(cand, id, parent_id, user_id, origin, depth) AS (
		SELECT f.id, f.id, f.parent_id, f.user_id, f.origin, 0 FROM files f JOIN cand ON f.id = cand.id WHERE f.trash_id IS NULL
		UNION ALL
		SELECT up.cand, f.id, f.parent_id, f.user_id, f.origin, up.depth + 1
		  FROM files f JOIN up ON f.id = up.parent_id WHERE up.depth < 256
	),
	hits(cand, depth, perm, created_at, created_by) AS (
		SELECT up.cand, up.depth, CASE a.permission WHEN 'edit' THEN 2 ELSE 1 END, a.created_at, a.created_by
		  FROM up JOIN file_access a ON a.file_id = up.id WHERE ` + matchesCaller + `
	),
	owned(cand) AS (SELECT cand FROM up WHERE parent_id IS NULL AND origin = 'managed' AND user_id = ?)`

// SharedWithMe lists the top-most items shared with the caller, newest
// share first: items with an entry matching them and none on a folder above
// (a shared folder appears once, not each thing inside it), outside the
// caller's own trees. files.all doesn't count: this is about shares. Each
// row carries the caller's permission (shares above included), who made the
// newest share on it, and when. One query, paged.
func (s *Store) SharedWithMe(ctx context.Context, c Caller, limit, offset int) ([]*SharedItem, error) {
	rows, err := s.db.QueryContext(ctx, matchingEntriesCTE+`
		SELECT cand, MAX(perm), strftime('%Y-%m-%dT%H:%M:%SZ', MAX(CASE WHEN depth = 0 THEN created_at END))
		  FROM hits
		 WHERE cand NOT IN (SELECT cand FROM owned)
		 GROUP BY cand
		HAVING MAX(depth) = 0
		 ORDER BY MAX(CASE WHEN depth = 0 THEN created_at END) DESC, cand DESC
		 LIMIT ? OFFSET ?`,
		c.UserID, c.RoleID, c.UserID, c.RoleID, c.UserID, limit, offset)
	if err != nil {
		return nil, err
	}
	type row struct {
		id   int64
		perm int
		at   string
	}
	var page []row
	for rows.Next() {
		var x row
		if err := rows.Scan(&x.id, &x.perm, &x.at); err != nil {
			_ = rows.Close()
			return nil, err
		}
		page = append(page, x)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(page) == 0 {
		return []*SharedItem{}, nil
	}

	ids := make([]int64, len(page))
	for i, x := range page {
		ids[i] = x.id
	}
	files, err := s.filesByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	sharers, err := s.newestSharers(ctx, c, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*SharedItem, 0, len(page))
	for _, x := range page {
		f := files[x.id]
		if f == nil {
			continue
		}
		// Top-most: the caller can't open the folder above, so don't hand
		// out its id.
		f.ParentID = nil
		perm := PermissionView
		if x.perm >= 2 {
			perm = PermissionEdit
		}
		out = append(out, &SharedItem{File: f, Permission: perm, SharedBy: sharers[x.id], SharedAt: parseUTC(x.at)})
	}
	return out, nil
}

// newestSharers returns, per file, the email of whoever made the newest
// entry on it that matches the caller.
func (s *Store) newestSharers(ctx context.Context, c Caller, ids []int64) (map[int64]string, error) {
	marks, args := inList(ids)
	args = append(args, c.UserID, c.RoleID)
	rows, err := s.db.QueryContext(ctx,
		`SELECT a.file_id, COALESCE(u.email, '') FROM file_access a LEFT JOIN users u ON u.id = a.created_by
		  WHERE a.file_id IN (`+marks+`) AND `+matchesCaller+`
		  ORDER BY a.file_id, a.created_at DESC, a.rowid DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]string{}
	for rows.Next() {
		var id int64
		var email string
		if err := rows.Scan(&id, &email); err != nil {
			return nil, err
		}
		if _, seen := out[id]; !seen {
			out[id] = email
		}
	}
	return out, rows.Err()
}

// SharedByMe lists the items in the caller's own trees that have entries,
// with those entries, newest share first. It walks down from the caller's
// top-level items, so its cost follows the caller's own tree, not the
// whole instance. Paged.
func (s *Store) SharedByMe(ctx context.Context, c Caller, limit, offset int) ([]*SharedItem, error) {
	rows, err := s.db.QueryContext(ctx,
		`WITH RECURSIVE mine(id, depth) AS (
			SELECT id, 0 FROM files WHERE parent_id IS NULL AND trash_id IS NULL AND origin = 'managed' AND user_id = ?
			UNION ALL
			SELECT f.id, mine.depth + 1 FROM files f JOIN mine ON f.parent_id = mine.id WHERE mine.depth < 256
		)
		SELECT a.file_id, strftime('%Y-%m-%dT%H:%M:%SZ', MAX(a.created_at))
		  FROM file_access a JOIN mine ON mine.id = a.file_id
		 GROUP BY a.file_id
		 ORDER BY MAX(a.created_at) DESC, a.file_id DESC
		 LIMIT ? OFFSET ?`, c.UserID, limit, offset)
	if err != nil {
		return nil, err
	}
	var ids []int64
	at := map[int64]string{}
	for rows.Next() {
		var id int64
		var t string
		if err := rows.Scan(&id, &t); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
		at[id] = t
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []*SharedItem{}, nil
	}
	files, err := s.filesByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	entries, err := s.shareEntries(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := make([]*SharedItem, 0, len(ids))
	for _, id := range ids {
		if f := files[id]; f != nil {
			out = append(out, &SharedItem{File: f, SharedAt: parseUTC(at[id]), Entries: entries[id]})
		}
	}
	return out, nil
}

func (s *Store) filesByID(ctx context.Context, ids []int64) (map[int64]*File, error) {
	marks, args := inList(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT `+fileCols+` FROM files WHERE trash_id IS NULL AND id IN (`+marks+`)`, args...)
	if err != nil {
		return nil, err
	}
	list, err := collectFiles(rows)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]*File, len(list))
	for _, f := range list {
		out[f.ID] = f
	}
	return out, nil
}

func inList(ids []int64) (string, []any) {
	args := make([]any, len(ids))
	marks := make([]string, len(ids))
	for i, id := range ids {
		args[i], marks[i] = id, "?"
	}
	return strings.Join(marks, ","), args
}

// parseUTC reads a strftime('%Y-%m-%dT%H:%M:%SZ') value.
func parseUTC(v string) time.Time {
	if v == "" {
		return time.Time{}
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		log.Printf("sharing: unreadable timestamp %q: %v", v, err)
	}
	return t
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

// DirectoryMinQuery is the shortest search the user directory answers, and
// DirectoryLimit the most users one search returns: enough for a picker,
// not a way to list everyone.
const (
	DirectoryMinQuery = 2
	DirectoryLimit    = 10
)

// Directory finds users whose email contains q (excluding exclude) and lists
// every role, for picking whom to share with. Shorter queries return no
// users.
func (s *Store) Directory(ctx context.Context, q string, exclude int64) ([]DirectoryUser, []DirectoryRole, error) {
	users := []DirectoryUser{}
	roles := []DirectoryRole{}
	q = strings.TrimSpace(q)
	if len([]rune(q)) >= DirectoryMinQuery {
		rows, err := s.db.QueryContext(ctx,
			`SELECT id, email FROM users WHERE id <> ? AND email LIKE ? ESCAPE '\'
			 ORDER BY email COLLATE NOCASE LIMIT ?`, exclude, "%"+escapeLike(q)+"%", DirectoryLimit)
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
	marks, args := inList(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT id, email FROM users WHERE id IN (`+marks+`)`, args...)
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

// Upload visibility choices (settings.default_upload_visibility takes the
// first two).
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

// UpdateSettingsFields changes only the given fields, in one statement, so
// two admins saving different fields don't overwrite each other.
func (s *Store) UpdateSettingsFields(ctx context.Context, fillThreshold *int, defaultVisibility *string, trashDays *int) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE settings SET
		   fill_threshold_pct = COALESCE(?, fill_threshold_pct),
		   default_upload_visibility = COALESCE(?, default_upload_visibility),
		   trash_retention_days = COALESCE(?, trash_retention_days)
		 WHERE id = 1`, fillThreshold, defaultVisibility, trashDays)
	return err
}

// EntrySummary is what a listing needs to know about one file's own entries.
type EntrySummary struct {
	Shared bool        // the file has entries of its own
	Level  AccessLevel // the most its own entries give the caller
}

// EntrySummaries reads the own entries of many files at once (files without
// entries are absent).
func (s *Store) EntrySummaries(ctx context.Context, c Caller, fileIDs []int64) (map[int64]EntrySummary, error) {
	out := map[int64]EntrySummary{}
	const batch = 500 // well under SQLite's bound-parameter limit
	for start := 0; start < len(fileIDs); start += batch {
		marks, ids := inList(fileIDs[start:min(start+batch, len(fileIDs))])
		args := append([]any{c.UserID, c.RoleID}, ids...)
		rows, err := s.db.QueryContext(ctx,
			`SELECT a.file_id, MAX(CASE WHEN NOT `+matchesCaller+` THEN 0 WHEN a.permission = 'edit' THEN 2 ELSE 1 END)
			   FROM file_access a WHERE a.file_id IN (`+marks+`) GROUP BY a.file_id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var level int
			if err := rows.Scan(&id, &level); err != nil {
				_ = rows.Close()
				return nil, err
			}
			out[id] = EntrySummary{Shared: true, Level: AccessLevel(level)}
		}
		err = rows.Err()
		_ = rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// HasShares reports whether an item or any folder above it has entries: if
// so, everything inside it is shared too.
func (s *Store) HasShares(ctx context.Context, fileID int64) (bool, error) {
	var shared bool
	err := s.db.QueryRowContext(ctx, ancestorsCTE+`
		SELECT EXISTS (SELECT 1 FROM file_access a JOIN anc ON a.file_id = anc.id)`, fileID).Scan(&shared)
	return shared, err
}

// InheritedShare is an entry on a folder above an item, which also applies
// to the item.
type InheritedShare struct {
	ShareEntry
	FolderID   int64  `json:"folder_id"`
	FolderName string `json:"folder_name"`
}

// InheritedShares lists the entries on the folders above a file.
func (s *Store) InheritedShares(ctx context.Context, fileID int64) ([]InheritedShare, error) {
	rows, err := s.db.QueryContext(ctx, ancestorsCTE+` SELECT id FROM anc WHERE id <> ?`, fileID, fileID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return nil, err
	}
	out := []InheritedShare{}
	if len(ids) == 0 {
		return out, nil
	}
	entries, err := s.shareEntries(ctx, ids)
	if err != nil {
		return nil, err
	}
	folders, err := s.filesByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	for _, id := range ids { // nearest folder first
		for _, e := range entries[id] {
			if f := folders[id]; f != nil {
				out = append(out, InheritedShare{ShareEntry: e, FolderID: id, FolderName: f.Name})
			}
		}
	}
	return out, nil
}
