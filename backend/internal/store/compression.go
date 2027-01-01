package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"time"
)

// Compressed files (v1.10.0, UD-080). Compressing a file replaces the object that
// its current content is in by another one, with the same content. The columns of
// representations named compress... say what's to be done; pool/compress.go does it.
//
// While that goes on there are objects that no file needs: the new one until
// it's in use, and then the old one for a while. They have a delete_after, and
// are deleted at the provider once that has passed.

// What representations.compress says: CompressQueued, or why it isn't compressed.
// "" if that wasn't asked for.
const (
	CompressQueued = "queued"
	SkippedType    = "type"    // such files are compressed already
	SkippedSmall   = "small"   // too small to matter
	SkippedNoGain  = "no_gain" // it hardly got smaller
	CompressFailed = "failed"
	SkippedSpace   = "no_space" // it didn't fit on the disk or the account, several times
	SkippedProblem = "problem"  // it's missing at the provider or was changed there
)

func migrateCompression(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		`ALTER TABLE representations ADD COLUMN etag TEXT NOT NULL DEFAULT ''`, // if it isn't the one the object gives it
		`ALTER TABLE representations ADD COLUMN compress TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE representations ADD COLUMN compress_tries INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE representations ADD COLUMN compress_after INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX idx_representations_queued ON representations(compress_after, id) WHERE compress = 'queued'`,
		`CREATE INDEX idx_representations_zstd ON representations(object_id) WHERE encoding = 'zstd'`,
		// 0: a file needs it, or it goes with the file.
		`ALTER TABLE objects ADD COLUMN delete_after INTEGER NOT NULL DEFAULT 0`,
		`CREATE INDEX idx_objects_unused ON objects(delete_after) WHERE delete_after > 0`,
		`ALTER TABLE settings ADD COLUMN compression_auto INTEGER NOT NULL DEFAULT 0 CHECK (compression_auto IN (0, 1))`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// compressible limits representations r of files f with objects o to those that
// can be compressed: the current content of files uploaded through UniDisk.
const compressible = ` r.version_id IS NULL AND r.is_primary = 1 AND r.encoding = 'identity' AND f.origin = 'managed' AND f.trash_id IS NULL AND o.owned = 1 `

// ToCompress is a file whose content is to be compressed.
type ToCompress struct {
	ID        int64 // of the representation
	FileID    int64
	ObjectID  int64
	AccountID int64
	RemoteID  string
	Name      string
	MimeType  string
	Size      int64
	SHA256    string // "": not known
	Tries     int    // this one included
	Problem   bool   // the last check found that it isn't what was stored
}

const toCompress = `SELECT r.id, f.id, o.id, o.account_id, o.remote_id, f.name, f.mime_type, r.original_size, r.original_sha256, r.compress_tries, o.status IN ('missing', 'changed')
	FROM representations r CROSS JOIN files f ON f.id = r.file_id CROSS JOIN objects o ON o.id = r.object_id `

func (c *ToCompress) scan(row interface{ Scan(...any) error }) error {
	return row.Scan(&c.ID, &c.FileID, &c.ObjectID, &c.AccountID, &c.RemoteID, &c.Name, &c.MimeType, &c.Size, &c.SHA256, &c.Tries, &c.Problem)
}

// QueueCompression asks for a file, or all files in a folder, to be compressed.
// skip says why one needn't be, or "". What was found not to get smaller, and
// has the same content since, stays as it is.
func (s *Store) QueueCompression(ctx context.Context, nodeID int64, skip func(name, mimeType string, size int64) string) error {
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE tree(id) AS (VALUES(?) UNION SELECT f.id FROM files f JOIN tree ON f.parent_id = tree.id)
		SELECT r.id, f.name, f.mime_type, r.original_size, o.status IN ('missing', 'changed') FROM tree CROSS JOIN files f ON f.id = tree.id
		  CROSS JOIN representations r ON r.file_id = f.id CROSS JOIN objects o ON o.id = r.object_id
		 WHERE`+compressible+`AND r.compress NOT IN ('queued', 'no_gain')`, nodeID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	to := map[string][]int64{}
	for rows.Next() {
		var id, size int64
		var name, mime string
		var problem bool
		if err := rows.Scan(&id, &name, &mime, &size, &problem); err != nil {
			return err
		}
		state := skip(name, mime, size)
		if state == "" && problem {
			state = SkippedProblem
		} else if state == "" {
			state = CompressQueued
		}
		to[state] = append(to[state], id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_ = rows.Close() // the updates need the connection
	for state, ids := range to {
		for part := range slices.Chunk(ids, 500) {
			marks, args := inList(part)
			if _, err := s.db.ExecContext(ctx, `UPDATE representations SET compress = ?, compress_tries = 0, compress_after = 0
				WHERE encoding = 'identity' AND id IN (`+marks+`)`, append([]any{state}, args...)...); err != nil {
				return err
			}
		}
	}
	return nil
}

// StopCompression takes back what QueueCompression asked for, as far as it isn't
// done. The one being compressed is then left as it was. Older versions are
// included: one that was queued as the current content could be restored.
func (s *Store) StopCompression(ctx context.Context, nodeID int64) error {
	_, err := s.db.ExecContext(ctx, `WITH RECURSIVE tree(id) AS (VALUES(?) UNION SELECT f.id FROM files f JOIN tree ON f.parent_id = tree.id)
		UPDATE representations SET compress = '', compress_tries = 0, compress_after = 0
		 WHERE compress = 'queued' AND file_id IN (SELECT id FROM tree)`, nodeID)
	return err
}

// NextToCompress returns the queued file that has waited for longest, and counts
// a try, so that one that ends UniDisk each time isn't tried for ever. nil: none
// is due.
func (s *Store) NextToCompress(ctx context.Context, now time.Time) (*ToCompress, error) {
	c := &ToCompress{}
	err := c.scan(s.db.QueryRowContext(ctx, strings.Replace(toCompress, "representations r", "representations r INDEXED BY idx_representations_queued", 1)+
		`WHERE r.compress = 'queued' AND r.compress_after <= ? AND o.status <> 'deleting' AND`+compressible+`ORDER BY r.compress_after, r.id LIMIT 1`, now.Unix()))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	c.Tries++
	_, err = s.db.ExecContext(ctx, `UPDATE representations SET compress_tries = ? WHERE id = ?`, c.Tries, c.ID)
	return c, err
}

// autoWindow is how many representations AutoCandidates looks at: others wait
// for the database meanwhile, and most can be of files that a scan found.
const autoWindow = 10_000

// AutoCandidates lists files that nobody asked about, and that are at least of
// a size and were stored before a time. It looks at some after the given ID, and
// returns the ID to go on from, or 0 at the end.
func (s *Store) AutoCandidates(ctx context.Context, after, minSize int64, before time.Time) (found []*ToCompress, next int64, err error) {
	var last int64
	if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM representations`).Scan(&last); err != nil {
		return nil, 0, err
	}
	if next = after + autoWindow; next >= last {
		next = 0
	}
	rows, err := s.db.QueryContext(ctx, toCompress+`WHERE r.id > ? AND r.id <= ? AND r.compress = '' AND r.original_size >= ? AND o.created_at <= ? AND o.status = 'available' AND`+
		compressible+`ORDER BY r.id`, after, after+autoWindow, minSize, before.Unix())
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		c := &ToCompress{}
		if err := c.scan(rows); err != nil {
			return nil, 0, err
		}
		found = append(found, c)
	}
	return found, next, rows.Err()
}

