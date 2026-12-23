package store

import (
	"context"
	"database/sql"
	"errors"
)

// migrateScheduledScans adds the interval at which an account is scanned
// again, what each scan changed, and the 'cancelled' status (v1.4.0, UD-020).
// SQLite can't change a CHECK in place, so scans is rebuilt. Its AUTOINCREMENT
// counter is carried over: files.last_seen_scan_id refers to scan ids, so one
// must never be used twice.
func migrateScheduledScans(ctx context.Context, tx *sql.Tx) error {
	var seq sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT seq FROM sqlite_sequence WHERE name = 'scans'`).Scan(&seq); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	const old = `id, account_id, requested_by, status, current_folder, page_token, items_seen,
		folders_done, folders_total, error, created_at, started_at, updated_at, finished_at`
	for _, q := range []string{
		`ALTER TABLE accounts ADD COLUMN sync_interval_minutes INTEGER`, // NULL = only by hand
		`CREATE TABLE scans_new (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			account_id     INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			requested_by   INTEGER REFERENCES users(id) ON DELETE SET NULL, -- NULL = started by the schedule
			status         TEXT NOT NULL DEFAULT 'queued'
			               CHECK (status IN ('queued', 'running', 'completed', 'failed', 'cancelled')),
			current_folder TEXT,   -- folder being listed (NULL = pick the next queued one)
			page_token     TEXT,   -- provider page token within current_folder
			items_seen     INTEGER NOT NULL DEFAULT 0,
			items_added    INTEGER NOT NULL DEFAULT 0,
			items_updated  INTEGER NOT NULL DEFAULT 0,
			items_removed  INTEGER NOT NULL DEFAULT 0,
			folders_done   INTEGER NOT NULL DEFAULT 0,
			folders_total  INTEGER NOT NULL DEFAULT 0,
			error          TEXT,   -- user-facing summary; details are logged server-side
			created_at     TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			started_at     TIMESTAMP,
			updated_at     TIMESTAMP,
			finished_at    TIMESTAMP
		)`,
		`INSERT INTO scans_new (` + old + `) SELECT ` + old + ` FROM scans`,
		`DROP TABLE scans`,
		`ALTER TABLE scans_new RENAME TO scans`,
		`CREATE UNIQUE INDEX ux_scans_active ON scans(account_id) WHERE status IN ('queued', 'running')`,
		`CREATE INDEX idx_scans_account ON scans(account_id, id)`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	if !seq.Valid {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sqlite_sequence WHERE name = 'scans'`); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO sqlite_sequence (name, seq) VALUES ('scans', ?)`, seq.Int64)
	return err
}
