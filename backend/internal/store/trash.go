package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"strings"
	"time"
	"unicode/utf8"
)

// The recycle bin (v1.6.0, UD-040), for files uploaded through UniDisk.
//
// An item in the bin keeps its rows, and with them its id, shares, public
// links and favorites. Its row and all rows below it carry the item's id in
// files.trash_id, and nothing but this file and the deletion of its bytes may
// look at such rows: every other query on files needs "trash_id IS NULL". The
// item itself is taken out of its folder, which is remembered in the trash
// table, so that deleting the folder doesn't take the item along.

// DefaultTrashDays is how long deleted items are kept unless an admin
// changes it, and MaxTrashDays the most they can choose.
const (
	DefaultTrashDays = 30
	MaxTrashDays     = 3650
)

// ErrTrashOff is returned when deleted items aren't kept.
var ErrTrashOff = errors.New("the recycle bin is turned off")

func migrateTrash(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		`CREATE TABLE trash (
			file_id    INTEGER PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
			owner_id   INTEGER NOT NULL REFERENCES users(id), -- as DeleteUser hands it over
			parent_id  INTEGER REFERENCES files(id) ON DELETE SET NULL, -- the folder it was in
			deleted_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
			deleted_at INTEGER NOT NULL, -- Unix time in seconds, like expires_at
			expires_at INTEGER NOT NULL
		)`,
		`CREATE INDEX idx_trash_owner ON trash(owner_id)`,
		`CREATE INDEX idx_trash_deleted_by ON trash(deleted_by)`,
		`CREATE INDEX idx_trash_parent ON trash(parent_id)`,
		`CREATE INDEX idx_trash_expires ON trash(expires_at)`,
		`ALTER TABLE files ADD COLUMN trash_id INTEGER`, // NULL: not in the bin
		`CREATE INDEX idx_files_trash ON files(trash_id, is_dir, size_bytes) WHERE trash_id IS NOT NULL`,
		// Without what's in the bin. SQLite refuses to run a query that must
		// use this index but doesn't leave that out itself. trash_id is in it
		// so that the table needn't be read.
		`DROP INDEX idx_files_search`,
		`CREATE INDEX idx_files_search ON files(` + modifiedExpr + `, id, name, is_dir, size_bytes,
			account_id, origin, mime_type, trash_id) WHERE trash_id IS NULL`,
		fmt.Sprintf(`ALTER TABLE settings ADD COLUMN trash_retention_days INTEGER NOT NULL DEFAULT %d
			CHECK (trash_retention_days BETWEEN 0 AND %d)`, DefaultTrashDays, MaxTrashDays),
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// TrashFile puts an item and everything in it into the bin, or returns
// ErrTrashOff. When it will be deleted for good is decided now, so that a
// later change of the setting can't take away time someone counts on.
// deleting says whether an item is being deleted for good.
func (s *Store) TrashFile(ctx context.Context, id, by int64, now time.Time, deleting func(id int64) bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var days int
	if err := tx.QueryRowContext(ctx, `SELECT trash_retention_days FROM settings WHERE id = 1`).Scan(&days); err != nil {
		return err
	}
	if days == 0 {
		return ErrTrashOff
	}
	var origin string
	var parent sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT origin, parent_id FROM files WHERE id = ? AND trash_id IS NULL`, id).Scan(&origin, &parent)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if origin != OriginManaged {
		return ErrReadOnlyItem
	}
	chain, err := ancestorIDs(ctx, tx, id)
	if err != nil {
		return err
	}
	for _, a := range chain {
		if deleting(a) {
			return ErrBeingDeleted
		}
	}
	owner, err := treeOwner(ctx, tx, id)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO trash (file_id, owner_id, parent_id, deleted_by, deleted_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		id, owner, parent, by, now.Unix(), now.AddDate(0, 0, days).Unix()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`WITH RECURSIVE tree(id) AS (
			VALUES(?)
			UNION
			SELECT f.id FROM files f JOIN tree ON f.parent_id = tree.id
		) UPDATE files SET trash_id = ? WHERE id IN (SELECT id FROM tree)`, id, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE files SET parent_id = NULL WHERE id = ?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// TrashItem is an item in the bin, with what's in it.
type TrashItem struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	IsDir     bool      `json:"is_dir"`
	MimeType  string    `json:"mime_type"`
	Files     int64     `json:"files"`      // in a folder, at any depth; 1 for a file
	SizeBytes int64     `json:"size_bytes"` // of all of them
	DeletedAt time.Time `json:"deleted_at"`
	ExpiresAt time.Time `json:"expires_at"`
	DeletedBy string    `json:"deleted_by"` // email; empty if that user is gone
	Owner     string    `json:"owner"`      // email; empty unless it's the caller's or they have files.all
	// FolderID is where restoring puts it: the folder it was in, or nil for
	// the owner's top level if that's where it was or the folder is gone.
	FolderID *int64 `json:"folder_id"`
	Folder   string `json:"folder,omitempty"`
	// CanPurge: the caller may delete it for good.
	CanPurge bool `json:"can_purge"`

	ownerID   int64
	deletedBy int64
	parentID  sql.NullInt64
}

// trashSelect is completed with which rows of trash t to read. They're chosen
// first, so that only what's in those is counted.
const trashSelect = `SELECT f.id, f.name, f.is_dir, f.mime_type,
	(SELECT COUNT(*) FROM files x WHERE x.trash_id = f.id AND x.is_dir = 0),
	(SELECT COALESCE(SUM(x.size_bytes), 0) FROM files x WHERE x.trash_id = f.id AND x.is_dir = 0),
	t.deleted_at, t.expires_at, COALESCE(d.email, ''), o.email, t.owner_id, COALESCE(t.deleted_by, 0), t.parent_id
	FROM (SELECT * FROM trash t WHERE %s) t JOIN files f ON f.id = t.file_id JOIN users o ON o.id = t.owner_id
	LEFT JOIN users d ON d.id = t.deleted_by ORDER BY t.deleted_at DESC, t.file_id DESC`

func (t *TrashItem) scan(row interface{ Scan(...any) error }) error {
	var deleted, expires int64
	err := row.Scan(&t.ID, &t.Name, &t.IsDir, &t.MimeType, &t.Files, &t.SizeBytes, &deleted, &expires,
		&t.DeletedBy, &t.Owner, &t.ownerID, &t.deletedBy, &t.parentID)
	t.DeletedAt, t.ExpiresAt = time.Unix(deleted, 0).UTC(), time.Unix(expires, 0).UTC()
	return err
}

// placeTrashed says where restoring an item puts it, and whether the caller
// may see and restore it: its owner and files.all, and whoever deleted it, as
// long as they may still change the folder it goes back to.
//
// It only goes back to its folder while that still belongs to the same owner.
// If someone else has the folder now, restoring would hand them the item.
func placeTrashed(ctx context.Context, q queryer, c Caller, t *TrashItem) (bool, error) {
	t.CanPurge = c.All || t.ownerID == c.UserID
	if t.parentID.Valid {
		var name string
		err := q.QueryRowContext(ctx, `SELECT name FROM files WHERE id = ? AND trash_id IS NULL`, t.parentID.Int64).Scan(&name)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return false, err
		}
		if err == nil {
			owner, err := treeOwner(ctx, q, t.parentID.Int64)
			if err != nil {
				return false, err
			}
			if owner == t.ownerID {
				t.FolderID, t.Folder = &t.parentID.Int64, name
			}
		}
	}
	if t.CanPurge {
		return true, nil
	}
	t.Owner = "" // an edit share doesn't tell whose folder it is
	if t.deletedBy != c.UserID || t.FolderID == nil {
		return false, nil
	}
	level, err := accessTo(ctx, q, c, *t.FolderID)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	return level >= AccessEdit, err
}

// Trash lists the bin, what was deleted last first: the caller's own items
// and what they deleted in other people's folders, or with everyones (only
// for files.all) every user's.
func (s *Store) Trash(ctx context.Context, c Caller, everyones bool, limit, offset int) ([]*TrashItem, error) {
	where, args := `t.owner_id = ? OR t.deleted_by = ?`, []any{c.UserID, c.UserID}
	switch {
	case everyones && c.All:
		where, args = `1`, nil
	case !c.All:
		folders, err := s.trashedFrom(ctx, c)
		if err != nil {
			return nil, err
		}
		// Not left to placeTrashed alone, or pages would come out short.
		for _, f := range folders {
			args = append(args, f.id, f.owner)
		}
		where = `t.owner_id = ? OR (t.deleted_by = ? AND (t.parent_id, t.owner_id) IN (VALUES (0, 0)` +
			strings.Repeat(`, (?, ?)`, len(folders)) + `))`
	}
	if limit <= 0 {
		limit, offset = -1, 0
	}
	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(trashSelect, `(`+where+`) ORDER BY t.deleted_at DESC, t.file_id DESC LIMIT ? OFFSET ?`),
		append(args, limit, offset)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	found := []*TrashItem{}
	for rows.Next() {
		t := &TrashItem{}
		if err := t.scan(rows); err != nil {
			return nil, err
		}
		found = append(found, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close() // the next queries need the connection
	out := found[:0]
	for _, t := range found {
		visible, err := placeTrashed(ctx, s.db, c, t)
		if err != nil {
			return nil, err
		}
		if visible {
			out = append(out, t)
		}
	}
	return out, nil
}

type ownedFolder struct{ id, owner int64 }

// trashedFrom lists the folders of other people that the caller deleted items
// from and may still change.
func (s *Store) trashedFrom(ctx context.Context, c Caller) ([]ownedFolder, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT DISTINCT parent_id FROM trash WHERE deleted_by = ? AND owner_id <> ? AND parent_id IS NOT NULL`, c.UserID, c.UserID)
	if err != nil {
		return nil, err
	}
	folders, err := collectIDs(rows)
	if err != nil {
		return nil, err
	}
	var out []ownedFolder
	for _, id := range folders {
		level, err := s.Access(ctx, c, id)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if level < AccessEdit {
			continue
		}
		owner, err := s.TreeOwner(ctx, id)
		if err != nil {
			return nil, err
		}
		out = append(out, ownedFolder{id, owner})
	}
	return out, nil
}

