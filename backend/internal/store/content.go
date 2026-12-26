package store

import "context"

// What the whole pool holds (v1.5.0, UD-033): everything UniDisk knows of,
// uploaded or indexed, whoever it belongs to.

// Totals is a number of files and their size.
type Totals struct {
	Files int64 `json:"files"`
	Bytes int64 `json:"bytes"`
}

func (t *Totals) add(files, bytes int64) {
	t.Files += files
	t.Bytes += bytes
}

// AccountContent is what UniDisk knows of on one account.
type AccountContent struct {
	// AccountID is nil for uploads whose account was disconnected.
	AccountID *int64 `json:"account_id"`
	Totals
}

// Content is what the pool holds, added up in different ways.
type Content struct {
	Files    int64 `json:"files"`
	Folders  int64 `json:"folders"`
	Bytes    int64 `json:"logical_bytes"` // the files' sizes, not what providers count
	ByOrigin struct {
		Managed    Totals `json:"managed"`
		Discovered Totals `json:"discovered"`
	} `json:"by_origin"`
	ByAccount []AccountContent `json:"by_account"` // only accounts with files
	ByType    []TypeUsage      `json:"by_type"`    // most bytes first, only types with files
	Trash     Totals           `json:"trash"`      // in the recycle bin, not counted above
	Versions  Totals           `json:"versions"`   // older versions of all files, not counted above
	Waiting   Totals           `json:"waiting"`    // sent for upload requests and not reviewed yet, not counted above
}

// PoolContent adds up every file. It reads all of idx_files_search once,
// about a second per million files, and other requests wait meanwhile (the
// database has a single connection), so callers should keep the result a
// while. One number stands for account, origin and kind: grouping by that is
// much faster than by the columns.
func (s *Store) PoolContent(ctx context.Context) (*Content, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT COALESCE(account_id, 0) * 4 + (is_dir <> 0) * 2 + (origin = 'discovered') AS k,
		       mime_type, COUNT(*), COALESCE(SUM(size_bytes), 0)
		  FROM files INDEXED BY idx_files_search WHERE trash_id IS NULL GROUP BY k, mime_type ORDER BY k`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	c := &Content{ByAccount: []AccountContent{}}
	types := typeTotals{}
	last := int64(-1) // the account of the last entry in ByAccount
	for rows.Next() {
		var k, files, bytes int64
		var mime string
		if err := rows.Scan(&k, &mime, &files, &bytes); err != nil {
			return nil, err
		}
		account, isDir, discovered := k/4, k&2 != 0, k&1 != 0
		if isDir {
			c.Folders += files
			continue
		}
		c.Files += files
		c.Bytes += bytes
		if discovered {
			c.ByOrigin.Discovered.add(files, bytes)
		} else {
			c.ByOrigin.Managed.add(files, bytes)
		}
		if account != last {
			a := AccountContent{}
			if account != 0 {
				a.AccountID = &account
			}
			c.ByAccount = append(c.ByAccount, a)
			last = account
		}
		c.ByAccount[len(c.ByAccount)-1].add(files, bytes)
		types.add(mime, files, bytes)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	_ = rows.Close() // the next query needs the connection
	c.ByType = types.list()
	err = s.db.QueryRowContext(ctx,
		`SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM files WHERE trash_id IS NOT NULL AND is_dir = 0`).
		Scan(&c.Trash.Files, &c.Trash.Bytes)
	if err != nil {
		return nil, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM file_versions`).
		Scan(&c.Versions.Files, &c.Versions.Bytes)
	if err != nil {
		return nil, err
	}
	err = s.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(size_bytes), 0) FROM received_files WHERE status = 'waiting'`).
		Scan(&c.Waiting.Files, &c.Waiting.Bytes)
	return c, err
}

// LargestFiles returns the pool's largest files, whoever they belong to.
func (s *Store) LargestFiles(ctx context.Context) ([]LargeFile, error) {
	return s.largeFiles(ctx, `
		SELECT `+prefixed("f", fileCols)+`, COALESCE(p.name, '')
		  FROM files f LEFT JOIN files p ON p.id = f.parent_id
		 WHERE f.id IN (SELECT id FROM files INDEXED BY idx_files_search
		                 WHERE trash_id IS NULL AND is_dir = 0 AND size_bytes > 0 ORDER BY size_bytes DESC, id LIMIT ?)
		 ORDER BY f.size_bytes DESC, f.id`, largestFiles)
}
