package store

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"
)

const accountCols = `id, user_id, provider, display_name, credentials_json,
	status, quota_bytes, used_bytes, priority, created_at, last_checked_at,
	sync_interval_minutes`

// CreateAccount persists a verified provider account and returns it. UserID
// records who connected it; the account itself is part of the shared pool.
func (s *Store) CreateAccount(ctx context.Context, a *Account) (*Account, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO accounts
			(user_id, provider, display_name, credentials_json, status, quota_bytes, used_bytes, priority)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		a.UserID, a.Provider, a.DisplayName, a.CredentialsJSON,
		a.Status, a.QuotaBytes, a.UsedBytes, a.Priority)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.AccountByID(ctx, id)
}

// AccountByID fetches one account from the shared pool.
func (s *Store) AccountByID(ctx context.Context, id int64) (*Account, error) {
	return s.scanAccount(s.db.QueryRowContext(ctx,
		`SELECT `+accountCols+` FROM accounts WHERE id = ?`, id))
}

// ListAccounts returns all pool accounts ordered by routing priority.
func (s *Store) ListAccounts(ctx context.Context) ([]*Account, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+accountCols+` FROM accounts ORDER BY priority ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []*Account
	for rows.Next() {
		a, err := s.scanAccountRows(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// UpdateAccountUsage refreshes the cached quota/used figures and check time.
func (s *Store) UpdateAccountUsage(ctx context.Context, id, quota, used int64) error {
	_, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET quota_bytes = ?, used_bytes = ?, status = 'active',
			last_checked_at = ? WHERE id = ?`,
		quota, used, time.Now(), id)
	return err
}

// SetSyncInterval sets how often an account is scanned again (nil = only by
// hand).
func (s *Store) SetSyncInterval(ctx context.Context, id int64, minutes *int) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET sync_interval_minutes = ? WHERE id = ?`, minutes, id)
	return affected(res, err)
}

// UpdateAccountCredentials replaces an account's (already encrypted)
// credentials, e.g. after an OAuth refresh rotated the refresh token.
func (s *Store) UpdateAccountCredentials(ctx context.Context, id int64, encryptedCreds string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET credentials_json = ? WHERE id = ?`, encryptedCreds, id)
	return affected(res, err)
}

// SetAccountStatus records an account's health ('active' | 'error').
func (s *Store) SetAccountStatus(ctx context.Context, id int64, status string) error {
	res, err := s.db.ExecContext(ctx,
		`UPDATE accounts SET status = ?, last_checked_at = ? WHERE id = ?`, status, time.Now(), id)
	return affected(res, err)
}

// DeleteAccount removes an account. UniDisk-managed files referencing it
// have account_id set to NULL by the foreign-key constraint (the metadata row
// remains but is flagged orphaned by the missing account). The account's
// discovered index is removed with it, in the same transaction: those rows
// only mirror the provider and mean nothing without the account. So are files
// that wait for review there: nobody could accept them. Nothing is
// deleted in the provider itself.
func (s *Store) DeleteAccount(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	// Children cascade from their discovered parents; deleting every
	// discovered row of the account covers the whole tree.
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM files WHERE account_id = ? AND origin = 'discovered'`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM received_files WHERE account_id = ? AND status = 'waiting'`, id); err != nil {
		return err
	}
	res, err := tx.ExecContext(ctx, `DELETE FROM accounts WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return tx.Commit()
}

func (s *Store) scanAccount(row *sql.Row) (*Account, error) {
	var a Account
	err := row.Scan(&a.ID, &a.UserID, &a.Provider, &a.DisplayName, &a.CredentialsJSON,
		&a.Status, &a.QuotaBytes, &a.UsedBytes, &a.Priority, &a.CreatedAt, &a.LastCheckedAt,
		&a.SyncIntervalMinutes)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &a, nil
}

func (s *Store) scanAccountRows(rows *sql.Rows) (*Account, error) {
	var a Account
	err := rows.Scan(&a.ID, &a.UserID, &a.Provider, &a.DisplayName, &a.CredentialsJSON,
		&a.Status, &a.QuotaBytes, &a.UsedBytes, &a.Priority, &a.CreatedAt, &a.LastCheckedAt,
		&a.SyncIntervalMinutes)
	if err != nil {
		return nil, err
	}
	return &a, nil
}

// FileBytesByAccount returns the total size of the files UniDisk knows on
// each of the given accounts: uploaded through UniDisk ('managed'), with their
// older versions and files that wait for review, plus found by a scan
// ('discovered'). An object never has both rows: scans skip objects UniDisk
// manages, and CreateFile removes a discovered row for the same object in its
// own transaction (writes are serialized), so nothing is counted twice. Accounts without files are absent from the map.
func (s *Store) FileBytesByAccount(ctx context.Context, ids []int64) (map[int64]int64, error) {
	out := make(map[int64]int64, len(ids))
	if len(ids) == 0 {
		return out, nil
	}
	marks, args := inList(ids)
	rows, err := s.db.QueryContext(ctx,
		`SELECT account_id, SUM(n) FROM (
			SELECT account_id, SUM(size_bytes) AS n FROM files
			 WHERE is_dir = 0 AND account_id IN (`+marks+`) GROUP BY account_id
			UNION ALL
			SELECT account_id, SUM(size_bytes) FROM file_versions
			 WHERE account_id IN (`+marks+`) GROUP BY account_id
			UNION ALL
			SELECT account_id, SUM(size_bytes) FROM received_files
			 WHERE status = 'waiting' AND account_id IN (`+marks+`) GROUP BY account_id
		 ) GROUP BY account_id`, slices.Concat(args, args, args)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}
