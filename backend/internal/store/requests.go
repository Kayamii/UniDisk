package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Upload requests (v1.8.0, UD-061): whoever has the address can send files into
// a folder without an account, within the limits of the request.
//
// What they send waits until somebody accepts it, unless the request says
// otherwise. Until then it isn't in files at all but in received_files, so
// that no listing, search, link or archive can show it by mistake.

// UploadRequest is an address for sending files into a folder.
type UploadRequest struct {
	ID        int64  `json:"id"`
	Token     string `json:"-"`
	CreatedBy int64  `json:"-"`
	// FolderID is nil once the folder was deleted for good.
	FolderID   *int64 `json:"folder_id"`
	FolderName string `json:"folder_name"`

	Title         string     `json:"title"` // visitors see it, and the message
	Message       string     `json:"message"`
	PasswordHash  string     `json:"-"`
	HasPassword   bool       `json:"has_password"`
	ExpiresAt     *time.Time `json:"expires_at"`
	MaxFiles      int64      `json:"max_files"`
	MaxFileBytes  int64      `json:"max_file_bytes"`
	AllowedExt    []string   `json:"allowed_ext"` // lowercase, without a dot; empty: any
	RequireReview bool       `json:"require_review"`

	Received   int64      `json:"received"` // files, also those rejected
	Waiting    int64      `json:"waiting"`  // of them, for review
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
	RevokedAt  *time.Time `json:"revoked_at"`
}

// Expired reports whether its time is over.
func (q *UploadRequest) Expired(now time.Time) bool {
	return q.ExpiresAt != nil && now.After(*q.ExpiresAt)
}

// Full reports whether it got all the files it takes.
func (q *UploadRequest) Full() bool { return q.Received >= q.MaxFiles }

// Allows reports whether a file may have this name, going by its extension.
func (q *UploadRequest) Allows(name string) bool {
	if len(q.AllowedExt) == 0 {
		return true
	}
	name = strings.ToLower(name)
	for _, ext := range q.AllowedExt {
		if strings.HasSuffix(name, "."+ext) {
			return true
		}
	}
	return false
}

// ErrRequestFull is returned when no more files may be sent.
var ErrRequestFull = errors.New("this request takes no more files")

// Sender is who sent a file, as they say.
type Sender struct {
	Name  string `json:"sender_name"`
	Email string `json:"sender_email"`
}

// ReceivedFile is a file sent for an upload request.
type ReceivedFile struct {
	ID         int64     `json:"id"`
	RequestID  int64     `json:"-"`
	Name       string    `json:"name"`
	SizeBytes  int64     `json:"size_bytes"`
	MimeType   string    `json:"mime_type"`
	SHA256     string    `json:"sha256"`
	Waiting    bool      `json:"waiting"` // for review; else it was added
	ReceivedAt time.Time `json:"received_at"`
	Sender

	AccountID int64  `json:"-"`
	RemoteID  string `json:"-"`
}

