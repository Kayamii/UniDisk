package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Upload sessions (v1.7.0, UD-050): files that are sent in chunks, each in a
// request of its own, so that an upload can go on after a dropped connection,
// a page reload or a restart. The bytes aren't kept here but passed on to a
// provider; the row says how far that got.

// The size of chunks and how long an upload may pause, unless an admin changes
// them, and what they can choose. Some providers want chunks of a certain
// size, so that they can be larger. The time stays below the week after which
// providers forget unfinished uploads.
const (
	DefaultUploadChunkMB  = 8
	MinUploadChunkMB      = 5
	MaxUploadChunkMB      = 60
	DefaultUploadTTLHours = 24
	MaxUploadTTLHours     = 144

	// MaxUploadAge is how long an upload may take altogether.
	MaxUploadAge = 6 * 24 * time.Hour
)

// How many uploads can be on their way at a time, unless an admin changes it,
// and the most they can choose.
const (
	DefaultUploadsPerUser = 4
	MaxUploadsPerUser     = 64
	DefaultUploads        = 32
	MaxUploads            = 512
)

// UploadHistory is how long an upload that ended is listed.
const UploadHistory = 7 * 24 * time.Hour

// maxUploadsListed bounds the list; the newest are on it.
const maxUploadsListed = 200

// Upload session statuses.
const (
	UploadActive    = "active"
	UploadCompleted = "completed"
	UploadFailed    = "failed"    // for good; Error says why
	UploadCancelled = "cancelled" // or expired; only until it's aborted at the provider
)

// ErrUploadOver is returned for an upload that is no longer active.
var ErrUploadOver = errors.New("this upload is over")

