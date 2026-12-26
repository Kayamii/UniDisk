package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Public links: whoever has one can download a file, or what's in a folder,
// without an account. Since v1.8.0 (UD-060) they can have a password and a
// limit, and say how they're used.

// PresignedURL is a public link to a file or folder.
type PresignedURL struct {
	ID        int64      `json:"id"`
	Token     string     `json:"token,omitempty"`
	FileID    int64      `json:"file_id"`
	FileName  string     `json:"file_name"`
	IsDir     bool       `json:"is_dir"`
	CreatedBy int64      `json:"-"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at"`
	Downloads int64      `json:"downloads"`

	Label        string     `json:"label"` // only its maker and the owner see it
	PasswordHash string     `json:"-"`
	HasPassword  bool       `json:"has_password"`
	MaxDownloads *int64     `json:"max_downloads"` // nil: no limit
	RevokedAt    *time.Time `json:"revoked_at"`
	LastUsedAt   *time.Time `json:"last_used_at"`
	Visitors     int64      `json:"visitors"` // within LinkHistory
}

// UsedUp reports whether nothing more can be downloaded.
func (p *PresignedURL) UsedUp() bool { return p.MaxDownloads != nil && p.Downloads >= *p.MaxDownloads }

// Expired reports whether its time is over.
func (p *PresignedURL) Expired(now time.Time) bool {
	return p.ExpiresAt != nil && now.After(*p.ExpiresAt)
}

const (
	// LinkHistory is how long the use of a link is remembered, and a revoked
	// link itself.
	LinkHistory = 90 * 24 * time.Hour
	// maxLinkEvents bounds what one link can add; the newest are kept.
	maxLinkEvents = 1000
	// sameVisit is how long a visitor who looks around counts as one visit.
	sameVisit = 30 * time.Minute
)

func migrateLinkOptions(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		`ALTER TABLE presigned_urls ADD COLUMN label TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE presigned_urls ADD COLUMN password_hash TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE presigned_urls ADD COLUMN max_downloads INTEGER CHECK (max_downloads > 0)`,
		// Unix time in seconds.
		`ALTER TABLE presigned_urls ADD COLUMN revoked_at INTEGER`,
		`ALTER TABLE presigned_urls ADD COLUMN last_used_at INTEGER`,
		`CREATE TABLE link_events (
			id      INTEGER PRIMARY KEY AUTOINCREMENT,
			link_id INTEGER NOT NULL REFERENCES presigned_urls(id) ON DELETE CASCADE,
			at      INTEGER NOT NULL,
			kind    TEXT    NOT NULL CHECK (kind IN ('opened', 'downloaded')),
			-- Who: a keyed hash of the address and the link, so that it can
			-- neither be turned back nor compared between links.
			visitor TEXT    NOT NULL,
			client  TEXT    NOT NULL, -- computer, phone or program
			-- What was downloaded; its name, as the file may be gone later.
			file_id INTEGER NOT NULL,
			name    TEXT    NOT NULL
		)`,
		`CREATE INDEX idx_link_events_link ON link_events(link_id, id)`,
		`CREATE INDEX idx_link_events_at ON link_events(at)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// CreatePresignedURL stores a new public link. l has the token, item, maker and
// options.
func (s *Store) CreatePresignedURL(ctx context.Context, l *PresignedURL) (*PresignedURL, error) {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO presigned_urls (token, file_id, created_by, expires_at, label, password_hash, max_downloads)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		l.Token, l.FileID, l.CreatedBy, l.ExpiresAt, l.Label, l.PasswordHash, l.MaxDownloads)
	if err != nil {
		return nil, err
	}
	id, _ := res.LastInsertId()
	return s.PresignedByID(ctx, id)
}

// LinkChange says what to change about a link; nil leaves it as it is.
type LinkChange struct {
	Label        *string
	PasswordHash *string     // "": none
	MaxDownloads *int64      // 0: no limit
	ExpiresAt    **time.Time // to nil: never
}

// ChangePresigned changes a link that isn't revoked.
func (s *Store) ChangePresigned(ctx context.Context, id int64, c LinkChange) error {
	set, args := "id = id", []any{}
	add := func(col string, v any) {
		set += ", " + col + " = ?"
		args = append(args, v)
	}
	if c.Label != nil {
		add("label", *c.Label)
	}
	if c.PasswordHash != nil {
		add("password_hash", *c.PasswordHash)
	}
	if c.MaxDownloads != nil {
		add("max_downloads", sql.NullInt64{Int64: *c.MaxDownloads, Valid: *c.MaxDownloads > 0})
	}
	if c.ExpiresAt != nil {
		add("expires_at", *c.ExpiresAt)
	}
	res, err := s.db.ExecContext(ctx, `UPDATE presigned_urls SET `+set+` WHERE id = ? AND revoked_at IS NULL`, append(args, id)...)
	return affected(res, err)
}

// PresignedByID fetches one link with its file name.
func (s *Store) PresignedByID(ctx context.Context, id int64) (*PresignedURL, error) {
	return scanPresigned(s.db.QueryRowContext(ctx, presignedSelect+` WHERE p.id = ?`, id))
}

// ResolvePresigned looks up a link by its token for a visitor, with its file or
// folder. One that's revoked or has expired is ErrNotFound; one that's used up
// isn't, as a download that began in time may go on.
func (s *Store) ResolvePresigned(ctx context.Context, token string) (*PresignedURL, *File, error) {
	p, err := scanPresigned(s.db.QueryRowContext(ctx, presignedSelect+` WHERE p.token = ?`, token))
	if err != nil {
		return nil, nil, err
	}
	if p.RevokedAt != nil || p.Expired(time.Now()) {
		return nil, nil, ErrNotFound
	}
	file, err := s.FileByID(ctx, p.FileID)
	if err != nil {
		return nil, nil, err
	}
	return p, file, nil
}

// Visit is who uses a link, and for what.
type Visit struct {
	Visitor string // hashed
	Client  string // computer, phone or program
	FileID  int64
	Name    string
}

// CountPresignedDownload records a download through a link. It returns false,
// and counts nothing, if the link's downloads are used up.
func (s *Store) CountPresignedDownload(ctx context.Context, id int64, v Visit) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	now := time.Now().Unix()
	res, err := tx.ExecContext(ctx, `UPDATE presigned_urls SET downloads = downloads + 1, last_used_at = ?
		WHERE id = ? AND revoked_at IS NULL AND (max_downloads IS NULL OR downloads < max_downloads)`, now, id)
	if err := affected(res, err); errors.Is(err, ErrNotFound) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO link_events (link_id, at, kind, visitor, client, file_id, name)
		VALUES (?, ?, 'downloaded', ?, ?, ?, ?)`, id, now, v.Visitor, v.Client, v.FileID, v.Name); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, trimLinkEvents, id, id, maxLinkEvents); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

