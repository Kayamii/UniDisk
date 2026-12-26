package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Moving (v1.5.0, UD-030). The folder tree of managed items exists only in
// UniDisk, so moving one changes its row and nothing at the provider.

// Why a move was refused. An item the caller can't see is ErrNotFound.
var (
	ErrFolderNotFound = errors.New("the folder to move to wasn't found")
	ErrNotAFolder     = errors.New("items can only be moved into a folder")
	ErrFolderViewOnly = errors.New("the folder to move to is shared with you to view only")
	ErrReadOnlyItem   = errors.New("content discovered in a storage provider is read-only in UniDisk")
	ErrCantChange     = errors.New("you can view this item but not change it")
	ErrNotYoursToMove = errors.New("only its owner can move this out of their files")
	ErrIntoItself     = errors.New("a folder can't be moved into itself")
	ErrBeingDeleted   = errors.New("this is being deleted")
)

// NameTakenError says which of several items clashes with a name in the
// destination. It matches ErrNameTaken.
type NameTakenError struct{ Name string }

func (e *NameTakenError) Error() string {
	return fmt.Sprintf("%q already exists in that folder", e.Name)
}

func (e *NameTakenError) Unwrap() error { return ErrNameTaken }

// MoveFiles puts items into another folder, or at the top level for a nil
// parent: all of them, or none and an error. What is inside a folder moves
// with it.
//
// Being inside someone's top-level folder is what makes an item theirs (see
// access.go), so a move can change the owner:
//
//   - whoever has full access to an item may move it anywhere they can add to;
//     in another person's folder it becomes that person's;
//   - whoever may only edit it can rearrange it among its owner's folders, but
//     not take it away from them;
//   - at the top level it stays with the owner it had, whoever moves it.
//
// Entries on the item itself move along; those on the folders above it are
// left behind, and those of the new folder apply.
//
// deleting says whether a folder is being deleted. Everything is checked in
// the transaction that moves the items. As the database has one connection, a
// deletion that starts later sees the result.
func (s *Store) MoveFiles(ctx context.Context, c Caller, ids []int64, parent *int64, deleting func(id int64) bool) error {
	return s.move(ctx, c, ids, parent, deleting, nil)
}

// PreviewMove makes the same move, says what it changes for people, and
// undoes it. A move that would be refused is refused here too.
func (s *Store) PreviewMove(ctx context.Context, c Caller, ids []int64, parent *int64, deleting func(id int64) bool) (*MoveEffects, error) {
	p := &movePreview{counts: map[AccessChange]int{}, standings: map[principal]standing{}}
	if err := s.move(ctx, c, ids, parent, deleting, p); err != nil {
		return nil, err
	}
	return p.effects(), nil
}

func (s *Store) move(ctx context.Context, c Caller, ids []int64, parent *int64, deleting func(id int64) bool, preview *movePreview) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	above := map[int64]bool{} // the destination and the folders above it
	var newOwner int64
	if parent != nil {
		level, err := accessTo(ctx, tx, c, *parent)
		if errors.Is(err, ErrNotFound) || (err == nil && level == AccessNone) {
			return ErrFolderNotFound
		}
		if err != nil {
			return err
		}
		var isDir bool
		var origin string
		if err := tx.QueryRowContext(ctx, `SELECT is_dir, origin FROM files WHERE id = ?`, *parent).Scan(&isDir, &origin); err != nil {
			return err
		}
		switch {
		case !isDir:
			return ErrNotAFolder
		case origin == OriginDiscovered:
			return ErrReadOnlyItem
		case level < AccessEdit:
			return ErrFolderViewOnly
		}
		chain, err := ancestorIDs(ctx, tx, *parent)
		if err != nil {
			return err
		}
		for _, id := range chain {
			if deleting(id) {
				return ErrBeingDeleted
			}
			above[id] = true
		}
		if newOwner, err = treeOwner(ctx, tx, *parent); err != nil {
			return err
		}
		if preview != nil {
			preview.managesFolder = level == AccessFull
			if preview.folder, err = entriesAbove(ctx, tx, *parent); err != nil {
				return err
			}
		}
	}

	for _, id := range ids {
		level, err := accessTo(ctx, tx, c, id)
		if err != nil {
			return err
		}
		if level == AccessNone {
			return ErrNotFound
		}
		var from sql.NullInt64
		var name, origin string
		if err := tx.QueryRowContext(ctx, `SELECT parent_id, name, origin FROM files WHERE id = ?`, id).Scan(&from, &name, &origin); err != nil {
			return err
		}
		if origin == OriginDiscovered {
			return ErrReadOnlyItem
		}
		owner, err := treeOwner(ctx, tx, id)
		if err != nil {
			return err
		}
		if level < AccessFull {
			// As for renaming: an edit share is about what's inside the shared
			// folder, not the folder itself.
			folder := AccessNone
			if from.Valid {
				if folder, err = accessTo(ctx, tx, c, from.Int64); err != nil {
					return err
				}
			}
			if folder < AccessEdit {
				return ErrCantChange
			}
			if parent == nil || owner != newOwner {
				return ErrNotYoursToMove
			}
		}
		if above[id] {
			return ErrIntoItself
		}
		chain, err := ancestorIDs(ctx, tx, id)
		if err != nil {
			return err
		}
		for _, a := range chain {
			if deleting(a) {
				return ErrBeingDeleted
			}
		}
		if preview != nil {
			to := newOwner
			if parent == nil {
				to = owner
			}
			if err := preview.add(ctx, tx, id, level, owner, to, parent == nil); err != nil {
				return err
			}
		}
		if parent == nil {
			if err := keepUploader(ctx, tx, `id = ?`, id); err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE files SET parent_id = NULL, user_id = ? WHERE id = ?`, owner, id)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE files SET parent_id = ? WHERE id = ?`, *parent, id)
		}
		if err != nil {
			if isNameTaken(err) {
				return &NameTakenError{Name: name}
			}
			return err
		}
	}
	if preview != nil {
		return nil // rolled back
	}
	return tx.Commit()
}

// ancestorIDs lists an item and the folders above it.
func ancestorIDs(ctx context.Context, tx *sql.Tx, id int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx, ancestorsCTE+` SELECT id FROM anc`, id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var a int64
		if err := rows.Scan(&a); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
