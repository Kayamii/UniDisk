package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"time"
)

// What's stored, apart from what users see (v1.9.0, UD-070).
//
// An object is bytes at a provider: one row per account and remote id, whether
// UniDisk put them there (owned) or a scan found them. A representation says
// that an object holds the content of a file, or of an older version of it.
// For now each has exactly one: the original, or that compressed (see
// compression.go). Later there can be copies on other accounts too.
//
// Two files can have the same object: v1.0.0 let uploads of the same name to
// OneDrive and pCloud overwrite each other. That's why bytes may only be
// deleted through ClaimDeletion, which knows who else needs them.
//
// account_id and remote_id in files and file_versions say the same as the
// primary representation, and are written in the same transaction. They stay
// until 2.0.0; what opens content reads the representations.

func migrateObjects(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		// Times are Unix time in seconds.
		`CREATE TABLE objects (
			id            INTEGER PRIMARY KEY,
			account_id    INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			remote_id     TEXT    NOT NULL,
			stored_size   INTEGER NOT NULL,
			sha256        TEXT    NOT NULL DEFAULT '', -- of the stored bytes, if UniDisk added it up
			provider_hash TEXT    NOT NULL DEFAULT '', -- as the provider says, with its type in front
			storage_class TEXT    NOT NULL DEFAULT '',
			status        TEXT    NOT NULL DEFAULT 'available'
			              CHECK (status IN ('pending', 'available', 'deleting', 'missing', 'changed')),
			owned         INTEGER NOT NULL, -- 0: found by a scan; never changed or deleted
			created_at    INTEGER NOT NULL,
			verified_at   INTEGER
		)`,
		`CREATE TABLE representations (
			id              INTEGER PRIMARY KEY,
			file_id         INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
			version_id      INTEGER REFERENCES file_versions(id) ON DELETE CASCADE, -- NULL: the current content
			object_id       INTEGER NOT NULL REFERENCES objects(id) ON DELETE CASCADE,
			kind            TEXT    NOT NULL DEFAULT 'original'
			                CHECK (kind IN ('original', 'compressed', 'replica', 'restored')),
			encoding        TEXT    NOT NULL DEFAULT 'identity' CHECK (encoding IN ('identity', 'zstd')),
			original_size   INTEGER NOT NULL,
			original_sha256 TEXT    NOT NULL DEFAULT '',
			is_primary      INTEGER NOT NULL DEFAULT 1,
			created_at      INTEGER NOT NULL
		)`,
		// One object each, also where v1.0.0 recorded two files for it. The
		// indexes come after the rows, which is much faster.
		`INSERT INTO objects (account_id, remote_id, stored_size, sha256, owned, created_at)
		 SELECT account_id, remote_id, MAX(size), MAX(sha), MAX(owned), MIN(at) FROM (
			SELECT account_id, remote_id, size_bytes AS size, COALESCE(sha256, '') AS sha, origin = 'managed' AS owned,
			       COALESCE(content_at, CAST(strftime('%s', created_at) AS INTEGER), 0) AS at
			  FROM files WHERE is_dir = 0 AND account_id IS NOT NULL AND remote_id IS NOT NULL
			UNION ALL
			SELECT account_id, remote_id, size_bytes, COALESCE(sha256, ''), 1, uploaded_at FROM file_versions
			UNION ALL
			SELECT account_id, remote_id, size_bytes, sha256, 1, received_at FROM received_files WHERE status = 'waiting'
		 ) GROUP BY account_id, remote_id`,
		`CREATE UNIQUE INDEX ux_objects_remote ON objects(account_id, remote_id)`,
		`INSERT INTO representations (file_id, version_id, object_id, original_size, original_sha256, created_at)
		 SELECT f.id, NULL, o.id, f.size_bytes, COALESCE(f.sha256, ''), o.created_at
		   FROM files f JOIN objects o ON o.account_id = f.account_id AND o.remote_id = f.remote_id WHERE f.is_dir = 0`,
		`INSERT INTO representations (file_id, version_id, object_id, original_size, original_sha256, created_at)
		 SELECT v.file_id, v.id, o.id, v.size_bytes, COALESCE(v.sha256, ''), o.created_at
		   FROM file_versions v JOIN objects o ON o.account_id = v.account_id AND o.remote_id = v.remote_id`,
		`CREATE INDEX idx_representations_file ON representations(file_id)`,
		`CREATE INDEX idx_representations_object ON representations(object_id)`,
		`CREATE UNIQUE INDEX ux_representations_current ON representations(file_id) WHERE version_id IS NULL AND is_primary = 1`,
		`CREATE UNIQUE INDEX ux_representations_version ON representations(version_id) WHERE version_id IS NOT NULL AND is_primary = 1`,
		`CREATE INDEX idx_representations_version ON representations(version_id) WHERE version_id IS NOT NULL`,
		// Rows of files go in many ways, also with their folder or account. An
		// object that nothing refers to any more goes with them, unless its bytes
		// are still there and are UniDisk's to delete.
		`CREATE TRIGGER trg_representations_gone AFTER DELETE ON representations BEGIN
			DELETE FROM objects WHERE id = OLD.object_id AND (owned = 0 OR status = 'deleting')
			   AND NOT EXISTS (SELECT 1 FROM representations WHERE object_id = OLD.object_id);
		END`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return checkObjects(ctx, tx, "0") // there are no unused ones yet
}

