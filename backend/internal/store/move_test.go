package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func noneDeleting(int64) bool { return false }

func (f *accessFixture) folder(t *testing.T, owner Caller, parent *int64, name string) int64 {
	t.Helper()
	n, err := f.st.CreateFile(context.Background(), &File{UserID: owner.UserID, ParentID: parent, Name: name, IsDir: true})
	if err != nil {
		t.Fatal(err)
	}
	return n.ID
}

func (f *accessFixture) move(c Caller, parent *int64, ids ...int64) error {
	return f.st.MoveFiles(context.Background(), c, ids, parent, noneDeleting)
}

func (f *accessFixture) parentOf(t *testing.T, id int64) int64 {
	t.Helper()
	n, err := f.st.FileByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if n.ParentID == nil {
		return 0
	}
	return *n.ParentID
}

func TestMoveRefusals(t *testing.T) {
	f := newAccessFixture(t)
	admin := Caller{UserID: f.carol.UserID, All: true}
	clash := f.folder(t, f.alice, nil, "plan.txt")
	bobs := f.folder(t, f.bob, nil, "Bob's")
	shown := f.folder(t, f.alice, nil, "Shown")
	f.share(t, shown, PrincipalUser, f.bob.UserID, PermissionView)
	f.share(t, f.projects, PrincipalUser, f.bob.UserID, PermissionEdit)
	missing := int64(999999)
	cases := []struct {
		name   string
		caller Caller
		parent *int64
		id     int64
		want   error
	}{
		{"missing item", f.alice, &f.projects, missing, ErrNotFound},
		{"someone's private item", f.bob, &bobs, f.aliceRoot, ErrNotFound},
		{"missing folder", f.alice, &missing, f.aliceRoot, ErrFolderNotFound},
		{"someone's private folder", f.alice, &bobs, f.aliceRoot, ErrFolderNotFound},
		{"into a file", f.alice, &f.aliceRoot, f.plan, ErrNotAFolder},
		{"into a folder shared to view", f.bob, &shown, f.bobRoot, ErrFolderViewOnly},
		{"into indexed content", admin, &f.indexed, f.aliceRoot, ErrReadOnlyItem},
		{"indexed content", admin, &f.projects, f.foundFile, ErrReadOnlyItem},
		{"indexed content to the top", admin, nil, f.foundFile, ErrReadOnlyItem},
		{"into itself", f.alice, &f.projects, f.projects, ErrIntoItself},
		{"into a folder inside it", f.alice, &f.plans, f.projects, ErrIntoItself},
		{"the shared folder itself, by an editor", f.bob, &bobs, f.projects, ErrCantChange},
		{"out of its owner's files, by an editor", f.bob, &bobs, f.plan, ErrNotYoursToMove},
		{"to the top, by an editor", f.bob, nil, f.plan, ErrNotYoursToMove},
		{"to the top, by an editor who uploaded it", f.bob, nil, f.bobNotes, ErrNotYoursToMove},
	}
	for _, c := range cases {
		if err := f.move(c.caller, c.parent, c.id); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.name, err, c.want)
		}
	}

	// A name that's taken says which, and nothing of the batch has moved.
	err := f.move(f.alice, &f.plans, f.aliceRoot, clash)
	var taken *NameTakenError
	if !errors.As(err, &taken) || !errors.Is(err, ErrNameTaken) || taken.Name != "plan.txt" {
		t.Errorf("name clash: %v", err)
	}
	if p := f.parentOf(t, f.aliceRoot); p != 0 {
		t.Errorf("part of a refused batch moved to %d", p)
	}
	if err := f.move(f.alice, &f.projects, f.aliceRoot, missing); !errors.Is(err, ErrNotFound) || f.parentOf(t, f.aliceRoot) != 0 {
		t.Errorf("batch with a missing item: %v, first item in %d", err, f.parentOf(t, f.aliceRoot))
	}
}

func TestMoveChangesOwnerAndAudience(t *testing.T) {
	f := newAccessFixture(t)
	admin := Caller{UserID: f.carol.UserID, All: true}
	inbox := f.folder(t, f.bob, nil, "Inbox")
	f.share(t, inbox, PrincipalUser, f.alice.UserID, PermissionEdit)
	f.share(t, f.projects, PrincipalUser, f.bob.UserID, PermissionEdit)
	f.share(t, f.plan, PrincipalUser, f.carol.UserID, PermissionView)

	// An editor rearranges what's inside the shared folder.
	if err := f.move(f.bob, &f.projects, f.plan); err != nil {
		t.Fatalf("editor, within the shared folder: %v", err)
	}
	// The owner takes it out: the folder's audience loses it, its own keeps it.
	if err := f.move(f.alice, nil, f.plan); err != nil {
		t.Fatal(err)
	}
	if b, c := f.level(t, f.bob, f.plan), f.level(t, f.carol, f.plan); b != AccessNone || c != AccessView {
		t.Errorf("at the top level: bob %v, carol %v; want none, view", b, c)
	}
	// Into someone else's folder: theirs from then on.
	if err := f.move(f.alice, &inbox, f.plan); err != nil {
		t.Fatal(err)
	}
	if a, b := f.level(t, f.alice, f.plan), f.level(t, f.bob, f.plan); a != AccessEdit || b != AccessFull {
		t.Errorf("in bob's folder: alice %v, bob %v; want edit, full", a, b)
	}

	// To the top level, items stay with the tree's owner: not with whoever
	// uploaded them, nor with the admin who moves them.
	if err := f.move(admin, nil, f.bobNotes, f.plan); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]Caller{f.bobNotes: f.alice, f.plan: f.bob} {
		if l := f.level(t, want, id); l != AccessFull {
			t.Errorf("item %d belongs to the wrong person: %v for its owner", id, l)
		}
	}
	if l := f.level(t, f.bob, f.bobNotes); l != AccessNone {
		t.Errorf("uploader got %v of alice's file", l)
	}
	// Moving to where it already is changes nothing.
	if err := f.move(f.alice, &f.projects, f.plans); err != nil {
		t.Errorf("to the same folder: %v", err)
	}
}

func TestMoveRefusedWhileDeleting(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	busy := func(id int64) bool { return id == f.projects }
	if err := f.st.MoveFiles(ctx, f.alice, []int64{f.aliceRoot}, &f.plans, busy); !errors.Is(err, ErrBeingDeleted) {
		t.Errorf("into a folder being deleted: %v", err)
	}
	if err := f.st.MoveFiles(ctx, f.alice, []int64{f.plan}, nil, busy); !errors.Is(err, ErrBeingDeleted) {
		t.Errorf("out of a folder being deleted: %v", err)
	}
}

func TestMoveBigFolder(t *testing.T) {
	f := newAccessFixture(t)
	big := f.folder(t, f.alice, nil, "Big")
	for i := range 1000 {
		if _, err := f.st.CreateFile(context.Background(), &File{UserID: f.alice.UserID, ParentID: &big, Name: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	start := time.Now()
	if err := f.move(f.alice, &f.plans, big); err != nil {
		t.Fatal(err)
	}
	t.Logf("moved a folder of 1000 in %v", time.Since(start))
	kids, err := f.st.ListChildren(context.Background(), &big, 0, 0)
	if err != nil || len(kids) != 1000 || f.parentOf(t, big) != f.plans {
		t.Errorf("%d items inside after the move (%v)", len(kids), err)
	}
}
