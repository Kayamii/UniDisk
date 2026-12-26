package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// Each user's own lists: the files they used last and their favorites. They
// only point at files. What the user can reach is checked on every read, so an
// item that is no longer shared with them drops out, and comes back if it's
// shared again.

// How a file was last used.
const (
	UsedOpened     = "opened"
	UsedDownloaded = "downloaded"
	UsedUploaded   = "uploaded"
)

const (
	// RecentKept is how many recent files are remembered per user.
	RecentKept = 200
	// MaxFavorites bounds the list, which is read as a whole.
	MaxFavorites = 500
)

// ErrTooManyFavorites is returned when a user already has MaxFavorites.
var ErrTooManyFavorites = errors.New("too many favorites")

func migratePersonalLists(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		`CREATE TABLE recent_files (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
			used    TEXT    NOT NULL CHECK (used IN ('opened', 'downloaded', 'uploaded')),
			used_at INTEGER NOT NULL, -- Unix time in microseconds
			PRIMARY KEY (user_id, file_id)
		) WITHOUT ROWID`,
		`CREATE TABLE favorites (
			user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
			file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
			PRIMARY KEY (user_id, file_id)
		) WITHOUT ROWID`,
		// Without these, deleting files would read the whole table for each.
		`CREATE INDEX idx_recent_files_file ON recent_files(file_id)`,
		`CREATE INDEX idx_favorites_file ON favorites(file_id)`,
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// RecordUse notes that a user opened, downloaded or uploaded a file. Only the
// last use of each file counts. A file that's gone is ignored.
func (s *Store) RecordUse(ctx context.Context, userID, fileID int64, used string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO recent_files (user_id, file_id, used, used_at)
		 SELECT ?, id, ?, ? FROM files WHERE id = ? AND trash_id IS NULL
		 ON CONFLICT (user_id, file_id) DO UPDATE SET used = excluded.used, used_at = excluded.used_at`,
		userID, used, time.Now().UnixMicro(), fileID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx,
		`DELETE FROM recent_files WHERE user_id = ? AND file_id IN (
			SELECT file_id FROM recent_files WHERE user_id = ?
			 ORDER BY used_at DESC, file_id DESC LIMIT -1 OFFSET ?)`,
		userID, userID, RecentKept); err != nil {
		return err
	}
	return tx.Commit()
}

// RecentFile is a file and how the user last used it.
type RecentFile struct {
	*File
	Used   string
	UsedAt time.Time
}

// RecentFiles lists the files the caller used last, the latest first, as far
// as they can still reach them.
func (s *Store) RecentFiles(ctx context.Context, c Caller, limit int) ([]RecentFile, error) {
	uses, err := s.recentUses(ctx, c.UserID)
	if err != nil || len(uses) == 0 {
		return nil, err
	}
	ids := make([]int64, len(uses))
	for i, u := range uses {
		ids[i] = u.ID
	}
	files, err := s.filesByID(ctx, ids)
	if err != nil {
		return nil, err
	}
	var out []RecentFile
	for _, u := range uses {
		if len(out) == limit {
			break
		}
		f := files[u.ID]
		if f == nil { // deleted meanwhile
			continue
		}
		ok, err := s.canView(ctx, c, f.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, RecentFile{File: f, Used: u.used, UsedAt: time.UnixMicro(u.at).UTC()})
		}
	}
	return out, nil
}

type recentUse struct {
	ID   int64
	used string
	at   int64
}

func (s *Store) recentUses(ctx context.Context, userID int64) ([]recentUse, error) {
	rows, err := s.db.QueryContext(ctx,
		`SELECT file_id, used, used_at FROM recent_files WHERE user_id = ? ORDER BY used_at DESC, file_id DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []recentUse
	for rows.Next() {
		var u recentUse
		if err := rows.Scan(&u.ID, &u.used, &u.at); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// AddFavorite marks a file or folder as a user's favorite; doing it again
// changes nothing. The API checks that the user can reach it. At the limit,
// favorites they can't reach any more, and so can't remove, make room. Those in the recycle bin don't count, as they come
// back when they're restored.
func (s *Store) AddFavorite(ctx context.Context, c Caller, fileID int64) error {
	err := s.addFavorite(ctx, c.UserID, fileID)
	if !errors.Is(err, ErrTooManyFavorites) {
		return err
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT f.id FROM favorites v JOIN files f ON f.id = v.file_id WHERE v.user_id = ? AND f.trash_id IS NULL`, c.UserID)
	if err != nil {
		return err
	}
	ids, err := collectIDs(rows)
	if err != nil {
		return err
	}
	for _, id := range ids {
		ok, err := s.canView(ctx, c, id)
		if err != nil {
			return err
		}
		if !ok {
			if err := s.RemoveFavorite(ctx, c.UserID, id); err != nil {
				return err
			}
		}
	}
	return s.addFavorite(ctx, c.UserID, fileID)
}

func (s *Store) addFavorite(ctx context.Context, userID, fileID int64) error {
	res, err := s.db.ExecContext(ctx,
		`INSERT INTO favorites (user_id, file_id)
		 SELECT ?, id FROM files WHERE id = ? AND trash_id IS NULL
		    AND (SELECT COUNT(*) FROM favorites v JOIN files f ON f.id = v.file_id WHERE v.user_id = ? AND f.trash_id IS NULL) < ?
		 ON CONFLICT DO NOTHING`, userID, fileID, userID, MaxFavorites)
	if err := affected(res, err); !errors.Is(err, ErrNotFound) {
		return err
	}
	// Nothing was added: it already is one, it's gone, or there are too many.
	var is, exists bool
	if err := s.db.QueryRowContext(ctx,
		`SELECT EXISTS (SELECT 1 FROM favorites WHERE user_id = ? AND file_id = ?), EXISTS (SELECT 1 FROM files WHERE id = ? AND trash_id IS NULL)`,
		userID, fileID, fileID).Scan(&is, &exists); err != nil {
		return err
	}
	switch {
	case is:
		return nil
	case !exists:
		return ErrNotFound
	}
	return ErrTooManyFavorites
}

// RemoveFavorite undoes AddFavorite; an item that isn't one is ignored.
func (s *Store) RemoveFavorite(ctx context.Context, userID, fileID int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM favorites WHERE user_id = ? AND file_id = ?`, userID, fileID)
	return err
}

// Favorites lists the caller's favorites, as far as they can still reach them,
// in the same orders as a folder. Limit and Offset aren't used.
func (s *Store) Favorites(ctx context.Context, c Caller, l Listing) ([]*File, error) {
	l.Limit = 0
	files, err := s.list(ctx, `id IN (SELECT file_id FROM favorites WHERE user_id = ?)`, []any{c.UserID}, l)
	if err != nil {
		return nil, err
	}
	out := files[:0]
	for _, f := range files {
		ok, err := s.canView(ctx, c, f.ID)
		if err != nil {
			return nil, err
		}
		if ok {
			out = append(out, f)
		}
	}
	return out, nil
}

// FavoriteIDs returns the ids of all of a user's favorites.
func (s *Store) FavoriteIDs(ctx context.Context, userID int64) (map[int64]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT file_id FROM favorites WHERE user_id = ?`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (s *Store) canView(ctx context.Context, c Caller, fileID int64) (bool, error) {
	if c.All {
		return true, nil
	}
	level, err := s.Access(ctx, c, fileID)
	if errors.Is(err, ErrNotFound) { // deleted meanwhile
		return false, nil
	}
	return level >= AccessView, err
}
