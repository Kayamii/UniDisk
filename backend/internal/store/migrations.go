package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"
)

// Schema evolution.
//
// schema.sql is the v1.0.0 baseline and is applied on every boot with
// CREATE ... IF NOT EXISTS. Do not change it: every later change is a
// numbered migration below, applied in order and recorded in SQLite's
// PRAGMA user_version. Fresh installs run the same migrations as upgrades, so
// both paths are exercised by the same code.
//
// Before migrating a database that already holds data, a full copy is written
// next to it (VACUUM INTO). Rolling back an upgrade means stopping UniDisk and
// restoring that copy; see docs/UPGRADING.md.

type migration struct {
	version int
	name    string
	// rebuildsTables is set for migrations that recreate a table. SQLite's
	// procedure for that requires foreign-key enforcement to be off (it can
	// only be toggled outside a transaction); integrity is re-checked with
	// PRAGMA foreign_key_check before the migration commits.
	rebuildsTables bool
	up             func(ctx context.Context, tx *sql.Tx) error
}

var migrations = []migration{
	{version: 1, name: "files: origin and provider metadata", rebuildsTables: true, up: migrateFilesDiscovery},
	{version: 2, name: "scans", up: migrateScans},
	{version: 3, name: "file access and sharing", up: migrateFileAccess},
	{version: 4, name: "default upload visibility", up: migrateUploadVisibility},
	{version: 5, name: "scheduled scans and change counts", rebuildsTables: true, up: migrateScheduledScans},
	{version: 6, name: "search index", up: migrateSearchIndex},
	{version: 7, name: "recent files and favorites", up: migratePersonalLists},
	{version: 8, name: "recycle bin", up: migrateTrash},
	{version: 9, name: "file versions", up: migrateVersions},
	{version: 10, name: "upload sessions and checksums", up: migrateUploads},
	{version: 11, name: "upload limits", up: migrateUploadLimits},
	{version: 12, name: "limits for folder downloads", up: migrateZipLimits},
	{version: 13, name: "public link options and history", up: migrateLinkOptions},
	{version: 14, name: "upload requests", up: migrateUploadRequests},
	{version: 15, name: "stored objects", up: migrateObjects},
	{version: 16, name: "background jobs", up: migrateJobs},
	{version: 17, name: "compression", up: migrateCompression},
}

// SchemaVersion is the schema version this binary expects.
func SchemaVersion() int { return migrations[len(migrations)-1].version }

func (s *Store) migrate(ctx context.Context, path string) error {
	// One dedicated connection: PRAGMA foreign_keys is per connection.
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	var current int
	if err := conn.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&current); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	latest := SchemaVersion()
	if current > latest {
		return fmt.Errorf("database schema is version %d but this UniDisk build only knows up to %d; "+
			"run a newer UniDisk or restore a backup made before upgrading", current, latest)
	}
	if current == latest {
		return nil
	}

	if hasData, err := databaseHasData(ctx, conn); err != nil {
		return err
	} else if hasData && path != "" && !strings.HasPrefix(path, ":memory:") {
		backup := fmt.Sprintf("%s.pre-v%d-%s.bak", path, latest, time.Now().UTC().Format("20060102T150405Z"))
		if _, err := conn.ExecContext(ctx, `VACUUM INTO ?`, backup); err != nil {
			return fmt.Errorf("back up database before migrating: %w", err)
		}
		log.Printf("database backed up to %s before migrating schema v%d → v%d", backup, current, latest)
	}

	for _, m := range migrations {
		if m.version <= current {
			continue
		}
		if err := applyMigration(ctx, conn, m); err != nil {
			return fmt.Errorf("migration %d (%s): %w", m.version, m.name, err)
		}
		log.Printf("applied schema migration %d: %s", m.version, m.name)
	}
	return nil
}

func applyMigration(ctx context.Context, conn *sql.Conn, m migration) (err error) {
	if m.rebuildsTables {
		if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
			return err
		}
		defer func() {
			if _, ferr := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`); ferr != nil && err == nil {
				err = ferr
			}
		}()
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if err := m.up(ctx, tx); err != nil {
		return err
	}
	if m.rebuildsTables {
		if err := checkForeignKeys(ctx, tx); err != nil {
			return err
		}
	}
	// PRAGMA does not accept bound parameters; version is a trusted int.
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`PRAGMA user_version = %d`, m.version)); err != nil {
		return err
	}
	return tx.Commit()
}

func checkForeignKeys(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		return fmt.Errorf("foreign key check failed after migration")
	}
	return rows.Err()
}

// databaseHasData reports whether there is anything worth backing up: a
// fresh install has only the seeded roles/settings and no users yet.
func databaseHasData(ctx context.Context, conn *sql.Conn) (bool, error) {
	var n int
	err := conn.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM users) + (SELECT COUNT(*) FROM files)`).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("inspect database: %w", err)
	}
	return n > 0, nil
}

