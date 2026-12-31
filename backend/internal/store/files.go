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
	last_synced_at, sha256`

// CreateFile inserts a UniDisk-managed file or folder node and returns it.
// UserID records the creator; the node belongs to the shared pool.
//
// If a scan indexed the same provider object first (it can list the upload in
// the moment between the provider call and this insert), that discovered
// entry is removed in the same transaction: the object is UniDisk's.
//
// If the folder was deleted meanwhile, it returns ErrFolderNotFound: the file
// would be hidden in the recycle bin with it.
func (s *Store) CreateFile(ctx context.Context, f *File) (*File, error) {
	return s.CreateUploaded(ctx, f, "")
}

// CreateUploaded is CreateFile that also completes the upload session the file
// was sent in, if any. ErrUploadOver: it ended meanwhile, and there's no file.
func (s *Store) CreateUploaded(ctx context.Context, f *File, uploadID string) (*File, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	created, err := s.createFile(ctx, tx, f)
	if err != nil {
		return nil, err
	}
	if err := completeUpload(ctx, tx, uploadID, &created.ID, false); err != nil {
		return nil, err
	}
	return created, tx.Commit()
}

func (s *Store) createFile(ctx context.Context, tx *sql.Tx, f *File) (*File, error) {
	res, err := tx.ExecContext(ctx,
		`INSERT INTO files
			(user_id, parent_id, name, is_dir, size_bytes, mime_type, account_id, remote_id, sha256)
		 SELECT ?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, '')
		  WHERE ? IS NULL OR EXISTS (SELECT 1 FROM files WHERE id = ? AND trash_id IS NULL)`,
		f.UserID, f.ParentID, f.Name, f.IsDir, f.SizeBytes, f.MimeType, f.AccountID, f.RemoteID, f.SHA256, f.ParentID, f.ParentID)
	if err != nil {
		if isNameTaken(err) {
			return nil, ErrNameTaken
		}
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, ErrFolderNotFound
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if f.AccountID != nil && f.RemoteID != nil {
		if err := forgetIndexed(ctx, tx, *f.AccountID, *f.RemoteID); err != nil {
			return nil, err
		}
		if !f.IsDir {
			if err := setContent(ctx, tx, id, *f.AccountID, *f.RemoteID, f.SizeBytes, f.SHA256, true); err != nil {
				return nil, err
			}
		}
	}
	// Read before the commit: right after it, someone may delete the folder, and
	// a file that seems not to be recorded loses its bytes (see pool.Upload).
	return s.scanFile(tx.QueryRowContext(ctx, `SELECT `+fileCols+` FROM files WHERE id = ?`, id))
}

// FileByID fetches one node from the shared pool, unless it's in the recycle
// bin.
func (s *Store) FileByID(ctx context.Context, id int64) (*File, error) {
	return s.scanFile(s.db.QueryRowContext(ctx,
		`SELECT `+fileCols+` FROM files WHERE id = ? AND trash_id IS NULL`, id))
}

// AnyFileByID is FileByID that also finds what's in the recycle bin.
func (s *Store) AnyFileByID(ctx context.Context, id int64) (*File, error) {
	return s.scanFile(s.db.QueryRowContext(ctx,
		`SELECT `+fileCols+` FROM files WHERE id = ?`, id))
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
		`UPDATE files SET name = ?, updated_at = ? WHERE id = ? AND trash_id IS NULL`,
		name, time.Now(), id)
	return affected(res, err)
}

// StoredObject is where the bytes of a file uploaded through UniDisk are, or
// those of an older version of it.
type StoredObject struct {
	FileID    int64
	AccountID int64
	RemoteID  string
	VersionID int64 // 0: the file's current content
	Received  bool  // FileID is that of a file that waits for review
}

// storedUnderSQL selects what is in a provider of the files at or below a node. UNION, not UNION ALL, so that a parent cycle can't loop forever.
const storedUnderSQL = `WITH RECURSIVE tree(id) AS (
		VALUES(?)
		UNION
		SELECT f.id FROM files f JOIN tree ON f.parent_id = tree.id
	), stored AS (
		SELECT f.id, f.account_id, f.remote_id, 0 AS version FROM tree JOIN files f ON f.id = tree.id
		 WHERE f.is_dir = 0 AND f.origin = 'managed' AND f.account_id IS NOT NULL AND f.remote_id IS NOT NULL
		UNION ALL
		SELECT v.file_id, v.account_id, v.remote_id, v.id FROM tree CROSS JOIN file_versions v ON v.file_id = tree.id
	) `

// StoredUnder lists what is in a provider of the files uploaded through UniDisk
// at or below a node, at any depth: all older versions, then the files.
func (s *Store) StoredUnder(ctx context.Context, id int64) ([]StoredObject, error) {
	return s.storedObjects(ctx, storedUnderSQL+`SELECT id, account_id, remote_id, version FROM stored ORDER BY version = 0, id, version`, id)
}

func (s *Store) storedObjects(ctx context.Context, query string, args ...any) ([]StoredObject, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []StoredObject
	for rows.Next() {
		var o StoredObject
		if err := rows.Scan(&o.FileID, &o.AccountID, &o.RemoteID, &o.VersionID); err != nil {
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
	marks, args := inList(ids)
	_, err := s.db.ExecContext(ctx, `DELETE FROM files WHERE id IN (`+marks+`)`, args...)
	return err
}

// DeleteEmptied removes a node and everything below it, unless a file or a
// version with bytes in a provider is still there: then it changes nothing and returns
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

// scanDest lists the scan targets matching fileCols, in order.
func (f *File) scanDest() []any {
	return []any{&f.ID, &f.UserID, &f.ParentID, &f.Name, &f.IsDir, &f.SizeBytes,
		&f.MimeType, &f.AccountID, &f.RemoteID, &f.CreatedAt, &f.UpdatedAt,
		&f.Origin, &f.Downloadable, &f.RemoteParentID, &f.ProviderCreatedAt,
		&f.ProviderModifiedAt, &f.DiscoveredAt, &f.LastSyncedAt, (*orEmpty)(&f.SHA256)}
}

// orEmpty scans text that may be NULL, which becomes "".
type orEmpty string

func (s *orEmpty) Scan(v any) error {
	var n sql.NullString
	err := n.Scan(v)
	*s = orEmpty(n.String)
	return err
}

// ErrNameTaken is returned when a folder already holds an item of that name.
var ErrNameTaken = errors.New("a file with that name already exists here")

func isNameTaken(err error) bool {
	return strings.Contains(err.Error(), "UNIQUE constraint failed: files.parent_id, files.name")
}

// NameTaken reports whether a folder already holds an item of that name.
// Top-level items may share names.
func (s *Store) NameTaken(ctx context.Context, parentID int64, name string) (bool, error) {
	var taken bool
	err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM files WHERE parent_id = ? AND name = ?)`, parentID, name).Scan(&taken)
	return taken, err
}
