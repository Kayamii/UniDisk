package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ErrScanActive is returned by CreateScan when the account already has a
// queued or running scan; the active scan is returned alongside it.
var ErrScanActive = errors.New("a scan is already in progress for this account")

// scansKept is how many finished scans are retained per account (history
// for the status display; older rows are pruned when a scan finishes).
const scansKept = 10

// ErrScanEnded is returned when recording something for a scan that is no
// longer queued or running, because it was cancelled meanwhile.
var ErrScanEnded = errors.New("the scan has ended")

const scanCols = `id, account_id, requested_by, status, items_seen, items_added,
	items_updated, items_removed, folders_done, folders_total, error, created_at, started_at, updated_at, finished_at`

func scanScan(row interface{ Scan(...any) error }) (*Scan, error) {
	var sc Scan
	err := row.Scan(&sc.ID, &sc.AccountID, &sc.RequestedBy, &sc.Status, &sc.ItemsSeen,
		&sc.ItemsAdded, &sc.ItemsUpdated, &sc.ItemsRemoved,
		&sc.FoldersDone, &sc.FoldersTotal, &sc.Error, &sc.CreatedAt, &sc.StartedAt,
		&sc.UpdatedAt, &sc.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &sc, nil
}

// CreateScan queues a new scan of an account, starting at its root folder.
// If the account already has an active scan it returns that scan together
// with ErrScanActive.
func (s *Store) CreateScan(ctx context.Context, accountID int64, requestedBy *int64) (*Scan, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := tx.ExecContext(ctx,
		`INSERT INTO scans (account_id, requested_by, status, folders_total, updated_at)
		 VALUES (?, ?, 'queued', 1, ?)`, accountID, requestedBy, time.Now().UTC())
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			_ = tx.Rollback()
			active, aerr := s.activeScanFor(ctx, accountID)
			if aerr != nil {
				return nil, aerr
			}
			return active, ErrScanActive
		}
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO scan_queue (scan_id, remote_id) VALUES (?, '')`, id); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return s.ScanByID(ctx, id)
}

func (s *Store) activeScanFor(ctx context.Context, accountID int64) (*Scan, error) {
	return scanScan(s.db.QueryRowContext(ctx,
		`SELECT `+scanCols+` FROM scans
		 WHERE account_id = ? AND status IN ('queued', 'running')`, accountID))
}

// ScanByID fetches one scan.
func (s *Store) ScanByID(ctx context.Context, id int64) (*Scan, error) {
	return scanScan(s.db.QueryRowContext(ctx, `SELECT `+scanCols+` FROM scans WHERE id = ?`, id))
}

// LatestScans returns the most recent scan of every account that has one.
func (s *Store) LatestScans(ctx context.Context) ([]*Scan, error) {
	return s.queryScans(ctx,
		`SELECT `+scanCols+` FROM scans
		 WHERE id IN (SELECT MAX(id) FROM scans GROUP BY account_id)
		 ORDER BY account_id`)
}

// ActiveScans returns queued and running scans (to resume after a restart).
func (s *Store) ActiveScans(ctx context.Context) ([]*Scan, error) {
	return s.queryScans(ctx,
		`SELECT `+scanCols+` FROM scans WHERE status IN ('queued', 'running') ORDER BY id`)
}

func (s *Store) queryScans(ctx context.Context, q string, args ...any) ([]*Scan, error) {
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []*Scan{}
	for rows.Next() {
		sc, err := scanScan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// MarkScanRunning records that a worker picked the scan up.
func (s *Store) MarkScanRunning(ctx context.Context, id int64) error {
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx,
		`UPDATE scans SET status = 'running', started_at = COALESCE(started_at, ?), updated_at = ?
		 WHERE id = ? AND status IN ('queued', 'running')`, now, now, id)
	return err
}

// EnsureAccountRoot creates (or refreshes) the folder under which an
// account's discovered content appears: a top-level node named after the
// account, standing for the provider's own root. It returns the node id.
func (s *Store) EnsureAccountRoot(ctx context.Context, scanID int64, a *Account) (int64, error) {
	now := time.Now().UTC()
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO files (user_id, parent_id, name, is_dir, mime_type, account_id, remote_id,
			origin, discovered_at, last_seen_scan_id, created_at, updated_at)
		 VALUES (?, NULL, ?, 1, 'inode/directory', ?, '', 'discovered', ?, ?, ?, ?)
		 ON CONFLICT (account_id, remote_id) WHERE origin = 'discovered' DO UPDATE SET
			name = excluded.name, last_seen_scan_id = excluded.last_seen_scan_id`,
		a.UserID, a.DisplayName, a.ID, now, scanID, now, now)
	if err != nil {
		return 0, err
	}
	var id int64
	err = s.db.QueryRowContext(ctx,
		`SELECT id FROM files WHERE account_id = ? AND remote_id = '' AND origin = 'discovered'`, a.ID).Scan(&id)
	return id, err
}

