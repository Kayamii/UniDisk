package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// Search goes through one index that holds every column it filters or sorts by
// (idx_files_search), so even a search that matches nothing reads that index
// once and not the table. On a million files that takes 0.1-0.2 s; the usual
// one, newest first, stops as soon as a page is full.

// modifiedExpr is a file's modified time as the UI shows it, in Unix seconds:
// the provider's for indexed files, otherwise when it last changed in UniDisk.
// It's part of idx_files_search, so changing it takes a migration.
const modifiedExpr = `COALESCE(unixepoch(COALESCE(provider_modified_at, updated_at)), 0)`

func migrateSearchIndex(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, `CREATE INDEX idx_files_search ON files(
		`+modifiedExpr+`, id, name, is_dir, size_bytes, account_id, origin, mime_type)`)
	return err
}

// Sort orders of a search.
const (
	SortModified = "modified"
	SortName     = "name"
	SortSize     = "size"
)

var sortKeys = map[string]string{
	SortModified: modifiedExpr,
	SortName:     `name COLLATE NOCASE`,
	SortSize:     `size_bytes`,
}

// Types a search can be limited to, besides those of fileTypes.
const (
	TypeAny    = "any"
	TypeFile   = "file"
	TypeFolder = "folder"
)

// SearchQuery says what to look for. Zero values don't filter.
type SearchQuery struct {
	Name       string // every word of it must be in the name
	Type       string // TypeAny, TypeFile, TypeFolder or one of fileTypes; "" = TypeAny
	AccountIDs []int64
	// MinSize and MaxSize, in bytes, leave out folders.
	MinSize, MaxSize *int64
	// After and Before bound the modified time (both inclusive).
	After, Before *time.Time
	Sort          string // "" = SortModified
	Ascending     bool
	Limit         int
	// From continues after the page that returned it.
	From *SearchCursor
}

// ValidSearch reports whether a type and a sort order exist.
func ValidSearch(kind, sort string) bool {
	_, sortOK := sortKeys[sort]
	switch kind {
	case TypeAny, TypeFile, TypeFolder:
		return sortOK
	}
	for _, t := range fileTypes {
		if t == kind {
			return sortOK
		}
	}
	return false
}

// SearchCursor is where a page of results ended. It may be at an item the
// caller can't see, so its content must not be shown to them.
type SearchCursor struct {
	Sort      string `json:"s"`
	Ascending bool   `json:"a"`
	Text      []byte `json:"t,omitempty"` // the name, sorting by name; not always valid UTF-8, so not a string
	Number    int64  `json:"n,omitempty"` // otherwise the time or size
	ID        int64  `json:"i"`
}

func (c *SearchCursor) key() any {
	if c.Sort == SortName {
		return string(c.Text)
	}
	return c.Number
}

// searchChecked is how many matches one search checks for access at most, for
// callers without files.all. It bounds the cost when few of many matches are
// theirs; the cursor then continues from there.
const searchChecked = 2000

// Search returns the items a caller can reach that match, and where to
// continue if there may be more. A page can hold fewer than q.Limit items, or
// none, and still have more after it.
func (s *Store) Search(ctx context.Context, c Caller, q SearchQuery) ([]*File, *SearchCursor, error) {
	if q.Sort == "" {
		q.Sort = SortModified
	}
	fetch := q.Limit + 1
	if !c.All {
		fetch = max(fetch, searchChecked)
	}
	found, err := s.searchMatches(ctx, c, q, fetch)
	if err != nil {
		return nil, nil, err
	}
	// The caller must not learn of matches they can't see. So there's a next
	// page only if another item they can see was found for it, or if the limit
	// on checks was reached before knowing.
	var ids []int64
	var next *SearchCursor
	if len(found) == fetch {
		next = &found[fetch-1]
	}
	last := 0 // of the ids
	for i := range found {
		if !c.All {
			level, err := s.Access(ctx, c, found[i].ID)
			if err != nil && !errors.Is(err, ErrNotFound) { // deleted meanwhile
				return nil, nil, err
			}
			if level < AccessView {
				continue
			}
		}
		if len(ids) == q.Limit {
			next = &found[last]
			break
		}
		ids, last = append(ids, found[i].ID), i
	}
	if len(ids) == 0 {
		return nil, next, nil
	}
	byID, err := s.filesByID(ctx, ids)
	if err != nil {
		return nil, nil, err
	}
	files := make([]*File, 0, len(ids))
	for _, id := range ids {
		if f := byID[id]; f != nil {
			files = append(files, f)
		}
	}
	return files, next, nil
}

