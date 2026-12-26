package store

import (
	"cmp"
	"context"
	"slices"
	"strings"
)

// Storage use per user (v1.3.0, UD-014). A file counts towards the owner of
// its top-level folder, like access does (see access.go): what others add to
// your folder is yours. Indexed content has no owner and counts for nobody.

// TypeUsage is how much of one kind of file someone stores.
type TypeUsage struct {
	Type  string `json:"type"` // image, video, audio, document, archive or other
	Files int64  `json:"files"`
	Bytes int64  `json:"bytes"`
}

// LargeFile is one of the largest files, with the folder it's in.
type LargeFile struct {
	*File
	Folder string `json:"folder,omitempty"` // empty at the top level
}

// Usage is what one user stores.
type Usage struct {
	Files   int64       `json:"files"`
	Bytes   int64       `json:"bytes"`
	Types   []TypeUsage `json:"types"` // most bytes first
	Largest []LargeFile `json:"largest"`
	// SharedByMe and SharedWithMe count the rows of those two lists.
	SharedByMe   int64 `json:"shared_by_me"`
	SharedWithMe int64 `json:"shared_with_me"`
	// Trash is what the user has in the recycle bin; the rest leaves it out.
	Trash Totals `json:"trash"`
	// Versions is the older versions of the user's files, including those in
	// the recycle bin; the rest leaves them out.
	Versions Totals `json:"versions"`
	// Waiting is what was sent for the user's upload requests and wasn't
	// reviewed yet; the rest leaves it out.
	Waiting Totals `json:"waiting"`
}

// ownTreeCTE lists everything in a user's own trees as mine(id). Every item
// has one parent, so a walk down from the top visits each once. Its
// parameter is the user id.
const ownTreeCTE = `WITH RECURSIVE mine(id) AS (
	SELECT id FROM files WHERE parent_id IS NULL AND trash_id IS NULL AND origin = 'managed' AND user_id = ?
	UNION ALL
	SELECT f.id FROM files f JOIN mine ON f.parent_id = mine.id
)`

// largestFiles is how many of the largest files are listed.
const largestFiles = 10

// UserUsage returns what the caller stores and shares.
func (s *Store) UserUsage(ctx context.Context, c Caller) (*Usage, error) {
	u := &Usage{Types: []TypeUsage{}, Largest: []LargeFile{}}
	if err := s.usageByType(ctx, c.UserID, u); err != nil {
		return nil, err
	}
	if err := s.largest(ctx, c.UserID, u); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(f.size_bytes), 0) FROM trash t JOIN files f ON f.trash_id = t.file_id
		  WHERE t.owner_id = ? AND f.is_dir = 0`, c.UserID).Scan(&u.Trash.Files, &u.Trash.Bytes); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, ownTreeCTE+`
		SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM file_versions
		 WHERE file_id IN (SELECT id FROM mine UNION ALL
			SELECT f.id FROM trash t JOIN files f ON f.trash_id = t.file_id WHERE t.owner_id = ?)`,
		c.UserID, c.UserID).Scan(&u.Versions.Files, &u.Versions.Bytes); err != nil {
		return nil, err
	}
	if err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*), COALESCE(SUM(r.size_bytes), 0) FROM received_files r JOIN upload_requests q ON q.id = r.request_id
		 WHERE q.created_by = ? AND r.status = 'waiting'`, c.UserID).Scan(&u.Waiting.Files, &u.Waiting.Bytes); err != nil {
		return nil, err
	}
	err := s.db.QueryRowContext(ctx, ownTreeCTE+`
		SELECT COUNT(DISTINCT a.file_id) FROM file_access a JOIN mine ON mine.id = a.file_id`,
		c.UserID).Scan(&u.SharedByMe)
	if err != nil {
		return nil, err
	}
	err = s.db.QueryRowContext(ctx, matchingEntriesCTE+`
		SELECT COUNT(*) FROM (SELECT cand FROM hits WHERE cand NOT IN (SELECT cand FROM owned)
			GROUP BY cand HAVING MAX(depth) = 0)`,
		c.UserID, c.RoleID, c.UserID, c.RoleID, c.UserID).Scan(&u.SharedWithMe)
	return u, err
}

func (s *Store) usageByType(ctx context.Context, userID int64, u *Usage) error {
	rows, err := s.db.QueryContext(ctx, ownTreeCTE+`
		SELECT f.mime_type, COUNT(*), COALESCE(SUM(f.size_bytes), 0)
		  FROM files f JOIN mine ON mine.id = f.id WHERE f.is_dir = 0 GROUP BY f.mime_type`, userID)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	types := typeTotals{}
	for rows.Next() {
		var mime string
		var files, bytes int64
		if err := rows.Scan(&mime, &files, &bytes); err != nil {
			return err
		}
		types.add(mime, files, bytes)
		u.Files += files
		u.Bytes += bytes
	}
	u.Types = types.list()
	return rows.Err()
}

// typeTotals adds files up by type.
type typeTotals map[string]*TypeUsage

func (t typeTotals) add(mime string, files, bytes int64) {
	kind := fileType(mime)
	if t[kind] == nil {
		t[kind] = &TypeUsage{Type: kind}
	}
	t[kind].Files += files
	t[kind].Bytes += bytes
}

