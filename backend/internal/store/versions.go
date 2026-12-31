package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Older versions of files (v1.6.0, UD-041), for files uploaded through UniDisk.
//
// A file's row says where its current content is. When new content replaces
// it, the old one gets a row in file_versions, and the file keeps its id, and
// with it its shares, public links and favorites. A version's row never
// changes: bringing one back removes its row and adds one for the content it
// replaces, so an id always stands for the same object at a provider.
//
// Versions follow their file: into the recycle bin, and out of the database
// once it's deleted for good, which first deletes their bytes (see StoredUnder).

// How many older versions are kept unless an admin changes it, and the most
// they can choose, also for the age in days.
const (
	DefaultVersionsKeep = 10
	MaxVersionsKeep     = 100
	MaxVersionsDays     = 3650
)

// maxVersionsListed is above MaxVersionsKeep, as extra ones wait to be deleted.
const maxVersionsListed = 500

// ErrNotAFile is returned when a folder is given new content.
var ErrNotAFile = errors.New("this is a folder")

func migrateVersions(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		// Disconnecting an account forgets the versions on it.
		`CREATE TABLE file_versions (
			id          INTEGER PRIMARY KEY AUTOINCREMENT, -- higher: replaced later
			file_id     INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
			account_id  INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			remote_id   TEXT    NOT NULL,
			size_bytes  INTEGER NOT NULL,
			mime_type   TEXT    NOT NULL,
			uploaded_by INTEGER REFERENCES users(id) ON DELETE SET NULL,
			uploaded_at INTEGER NOT NULL, -- Unix time in seconds, like replaced_at
			replaced_at INTEGER NOT NULL
		)`,
		`CREATE INDEX idx_file_versions_file ON file_versions(file_id, id)`,
		`CREATE INDEX idx_file_versions_remote ON file_versions(account_id, remote_id)`,
		`CREATE INDEX idx_file_versions_uploaded_by ON file_versions(uploaded_by)`,
		// Who uploaded the current content and when. Without content_at it's
		// the first one: from user_id, at created_at.
		`ALTER TABLE files ADD COLUMN content_by INTEGER REFERENCES users(id) ON DELETE SET NULL`,
		`ALTER TABLE files ADD COLUMN content_at INTEGER`,
		`CREATE INDEX idx_files_content_by ON files(content_by) WHERE content_by IS NOT NULL`,
		fmt.Sprintf(`ALTER TABLE settings ADD COLUMN versions_keep INTEGER NOT NULL DEFAULT %d
			CHECK (versions_keep BETWEEN 1 AND %d)`, DefaultVersionsKeep, MaxVersionsKeep),
		fmt.Sprintf(`ALTER TABLE settings ADD COLUMN versions_max_age_days INTEGER NOT NULL DEFAULT 0
			CHECK (versions_max_age_days BETWEEN 0 AND %d)`, MaxVersionsDays),
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// FileContent is bytes at a provider.
type FileContent struct {
	AccountID int64
	RemoteID  string
	SizeBytes int64
	MimeType  string
	SHA256    string // in hex; empty if unknown
	UploadID  string // the session it was sent in, if any, which this completes

	version int64 // the version that this was until now, if any
}

// Version is content a file had, or its current one (without ID and
// ReplacedAt).
type Version struct {
	ID         int64      `json:"id,omitempty"`
	SizeBytes  int64      `json:"size_bytes"`
	MimeType   string     `json:"mime_type"`
	UploadedAt time.Time  `json:"uploaded_at"`
	UploadedBy string     `json:"uploaded_by"` // email; empty if that user is gone
	ReplacedAt *time.Time `json:"replaced_at,omitempty"`
	SHA256     string     `json:"sha256,omitempty"` // in hex, if known

	UploaderID int64  `json:"-"` // 0 if that user is gone
	AccountID  int64  `json:"-"`
	RemoteID   string `json:"-"`
}

// ReplaceContent gives a file new content, uploaded by a user, and keeps the
// old one as a version. Nothing changes, and the new bytes aren't needed, if
// the file is gone or in the recycle bin (ErrNotFound) or being deleted for
// good (ErrBeingDeleted; deleting says which items are).
func (s *Store) ReplaceContent(ctx context.Context, by Caller, id int64, c FileContent, now time.Time, deleting func(id int64) bool) (*File, error) {
	return s.changeContent(ctx, by, id, now, deleting, func(*sql.Tx) (*FileContent, *int64, int64, error) {
		return &c, &by.UserID, now.Unix(), nil
	})
}

// RestoreVersion makes a version a file's current content again. What it
// replaces becomes a version itself. versionDeleting says which versions are
// being deleted at their provider: those are gone (ErrNotFound).
func (s *Store) RestoreVersion(ctx context.Context, by Caller, id, version int64, now time.Time, deleting, versionDeleting func(id int64) bool) (*File, error) {
	return s.changeContent(ctx, by, id, now, deleting, func(tx *sql.Tx) (*FileContent, *int64, int64, error) {
		if versionDeleting(version) {
			return nil, nil, 0, ErrNotFound
		}
		var c FileContent
		var uploader *int64
		var at int64
		err := tx.QueryRowContext(ctx,
			`SELECT account_id, remote_id, size_bytes, mime_type, COALESCE(sha256, ''), uploaded_by, uploaded_at
			   FROM file_versions WHERE id = ? AND file_id = ?`, version, id).
			Scan(&c.AccountID, &c.RemoteID, &c.SizeBytes, &c.MimeType, &c.SHA256, &uploader, &at)
		if errors.Is(err, sql.ErrNoRows) {
			err = ErrNotFound
		}
		c.version = version
		return &c, uploader, at, err
	})
}

// changeContent keeps the current content as a version and puts what next
// returns in its place: the content, who uploaded it and when. The caller must
// be able to change the file now, however long ago their upload began.
func (s *Store) changeContent(ctx context.Context, c Caller, id int64, now time.Time, deleting func(id int64) bool,
	next func(tx *sql.Tx) (*FileContent, *int64, int64, error)) (*File, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	f, err := s.scanFile(tx.QueryRowContext(ctx, `SELECT `+fileCols+` FROM files WHERE id = ? AND trash_id IS NULL`, id))
	switch {
	case err != nil:
		return nil, err
	case f.Discovered():
		return nil, ErrReadOnlyItem
	case f.IsDir:
		return nil, ErrNotAFile
	}
	if err := checkCanChange(ctx, tx, c, f); err != nil {
		return nil, err
	}
	chain, err := ancestorIDs(ctx, tx, id)
	if err != nil {
		return nil, err
	}
	for _, a := range chain {
		if deleting(a) {
			return nil, ErrBeingDeleted
		}
	}
	content, uploader, at, err := next(tx)
	if err != nil {
		return nil, err
	}
	// Not if its account was disconnected: that content can't be reached.
	if f.AccountID != nil && f.RemoteID != nil {
		res, err := tx.ExecContext(ctx,
			`INSERT INTO file_versions (file_id, account_id, remote_id, size_bytes, mime_type, sha256, uploaded_by, uploaded_at, replaced_at)
			 SELECT id, account_id, remote_id, size_bytes, mime_type, sha256,
			        CASE WHEN content_at IS NULL THEN user_id ELSE content_by END, COALESCE(content_at, ?), ?
			   FROM files WHERE id = ?`, f.CreatedAt.Unix(), now.Unix(), id)
		if err != nil {
			return nil, err
		}
		kept, err := res.LastInsertId()
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE representations SET version_id = ? WHERE file_id = ? AND version_id IS NULL`, kept, id); err != nil {
			return nil, err
		}
	}
	if content.version != 0 {
		if _, err := tx.ExecContext(ctx, `UPDATE representations SET version_id = NULL WHERE version_id = ?`, content.version); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM file_versions WHERE id = ?`, content.version); err != nil {
			return nil, err
		}
	} else {
		if err := forgetIndexed(ctx, tx, content.AccountID, content.RemoteID); err != nil {
			return nil, err
		}
		if err := setContent(ctx, tx, id, content.AccountID, content.RemoteID, content.SizeBytes, content.SHA256, true); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE files SET account_id = ?, remote_id = ?, size_bytes = ?, mime_type = ?, sha256 = NULLIF(?, ''), content_by = ?, content_at = ?, updated_at = ?
		  WHERE id = ?`, content.AccountID, content.RemoteID, content.SizeBytes, content.MimeType, content.SHA256, uploader, at, now.UTC(), id); err != nil {
		return nil, err
	}
	f, err = s.scanFile(tx.QueryRowContext(ctx, `SELECT `+fileCols+` FROM files WHERE id = ?`, id))
	if err != nil {
		return nil, err
	}
	if err := completeUpload(ctx, tx, content.UploadID, &id, true); err != nil {
		return nil, err
	}
	return f, tx.Commit()
}

// checkCanChange returns ErrNotFound or ErrCantChange unless the caller owns the
// item or can edit the folder it's in.
func checkCanChange(ctx context.Context, tx *sql.Tx, c Caller, f *File) error {
	level, err := accessTo(ctx, tx, c, f.ID)
	if err != nil || level == AccessFull {
		return err
	}
	if level == AccessNone {
		return ErrNotFound
	}
	if f.ParentID != nil {
		if level, err = accessTo(ctx, tx, c, *f.ParentID); err != nil || level >= AccessEdit {
			return err
		}
	}
	return ErrCantChange
}

// keepUploader writes down who uploaded files that still have their first
// content, before their user_id, which says that until then, changes.
func keepUploader(ctx context.Context, tx *sql.Tx, where string, args ...any) error {
	_, err := tx.ExecContext(ctx,
		`UPDATE files SET content_by = user_id, content_at = CAST(strftime('%s', created_at) AS INTEGER)
		  WHERE content_at IS NULL AND is_dir = 0 AND origin = 'managed' AND `+where, args...)
	return err
}

// forgetIndexed removes what a scan recorded for an object that is UniDisk's:
// it can list an upload in the moment before the upload itself is recorded.
func forgetIndexed(ctx context.Context, tx *sql.Tx, accountID int64, remoteID string) error {
	_, err := tx.ExecContext(ctx,
		`DELETE FROM files WHERE account_id = ? AND remote_id = ? AND origin = 'discovered' AND is_dir = 0`, accountID, remoteID)
	return err
}

// CurrentVersion describes a file's current content.
func (s *Store) CurrentVersion(ctx context.Context, f *File) (*Version, error) {
	v := &Version{SizeBytes: f.SizeBytes, MimeType: f.MimeType, SHA256: f.SHA256}
	at := f.CreatedAt.Unix()
	err := s.db.QueryRowContext(ctx,
		`SELECT COALESCE(f.content_at, ?), COALESCE(u.id, 0), COALESCE(u.email, '') FROM files f
		   LEFT JOIN users u ON u.id = CASE WHEN f.content_at IS NULL THEN f.user_id ELSE f.content_by END
		  WHERE f.id = ?`, at, f.ID).Scan(&at, &v.UploaderID, &v.UploadedBy)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	v.UploadedAt = time.Unix(at, 0).UTC()
	return v, err
}

const versionSelect = `SELECT v.id, v.size_bytes, v.mime_type, v.uploaded_at, v.replaced_at, v.account_id, v.remote_id,
	COALESCE(v.sha256, ''), COALESCE(u.id, 0), COALESCE(u.email, '') FROM file_versions v LEFT JOIN users u ON u.id = v.uploaded_by `

func (v *Version) scan(row interface{ Scan(...any) error }) error {
	var uploaded, replaced int64
	err := row.Scan(&v.ID, &v.SizeBytes, &v.MimeType, &uploaded, &replaced, &v.AccountID, &v.RemoteID, &v.SHA256, &v.UploaderID, &v.UploadedBy)
	v.UploadedAt = time.Unix(uploaded, 0).UTC()
	at := time.Unix(replaced, 0).UTC()
	v.ReplacedAt = &at
	return err
}

// Versions lists a file's older versions, the last replaced first.
func (s *Store) Versions(ctx context.Context, fileID int64) ([]*Version, error) {
	rows, err := s.db.QueryContext(ctx, versionSelect+`WHERE v.file_id = ? ORDER BY v.id DESC LIMIT ?`, fileID, maxVersionsListed)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []*Version{}
	for rows.Next() {
		v := &Version{}
		if err := v.scan(rows); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// VersionByID returns one older version of a file.
func (s *Store) VersionByID(ctx context.Context, fileID, id int64) (*Version, error) {
	v := &Version{}
	err := v.scan(s.db.QueryRowContext(ctx, versionSelect+`WHERE v.file_id = ? AND v.id = ?`, fileID, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return v, err
}

// ExcessVersions lists the versions that the settings say not to keep. Those of
// files in the recycle bin all stay, so that a file comes back as it was. The
// order differs each time: some that a provider never deletes, always first,
// would use up the failures after which its account is left alone.
func (s *Store) ExcessVersions(ctx context.Context, now time.Time) ([]StoredObject, error) {
	return s.storedObjects(ctx, `
		SELECT v.file_id, v.account_id, v.remote_id, v.id
		  FROM (SELECT x.*, ROW_NUMBER() OVER (PARTITION BY x.file_id ORDER BY x.id DESC) AS n
		          FROM file_versions x JOIN files f ON f.id = x.file_id WHERE f.trash_id IS NULL) v
		  JOIN settings s ON s.id = 1
		 WHERE v.n > s.versions_keep
		    OR (s.versions_max_age_days > 0 AND v.replaced_at < ? - s.versions_max_age_days * 86400)
		 ORDER BY RANDOM()`, now.Unix())
}

// VersionsLeft returns which of these versions still exist.
func (s *Store) VersionsLeft(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	marks, args := inList(ids)
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM file_versions WHERE id IN (`+marks+`)`, args...)
	if err != nil {
		return nil, err
	}
	left, err := collectIDs(rows)
	for _, id := range left {
		out[id] = true
	}
	return out, err
}