// TrashItem returns an item in the bin, or ErrNotFound if it isn't there or
// not for the caller to see.
func (s *Store) TrashItem(ctx context.Context, c Caller, id int64) (*TrashItem, error) {
	return trashItem(ctx, s.db, c, id)
}

func trashItem(ctx context.Context, q queryer, c Caller, id int64) (*TrashItem, error) {
	t := &TrashItem{}
	err := t.scan(q.QueryRowContext(ctx, fmt.Sprintf(trashSelect, `t.file_id = ?`), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	visible, err := placeTrashed(ctx, q, c, t)
	if err != nil {
		return nil, err
	}
	if !visible {
		return nil, ErrNotFound
	}
	return t, nil
}

// RestoreFile takes an item out of the bin, back to its folder or the owner's
// top level (see placeTrashed). If the folder has another item of that name by
// now, it gets a new one. The result says where it is and what it's called.
// Nothing goes back into a folder that is being deleted for good (deleting
// says which are): it would be deleted too.
func (s *Store) RestoreFile(ctx context.Context, c Caller, id int64, deleting func(id int64) bool) (*TrashItem, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	t, err := trashItem(ctx, tx, c, id)
	if err != nil {
		return nil, err
	}
	if t.FolderID != nil {
		chain, err := ancestorIDs(ctx, tx, *t.FolderID)
		if err != nil {
			return nil, err
		}
		for _, a := range chain {
			if deleting(a) {
				return nil, ErrBeingDeleted
			}
		}
	}
	name := t.Name
	for n := 1; t.FolderID != nil; n++ { // names may repeat at the top level
		var taken bool
		if err := tx.QueryRowContext(ctx,
			`SELECT EXISTS (SELECT 1 FROM files WHERE parent_id = ? AND name = ?)`, *t.FolderID, t.Name).Scan(&taken); err != nil {
			return nil, err
		}
		if !taken {
			break
		}
		t.Name = restoredName(name, t.IsDir, n)
	}
	if _, err := tx.ExecContext(ctx, `UPDATE files SET trash_id = NULL WHERE trash_id = ?`, id); err != nil {
		return nil, err
	}
	// At the top level, user_id says whose it is.
	if err := keepUploader(ctx, tx, `id = ?`, id); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE files SET parent_id = ?, name = ?, user_id = CASE WHEN ? THEN ? ELSE user_id END WHERE id = ?`,
		t.FolderID, t.Name, t.FolderID == nil, t.ownerID, id); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM trash WHERE file_id = ?`, id); err != nil {
		return nil, err
	}
	return t, tx.Commit()
}

// restoredName is "photo (restored).jpg", then "photo (restored 2).jpg" and
// so on, within the 255 bytes a name may have.
func restoredName(name string, isDir bool, n int) string {
	if n > 1 {
		return markedName(name, isDir, fmt.Sprintf(" (restored %d)", n))
	}
	return markedName(name, isDir, " (restored)")
}

// markedName puts a mark at the end of a name, before a file's extension.
func markedName(name string, isDir bool, mark string) string {
	ext := ""
	if !isDir {
		if ext = path.Ext(name); ext == name || len(ext) > 20 { // ".env", or not really one
			ext = ""
		}
	}
	base := strings.TrimSuffix(name, ext)
	if room := 255 - len(mark) - len(ext); len(base) > room {
		for room > 0 && !utf8.RuneStart(base[room]) {
			room--
		}
		base = base[:room]
	}
	return base + mark + ext
}

// Trashed is an item in the bin and when it was put there (Unix seconds): if
// it's restored and deleted again, its time starts anew.
type Trashed struct{ ID, DeletedAt int64 }

// TrashedAt says when an item was deleted, or 0 if it isn't in the bin itself
// (it may be inside something that is).
func (s *Store) TrashedAt(ctx context.Context, id int64) (int64, error) {
	var at int64
	err := s.db.QueryRowContext(ctx, `SELECT deleted_at FROM trash WHERE file_id = ?`, id).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return at, err
}

// TrashOf lists a user's items in the bin.
func (s *Store) TrashOf(ctx context.Context, ownerID int64) ([]Trashed, error) {
	return s.trashed(ctx, `owner_id = ?`, ownerID)
}

// AllTrash lists everyone's items in the bin.
func (s *Store) AllTrash(ctx context.Context) ([]Trashed, error) {
	return s.trashed(ctx, `1`)
}

// ExpiredTrash lists the items whose time in the bin is over.
func (s *Store) ExpiredTrash(ctx context.Context, now time.Time) ([]Trashed, error) {
	return s.trashed(ctx, `expires_at <= ?`, now.Unix())
}

func (s *Store) trashed(ctx context.Context, where string, args ...any) ([]Trashed, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT file_id, deleted_at FROM trash WHERE `+where+` ORDER BY expires_at, file_id`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Trashed
	for rows.Next() {
		var t Trashed
		if err := rows.Scan(&t.ID, &t.DeletedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func collectIDs(rows *sql.Rows) ([]int64, error) {
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