// migrateFilesDiscovery rebuilds the files table (SQLite cannot drop a table
// constraint in place) to:
//
//   - add origin ('managed' = uploaded through UniDisk, 'discovered' = found in
//     a provider by a scan) and the provider metadata a scan records;
//   - replace UNIQUE(parent_id, name) with a partial index with the same
//     semantics that applies only to managed nodes, because providers such as
//     Google Drive allow duplicate names in one folder. (As in v1.0.0, root
//     entries are not covered: SQLite treats NULL parents as distinct.);
//   - make (account_id, remote_id) unique among discovered nodes, so a provider
//     object is indexed at most once. Managed rows are not constrained: v1.0.0
//     could record two rows for one object (OneDrive and pCloud uploads used
//     to overwrite same-named files, returning the same id), and those
//     databases must still upgrade. A plain index serves managed lookups.
//
// The AUTOINCREMENT counter is carried over, so ids of deleted v1.0.0 files
// are never reused.
func migrateFilesDiscovery(ctx context.Context, tx *sql.Tx) error {
	var seq sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT seq FROM sqlite_sequence WHERE name = 'files'`).Scan(&seq); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}

	stmts := []string{
		`CREATE TABLE files_new (
			id          INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			parent_id   INTEGER REFERENCES files(id) ON DELETE CASCADE, -- NULL = root
			name        TEXT NOT NULL,
			is_dir      INTEGER NOT NULL DEFAULT 0,
			size_bytes  INTEGER NOT NULL DEFAULT 0,
			mime_type   TEXT NOT NULL DEFAULT 'application/octet-stream',
			account_id  INTEGER REFERENCES accounts(id) ON DELETE SET NULL,
			remote_id   TEXT,          -- provider object id/key
			created_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at  TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			-- 'managed': created through UniDisk. 'discovered': found in a
			-- provider by a scan; read-only in UniDisk.
			origin      TEXT NOT NULL DEFAULT 'managed' CHECK (origin IN ('managed', 'discovered')),
			-- Discovered nodes only:
			remote_parent_id     TEXT,      -- provider id of the containing folder ('' = account root)
			downloadable         INTEGER NOT NULL DEFAULT 1, -- 0 for objects with no byte content (e.g. Google Docs)
			provider_created_at  TIMESTAMP, -- as reported by the provider, when available
			provider_modified_at TIMESTAMP,
			discovered_at        TIMESTAMP, -- first seen by a scan
			last_synced_at       TIMESTAMP, -- last confirmed by a completed scan
			last_seen_scan_id    INTEGER    -- scan that last confirmed it (removal sweep)
		)`,
		`INSERT INTO files_new
			(id, user_id, parent_id, name, is_dir, size_bytes, mime_type, account_id, remote_id, created_at, updated_at)
		 SELECT id, user_id, parent_id, name, is_dir, size_bytes, mime_type, account_id, remote_id, created_at, updated_at
		 FROM files`,
		`DROP TABLE files`,
		`ALTER TABLE files_new RENAME TO files`,
		`CREATE INDEX idx_files_parent ON files(parent_id)`,
		`CREATE INDEX idx_files_account ON files(account_id)`,
		`CREATE INDEX idx_files_remote ON files(account_id, remote_id)`,
		// Same rule as v1.0.0's UNIQUE(parent_id, name), for managed nodes only.
		`CREATE UNIQUE INDEX ux_files_managed_name ON files(parent_id, name) WHERE origin = 'managed'`,
		`CREATE UNIQUE INDEX ux_files_discovered_remote ON files(account_id, remote_id) WHERE origin = 'discovered'`,
	}
	for _, q := range stmts {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if seq.Valid {
		if _, err := tx.ExecContext(ctx,
			`UPDATE sqlite_sequence SET seq = MAX(seq, ?) WHERE name = 'files'`, seq.Int64); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO sqlite_sequence (name, seq) SELECT 'files', ? WHERE NOT EXISTS
			 (SELECT 1 FROM sqlite_sequence WHERE name = 'files')`, seq.Int64); err != nil {
			return err
		}
	}
	return nil
}

// migrateScans adds discovery scan bookkeeping. scan_queue holds the folders a
// scan still has to list, so a scan interrupted by a restart resumes where it
// stopped instead of starting over.
func migrateScans(ctx context.Context, tx *sql.Tx) error {
	stmts := []string{
		`CREATE TABLE scans (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id     INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			requested_by   INTEGER REFERENCES users(id) ON DELETE SET NULL,
			status         TEXT NOT NULL DEFAULT 'queued'
			               CHECK (status IN ('queued', 'running', 'completed', 'failed')),
			current_folder TEXT,   -- folder being listed (NULL = pick the next queued one)
			page_token     TEXT,   -- provider page token within current_folder
			items_seen     INTEGER NOT NULL DEFAULT 0,
			folders_done   INTEGER NOT NULL DEFAULT 0,
			folders_total  INTEGER NOT NULL DEFAULT 0,
			error          TEXT,   -- user-facing summary; details are logged server-side
			created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			started_at     TIMESTAMP,
			updated_at     TIMESTAMP,
			finished_at    TIMESTAMP
		)`,
		// At most one queued/running scan per account.
		`CREATE UNIQUE INDEX ux_scans_active ON scans(account_id) WHERE status IN ('queued', 'running')`,
		`CREATE INDEX idx_scans_account ON scans(account_id, id)`,
		`CREATE TABLE scan_queue (
			scan_id   INTEGER NOT NULL REFERENCES scans(id) ON DELETE CASCADE,
			remote_id TEXT NOT NULL,             -- provider folder id ('' = account root)
			done      INTEGER NOT NULL DEFAULT 0,
			-- 1 if the folder held UniDisk-managed files (prune it if empty).
			held_managed INTEGER NOT NULL DEFAULT 0,
			PRIMARY KEY (scan_id, remote_id)     -- each folder is listed once per scan
		)`,
		`CREATE INDEX idx_scan_queue_pending ON scan_queue(scan_id, done)`,
	}
	for _, q := range stmts {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}