// searchMatches returns the first matches after q.From, whoever they belong to.
func (s *Store) searchMatches(ctx context.Context, c Caller, q SearchQuery, limit int) ([]SearchCursor, error) {
	where := []string{"1"}
	var args []any
	and := func(cond string, a ...any) {
		where = append(where, cond)
		args = append(args, a...)
	}
	for _, word := range strings.Fields(q.Name) {
		and(`name LIKE ? ESCAPE '\'`, "%"+escapeLike(word)+"%")
	}
	if len(q.AccountIDs) > 0 {
		marks, ids := inList(q.AccountIDs)
		and(`account_id IN (`+marks+`)`, ids...)
	}
	if q.MinSize != nil {
		and(`is_dir = 0 AND size_bytes >= ?`, *q.MinSize)
	}
	if q.MaxSize != nil {
		and(`is_dir = 0 AND size_bytes <= ?`, *q.MaxSize)
	}
	if q.After != nil {
		and(modifiedExpr+` >= ?`, q.After.Unix())
	}
	if q.Before != nil {
		and(modifiedExpr+` <= ?`, q.Before.Unix())
	}
	if !c.All {
		// Indexed items have no owner. Skip accounts of which no folder is
		// shared with the caller: they can hold most of the files.
		const shared = ` FROM file_access a JOIN files i ON i.id = a.file_id
			 WHERE i.origin = 'discovered' AND ` + matchesCaller
		and(`(origin = 'managed' OR account_id IS NULL
			OR account_id IN (SELECT i.account_id`+shared+` AND i.is_dir = 1)
			OR id IN (SELECT i.id`+shared+`))`, c.UserID, c.RoleID, c.UserID, c.RoleID)
	}
	// Last, because it's the slowest to check.
	switch q.Type {
	case "", TypeAny:
	case TypeFile:
		and(`is_dir = 0`)
	case TypeFolder:
		and(`is_dir = 1`)
	case "image", "video", "audio":
		and(`is_dir = 0 AND mime_type LIKE ?`, q.Type+"/%")
	default:
		and(`is_dir = 0 AND `+fileTypeSQL+` = ?`, q.Type)
	}
	key, dir, after := sortKeys[q.Sort], `DESC`, `<`
	if q.Ascending {
		dir, after = `ASC`, `>`
	}
	if q.From != nil {
		k := q.From.key()
		and(key+` `+after+`= ? AND (`+key+` `+after+` ? OR id `+after+` ?)`, k, k, q.From.ID)
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT id, `+key+` FROM files INDEXED BY idx_files_search
		 WHERE `+strings.Join(where, ` AND `)+`
		 ORDER BY `+key+` `+dir+`, id `+dir+` LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SearchCursor
	for rows.Next() {
		m := SearchCursor{Sort: q.Sort, Ascending: q.Ascending}
		var dest any = &m.Number
		if q.Sort == SortName {
			dest = &m.Text
		}
		if err := rows.Scan(&m.ID, dest); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// PathFolder is a folder on the way to an item, as the caller sees it.
type PathFolder struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Access string `json:"access"`
	// Shared is only told to who manages the folder.
	Shared bool `json:"shared,omitempty"`
}

// FolderPath returns the folders from the top down to and including folderID,
// starting with the first one the caller can reach: the names of folders above
// something that was shared with them stay private.
func (s *Store) FolderPath(ctx context.Context, c Caller, folderID int64) ([]PathFolder, error) {
	rows, err := s.db.QueryContext(ctx, ancestorsCTE+`
		SELECT f.id, f.parent_id, f.name,
			f.parent_id IS NULL AND f.origin = 'managed' AND f.user_id = ?,
			COALESCE((SELECT MAX(CASE a.permission WHEN 'edit' THEN 2 ELSE 1 END)
			   FROM file_access a WHERE a.file_id = f.id AND `+matchesCaller+`), 0),
			EXISTS (SELECT 1 FROM file_access a WHERE a.file_id = f.id)
		  FROM anc JOIN files f ON f.id = anc.id`,
		folderID, c.UserID, c.UserID, c.RoleID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	type folder struct {
		PathFolder
		parent sql.NullInt64
		level  AccessLevel
	}
	above := map[int64]folder{}
	for rows.Next() {
		var f folder
		var owned bool
		if err := rows.Scan(&f.ID, &f.parent, &f.Name, &owned, &f.level, &f.Shared); err != nil {
			return nil, err
		}
		if owned || c.All {
			f.level = AccessFull
		}
		above[f.ID] = f
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var chain []folder // from the folder up
	for id, ok := folderID, true; ok; {
		f, known := above[id]
		if !known {
			break
		}
		delete(above, id) // so a cycle ends
		chain = append(chain, f)
		id, ok = f.parent.Int64, f.parent.Valid
	}
	path := []PathFolder{}
	level, shared := AccessNone, false
	for i := len(chain) - 1; i >= 0; i-- {
		f := chain[i]
		level, shared = max(level, f.level), shared || f.Shared
		if level == AccessNone {
			continue
		}
		f.Access, f.Shared = level.String(), shared && level == AccessFull
		path = append(path, f.PathFolder)
	}
	return path, nil
}