// Forget removes files and versions whose bytes are gone from their provider.
// Those that don't exist are ignored.
func (s *Store) Forget(ctx context.Context, objects []StoredObject) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, o := range objects {
		// Marked again: two deletions can overlap, and one that failed took the
		// mark away. The object goes with its last representation.
		if _, err := tx.ExecContext(ctx, `UPDATE objects SET status = 'deleting' WHERE account_id = ? AND remote_id = ?
			AND id IN (SELECT object_id FROM representations WHERE file_id = ? AND version_id IS ?)`,
			o.AccountID, o.RemoteID, o.FileID, idOrNull(o.VersionID)); err != nil {
			return err
		}
		query, id := `DELETE FROM files WHERE id = ?`, o.FileID
		if o.VersionID != 0 {
			query, id = `DELETE FROM file_versions WHERE id = ?`, o.VersionID
		}
		if _, err := tx.ExecContext(ctx, query, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// NameConflict is an item that is in the way of an upload.
type NameConflict struct {
	ID    int64  `json:"id"`
	Name  string `json:"name"`
	IsDir bool   `json:"is_dir"`
}

// NameConflicts returns the items with one of these names in a folder, or at
// the user's own top level (nil). Names may repeat there: then it's the one
// changed last, files first.
func (s *Store) NameConflicts(ctx context.Context, userID int64, parent *int64, names []string) ([]NameConflict, error) {
	out := []NameConflict{}
	if len(names) == 0 {
		return out, nil
	}
	where, args := `parent_id = ?`, []any{parent}
	if parent == nil {
		where, args = `parent_id IS NULL AND user_id = ?`, []any{userID}
	}
	for _, n := range names {
		args = append(args, n)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, name, is_dir FROM files WHERE `+where+` AND origin = 'managed' AND trash_id IS NULL
		    AND name IN (`+strings.TrimSuffix(strings.Repeat("?,", len(names)), ",")+`)
		  ORDER BY name, is_dir, updated_at DESC, id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var c NameConflict
		if err := rows.Scan(&c.ID, &c.Name, &c.IsDir); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].Name != c.Name {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

// FreeName returns name, or if it's taken, "name (2).ext", "name (3).ext" and
// so on.
func (s *Store) FreeName(ctx context.Context, userID int64, parent *int64, name string) (string, error) {
	try := name
	for n := 2; ; n++ {
		taken, err := s.NameConflicts(ctx, userID, parent, []string{try})
		if err != nil || len(taken) == 0 {
			return try, err
		}
		try = markedName(name, false, fmt.Sprintf(" (%d)", n))
	}
}