const trimLinkEvents = `DELETE FROM link_events WHERE link_id = ? AND id <=
	(SELECT id FROM link_events WHERE link_id = ? ORDER BY id DESC LIMIT 1 OFFSET ?)`

// NoteLinkOpened records that a link's page was looked at, once per visit.
func (s *Store) NoteLinkOpened(ctx context.Context, id int64, v Visit) error {
	now := time.Now()
	res, err := s.db.ExecContext(ctx, `INSERT INTO link_events (link_id, at, kind, visitor, client, file_id, name)
		SELECT ?, ?, 'opened', ?, ?, ?, ? WHERE NOT EXISTS
			(SELECT 1 FROM link_events WHERE link_id = ? AND visitor = ? AND at > ?)`,
		id, now.Unix(), v.Visitor, v.Client, v.FileID, v.Name, id, v.Visitor, now.Add(-sameVisit).Unix())
	if err := affected(res, err); errors.Is(err, ErrNotFound) {
		return nil // still the same visit
	} else if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, trimLinkEvents, id, id, maxLinkEvents); err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `UPDATE presigned_urls SET last_used_at = ? WHERE id = ?`, now.Unix(), id)
	return err
}

// DownloadBegun reports whether a visitor started downloading a file through a
// link since then, so that they may go on with it.
func (s *Store) DownloadBegun(ctx context.Context, id int64, v Visit, since time.Time) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM link_events
		WHERE link_id = ? AND visitor = ? AND file_id = ? AND kind = 'downloaded' AND at > ?)`,
		id, v.Visitor, v.FileID, since.Unix()).Scan(&found)
	return found, err
}

// LinkEvent is one use of a link.
type LinkEvent struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`   // opened or downloaded
	Client  string    `json:"client"` // computer, phone or program
	Name    string    `json:"name"`   // of the file
	Visitor string    `json:"-"`
}

