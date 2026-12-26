package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// The most a ZIP archive of a folder holds, unless an admin changes it, and the
// most they can choose.
const (
	DefaultZipFiles = 10_000
	MaxZipFiles     = 100_000
	DefaultZipGB    = 20
	MaxZipGB        = 1000
)

func migrateZipLimits(ctx context.Context, tx *sql.Tx) error {
	for _, stmt := range []string{
		fmt.Sprintf(`ALTER TABLE settings ADD COLUMN zip_max_files INTEGER NOT NULL DEFAULT %d
			CHECK (zip_max_files BETWEEN 1 AND %d)`, DefaultZipFiles, MaxZipFiles),
		fmt.Sprintf(`ALTER TABLE settings ADD COLUMN zip_max_gb INTEGER NOT NULL DEFAULT %d
			CHECK (zip_max_gb BETWEEN 1 AND %d)`, DefaultZipGB, MaxZipGB),
	} {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// ErrTooManyItems is returned by Tree for a folder with more than it may list.
var ErrTooManyItems = errors.New("the folder holds too many items")

// TreeItem is an item somewhere in a folder.
type TreeItem struct {
	File
	Depth int // 1 for what's directly in the folder
}

// ErrTooDeep is returned by Tree for folders in folders beyond maxTreeDepth.
var ErrTooDeep = errors.New("the folder has too many folders in each other")

// maxTreeDepth is far more than anyone nests. A path of so many names still fits
// into an archive.
const maxTreeDepth = 200

// Tree lists everything in a folder, at any depth, without the folder: every
// folder before what's in it, in order of name. Who can open a folder can open
// all of it, so there's no other check. ErrTooManyItems: there are more than limit.
func (s *Store) Tree(ctx context.Context, folderID int64, limit int) ([]*TreeItem, error) {
	rows, err := s.db.QueryContext(ctx, `
		WITH RECURSIVE tree(id, depth) AS (
			SELECT id, 1 FROM files WHERE parent_id = ? AND trash_id IS NULL
			UNION ALL
			SELECT f.id, tree.depth + 1 FROM files f JOIN tree ON f.parent_id = tree.id
			 WHERE f.trash_id IS NULL AND tree.depth < ?
			 LIMIT ?
		) SELECT `+prefixed("f", fileCols)+`, tree.depth FROM tree CROSS JOIN files f ON f.id = tree.id
		 ORDER BY f.name, f.id`, folderID, maxTreeDepth, limit+1)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	children := map[int64][]*TreeItem{}
	n := 0
	seen := map[int64]bool{folderID: true} // each item once, even if the data has a loop
	for rows.Next() {
		t := &TreeItem{}
		if err := rows.Scan(append(t.scanDest(), &t.Depth)...); err != nil {
			return nil, err
		}
		if n++; n > limit {
			return nil, ErrTooManyItems
		}
		if seen[t.ID] {
			continue
		}
		seen[t.ID] = true
		if t.IsDir && t.Depth >= maxTreeDepth {
			return nil, ErrTooDeep
		}
		children[*t.ParentID] = append(children[*t.ParentID], t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]*TreeItem, 0, n)
	var add func(parent int64)
	add = func(parent int64) {
		for _, t := range children[parent] {
			out = append(out, t)
			if t.IsDir {
				add(t.ID)
			}
		}
	}
	add(folderID)
	return out, nil
}

// Names hands out names within one folder of an archive, so that no two are the
// same file on any system.
type Names map[string]int // in lower case; how many wanted it

// Take returns name made safe, with a number if it's taken: "a (2).txt".
func (n Names) Take(name string, isDir bool) string {
	name = PlainName(name, isDir)
	key := strings.ToLower(name)
	free := name
	for i := n[key]; i > 0; i++ {
		free = markedName(name, isDir, fmt.Sprintf(" (%d)", i+1))
		n[key] = i + 1
		if n[strings.ToLower(free)] == 0 {
			break
		}
	}
	n[strings.ToLower(free)]++
	return free
}

// PlainName makes a name one that every system can store. Names found by a scan
// can hold anything their provider allows.
func PlainName(name string, isDir bool) string {
	name = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, strings.ToValidUTF8(name, "_"))
	// Windows drops dots and spaces at the end, and doesn't make some names.
	end := strings.TrimRight(name, ". ")
	if name = end + strings.Repeat("_", min(len(name)-len(end), 1)); name == "" {
		return "_"
	}
	device, _, _ := strings.Cut(strings.ToUpper(name), ".")
	switch device = strings.TrimRight(device, " "); device {
	case "CON", "PRN", "AUX", "NUL":
		name = "_" + name
	default:
		if len(device) == 4 && (device[:3] == "COM" || device[:3] == "LPT") && device[3] >= '0' && device[3] <= '9' {
			name = "_" + name
		}
	}
	return markedName(name, isDir, "") // not longer than file systems allow
}
