package store

import "context"

// Listing says how to list one folder. The zero value is everything in it, by
// name from A to Z, as in v1.0.0.
type Listing struct {
	Type       string // as in SearchQuery; "" = TypeAny
	Sort       string // SortName, SortSize, SortModified or SortType; "" = SortName
	Descending bool
	// Limit <= 0 lists the whole folder.
	Limit, Offset int
}

// SortType groups files by kind, then by exact type. Only folders sort by it.
const SortType = "type"

// ValidListing reports whether a type and a sort order exist.
func ValidListing(kind, sort string) bool {
	if sort == SortType {
		sort = SortName
	}
	return ValidSearch(kind, sort)
}

// ListChildren returns the direct children of parentID (nil = root). Folders
// come first, whatever the order.
func (s *Store) ListChildren(ctx context.Context, parentID *int64, l Listing) ([]*File, error) {
	if parentID == nil {
		return s.list(ctx, `parent_id IS NULL`, nil, l)
	}
	return s.list(ctx, `parent_id = ?`, []any{*parentID}, l)
}

// ListRootOwnedBy returns the root items a user owns: a non-files.all user's
// home.
func (s *Store) ListRootOwnedBy(ctx context.Context, userID int64, l Listing) ([]*File, error) {
	return s.list(ctx, `parent_id IS NULL AND origin = 'managed' AND user_id = ?`, []any{userID}, l)
}

// list leaves out what's in the recycle bin.
func (s *Store) list(ctx context.Context, where string, args []any, l Listing) ([]*File, error) {
	if cond, a := typeCondition(l.Type); cond != "" {
		where += ` AND ` + cond
		args = append(args, a...)
	}
	dir := ` ASC`
	if l.Descending {
		dir = ` DESC`
	}
	order := `is_dir DESC, `
	switch l.Sort {
	case SortSize: // folders have none
		order += `CASE WHEN is_dir THEN 0 ELSE size_bytes END` + dir + `, name COLLATE NOCASE`
	case SortModified:
		order += modifiedExpr + dir + `, name COLLATE NOCASE`
	case SortType:
		order += `CASE WHEN is_dir THEN '' ELSE ` + fileTypeSQL + ` END` + dir +
			`, CASE WHEN is_dir THEN '' ELSE mime_type END` + dir + `, name COLLATE NOCASE`
	default:
		order += `name COLLATE NOCASE` + dir
	}
	if l.Limit <= 0 {
		l.Limit, l.Offset = -1, 0 // SQLite: LIMIT -1 means no limit
	}
	rows, err := s.db.QueryContext(ctx,
		`SELECT `+fileCols+` FROM files WHERE trash_id IS NULL AND `+where+` ORDER BY `+order+`, id LIMIT ? OFFSET ?`,
		append(args, l.Limit, l.Offset)...)
	if err != nil {
		return nil, err
	}
	return collectFiles(rows)
}

// typeCondition limits a query on files to a type; "" when it doesn't.
func typeCondition(kind string) (string, []any) {
	switch kind {
	case "", TypeAny:
		return "", nil
	case TypeFile:
		return `is_dir = 0`, nil
	case TypeFolder:
		return `is_dir = 1`, nil
	case "image", "video", "audio":
		return `is_dir = 0 AND mime_type LIKE ?`, []any{kind + "/%"}
	}
	return `is_dir = 0 AND ` + fileTypeSQL + ` = ?`, []any{kind}
}