// CheckObjects returns an error if files, versions and what's stored don't
// match: each one that has an account has exactly one primary representation,
// with the object that its own row names.
func (s *Store) CheckObjects(ctx context.Context) error {
	return checkObjects(ctx, s.db, "o.delete_after > 0")
}

// checkObjects takes the condition for objects that are known to be unused.
func checkObjects(ctx context.Context, q queryer, unused string) error {
	for what, query := range map[string]string{
		"files without their object": `SELECT COUNT(*) FROM files f WHERE f.is_dir = 0 AND f.account_id IS NOT NULL AND f.remote_id IS NOT NULL
			AND NOT EXISTS (SELECT 1 FROM representations r JOIN objects o ON o.id = r.object_id
				WHERE r.file_id = f.id AND r.version_id IS NULL AND r.is_primary = 1 AND r.original_size = f.size_bytes
				  AND o.account_id = f.account_id AND o.remote_id = f.remote_id AND o.owned >= (f.origin = 'managed'))`,
		"versions without their object": `SELECT COUNT(*) FROM file_versions v
			WHERE NOT EXISTS (SELECT 1 FROM representations r JOIN objects o ON o.id = r.object_id
				WHERE r.version_id = v.id AND r.file_id = v.file_id AND r.is_primary = 1 AND r.original_size = v.size_bytes
				  AND o.account_id = v.account_id AND o.remote_id = v.remote_id AND o.owned = 1)`,
		"files for review without their object": `SELECT COUNT(*) FROM received_files w WHERE w.status = 'waiting'
			AND NOT EXISTS (SELECT 1 FROM objects o WHERE o.account_id = w.account_id AND o.remote_id = w.remote_id AND o.owned = 1)`,
		"objects that nothing needs": `SELECT COUNT(*) FROM objects o
			WHERE NOT (` + unused + `) AND NOT EXISTS (SELECT 1 FROM representations r WHERE r.object_id = o.id)
			  AND NOT EXISTS (SELECT 1 FROM received_files w WHERE w.status = 'waiting' AND w.account_id = o.account_id AND w.remote_id = o.remote_id)`,
		"objects in use that are to be deleted": `SELECT COUNT(*) FROM objects o WHERE (` + unused + `)
			AND EXISTS (SELECT 1 FROM representations r WHERE r.object_id = o.id)`,
	} {
		var n int64
		if err := q.QueryRowContext(ctx, query).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return fmt.Errorf("%d %s", n, what)
		}
	}
	return nil
}

// putObject records bytes at a provider and returns the object's id.
func putObject(ctx context.Context, tx *sql.Tx, accountID int64, remoteID string, size int64, sha256 string, owned bool) (int64, error) {
	var id int64
	err := tx.QueryRowContext(ctx,
		`INSERT INTO objects (account_id, remote_id, stored_size, sha256, owned, created_at) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT (account_id, remote_id) DO UPDATE SET stored_size = excluded.stored_size, sha256 = excluded.sha256,
			provider_hash = '', status = 'available', owned = MAX(owned, excluded.owned), verified_at = NULL,
			check_after = 0, changed_hash = '', delete_after = 0
		 RETURNING id`, accountID, remoteID, size, sha256, owned, time.Now().Unix()).Scan(&id)
	return id, err
}

