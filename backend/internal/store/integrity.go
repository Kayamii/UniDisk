package store

import (
	"context"
	"time"
)

// Whether what UniDisk stored is still there (v1.9.0, UD-071). Only objects it
// put there itself are checked: others are expected to change, and scans follow
// that.

const (
	verifyEvery        = 30 * 24 * time.Hour
	verifyProblemEvery = 20 * time.Hour // it may be back
)

// Verifiable is an object to be checked.
type Verifiable struct {
	ID           int64
	AccountID    int64
	RemoteID     string
	Size         int64
	SHA256       string // "": not known
	ProviderHash string // when it was last checked; "": not yet
	Status       string
}

// VerifiableObjects lists objects of an account that are to be checked: those
// with a problem, then those never checked, then those not checked for longest.
// With onlyProblems it's just the first, however recently they were checked.
func (s *Store) VerifiableObjects(ctx context.Context, accountID int64, now time.Time, limit int, onlyProblems bool) ([]Verifiable, error) {
	const columns = `SELECT id, account_id, remote_id, stored_size, sha256, provider_hash, status FROM objects `
	problemsBefore := now.Add(-verifyProblemEvery)
	if onlyProblems {
		problemsBefore = now.Add(time.Hour) // all
	}
	out, err := s.verifiable(ctx, columns+`WHERE account_id = ? AND status IN ('missing', 'changed') AND owned = 1
		AND (verified_at IS NULL OR verified_at < ?) ORDER BY verified_at LIMIT ?`, accountID, problemsBefore.Unix(), limit)
	if err != nil || onlyProblems || len(out) >= limit {
		return out, err
	}
	more, err := s.verifiable(ctx, columns+`WHERE account_id = ? AND owned = 1 AND status = 'available'
		AND (verified_at IS NULL OR verified_at < ?) ORDER BY verified_at LIMIT ?`, accountID, now.Add(-verifyEvery).Unix(), limit-len(out))
	return append(out, more...), err
}

func (s *Store) verifiable(ctx context.Context, query string, args ...any) ([]Verifiable, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Verifiable
	for rows.Next() {
		var v Verifiable
		if err := rows.Scan(&v.ID, &v.AccountID, &v.RemoteID, &v.Size, &v.SHA256, &v.ProviderHash, &v.Status); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// The results of a check.
const (
	ObjectAvailable = "available"
	ObjectMissing   = "missing"
	ObjectChanged   = "changed" // it has another content than UniDisk stored
)

// SetVerified records the result of a check, unless the object is being deleted
// or was replaced meanwhile.
func (s *Store) SetVerified(ctx context.Context, v Verifiable, status, providerHash string, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `UPDATE objects SET status = ?, provider_hash = ?, verified_at = ?
		WHERE id = ? AND account_id = ? AND remote_id = ? AND stored_size = ? AND sha256 = ? AND status <> 'deleting'`,
		status, providerHash, now.Unix(), v.ID, v.AccountID, v.RemoteID, v.Size, v.SHA256)
	return err
}

// Problem is a file, or an older version of it, whose content isn't at its
// provider any more as UniDisk stored it.
type Problem struct {
	Status    string `json:"status"` // ObjectMissing or ObjectChanged
	AccountID int64  `json:"account_id"`
	Name      string `json:"name"`
	SizeBytes int64  `json:"size_bytes"`
	// FileID is nil for a file that waits for review, as it has none yet.
	FileID     *int64    `json:"file_id"`
	OldVersion bool      `json:"old_version"`
	InTrash    bool      `json:"in_trash"`
	Folder     string    `json:"folder"` // its name; "" at the top
	Owner      string    `json:"owner"`
	CheckedAt  time.Time `json:"checked_at"`
}

// Integrity says how the checks are going.
type Integrity struct {
	Objects  int64     `json:"objects"` // that UniDisk stored
	Checked  int64     `json:"checked"` // at least once
	Affected int64     `json:"affected"`
	Problems []Problem `json:"problems"` // the first of them
}

// Integrity counts the objects UniDisk stored and lists files with a problem.
func (s *Store) Integrity(ctx context.Context, limit int) (*Integrity, error) {
	out := &Integrity{Problems: []Problem{}}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*), COUNT(verified_at) FROM objects WHERE owned = 1`).Scan(&out.Objects, &out.Checked); err != nil {
		return nil, err
	}
	const affected = `
		SELECT o.status, o.account_id, f.name, r.original_size AS size, f.id AS file, r.version_id IS NOT NULL AS old, f.trash_id IS NOT NULL AS trashed,
		       COALESCE(p.name, '') AS folder, COALESCE(u.email, '') AS owner, o.verified_at AS at
		  FROM objects o JOIN representations r ON r.object_id = o.id JOIN files f ON f.id = r.file_id
		  LEFT JOIN files p ON p.id = f.parent_id LEFT JOIN users u ON u.id = f.user_id
		 WHERE o.status IN ('missing', 'changed')
		UNION ALL
		SELECT o.status, o.account_id, w.name, w.size_bytes, NULL, 0, 0, COALESCE(p.name, ''), '', o.verified_at
		  FROM objects o JOIN received_files w ON w.account_id = o.account_id AND w.remote_id = o.remote_id AND w.status = 'waiting'
		  JOIN upload_requests q ON q.id = w.request_id LEFT JOIN files p ON p.id = q.folder_id
		 WHERE o.status IN ('missing', 'changed')`
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM (`+affected+`)`).Scan(&out.Affected); err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM (`+affected+`) ORDER BY name COLLATE NOCASE, file, old LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var p Problem
		var at int64
		if err := rows.Scan(&p.Status, &p.AccountID, &p.Name, &p.SizeBytes, &p.FileID, &p.OldVersion, &p.InTrash, &p.Folder, &p.Owner, &at); err != nil {
			return nil, err
		}
		p.CheckedAt = time.Unix(at, 0).UTC()
		out.Problems = append(out.Problems, p)
	}
	return out, rows.Err()
}
