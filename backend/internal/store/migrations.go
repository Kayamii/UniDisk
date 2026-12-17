package store

import (
	"context"
	"database/sql"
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
//   - replace UNIQUE(parent_id, name) with a partial index that applies only to
//     managed nodes, because providers such as Google Drive allow duplicate
//     names in one folder. The new index also covers the root folder, which
//     the old constraint missed (SQLite treats NULL parents as distinct);
//   - make (account_id, remote_id) unique so a provider object is indexed at
//     most once, whether it was uploaded through UniDisk or discovered.
func migrateFilesDiscovery(ctx context.Context, tx *sql.Tx) error {
	// Duplicate names at the root were possible before; rename the newer ones
	// ("name (2)", "name (3)", ...) so the stricter index can be created.
	// Only UniDisk's own metadata changes; provider objects are untouched.
	if err := dedupeRootNames(ctx, tx); err != nil {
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
			last_synced_at       TIMESTAMP, -- last confirmed by a scan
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
		// Names are unique within a folder for UniDisk-managed nodes (root
		// included via COALESCE). Discovered nodes mirror the provider.
		`CREATE UNIQUE INDEX ux_files_managed_name ON files(COALESCE(parent_id, 0), name) WHERE origin = 'managed'`,
		`CREATE UNIQUE INDEX ux_files_remote ON files(account_id, remote_id) WHERE remote_id IS NOT NULL`,
	}
	for _, q := range stmts {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

func dedupeRootNames(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT id, name FROM files
		 WHERE parent_id IS NULL AND name IN (
			SELECT name FROM files WHERE parent_id IS NULL GROUP BY name HAVING COUNT(*) > 1)
		 ORDER BY name, id`)
	if err != nil {
		return err
	}
	type node struct {
		id   int64
		name string
	}
	var dups []node
	for rows.Next() {
		var n node
		if err := rows.Scan(&n.id, &n.name); err != nil {
			_ = rows.Close()
			return err
		}
		dups = append(dups, n)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}

	seen := map[string]int{}
	for _, n := range dups {
		seen[n.name]++
		if seen[n.name] == 1 {
			continue // the oldest keeps its name
		}
		for i := seen[n.name]; ; i++ {
			candidate := fmt.Sprintf("%s (%d)", n.name, i)
			var exists int
			if err := tx.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM files WHERE parent_id IS NULL AND name = ?`, candidate).Scan(&exists); err != nil {
				return err
			}
			if exists == 0 {
				if _, err := tx.ExecContext(ctx, `UPDATE files SET name = ? WHERE id = ?`, candidate, n.id); err != nil {
					return err
				}
				log.Printf("migration: renamed duplicate root entry %d %q to %q", n.id, n.name, candidate)
				break
			}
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
