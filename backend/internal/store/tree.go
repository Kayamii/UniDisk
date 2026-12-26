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

// maxTreeDepth is far more than anyone nests, and ends a loop in the data.
const maxTreeDepth = 256

// Tree lists everything in a folder, at any depth, without the folder: every
// folder before what's in it, in order of name. Who can open a folder can open
// all of it, so there's no other check. ErrTooManyItems: there are more than max.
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
	for rows.Next() {
		t := &TreeItem{}
		if err := rows.Scan(append(t.scanDest(), &t.Depth)...); err != nil {
			return nil, err
		}
		if n++; n > limit {
			return nil, ErrTooManyItems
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

// FreeNameIn returns name, or if it's taken, name with a number: "a (2).txt".
func FreeNameIn(name string, isDir bool, taken func(string) bool) string {
	free := name
	for n := 2; taken(free); n++ {
		free = markedName(name, isDir, fmt.Sprintf(" (%d)", n))
	}
	return free
}

// PlainName makes a name safe as part of a path on any system. Names found by a
// scan can hold anything their provider allows.
func PlainName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, strings.ToValidUTF8(name, "_"))
	if strings.Trim(name, ". ") == "" {
		return "_"
	}
	return name
}
