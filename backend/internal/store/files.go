package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

const fileCols = `id, user_id, parent_id, name, is_dir, size_bytes, mime_type,
	account_id, remote_id, created_at, updated_at, origin, downloadable,
	remote_parent_id, provider_created_at, provider_modified_at, discovered_at,
	last_synced_at`

// CreateFile inserts a UniDisk-managed file or folder node and returns it.
// UserID records the creator; the node belongs to the shared pool.
//
// If a scan indexed the same provider object first (it can list the upload in
// the moment between the provider call and this insert), that discovered
// entry is removed in the same transaction: the object is UniDisk's.
func (s *Store) CreateFile(ctx context.Context, f *File) (*File, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx,
		`INSERT INTO files
			(user_id, parent_id, name, is_dir, size_bytes, mime_type, account_id, remote_id)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		f.UserID, f.ParentID, f.Name, f.IsDir, f.SizeBytes, f.MimeType, f.AccountID, f.RemoteID)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: files.parent_id, files.name") {
			return nil, ErrNameTaken
		}
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if f.AccountID != nil && f.RemoteID != nil {
		if _, err := tx.ExecContext(ctx,
			`DELETE FROM files WHERE account_id = ? AND remote_id = ? AND origin = 'discovered' AND is_dir = 0`,
			*f.AccountID, *f.RemoteID); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.FileByID(ctx, id)
}

// FileByID fetches one node from the shared pool.
func (s *Store) FileByID(ctx context.Context, id int64) (*File, error) {
	return s.scanFile(s.db.QueryRowContext(ctx,
		`SELECT `+fileCols+` FROM files WHERE id = ?`, id))
}

// ListChildren returns the direct children of parentID (NULL parent = root),
// folders first then files, alphabetically. limit <= 0 returns every child
// (the v1.0.0 behaviour); otherwise at most limit children after offset.
func (s *Store) ListChildren(ctx context.Context, parentID *int64, limit, offset int) ([]*File, error) {
	var (
		rows *sql.Rows
		err  error
	)
	q := `SELECT ` + fileCols + ` FROM files WHERE parent_id `
	order := ` ORDER BY is_dir DESC, name COLLATE NOCASE ASC, id ASC LIMIT ? OFFSET ?`
	if limit <= 0 {
		limit, offset = -1, 0 // SQLite: LIMIT -1 means no limit
	}
	if parentID == nil {
		rows, err = s.db.QueryContext(ctx, q+`IS NULL`+order, limit, offset)
	} else {
		rows, err = s.db.QueryContext(ctx, q+`= ?`+order, *parentID, limit, offset)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*File
	for rows.Next() {
		f, err := s.scanFileRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SearchFiles returns up to limit non-folder nodes whose name matches the
// query (case-insensitive substring), across the whole pool, newest first.
func (s *Store) SearchFiles(ctx context.Context, query string, limit int) ([]*File, error) {
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+fileCols+` FROM files
		 WHERE is_dir = 0 AND name LIKE ? ESCAPE '\'
		 ORDER BY updated_at DESC LIMIT ?`,
		"%"+escapeLike(query)+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*File
	for rows.Next() {
		f, err := s.scanFileRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// escapeLike escapes LIKE wildcards so user input is treated literally.
func escapeLike(s string) string {
	r := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\', '%', '_':
			r = append(r, '\\')
		}
		r = append(r, s[i])
	}
	return string(r)
}

// RenameFile updates a node's name. Callers must not rename discovered
// nodes (they mirror the provider); the API rejects that before calling.
func (s *Store) RenameFile(ctx context.Context, id int64, name string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE files SET name = ?, updated_at = ? WHERE id = ?`,
		name, time.Now(), id)
	return affected(res, err)
}

// StoredObject is a file uploaded through UniDisk and where its bytes are.
type StoredObject struct {
	FileID    int64
	AccountID int64
	RemoteID  string
}

// storedUnderSQL selects the files with bytes in a provider at or below a
// node. UNION, not UNION ALL, so that a parent cycle can't loop forever.
const storedUnderSQL = `WITH RECURSIVE tree(id) AS (
		VALUES(?)
		UNION
		SELECT f.id FROM files f JOIN tree ON f.parent_id = tree.id
	), stored AS (
		SELECT f.id, f.account_id, f.remote_id FROM tree JOIN files f ON f.id = tree.id
		 WHERE f.is_dir = 0 AND f.origin = 'managed' AND f.account_id IS NOT NULL AND f.remote_id IS NOT NULL
	) `

// StoredUnder lists the files uploaded through UniDisk at or below a node, at
// any depth, that have bytes in a provider.
func (s *Store) StoredUnder(ctx context.Context, id int64) ([]StoredObject, error) {
	rows, err := s.db.QueryContext(ctx, storedUnderSQL+`SELECT id, account_id, remote_id FROM stored ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []StoredObject
	for rows.Next() {
		var o StoredObject
		if err := rows.Scan(&o.FileID, &o.AccountID, &o.RemoteID); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// DeleteFiles removes several nodes at once; ids that are gone are ignored.
func (s *Store) DeleteFiles(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	_, err := s.db.ExecContext(ctx,
		`DELETE FROM files WHERE id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
	return err
}

// DeleteEmptied removes a node and everything below it, unless a file with
// bytes in a provider is still there: then it changes nothing and returns
// false. Check and delete are one statement, so an upload finishing at the
// same moment can't be swept away with the folder.
func (s *Store) DeleteEmptied(ctx context.Context, id int64) (bool, error) {
	res, err := s.db.ExecContext(ctx, storedUnderSQL+`DELETE FROM files WHERE id = ? AND NOT EXISTS (SELECT 1 FROM stored)`, id, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// DeleteFile removes a node (cascades to children for folders).
func (s *Store) DeleteFile(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM files WHERE id = ?`, id)
	return affected(res, err)
}

func affected(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) scanFile(row *sql.Row) (*File, error) {
	var f File
	err := row.Scan(f.scanDest()...)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}

func (s *Store) scanFileRows(rows *sql.Rows) (*File, error) {
	var f File
	err := rows.Scan(f.scanDest()...)
	if err != nil {
		return nil, err
	}
	return &f, nil
}

// scanDest lists the scan targets matching fileCols, in order.
func (f *File) scanDest() []any {
	return []any{&f.ID, &f.UserID, &f.ParentID, &f.Name, &f.IsDir, &f.SizeBytes,
		&f.MimeType, &f.AccountID, &f.RemoteID, &f.CreatedAt, &f.UpdatedAt,
		&f.Origin, &f.Downloadable, &f.RemoteParentID, &f.ProviderCreatedAt,
		&f.ProviderModifiedAt, &f.DiscoveredAt, &f.LastSyncedAt}
}

// ErrNameTaken is returned when a folder already holds an item of that name.
var ErrNameTaken = errors.New("a file with that name already exists here")

// NameTaken reports whether a folder already holds an item of that name.
// Top-level items may share names.
func (s *Store) NameTaken(ctx context.Context, parentID int64, name string) (bool, error) {
	var taken bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM files WHERE parent_id = ? AND name = ?)`, parentID, name).Scan(&taken)
	return taken, err
}