// SetCompress records what became of a try, or queues a file that nobody asked
// about. It only counts if the content is still the same one, and if it was
// queued, nobody stopped it.
func (s *Store) SetCompress(ctx context.Context, c *ToCompress, from, to string, tries int, after time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE representations SET compress = ?, compress_tries = ?, compress_after = ?
		WHERE id = ? AND object_id = ? AND compress = ?`, to, tries, after.Unix(), c.ID, c.ObjectID, from)
	return err
}

// PostponeCompression has the queued files on an account wait.
func (s *Store) PostponeCompression(ctx context.Context, accountID int64, until time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE representations INDEXED BY idx_representations_queued SET compress_after = ?
		WHERE compress = 'queued' AND compress_after < ? AND object_id IN (SELECT id FROM objects WHERE account_id = ?)`,
		until.Unix(), until.Unix(), accountID)
	return err
}

// Unused is an object that no file needs, or not yet.
type Unused struct {
	ID        int64
	AccountID int64
	RemoteID  string
}

// ErrInUse says that a provider named an object that a file has already.
var ErrInUse = errors.New("the provider stored it in place of another file")

// AddPending records an object that was just stored but isn't in use yet, so
// that a scan doesn't take it for somebody's file, and that it's deleted if
// it's never used.
func (s *Store) AddPending(ctx context.Context, accountID int64, remoteID string, size int64, sha256 string, deleteAfter time.Time) (*Unused, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := forgetIndexed(ctx, tx, accountID, remoteID); err != nil {
		return nil, err
	}
	var inUse bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM objects WHERE account_id = ? AND remote_id = ? AND owned = 1)`, accountID, remoteID).
		Scan(&inUse); err != nil {
		return nil, err
	}
	if inUse {
		return nil, ErrInUse
	}
	id, err := putObject(ctx, tx, accountID, remoteID, size, sha256, true)
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE objects SET status = 'pending', delete_after = ? WHERE id = ?`, deleteAfter.Unix(), id); err != nil {
		return nil, err
	}
	return &Unused{ID: id, AccountID: accountID, RemoteID: remoteID}, tx.Commit()
}