// list returns the types there are files of, most bytes first.
func (t typeTotals) list() []TypeUsage {
	out := []TypeUsage{}
	for _, kind := range fileTypes {
		if t[kind] != nil {
			out = append(out, *t[kind])
		}
	}
	slices.SortStableFunc(out, func(a, b TypeUsage) int { return cmp.Compare(b.Bytes, a.Bytes) })
	return out
}

func (s *Store) largest(ctx context.Context, userID int64, u *Usage) (err error) {
	u.Largest, err = s.largeFiles(ctx, ownTreeCTE+`
		SELECT `+prefixed("f", fileCols)+`, COALESCE(p.name, '')
		  FROM files f JOIN mine ON mine.id = f.id LEFT JOIN files p ON p.id = f.parent_id
		 WHERE f.is_dir = 0 AND f.size_bytes > 0
		 ORDER BY f.size_bytes DESC, f.id LIMIT ?`, userID, largestFiles)
	return err
}

// largeFiles runs a query for fileCols and the folder's name.
func (s *Store) largeFiles(ctx context.Context, query string, args ...any) ([]LargeFile, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []LargeFile{}
	for rows.Next() {
		l := LargeFile{File: &File{}}
		if err := rows.Scan(append(l.scanDest(), &l.Folder)...); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// prefixed qualifies a column list with a table alias.
func prefixed(alias, cols string) string {
	list := strings.Split(cols, ",")
	for i, c := range list {
		list[i] = alias + "." + strings.TrimSpace(c)
	}
	return strings.Join(list, ", ")
}

// UserTotal is one user's storage use, as admins see it.
type UserTotal struct {
	UserID int64  `json:"user_id"`
	Email  string `json:"email"`
	Files  int64  `json:"files"`
	Bytes  int64  `json:"bytes"`
}

// UsageByUser returns every user's storage use, most first. Only folders are
// walked recursively and their files added up in one go: the database has a
// single connection, so other requests wait for this.
func (s *Store) UsageByUser(ctx context.Context) ([]UserTotal, error) {
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE dirs(id, owner) AS (
			SELECT id, user_id FROM files WHERE parent_id IS NULL AND trash_id IS NULL AND origin = 'managed' AND is_dir = 1
			UNION ALL
			SELECT f.id, dirs.owner FROM files f JOIN dirs ON f.parent_id = dirs.id WHERE f.is_dir = 1
		), parts(owner, files, bytes) AS (
			SELECT dirs.owner, COUNT(*), SUM(f.size_bytes)
			  FROM dirs CROSS JOIN files f ON f.parent_id = dirs.id WHERE f.is_dir = 0 GROUP BY dirs.owner
			UNION ALL
			SELECT user_id, COUNT(*), SUM(size_bytes) FROM files
			 WHERE parent_id IS NULL AND trash_id IS NULL AND origin = 'managed' AND is_dir = 0 GROUP BY user_id
		), used(owner, files, bytes) AS (
			SELECT owner, SUM(files), SUM(bytes) FROM parts GROUP BY owner
		)
		SELECT u.id, u.email, COALESCE(used.files, 0), COALESCE(used.bytes, 0)
		  FROM users u LEFT JOIN used ON used.owner = u.id
		 ORDER BY 4 DESC, 3 DESC, u.email`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []UserTotal{}
	for rows.Next() {
		var t UserTotal
		if err := rows.Scan(&t.UserID, &t.Email, &t.Files, &t.Bytes); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

var fileTypes = []string{"image", "video", "audio", "document", "archive", "other"}

// What the part after the slash contains, for archives and then documents.
var (
	archiveMarks  = []string{"zip", "x-tar", "x-gtar", "x-7z", "rar", "x-bzip", "x-xz", "zstd"}
	documentMarks = []string{"pdf", "msword", "ms-excel", "ms-powerpoint", "officedocument", "opendocument", "rtf", "json", "xml"}
)

// fileTypeSQL is fileType(mime_type) in SQL.
var fileTypeSQL = func() string {
	const mime = `substr(mime_type, 1, instr(mime_type || ';', ';') - 1)` // without parameters
	marks := func(list []string) string {
		return mime + ` LIKE '%/%` + strings.Join(list, `%' OR `+mime+` LIKE '%/%`) + `%'`
	}
	return `CASE
		WHEN mime_type LIKE 'image/%' THEN 'image'
		WHEN mime_type LIKE 'video/%' THEN 'video'
		WHEN mime_type LIKE 'audio/%' THEN 'audio'
		WHEN mime_type LIKE 'text/%' OR ` + mime + ` LIKE '%/epub%' THEN 'document'
		WHEN ` + marks(archiveMarks) + ` THEN 'archive'
		WHEN ` + marks(documentMarks) + ` THEN 'document'
		ELSE 'other' END`
}()

// fileType sorts a MIME type into one of fileTypes.
func fileType(mime string) string {
	mime, _, _ = strings.Cut(strings.ToLower(mime), ";")
	mime = strings.TrimSpace(mime)
	kind, sub, _ := strings.Cut(mime, "/")
	switch kind {
	case "image", "video", "audio":
		return kind
	case "text":
		return "document"
	}
	if strings.HasPrefix(sub, "epub") { // application/epub+zip
		return "document"
	}
	for _, part := range archiveMarks {
		if strings.Contains(sub, part) {
			return "archive"
		}
	}
	for _, part := range documentMarks {
		if strings.Contains(sub, part) {
			return "document"
		}
	}
	return "other"
}