// LinkEvents lists the last uses of a link, the latest first.
func (s *Store) LinkEvents(ctx context.Context, id int64, limit int) ([]LinkEvent, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT at, kind, client, name, visitor FROM link_events
		WHERE link_id = ? ORDER BY id DESC LIMIT ?`, id, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []LinkEvent{}
	for rows.Next() {
		var e LinkEvent
		var at int64
		if err := rows.Scan(&at, &e.Kind, &e.Client, &e.Name, &e.Visitor); err != nil {
			return nil, err
		}
		e.At = time.Unix(at, 0).UTC()
		out = append(out, e)
	}
	return out, rows.Err()
}

// ForgetLinks removes the history that's older than LinkHistory, and the links
// revoked before that.
func (s *Store) ForgetLinks(ctx context.Context, now time.Time) error {
	before := now.Add(-LinkHistory).Unix()
	if _, err := s.db.ExecContext(ctx, `DELETE FROM link_events WHERE at <= ?`, before); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, `DELETE FROM presigned_urls WHERE revoked_at <= ?`, before)
	return err
}

// ListPresignedByUser returns links created by a user, newest first.
func (s *Store) ListPresignedByUser(ctx context.Context, userID int64) ([]*PresignedURL, error) {
	return s.listPresigned(ctx, `WHERE p.created_by = ?`, userID)
}

// ListPresignedForFile returns every link to a file that isn't revoked, whoever
// made it, newest first.
func (s *Store) ListPresignedForFile(ctx context.Context, fileID int64) ([]*PresignedURL, error) {
	return s.listPresigned(ctx, `WHERE p.file_id = ? AND p.revoked_at IS NULL`, fileID)
}

// ListPresigned returns every link there is, newest first.
func (s *Store) ListPresigned(ctx context.Context) ([]*PresignedURL, error) {
	return s.listPresigned(ctx, ``)
}

func (s *Store) listPresigned(ctx context.Context, where string, args ...any) ([]*PresignedURL, error) {
	rows, err := s.db.QueryContext(ctx, presignedSelect+` `+where+` ORDER BY p.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*PresignedURL
	for rows.Next() {
		p, err := scanPresigned(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// RevokePresigned stops a link for good. It stays listed for LinkHistory. The
// caller checks who may.
func (s *Store) RevokePresigned(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE presigned_urls SET revoked_at = ? WHERE id = ? AND revoked_at IS NULL`, time.Now().Unix(), id)
	return affected(res, err)
}

const presignedSelect = `SELECT p.id, p.token, p.file_id, COALESCE(f.name, ''), COALESCE(f.is_dir, 0),
	p.created_by, p.created_at, p.expires_at, p.downloads, p.label, p.password_hash, p.max_downloads, p.revoked_at, p.last_used_at,
	(SELECT COUNT(DISTINCT e.visitor) FROM link_events e WHERE e.link_id = p.id)
	FROM presigned_urls p LEFT JOIN files f ON f.id = p.file_id`

func scanPresigned(row interface{ Scan(...any) error }) (*PresignedURL, error) {
	var (
		p             PresignedURL
		expires       sql.NullTime
		revoked, used sql.NullInt64
	)
	err := row.Scan(&p.ID, &p.Token, &p.FileID, &p.FileName, &p.IsDir, &p.CreatedBy, &p.CreatedAt, &expires, &p.Downloads,
		&p.Label, &p.PasswordHash, &p.MaxDownloads, &revoked, &used, &p.Visitors)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.HasPassword = p.PasswordHash != ""
	if expires.Valid {
		p.ExpiresAt = &expires.Time
	}
	for _, t := range []struct {
		at  sql.NullInt64
		dst **time.Time
	}{{revoked, &p.RevokedAt}, {used, &p.LastUsedAt}} {
		if t.at.Valid {
			at := time.Unix(t.at.Int64, 0).UTC()
			*t.dst = &at
		}
	}
	return &p, nil
}

// PathWithin returns the folders from the first one down to an item, with both.
// ErrNotFound: the item isn't in that folder, at any depth.
func (s *Store) PathWithin(ctx context.Context, folderID, id int64) ([]*File, error) {
	var path []*File
	for range maxTreeDepth {
		f, err := s.FileByID(ctx, id)
		if err != nil {
			return nil, err
		}
		path = append([]*File{f}, path...)
		if f.ID == folderID {
			return path, nil
		}
		if f.ParentID == nil {
			break
		}
		id = *f.ParentID
	}
	return nil, ErrNotFound
}