// errNotSwitched ends the transaction of UseCompressed without a change.
var errNotSwitched = errors.New("not switched")

// UseCompressed puts a compressed object in the place of the one that c's content
// is in. The old one is to be deleted after a while. It returns false, and
// changes nothing, if the file has other content by now, is in the recycle bin
// or being deleted, if somebody stopped it, or if a check found a problem.
func (s *Store) UseCompressed(ctx context.Context, c *ToCompress, with *Unused, sha256, etag string, deleteAfter time.Time, deleting func(id int64) bool) (bool, error) {
	err := s.useCompressed(ctx, c, with, sha256, etag, deleteAfter, deleting)
	if errors.Is(err, errNotSwitched) {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) useCompressed(ctx context.Context, c *ToCompress, with *Unused, sha256, etag string, deleteAfter time.Time, deleting func(id int64) bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	chain, err := ancestorIDs(ctx, tx, c.FileID)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(chain, deleting) {
		return errNotSwitched
	}
	changed := func(query string, args ...any) error {
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n > 0 {
			return err
		}
		return errNotSwitched
	}
	if err := changed(`UPDATE objects SET status = 'available', delete_after = 0 WHERE id = ? AND status = 'pending'`, with.ID); err != nil {
		return err
	}
	if err := changed(`UPDATE representations AS r SET object_id = ?, kind = 'compressed', encoding = 'zstd', etag = ?, original_sha256 = ?,
			compress = '', compress_tries = 0, compress_after = 0
		 WHERE id = ? AND object_id = ? AND compress = 'queued' AND EXISTS (
			SELECT 1 FROM files f JOIN objects o ON o.id = r.object_id WHERE f.id = r.file_id AND o.status = 'available' AND`+compressible+`)`,
		with.ID, etag, sha256, c.ID, c.ObjectID); err != nil {
		return err
	}
	// Deprecated, but kept the same; see objects.go. The checksum may be new.
	if err := changed(`UPDATE files SET account_id = ?, remote_id = ?, sha256 = ? WHERE id = ?`, with.AccountID, with.RemoteID, sha256, c.FileID); err != nil {
		return err
	}
	// Unless something else has the same object.
	if _, err := tx.ExecContext(ctx, `UPDATE objects AS o SET status = 'deleting', delete_after = ? WHERE id = ?
		AND NOT EXISTS (SELECT 1 FROM representations r WHERE r.object_id = o.id)
		AND NOT EXISTS (SELECT 1 FROM received_files w WHERE w.status = 'waiting' AND w.account_id = o.account_id AND w.remote_id = o.remote_id)`,
		deleteAfter.Unix(), c.ObjectID); err != nil {
		return err
	}
	return tx.Commit()
}

// UnusedObjects lists objects after the one with the given ID that are to be
// deleted by now.
func (s *Store) UnusedObjects(ctx context.Context, now time.Time, after int64, limit int) ([]*Unused, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, account_id, remote_id FROM objects WHERE delete_after > 0 AND delete_after <= ? AND id > ?
		ORDER BY id LIMIT ?`, now.Unix(), after, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*Unused
	for rows.Next() {
		u := &Unused{}
		if err := rows.Scan(&u.ID, &u.AccountID, &u.RemoteID); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UnusedUntil reports whether an account has objects that are deleted by then.
func (s *Store) UnusedUntil(ctx context.Context, accountID int64, until time.Time) (bool, error) {
	var yes bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM objects INDEXED BY idx_objects_unused
		WHERE delete_after > 0 AND delete_after <= ? AND account_id = ?)`, until.Unix(), accountID).Scan(&yes)
	return yes, err
}