// NextScanFolder returns the folder (and page token) the scan should list
// next. It resumes the folder in progress, otherwise claims the next queued
// one. ok is false when every queued folder has been listed.
func (s *Store) NextScanFolder(ctx context.Context, scanID int64) (folder, pageToken string, ok bool, err error) {
	var cur, tok sql.NullString
	if err := s.db.QueryRowContext(ctx,
		`SELECT current_folder, page_token FROM scans WHERE id = ?`, scanID).Scan(&cur, &tok); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", false, ErrNotFound
		}
		return "", "", false, err
	}
	if cur.Valid {
		return cur.String, tok.String, true, nil
	}
	err = s.db.QueryRowContext(ctx,
		`SELECT remote_id FROM scan_queue WHERE scan_id = ? AND done = 0 ORDER BY rowid LIMIT 1`,
		scanID).Scan(&folder)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	if _, err := s.db.ExecContext(ctx,
		`UPDATE scans SET current_folder = ?, page_token = '' WHERE id = ?`, folder, scanID); err != nil {
		return "", "", false, err
	}
	return folder, "", true, nil
}

// DiscoveredItem is one provider object as recorded by a scan. Values are
// expected to be sanitized by the caller.
type DiscoveredItem struct {
	RemoteID     string
	Name         string
	IsDir        bool
	Size         int64
	MimeType     string
	CreatedAt    *time.Time
	ModifiedAt   *time.Time
	Downloadable bool
}

// ScanPage is one page of a folder listing to record.
type ScanPage struct {
	ScanID    int64
	Account   *Account
	Folder    string // provider id of the listed folder ('' = account root)
	Items     []DiscoveredItem
	NextToken string // '' = the folder is fully listed
}

// ScanPageResult reports what CommitScanPage did.
type ScanPageResult struct {
	// SkippedManaged is true when the page contained objects that are
	// already UniDisk-managed files or older versions of them (they are never
	// re-indexed).
	SkippedManaged bool
}