// setContent records what holds a file's current content.
func setContent(ctx context.Context, tx *sql.Tx, fileID, accountID int64, remoteID string, size int64, sha256 string, owned bool) error {
	object, err := putObject(ctx, tx, accountID, remoteID, size, sha256, owned)
	if err != nil {
		return err
	}
	// Updated if there is one: deleting it would take the object along.
	res, err := tx.ExecContext(ctx, `UPDATE representations SET object_id = ?, original_size = ?, original_sha256 = ?,
		kind = 'original', encoding = 'identity', etag = '', compress = '', compress_tries = 0, compress_after = 0
		WHERE file_id = ? AND version_id IS NULL AND is_primary = 1`, object, size, sha256, fileID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO representations (file_id, object_id, original_size, original_sha256, created_at)
		VALUES (?, ?, ?, ?, ?)`, fileID, object, size, sha256, time.Now().Unix())
	return err
}

// Stored is where the content of a file or version can be read.
type Stored struct {
	AccountID int64
	RemoteID  string
	SizeBytes int64  // of the content
	StoredAs  int64  // how large the object is
	Zstd      bool   // it's compressed; see package zst
	ETag      string // "": the one that follows from the rest
}

// StoredContent returns where to read a file, or an older version of it (0: its
// current content). ErrNotFound: nowhere, as its account was disconnected.
func (s *Store) StoredContent(ctx context.Context, fileID, version int64) (Stored, error) {
	var c Stored
	err := s.db.QueryRowContext(ctx,
		`SELECT o.account_id, o.remote_id, r.original_size, o.stored_size, r.encoding = 'zstd', r.etag FROM representations r JOIN objects o ON o.id = r.object_id
		  WHERE r.file_id = ? AND r.version_id IS ?
		  ORDER BY o.status = 'available' DESC, r.is_primary DESC, r.id LIMIT 1`, fileID, idOrNull(version)).
		Scan(&c.AccountID, &c.RemoteID, &c.SizeBytes, &c.StoredAs, &c.Zstd, &c.ETag)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return c, err
}

func idOrNull(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

// ClaimDeletion says which bytes may be deleted at their provider now that
// these files, versions and received files go. It's the only way to that:
//
//   - remove lists those whose object is theirs alone. It's marked, so that
//     Forget and ForgetReceived remove it. If its provider doesn't delete it,
//     KeepObjects takes the mark away.
//   - done lists those with nothing to delete. If something else needs the
//     same object, they're removed from the database here, at once, so that of
//     two that share one, the second gets it.
//
// The others are refused: UniDisk didn't store them, or they have other content
// by now.
func (s *Store) ClaimDeletion(ctx context.Context, items []StoredObject) (remove, done []StoredObject, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, o := range items {
		var object int64
		var owned bool
		var at StoredObject
		row := tx.QueryRowContext(ctx, `SELECT o.id, o.owned, o.account_id, o.remote_id FROM representations r JOIN objects o ON o.id = r.object_id
			WHERE r.file_id = ? AND r.version_id IS ? AND r.is_primary = 1`, o.FileID, idOrNull(o.VersionID))
		if o.Received {
			row = tx.QueryRowContext(ctx, `SELECT o.id, o.owned, o.account_id, o.remote_id FROM objects o
				JOIN received_files w ON w.account_id = o.account_id AND w.remote_id = o.remote_id AND w.status = 'waiting' WHERE w.id = ?`, o.FileID)
		}
		err := row.Scan(&object, &owned, &at.AccountID, &at.RemoteID)
		if errors.Is(err, sql.ErrNoRows) { // its account was disconnected
			done = append(done, o)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if !owned || at.AccountID != o.AccountID || at.RemoteID != o.RemoteID {
			log.Printf("delete: refused for file %d on account %d: not stored by UniDisk, or replaced meanwhile", o.FileID, o.AccountID)
			continue
		}
		var shared bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM representations r JOIN files f ON f.id = r.file_id
				WHERE r.object_id = ? AND f.origin = 'managed' AND (? OR r.file_id <> ? OR r.version_id IS NOT ?))
			OR EXISTS (SELECT 1 FROM received_files w WHERE w.account_id = ? AND w.remote_id = ? AND w.status = 'waiting' AND NOT (? AND w.id = ?))`,
			object, o.Received, o.FileID, idOrNull(o.VersionID), o.AccountID, o.RemoteID, o.Received, o.FileID).Scan(&shared); err != nil {
			return nil, nil, err
		}
		if !shared {
			if _, err := tx.ExecContext(ctx, `UPDATE objects SET status = 'deleting' WHERE id = ?`, object); err != nil {
				return nil, nil, err
			}
			remove = append(remove, o)
			continue
		}
		query, id := `DELETE FROM files WHERE id = ?`, o.FileID
		if o.Received {
			query = `DELETE FROM received_files WHERE id = ?`
		} else if o.VersionID != 0 {
			query, id = `DELETE FROM file_versions WHERE id = ?`, o.VersionID
		}
		if _, err := tx.ExecContext(ctx, query, id); err != nil {
			return nil, nil, err
		}
		done = append(done, o)
	}
	return remove, done, tx.Commit()
}

// KeepObjects takes back what ClaimDeletion marked, as the bytes are still there.
// Whether they were missing or changed is checked again.
func (s *Store) KeepObjects(ctx context.Context, items []StoredObject) error {
	for _, o := range items {
		if _, err := s.db.ExecContext(ctx, `UPDATE objects SET status = 'available', check_after = 0
			WHERE account_id = ? AND remote_id = ? AND status = 'deleting' AND delete_after = 0`, o.AccountID, o.RemoteID); err != nil {
			return err
		}
	}
	return nil
}

// KeepAllObjects takes back the marks of deletions that a restart cut off. Only
// for the start, when nothing is being deleted.
func (s *Store) KeepAllObjects(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE objects SET status = 'available', check_after = 0 WHERE status = 'deleting' AND delete_after = 0`)
	return err
}