// PostponeUnused has an object that couldn't be deleted wait.
func (s *Store) PostponeUnused(ctx context.Context, u *Unused, until time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE objects SET delete_after = ? WHERE id = ? AND delete_after > 0`, until.Unix(), u.ID)
	return err
}

// ClaimUnused marks an object before it's deleted at the provider. It returns
// false if it's in use, or gone.
func (s *Store) ClaimUnused(ctx context.Context, u *Unused) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE objects SET status = 'deleting' WHERE id = ? AND delete_after > 0
		AND NOT EXISTS (SELECT 1 FROM representations WHERE object_id = objects.id)`, u.ID)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

// ForgetUnused removes an object that's gone at the provider.
func (s *Store) ForgetUnused(ctx context.Context, u *Unused) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM objects WHERE id = ? AND status = 'deleting' AND delete_after > 0`, u.ID)
	return err
}

// Compression says what compression does for a file, for what's in a folder, or
// for everything.
type Compression struct {
	Files         int64 `json:"files"` // that are compressed
	OriginalBytes int64 `json:"original_bytes"`
	StoredBytes   int64 `json:"stored_bytes"`
	Queued        int64 `json:"queued"`
	QueuedBytes   int64 `json:"queued_bytes"`
	// Failing is how many of the queued ones wait after a failure.
	Failing int64 `json:"failing"`
	// Skipped has the others by why they aren't compressed: "type", "small",
	// "no_gain", "no_space", "problem" or "failed". Those that nobody asked for aren't in it.
	Skipped map[string]int64 `json:"skipped,omitempty"`
}

// CompressionOf adds up a file, or what's in a folder.
func (s *Store) CompressionOf(ctx context.Context, nodeID int64, now time.Time) (*Compression, error) {
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE tree(id) AS (VALUES(?) UNION SELECT f.id FROM files f JOIN tree ON f.parent_id = tree.id)
		SELECT r.encoding, r.compress, r.compress_after > ?, COUNT(*), SUM(r.original_size), SUM(o.stored_size)
		  FROM tree CROSS JOIN files f ON f.id = tree.id CROSS JOIN representations r ON r.file_id = f.id CROSS JOIN objects o ON o.id = r.object_id
		 WHERE r.version_id IS NULL AND r.is_primary = 1 AND f.origin = 'managed' AND f.trash_id IS NULL GROUP BY 1, 2, 3`, nodeID, now.Unix())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	c := &Compression{Skipped: map[string]int64{}}
	for rows.Next() {
		var encoding, state string
		var waits bool
		var n, original, stored int64
		if err := rows.Scan(&encoding, &state, &waits, &n, &original, &stored); err != nil {
			return nil, err
		}
		switch {
		case encoding != "identity":
			c.Files += n
			c.OriginalBytes += original
			c.StoredBytes += stored
		case state == CompressQueued:
			c.Queued += n
			c.QueuedBytes += original
			if waits {
				c.Failing += n
			}
		case state != "":
			c.Skipped[state] += n
		}
	}
	return c, rows.Err()
}

// AllCompression adds up everything, older versions and the recycle bin
// included, without what was skipped.
func (s *Store) AllCompression(ctx context.Context, now time.Time) (*Compression, error) {
	c := &Compression{}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(r.original_size), 0), COALESCE(SUM(o.stored_size), 0)
		FROM representations r INDEXED BY idx_representations_zstd CROSS JOIN objects o ON o.id = r.object_id WHERE r.encoding = 'zstd'`).
		Scan(&c.Files, &c.OriginalBytes, &c.StoredBytes); err != nil {
		return nil, err
	}
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(r.original_size), 0), COALESCE(SUM(r.compress_after > ?), 0)
		FROM representations r INDEXED BY idx_representations_queued CROSS JOIN files f ON f.id = r.file_id CROSS JOIN objects o ON o.id = r.object_id
		WHERE r.compress = 'queued' AND`+compressible, now.Unix()).Scan(&c.Queued, &c.QueuedBytes, &c.Failing)
	return c, err
}