// CommitScanPage records one listed page in a single short transaction:
// upserts the discovered items under the folder's node, queues new
// subfolders, and advances the scan's position. UniDisk-managed files that
// the provider lists are left untouched, so nothing is indexed twice.
func (s *Store) CommitScanPage(ctx context.Context, p ScanPage) (ScanPageResult, error) {
	var result ScanPageResult
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return result, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := requireActive(ctx, tx, p.ScanID); err != nil {
		return result, err
	}

	var parentID int64
	err = tx.QueryRowContext(ctx,
		`SELECT id FROM files WHERE account_id = ? AND remote_id = ? AND origin = 'discovered' AND is_dir = 1`,
		p.Account.ID, p.Folder).Scan(&parentID)
	if errors.Is(err, sql.ErrNoRows) {
		return result, ErrNotFound
	}
	if err != nil {
		return result, err
	}

	now := time.Now().UTC()
	var queued, added, updated int64
	for _, it := range p.Items {
		// '' is reserved for the account root; an item claiming to be its
		// own folder would create a cycle.
		if it.RemoteID == "" || it.RemoteID == p.Folder {
			continue
		}
		// What's known about the object; a managed row comes first.
		var (
			known    = true
			origin   string
			was      DiscoveredItem
			wasIn    sql.NullInt64
			wasMtime sql.NullTime
			seenIn   sql.NullInt64
		)
		err := tx.QueryRowContext(ctx,
			`SELECT origin, name, is_dir, size_bytes, mime_type, parent_id, provider_modified_at, last_seen_scan_id FROM files
			 WHERE account_id = ? AND remote_id = ? ORDER BY origin = 'managed' DESC LIMIT 1`,
			p.Account.ID, it.RemoteID).Scan(&origin, &was.Name, &was.IsDir, &was.Size, &was.MimeType, &wasIn, &wasMtime, &seenIn)
		if errors.Is(err, sql.ErrNoRows) {
			known = false
		} else if err != nil {
			return result, err
		}
		version := false
		if origin != OriginManaged {
			if err := tx.QueryRowContext(ctx,
				`SELECT EXISTS (SELECT 1 FROM file_versions WHERE account_id = ? AND remote_id = ?)
				     OR EXISTS (SELECT 1 FROM received_files WHERE account_id = ? AND remote_id = ? AND status = 'waiting')`,
				p.Account.ID, it.RemoteID, p.Account.ID, it.RemoteID).Scan(&version); err != nil {
				return result, err
			}
		}
		if origin == OriginManaged || version {
			result.SkippedManaged = true
			continue
		}
		// Listed before by this scan: it has several parents (Google Drive), or
		// was moved meanwhile. It stays where it was first; going back and forth
		// would look like a change in every scan.
		if known && seenIn.Valid && seenIn.Int64 == p.ScanID {
			continue
		}
		switch {
		case !known:
			added++
		case was.Name != it.Name || wasIn.Int64 != parentID || was.IsDir != it.IsDir,
			// A folder's own date changes with its content, which is counted
			// already.
			!it.IsDir && (was.Size != it.Size || was.MimeType != it.MimeType || !sameTime(wasMtime, it.ModifiedAt)):
			updated++
		}

		if _, err := tx.ExecContext(ctx,
			`INSERT INTO files (user_id, parent_id, name, is_dir, size_bytes, mime_type, account_id,
				remote_id, origin, remote_parent_id, downloadable, provider_created_at,
				provider_modified_at, discovered_at, last_synced_at, last_seen_scan_id, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'discovered', ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT (account_id, remote_id) WHERE origin = 'discovered' DO UPDATE SET
				updated_at = CASE
					WHEN files.name IS NOT excluded.name
					  OR files.parent_id IS NOT excluded.parent_id
					  OR files.size_bytes IS NOT excluded.size_bytes
					  OR files.provider_modified_at IS NOT excluded.provider_modified_at
					THEN excluded.updated_at ELSE files.updated_at END,
				parent_id = excluded.parent_id,
				name = excluded.name,
				is_dir = excluded.is_dir,
				size_bytes = excluded.size_bytes,
				mime_type = excluded.mime_type,
				remote_parent_id = excluded.remote_parent_id,
				downloadable = excluded.downloadable,
				provider_created_at = excluded.provider_created_at,
				provider_modified_at = excluded.provider_modified_at,
				last_synced_at = excluded.last_synced_at,
				last_seen_scan_id = excluded.last_seen_scan_id`,
			p.Account.UserID, parentID, it.Name, it.IsDir, it.Size, it.MimeType, p.Account.ID,
			it.RemoteID, p.Folder, it.Downloadable, it.CreatedAt, it.ModifiedAt,
			now, now, p.ScanID, now, now); err != nil {
			return result, err
		}
		if it.IsDir {
			res, err := tx.ExecContext(ctx,
				`INSERT OR IGNORE INTO scan_queue (scan_id, remote_id) VALUES (?, ?)`, p.ScanID, it.RemoteID)
			if err != nil {
				return result, err
			}
			if n, _ := res.RowsAffected(); n > 0 {
				queued++
			}
		}
	}

	if result.SkippedManaged {
		if _, err := tx.ExecContext(ctx,
			`UPDATE scan_queue SET held_managed = 1 WHERE scan_id = ? AND remote_id = ?`, p.ScanID, p.Folder); err != nil {
			return result, err
		}
	}

	done := p.NextToken == ""
	if _, err := tx.ExecContext(ctx,
		`UPDATE scans SET
			items_seen = items_seen + ?,
			items_added = items_added + ?,
			items_updated = items_updated + ?,
			folders_total = folders_total + ?,
			folders_done = folders_done + ?,
			current_folder = CASE WHEN ? THEN NULL ELSE current_folder END,
			page_token = CASE WHEN ? THEN NULL ELSE ? END,
			updated_at = ?
		 WHERE id = ?`,
		len(p.Items), added, updated, queued, boolInt(done), done, done, p.NextToken, now, p.ScanID); err != nil {
		return result, err
	}
	if done {
		if _, err := tx.ExecContext(ctx,
			`UPDATE scan_queue SET done = 1 WHERE scan_id = ? AND remote_id = ?`, p.ScanID, p.Folder); err != nil {
			return result, err
		}
	}
	return result, tx.Commit()
}