func migrateUploadRequests(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		// Times are Unix time in seconds.
		`CREATE TABLE upload_requests (
			id             INTEGER PRIMARY KEY AUTOINCREMENT,
			token          TEXT    NOT NULL UNIQUE,
			created_by     INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			folder_id      INTEGER REFERENCES files(id) ON DELETE SET NULL,
			title          TEXT    NOT NULL,
			message        TEXT    NOT NULL,
			password_hash  TEXT    NOT NULL,
			expires_at     INTEGER,
			max_files      INTEGER NOT NULL CHECK (max_files > 0),
			max_file_bytes INTEGER NOT NULL CHECK (max_file_bytes > 0),
			allowed_ext    TEXT    NOT NULL, -- separated by spaces; '' for any
			require_review INTEGER NOT NULL,
			received       INTEGER NOT NULL DEFAULT 0,
			created_at     INTEGER NOT NULL,
			last_used_at   INTEGER,
			revoked_at     INTEGER
		)`,
		`CREATE INDEX idx_upload_requests_user ON upload_requests(created_by)`,
		`CREATE INDEX idx_upload_requests_folder ON upload_requests(folder_id)`,
		// Those that wait hold bytes at a provider that nothing in files knows;
		// where file_versions are looked at, these are too. The others are
		// only the history, which outlives their account: file_id would say too
		// much, as files come and go.
		`CREATE TABLE received_files (
			id           INTEGER PRIMARY KEY AUTOINCREMENT,
			request_id   INTEGER NOT NULL REFERENCES upload_requests(id) ON DELETE CASCADE,
			status       TEXT    NOT NULL CHECK (status IN ('waiting', 'added')),
			account_id   INTEGER REFERENCES accounts(id) ON DELETE SET NULL,
			remote_id    TEXT    NOT NULL,
			name         TEXT    NOT NULL,
			size_bytes   INTEGER NOT NULL,
			mime_type    TEXT    NOT NULL,
			sha256       TEXT    NOT NULL,
			sender_name  TEXT    NOT NULL,
			sender_email TEXT    NOT NULL,
			received_at  INTEGER NOT NULL,
			CHECK (status <> 'waiting' OR account_id IS NOT NULL)
		)`,
		`CREATE INDEX idx_received_files_request ON received_files(request_id, id)`,
		`CREATE INDEX idx_received_files_remote ON received_files(account_id, remote_id) WHERE status = 'waiting'`,
		`ALTER TABLE upload_sessions ADD COLUMN request_id INTEGER REFERENCES upload_requests(id) ON DELETE SET NULL`,
		`ALTER TABLE upload_sessions ADD COLUMN visitor TEXT NOT NULL DEFAULT ''`, // hashed, as in link_events
		`ALTER TABLE upload_sessions ADD COLUMN client_key TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE upload_sessions ADD COLUMN sender_name TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE upload_sessions ADD COLUMN sender_email TEXT NOT NULL DEFAULT ''`,
		`CREATE INDEX idx_upload_sessions_request ON upload_sessions(request_id) WHERE request_id IS NOT NULL`,
		`CREATE UNIQUE INDEX ux_upload_sessions_key ON upload_sessions(request_id, client_key) WHERE client_key <> '' AND status = 'active'`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

const requestSelect = `SELECT q.id, q.token, q.created_by, q.folder_id, COALESCE(f.name, ''), q.title, q.message, q.password_hash,
	q.expires_at, q.max_files, q.max_file_bytes, q.allowed_ext, q.require_review, q.received, q.created_at, q.last_used_at, q.revoked_at,
	(SELECT COUNT(*) FROM received_files r WHERE r.request_id = q.id AND r.status = 'waiting')
	FROM upload_requests q LEFT JOIN files f ON f.id = q.folder_id `

func scanRequest(row interface{ Scan(...any) error }) (*UploadRequest, error) {
	var q UploadRequest
	var ext string
	var created int64
	var expires, used, revoked sql.NullInt64
	err := row.Scan(&q.ID, &q.Token, &q.CreatedBy, &q.FolderID, &q.FolderName, &q.Title, &q.Message, &q.PasswordHash,
		&expires, &q.MaxFiles, &q.MaxFileBytes, &ext, &q.RequireReview, &q.Received, &created, &used, &revoked, &q.Waiting)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	q.HasPassword = q.PasswordHash != ""
	q.AllowedExt = strings.Fields(ext)
	q.CreatedAt = time.Unix(created, 0).UTC()
	q.ExpiresAt, q.LastUsedAt, q.RevokedAt = unixTime(expires), unixTime(used), unixTime(revoked)
	return &q, nil
}

func unixTime(at sql.NullInt64) *time.Time {
	if !at.Valid {
		return nil
	}
	t := time.Unix(at.Int64, 0).UTC()
	return &t
}

func unixOrNull(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Unix()
}

// CreateUploadRequest stores a new request. q has everything but the id.
func (s *Store) CreateUploadRequest(ctx context.Context, q *UploadRequest) (*UploadRequest, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO upload_requests
			(token, created_by, folder_id, title, message, password_hash, expires_at, max_files, max_file_bytes, allowed_ext, require_review, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		q.Token, q.CreatedBy, q.FolderID, q.Title, q.Message, q.PasswordHash, unixOrNull(q.ExpiresAt), q.MaxFiles, q.MaxFileBytes,
		strings.Join(q.AllowedExt, " "), q.RequireReview, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	return s.UploadRequestByID(ctx, id)
}

// ChangeUploadRequest stores the title, message, password, expiry, limits and
// review of a request that isn't revoked.
func (s *Store) ChangeUploadRequest(ctx context.Context, q *UploadRequest) error {
	res, err := s.db.ExecContext(ctx, `UPDATE upload_requests SET title = ?, message = ?, password_hash = ?, expires_at = ?,
			max_files = ?, max_file_bytes = ?, allowed_ext = ?, require_review = ? WHERE id = ? AND revoked_at IS NULL`,
		q.Title, q.Message, q.PasswordHash, unixOrNull(q.ExpiresAt), q.MaxFiles, q.MaxFileBytes,
		strings.Join(q.AllowedExt, " "), q.RequireReview, q.ID)
	return affected(res, err)
}

// UploadRequestByID fetches one request.
func (s *Store) UploadRequestByID(ctx context.Context, id int64) (*UploadRequest, error) {
	return scanRequest(s.db.QueryRowContext(ctx, requestSelect+`WHERE q.id = ?`, id))
}

// UploadRequestByToken fetches the request at an address. One that's revoked or
// has expired is ErrNotFound; one that's full isn't, as uploads may be under way.
func (s *Store) UploadRequestByToken(ctx context.Context, token string) (*UploadRequest, error) {
	q, err := scanRequest(s.db.QueryRowContext(ctx, requestSelect+`WHERE q.token = ?`, token))
	if err != nil {
		return nil, err
	}
	if q.RevokedAt != nil || q.Expired(time.Now()) {
		return nil, ErrNotFound
	}
	return q, nil
}

// UploadRequests lists all requests, the newest first.
func (s *Store) UploadRequests(ctx context.Context) ([]*UploadRequest, error) {
	rows, err := s.db.QueryContext(ctx, requestSelect+`ORDER BY q.id DESC`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*UploadRequest
	for rows.Next() {
		q, err := scanRequest(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// WaitingForReview counts the files that were sent for a user's requests and
// wait to be accepted.
func (s *Store) WaitingForReview(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM received_files r JOIN upload_requests q ON q.id = r.request_id
		WHERE q.created_by = ? AND r.status = 'waiting'`, userID).Scan(&n)
	return n, err
}

// WaitingByAccount counts the files that wait for review on each account that
// has any.
func (s *Store) WaitingByAccount(ctx context.Context) (map[int64]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT account_id, COUNT(*) FROM received_files WHERE status = 'waiting' GROUP BY account_id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]int64{}
	for rows.Next() {
		var id, n int64
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// RevokeUploadRequest closes a request for good, and cancels what's being sent.
// What was received stays.
func (s *Store) RevokeUploadRequest(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx, `UPDATE upload_requests SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, now, id)
	if err := affected(res, err); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE upload_sessions SET status = 'cancelled', updated_at = ?
		WHERE request_id = ? AND status = 'active'`, now, id); err != nil {
		return err
	}
	return tx.Commit()
}

// MaxUnfinishedPerVisitor is how many unfinished uploads one visitor can have
// for a request, so that they can't take all its places without sending
// anything.
const MaxUnfinishedPerVisitor = 10

// visitorUploads counts a visitor's unfinished uploads for a request (alias q),
// as an SQL expression with the visitor and the time as its parameters.
const visitorUploads = `(SELECT COUNT(*) FROM upload_sessions u WHERE u.request_id = q.id AND u.visitor = ? AND u.status = 'active' AND u.expires_at > ?)`

// requestPlaces is how many files a request (alias q) still takes, as an SQL
// expression with the time as its parameter: those being sent have theirs.
const requestPlaces = `(q.max_files - q.received -
	(SELECT COUNT(*) FROM upload_sessions u WHERE u.request_id = q.id AND u.status = 'active' AND u.expires_at > ?))`

// RequestPlaces returns how many files a request still takes, and how many
// unfinished uploads a visitor has.
func (s *Store) RequestPlaces(ctx context.Context, id int64, visitor string, now time.Time) (places, unfinished int64, err error) {
	err = s.db.QueryRowContext(ctx, `SELECT `+requestPlaces+`, `+visitorUploads+`
		FROM upload_requests q WHERE q.id = ?`, now.Unix(), visitor, now.Unix(), id).Scan(&places, &unfinished)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return max(places, 0), unfinished, err
}

// ReceiveFile keeps a file that was sent for a request until it's reviewed, and
// completes its upload session.
func (s *Store) ReceiveFile(ctx context.Context, r *ReceivedFile, uploadID string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := addReceived(ctx, tx, r); err != nil {
		return err
	}
	if err := completeUpload(ctx, tx, uploadID, nil, false); err != nil {
		return err
	}
	return tx.Commit()
}

// NoteReceived adds a file that needed no review to a request's history.
func (s *Store) NoteReceived(ctx context.Context, r *ReceivedFile) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := addReceived(ctx, tx, r); err != nil {
		return err
	}
	return tx.Commit()
}

func addReceived(ctx context.Context, tx *sql.Tx, r *ReceivedFile) error {
	status := "added"
	if r.Waiting {
		status = "waiting"
		if err := forgetIndexed(ctx, tx, r.AccountID, r.RemoteID); err != nil {
			return err
		}
		if _, err := putObject(ctx, tx, r.AccountID, r.RemoteID, r.SizeBytes, r.SHA256, true); err != nil {
			return err
		}
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO received_files
			(request_id, status, account_id, remote_id, name, size_bytes, mime_type, sha256, sender_name, sender_email, received_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		r.RequestID, status, r.AccountID, r.RemoteID, r.Name, r.SizeBytes, r.MimeType, r.SHA256, r.Sender.Name, r.Email, time.Now().Unix())
	return err
}

const receivedSelect = `SELECT id, request_id, name, size_bytes, mime_type, sha256, status = 'waiting', received_at,
	sender_name, sender_email, COALESCE(account_id, 0), remote_id FROM received_files `

func scanReceived(row interface{ Scan(...any) error }) (*ReceivedFile, error) {
	var r ReceivedFile
	var at int64
	err := row.Scan(&r.ID, &r.RequestID, &r.Name, &r.SizeBytes, &r.MimeType, &r.SHA256, &r.Waiting, &at,
		&r.Sender.Name, &r.Email, &r.AccountID, &r.RemoteID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	r.ReceivedAt = time.Unix(at, 0).UTC()
	return &r, err
}

// ReceivedFiles lists what was sent for a request: what waits first, then the
// rest, the latest first.
func (s *Store) ReceivedFiles(ctx context.Context, requestID int64, limit int) ([]*ReceivedFile, error) {
	rows, err := s.db.QueryContext(ctx, receivedSelect+`WHERE request_id = ? ORDER BY status = 'waiting' DESC, id DESC LIMIT ?`, requestID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*ReceivedFile
	for rows.Next() {
		r, err := scanReceived(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// WaitingFile returns a file of a request that waits for review.
func (s *Store) WaitingFile(ctx context.Context, requestID, id int64) (*ReceivedFile, error) {
	return scanReceived(s.db.QueryRowContext(ctx, receivedSelect+`WHERE id = ? AND request_id = ? AND status = 'waiting'`, id, requestID))
}

// AcceptReceived makes a waiting file one of a folder, or of a user's top level,
// under a name.
func (s *Store) AcceptReceived(ctx context.Context, r *ReceivedFile, by int64, folder *int64, name string) (*File, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `UPDATE received_files SET status = 'added' WHERE id = ? AND status = 'waiting'`, r.ID)
	if err := affected(res, err); err != nil {
		return nil, err
	}
	f, err := s.createFile(ctx, tx, &File{UserID: by, ParentID: folder, Name: name, SizeBytes: r.SizeBytes, MimeType: r.MimeType,
		AccountID: &r.AccountID, RemoteID: &r.RemoteID, SHA256: r.SHA256})
	if err != nil {
		return nil, err
	}
	return f, tx.Commit()
}

// ForgetReceived removes a waiting file whose bytes are gone.
func (s *Store) ForgetReceived(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		`DELETE FROM objects WHERE status = 'deleting' AND (account_id, remote_id) =
			(SELECT account_id, remote_id FROM received_files WHERE id = ? AND status = 'waiting')`,
		`DELETE FROM received_files WHERE id = ? AND status = 'waiting'`,
	} {
		if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ForgetUploadRequests removes requests that were closed LinkHistory ago, unless
// something still waits, and the history that's older.
func (s *Store) ForgetUploadRequests(ctx context.Context, now time.Time) error {
	before := now.Add(-LinkHistory).Unix()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM received_files WHERE status = 'added' AND received_at <= ?`, before); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM upload_requests WHERE revoked_at <= ?
		AND NOT EXISTS (SELECT 1 FROM received_files r WHERE r.request_id = upload_requests.id AND r.status = 'waiting')`, before)
	return err
}