func migrateUploads(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		`CREATE TABLE upload_sessions (
			id          TEXT PRIMARY KEY, -- random
			user_id     INTEGER REFERENCES users(id) ON DELETE SET NULL,
			account_id  INTEGER NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
			-- Where the file goes. No foreign keys: if the folder or file is
			-- deleted meanwhile, the upload fails instead of going elsewhere.
			parent_id   INTEGER,
			replace_id  INTEGER, -- the file that gets this as its new content
			on_conflict TEXT    NOT NULL,
			name        TEXT    NOT NULL,
			mime_type   TEXT    NOT NULL,
			size_bytes  INTEGER NOT NULL,
			shares      TEXT    NOT NULL, -- JSON: whom to share it with
			chunk_size  INTEGER NOT NULL,
			offset      INTEGER NOT NULL DEFAULT 0,
			state       TEXT    NOT NULL, -- encrypted; '' once nothing is left at the provider
			status      TEXT    NOT NULL DEFAULT 'active'
			            CHECK (status IN ('active', 'completed', 'failed', 'cancelled')),
			file_id     INTEGER, -- what it became
			replaced    INTEGER NOT NULL DEFAULT 0, -- as a new version of that file
			error       TEXT    NOT NULL DEFAULT '',
			created_at  INTEGER NOT NULL, -- Unix time in seconds, like the others
			updated_at  INTEGER NOT NULL,
			expires_at  INTEGER NOT NULL
		)`,
		`CREATE INDEX idx_upload_sessions_user ON upload_sessions(user_id)`,
		`CREATE INDEX idx_upload_sessions_account ON upload_sessions(account_id)`,
		`CREATE INDEX idx_upload_sessions_expires ON upload_sessions(expires_at)`,
		// Of the current content, in hex, if it was uploaded since this version.
		`ALTER TABLE files ADD COLUMN sha256 TEXT`,
		`ALTER TABLE file_versions ADD COLUMN sha256 TEXT`,
		fmt.Sprintf(`ALTER TABLE settings ADD COLUMN upload_chunk_mb INTEGER NOT NULL DEFAULT %d
			CHECK (upload_chunk_mb BETWEEN %d AND %d)`, DefaultUploadChunkMB, MinUploadChunkMB, MaxUploadChunkMB),
		fmt.Sprintf(`ALTER TABLE settings ADD COLUMN upload_session_ttl_hours INTEGER NOT NULL DEFAULT %d
			CHECK (upload_session_ttl_hours BETWEEN 1 AND %d)`, DefaultUploadTTLHours, MaxUploadTTLHours),
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

func migrateUploadLimits(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		fmt.Sprintf(`ALTER TABLE settings ADD COLUMN max_uploads_per_user INTEGER NOT NULL DEFAULT %d
			CHECK (max_uploads_per_user BETWEEN 1 AND %d)`, DefaultUploadsPerUser, MaxUploadsPerUser),
		fmt.Sprintf(`ALTER TABLE settings ADD COLUMN max_uploads INTEGER NOT NULL DEFAULT %d
			CHECK (max_uploads BETWEEN 1 AND %d)`, DefaultUploads, MaxUploads),
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// UploadSession is a file being sent in chunks.
type UploadSession struct {
	ID         string
	UserID     int64 // 0 if that user is gone
	AccountID  int64
	ParentID   *int64
	ReplaceID  *int64
	OnConflict string
	Name       string
	MimeType   string
	SizeBytes  int64
	Shares     []ShareChange
	ChunkSize  int64
	Offset     int64  // how much is stored
	State      string // encrypted
	Status     string
	FileID     *int64
	Replaced   bool
	Error      string
	CreatedAt  time.Time
	UpdatedAt  time.Time
	ExpiresAt  time.Time

	// For an upload request: UserID is who made that.
	RequestID *int64
	Visitor   string
	ClientKey string // random, from the client: the same one isn't begun twice
	Sender    Sender
}

const uploadSelect = `SELECT id, COALESCE(user_id, 0), account_id, parent_id, replace_id, on_conflict, name, mime_type,
	size_bytes, shares, chunk_size, offset, state, status, file_id, replaced, error, created_at, updated_at, expires_at,
	request_id, visitor, client_key, sender_name, sender_email FROM upload_sessions `

func scanUpload(row interface{ Scan(...any) error }) (*UploadSession, error) {
	var u UploadSession
	var shares string
	var created, updated, expires int64
	err := row.Scan(&u.ID, &u.UserID, &u.AccountID, &u.ParentID, &u.ReplaceID, &u.OnConflict, &u.Name, &u.MimeType,
		&u.SizeBytes, &shares, &u.ChunkSize, &u.Offset, &u.State, &u.Status, &u.FileID, &u.Replaced, &u.Error, &created, &updated, &expires,
		&u.RequestID, &u.Visitor, &u.ClientKey, &u.Sender.Name, &u.Sender.Email)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	u.CreatedAt, u.UpdatedAt, u.ExpiresAt = time.Unix(created, 0).UTC(), time.Unix(updated, 0).UTC(), time.Unix(expires, 0).UTC()
	return &u, json.Unmarshal([]byte(shares), &u.Shares)
}

// CreateUpload records a new upload session. u has everything but the status.
// ErrRequestFull: it's for a request that takes no more, or no more from this
// visitor.
func (s *Store) CreateUpload(ctx context.Context, u *UploadSession) error {
	shares, err := json.Marshal(u.Shares)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO upload_sessions (id, user_id, account_id, parent_id, replace_id, on_conflict, name, mime_type,
			size_bytes, shares, chunk_size, state, created_at, updated_at, expires_at, request_id, visitor, client_key, sender_name, sender_email)
		 SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?
		  WHERE ? IS NULL OR EXISTS (SELECT 1 FROM upload_requests q WHERE q.id = ? AND q.revoked_at IS NULL
			AND `+requestPlaces+` > 0 AND `+visitorUploads+` < ?)`,
		u.ID, u.UserID, u.AccountID, u.ParentID, u.ReplaceID, u.OnConflict, u.Name, u.MimeType,
		u.SizeBytes, string(shares), u.ChunkSize, u.State, u.CreatedAt.Unix(), u.CreatedAt.Unix(), u.ExpiresAt.Unix(),
		u.RequestID, u.Visitor, u.ClientKey, u.Sender.Name, u.Sender.Email,
		u.RequestID, u.RequestID, u.CreatedAt.Unix(), u.Visitor, u.CreatedAt.Unix(), MaxUnfinishedPerVisitor)
	if err := affected(res, err); errors.Is(err, ErrNotFound) {
		return ErrRequestFull
	} else if err != nil {
		return err
	}
	return nil
}

// UploadByKey returns the active upload for a request that a client began with
// a key.
func (s *Store) UploadByKey(ctx context.Context, requestID int64, key string, now time.Time) (*UploadSession, error) {
	return scanUpload(s.db.QueryRowContext(ctx,
		uploadSelect+`WHERE request_id = ? AND client_key = ? AND status = 'active' AND expires_at > ?`, requestID, key, now.Unix()))
}

// UploadByID returns a user's upload session. One that was cancelled or has
// expired is ErrNotFound.
func (s *Store) UploadByID(ctx context.Context, userID int64, id string, now time.Time) (*UploadSession, error) {
	return scanUpload(s.db.QueryRowContext(ctx,
		uploadSelect+`WHERE id = ? AND user_id = ? AND (status IN ('completed', 'failed') OR (status = 'active' AND expires_at > ?))`, id, userID, now.Unix()))
}

// Uploads lists a user's sessions, without those for their upload requests:
// unfinished ones, then what ended within UploadHistory, the last used first.
func (s *Store) Uploads(ctx context.Context, userID int64, now time.Time) ([]*UploadSession, error) {
	return s.uploads(ctx, `WHERE user_id = ? AND request_id IS NULL AND ((status = 'active' AND expires_at > ?) OR (status IN ('completed', 'failed') AND updated_at > ?))
		ORDER BY status = 'active' DESC, updated_at DESC, id LIMIT ?`, userID, now.Unix(), now.Add(-UploadHistory).Unix(), maxUploadsListed)
}

// AdvanceUpload records that a session's chunks up to offset are stored.
func (s *Store) AdvanceUpload(ctx context.Context, id string, offset int64, state string, now, expires time.Time) error {
	return s.changeUpload(ctx, `UPDATE upload_sessions SET offset = ?, state = ?, error = '', updated_at = ?, expires_at = ?
		WHERE id = ? AND status = 'active'`, offset, state, now.Unix(), expires.Unix(), id)
}

// KeepUpload makes sure that a session doesn't expire before a chunk of it is
// stored.
func (s *Store) KeepUpload(ctx context.Context, id string, until time.Time) error {
	return s.changeUpload(ctx, `UPDATE upload_sessions SET error = '', expires_at = MAX(expires_at, ?)
		WHERE id = ? AND status = 'active'`, until.Unix(), id)
}

// NoteUploadError records why the last chunk wasn't stored. It can be sent again.
func (s *Store) NoteUploadError(ctx context.Context, id, why string) error {
	return s.changeUpload(ctx, `UPDATE upload_sessions SET error = ? WHERE id = ? AND status = 'active'`, why, id)
}

// completeUpload records what a session became, along with that file, so that
// there's never one without the other. It stays for a while, for the history,
// and as the answer that says so may get lost.
func completeUpload(ctx context.Context, tx *sql.Tx, id string, fileID *int64, replaced bool) error {
	if id == "" {
		return nil
	}
	res, err := tx.ExecContext(ctx, `UPDATE upload_sessions SET status = 'completed', offset = size_bytes, state = '', error = '',
		file_id = ?, replaced = ?, updated_at = ? WHERE id = ? AND status = 'active'`, fileID, replaced, time.Now().Unix(), id)
	if err := affected(res, err); errors.Is(err, ErrNotFound) {
		return ErrUploadOver
	} else if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE upload_requests SET received = received + 1, last_used_at = ?
		WHERE id = (SELECT request_id FROM upload_sessions WHERE id = ?)`, time.Now().Unix(), id)
	return err
}

// FailUpload ends a session for good. why is told to its user.
func (s *Store) FailUpload(ctx context.Context, id, why string, now time.Time) error {
	return s.changeUpload(ctx, `UPDATE upload_sessions SET status = 'failed', error = ?, updated_at = ?
		WHERE id = ? AND status = 'active'`, why, now.Unix(), id)
}

// CancelUpload ends a session that its user gave up.
func (s *Store) CancelUpload(ctx context.Context, id string, now time.Time) error {
	return s.changeUpload(ctx, `UPDATE upload_sessions SET status = 'cancelled', updated_at = ?
		WHERE id = ? AND status = 'active'`, now.Unix(), id)
}

// uploadExpired says, with the time as both parameters, that a session's time
// is over, or that of the request it's for.
const uploadExpired = `(expires_at <= ? OR request_id IN (SELECT id FROM upload_requests WHERE expires_at <= ?))`

// ExpireUpload ends a session unless a chunk came in time after all.
func (s *Store) ExpireUpload(ctx context.Context, id string, now time.Time) error {
	return s.changeUpload(ctx, `UPDATE upload_sessions SET status = 'cancelled', updated_at = ?
		WHERE id = ? AND status = 'active' AND `+uploadExpired, now.Unix(), id, now.Unix(), now.Unix())
}

func (s *Store) changeUpload(ctx context.Context, query string, args ...any) error {
	res, err := s.db.ExecContext(ctx, query, args...)
	if err := affected(res, err); errors.Is(err, ErrNotFound) {
		return ErrUploadOver
	} else if err != nil {
		return err
	}
	return nil
}

// UploadAborted records that nothing is left of a session at its provider. A
// cancelled one is forgotten.
func (s *Store) UploadAborted(ctx context.Context, id string) error {
	if _, err := s.db.ExecContext(ctx, `DELETE FROM upload_sessions WHERE id = ? AND status = 'cancelled'`, id); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE upload_sessions SET state = '' WHERE id = ? AND status <> 'active'`, id)
	return err
}

// ExpiredUploads lists the active sessions whose time is over.
func (s *Store) ExpiredUploads(ctx context.Context, now time.Time) ([]*UploadSession, error) {
	return s.uploads(ctx, `WHERE status = 'active' AND `+uploadExpired, now.Unix(), now.Unix())
}

// UploadsToAbort lists the sessions that ended but may still take up space at
// their provider.
func (s *Store) UploadsToAbort(ctx context.Context) ([]*UploadSession, error) {
	return s.uploads(ctx, `WHERE status <> 'active' AND state <> ''`)
}

// UploadsFor lists the sessions for an upload request that may take up space at
// their provider.
func (s *Store) UploadsFor(ctx context.Context, requestID int64) ([]*UploadSession, error) {
	return s.uploads(ctx, `WHERE request_id = ? AND state <> ''`, requestID)
}

// UploadsTo lists the sessions that may take up space at an account.
func (s *Store) UploadsTo(ctx context.Context, accountID int64) ([]*UploadSession, error) {
	return s.uploads(ctx, `WHERE account_id = ? AND state <> ''`, accountID)
}

func (s *Store) uploads(ctx context.Context, where string, args ...any) ([]*UploadSession, error) {
	rows, err := s.db.QueryContext(ctx, uploadSelect+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*UploadSession
	for rows.Next() {
		u, err := scanUpload(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ForgetUploads removes sessions that ended UploadHistory ago, and those that could
// not be aborted for so long that their provider has dropped them.
func (s *Store) ForgetUploads(ctx context.Context, now time.Time) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM upload_sessions
		WHERE status <> 'active' AND ((state = '' AND updated_at <= ?) OR updated_at <= ?)`,
		now.Add(-UploadHistory).Unix(), now.Add(-2*MaxUploadAge).Unix())
	return err
}

// ActiveUploads counts the sessions a user has open, without those for their
// upload requests.
func (s *Store) ActiveUploads(ctx context.Context, userID int64, now time.Time) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM upload_sessions
		WHERE user_id = ? AND request_id IS NULL AND status = 'active' AND expires_at > ?`, userID, now.Unix()).Scan(&n)
	return n, err
}

// UploadHoldsParts reports whether a session may still have parts stored
// somewhere: it's not over, or wasn't cleaned up yet.
func (s *Store) UploadHoldsParts(ctx context.Context, id string) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM upload_sessions WHERE id = ? AND (status = 'active' OR state <> ''))`, id).Scan(&found)
	return found, err
}