// SkipScanFolder marks a queued folder as listed without recording anything,
// e.g. when it was deleted in the provider while the scan was running.
func (s *Store) SkipScanFolder(ctx context.Context, scanID int64, folder string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`UPDATE scan_queue SET done = 1 WHERE scan_id = ? AND remote_id = ?`, scanID, folder); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE scans SET current_folder = NULL, page_token = NULL,
			folders_done = folders_done + 1, updated_at = ? WHERE id = ?`, time.Now().UTC(), scanID); err != nil {
		return err
	}
	return tx.Commit()
}

// FinishScan completes a scan that listed every folder. Only then is it safe
// to remove index entries the scan did not see (objects deleted in the
// provider); a failed or interrupted scan never removes anything.
//
// It also prunes folders that only exist because of UniDisk's own files (see
// pruneManagedFolders).
func (s *Store) FinishScan(ctx context.Context, scanID, accountID int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := requireActive(ctx, tx, scanID); err != nil {
		return err
	}

	// Stale rows; their discovered descendants cascade (and are stale too, so
	// counting first counts them all).
	const stale = ` FROM files WHERE account_id = ? AND origin = 'discovered' AND remote_id <> ''
		   AND (last_seen_scan_id IS NULL OR last_seen_scan_id <> ?)`
	var removed int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*)`+stale, accountID, scanID).Scan(&removed); err != nil {
		return err
	}
	if removed > 0 {
		if _, err := tx.ExecContext(ctx, `DELETE`+stale, accountID, scanID); err != nil {
			return err
		}
	}

	if err := pruneManagedFolders(ctx, tx, scanID, accountID); err != nil {
		return err
	}

	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE files SET last_synced_at = ? WHERE account_id = ? AND remote_id = '' AND origin = 'discovered'`,
		now, accountID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`UPDATE scans SET status = 'completed', error = NULL, current_folder = NULL, page_token = NULL,
			items_removed = items_removed + ?, updated_at = ?, finished_at = ? WHERE id = ?`, removed, now, now, scanID); err != nil {
		return err
	}
	if err := endScan(ctx, tx, scanID, accountID); err != nil {
		return err
	}
	return tx.Commit()
}

// requireActive makes sure a scan wasn't cancelled before more is recorded for
// it. That matters most for FinishScan: a cancelled scan has no folders left
// to list, which must not be taken for having seen everything.
func requireActive(ctx context.Context, tx *sql.Tx, scanID int64) error {
	var active bool
	err := tx.QueryRowContext(ctx,
		`SELECT status IN ('queued', 'running') FROM scans WHERE id = ?`, scanID).Scan(&active)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !active {
		return ErrScanEnded
	}
	return err
}

func sameTime(a sql.NullTime, b *time.Time) bool {
	if !a.Valid || b == nil {
		return !a.Valid && b == nil
	}
	return a.Time.Equal(*b)
}

// FailScan records a scan failure. The index is left as it was: entries
// recorded so far are kept and nothing is removed.
func (s *Store) FailScan(ctx context.Context, scanID, accountID int64, msg string) error {
	return s.stopScan(ctx, scanID, accountID, ScanFailed, &msg)
}

// CancelScan ends a scan at someone's request. Like a failed scan, it leaves
// the index as it is.
func (s *Store) CancelScan(ctx context.Context, scanID, accountID int64) error {
	return s.stopScan(ctx, scanID, accountID, ScanCancelled, nil)
}

// ActiveScan returns the account's queued or running scan, or ErrNotFound.
func (s *Store) ActiveScan(ctx context.Context, accountID int64) (*Scan, error) {
	return s.activeScanFor(ctx, accountID)
}

func (s *Store) stopScan(ctx context.Context, scanID, accountID int64, status string, msg *string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := requireActive(ctx, tx, scanID); err != nil {
		return err
	}
	// UniDisk's own uploads on S3 each have a folder, "ab12cd34/". Those this
	// scan found but didn't list yet are known by the key of the upload in them
	// ('0' is the character after '/').
	if _, err := tx.ExecContext(ctx,
		`UPDATE scan_queue SET held_managed = 1
		 WHERE scan_id = ? AND done = 0 AND substr(remote_id, -1) = '/'
		   AND (EXISTS (SELECT 1 FROM files m WHERE m.account_id = ? AND m.origin = 'managed'
			AND m.remote_id > scan_queue.remote_id
			AND m.remote_id < substr(scan_queue.remote_id, 1, length(scan_queue.remote_id) - 1) || '0')
		    OR EXISTS (SELECT 1 FROM file_versions v WHERE v.account_id = ?
			AND v.remote_id > scan_queue.remote_id
			AND v.remote_id < substr(scan_queue.remote_id, 1, length(scan_queue.remote_id) - 1) || '0')
		    OR EXISTS (SELECT 1 FROM received_files r WHERE r.account_id = ? AND r.status = 'waiting'
			AND r.remote_id > scan_queue.remote_id
			AND r.remote_id < substr(scan_queue.remote_id, 1, length(scan_queue.remote_id) - 1) || '0'))`,
		scanID, accountID, accountID, accountID); err != nil {
		return err
	}
	// Pruning only removes empty folders that held UniDisk's own files, so it
	// is safe even when the scan did not finish.
	if err := pruneManagedFolders(ctx, tx, scanID, accountID); err != nil {
		return err
	}
	now := time.Now().UTC()
	if _, err := tx.ExecContext(ctx,
		`UPDATE scans SET status = ?, error = ?, current_folder = NULL, page_token = NULL,
			updated_at = ?, finished_at = ? WHERE id = ?`, status, msg, now, now, scanID); err != nil {
		return err
	}
	if err := endScan(ctx, tx, scanID, accountID); err != nil {
		return err
	}
	return tx.Commit()
}

// pruneManagedFolders removes discovered folders that held UniDisk-managed
// files and ended up empty, and then any ancestors left empty by that. Such a
// folder exists only because of UniDisk's own uploads (S3 stores each upload
// under its own key prefix), so showing it as an empty indexed folder would
// be noise. Which folders qualify is recorded on scan_queue as the scan runs,
// so it survives an interrupted scan. A folder the scan had only just added
// doesn't count as new.
func pruneManagedFolders(ctx context.Context, tx *sql.Tx, scanID, accountID int64) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT remote_id FROM scan_queue WHERE scan_id = ? AND held_managed = 1`, scanID)
	if err != nil {
		return err
	}
	var folders []string
	for rows.Next() {
		var f string
		if err := rows.Scan(&f); err != nil {
			_ = rows.Close()
			return err
		}
		folders = append(folders, f)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, folder := range folders {
		for folder != "" {
			var (
				id     int64
				parent sql.NullString
				fresh  bool
			)
			err := tx.QueryRowContext(ctx,
				`SELECT id, remote_parent_id, COALESCE(discovered_at >= (SELECT created_at FROM scans WHERE id = ?), 0) FROM files
				 WHERE account_id = ? AND remote_id = ? AND origin = 'discovered' AND is_dir = 1
				   AND NOT EXISTS (SELECT 1 FROM files c WHERE c.parent_id = files.id)`,
				scanID, accountID, folder).Scan(&id, &parent, &fresh)
			if errors.Is(err, sql.ErrNoRows) {
				break // gone already, or not empty
			}
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE id = ?`, id); err != nil {
				return err
			}
			if fresh {
				if _, err := tx.ExecContext(ctx,
					`UPDATE scans SET items_added = MAX(items_added - 1, 0) WHERE id = ?`, scanID); err != nil {
					return err
				}
			}
			folder = parent.String
		}
	}
	return nil
}

// endScan drops a finished scan's queue and old scan history.
func endScan(ctx context.Context, tx *sql.Tx, scanID, accountID int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM scan_queue WHERE scan_id = ?`, scanID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx,
		`DELETE FROM scans WHERE account_id = ? AND status NOT IN ('queued', 'running')
		   AND id NOT IN (SELECT id FROM scans WHERE account_id = ? ORDER BY id DESC LIMIT ?)`,
		accountID, accountID, scansKept)
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
