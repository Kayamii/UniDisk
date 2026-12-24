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
	kids, err := f.st.ListChildren(context.Background(), &big, Listing{})
	if err != nil || len(kids) != 1000 || f.parentOf(t, big) != f.plans {
		t.Errorf("%d items inside after the move (%v)", len(kids), err)
	}
}

func TestPreviewMove(t *testing.T) {
	f := newAccessFixture(t)
	admin := Caller{UserID: f.carol.UserID, All: true}
	inbox := f.folder(t, f.bob, nil, "Inbox")
	open := f.folder(t, f.alice, &f.projects, "Open")
	private := f.folder(t, f.alice, nil, "Private")
	f.share(t, inbox, PrincipalUser, f.alice.UserID, PermissionEdit)
	f.share(t, f.projects, PrincipalUser, f.bob.UserID, PermissionEdit)
	f.share(t, open, PrincipalEveryone, 0, PermissionView)
	f.share(t, f.aliceRoot, PrincipalRole, f.team, PermissionView)

	// Bob is in the team; Dave has files.all.
	forBob, forTeam := f.folder(t, f.alice, nil, "For Bob"), f.folder(t, f.alice, nil, "For the team")
	f.share(t, forBob, PrincipalUser, f.bob.UserID, PermissionView)
	f.share(t, forTeam, PrincipalRole, f.team, PermissionEdit)
	inBobs, inTeams := f.folder(t, f.alice, &forBob, "a"), f.folder(t, f.alice, &forTeam, "b")
	bobsToo := f.folder(t, f.alice, &forTeam, "c")
	f.share(t, bobsToo, PrincipalUser, f.bob.UserID, PermissionView)
	adminRole, err := f.st.RoleByName(context.Background(), "Admin")
	if err != nil {
		t.Fatal(err)
	}
	dave, err := f.st.CreateUser(context.Background(), "dave@x", "h", adminRole.ID, false)
	if err != nil {
		t.Fatal(err)
	}
	forAdmins := f.folder(t, f.alice, nil, "For admins")
	f.share(t, forAdmins, PrincipalRole, adminRole.ID, PermissionView)
	f.share(t, forAdmins, PrincipalUser, dave.ID, PermissionEdit)

	cases := []struct {
		name   string
		caller Caller
		parent *int64
		ids    []int64
		want   string
	}{
		{"from a user to their role: they get more", f.alice, &forTeam, []int64{inBobs}, "Team none>edit;bob@x view>edit;"},
		{"from a role to one of its users: they keep some", f.alice, &forBob, []int64{inTeams}, "Team edit>none;bob@x edit>view;"},
		{"a change for one of two", f.alice, nil, []int64{inTeams, bobsToo}, "Team edit>none;bob@x edit>view some;"},
		{"a former owner whose role can edit", admin, &forTeam, []int64{f.bobRoot}, "owner alice@x;Team none>edit;bob@x full>edit;"},
		{"nothing changes for files.all", f.alice, &forAdmins, []int64{f.aliceRoot}, ""},
		{"nothing changes", f.alice, &private, []int64{f.folder(t, f.alice, nil, "Empty")}, ""},
		{"into a shared folder", f.alice, &f.projects, []int64{private}, "bob@x none>edit;"},
		{"out of it", f.alice, nil, []int64{f.plan}, "bob@x edit>none;"},
		// The team, with Bob, could view it anyway through its own share; Bob gets more.
		{"what's shared on the item stays", f.alice, &open, []int64{f.aliceRoot}, "Everyone none>view;bob@x view>edit;"},
		{"open to more people", f.alice, &open, []int64{f.plan}, "Everyone none>view;"},
		{"an editor learns only that it changes", f.bob, &open, []int64{f.plan}, "audience;"},
		{"giving it away", f.alice, &inbox, []int64{f.plan}, "owner;audience;"},
		{"giving away one of two", f.bob, &f.projects, []int64{f.bobRoot, f.plans}, "owner;audience;"},
		{"admin giving it to someone", admin, &inbox, []int64{f.aliceRoot}, "owner bob@x;alice@x full>edit;"},
		{"admin taking it", admin, &private, []int64{f.bobRoot}, "owner alice@x;bob@x full>none;"},
		{"admin, to the top", admin, nil, []int64{f.bobNotes}, "bob@x edit>none;"},
	}
	for _, c := range cases {
		e, err := f.st.PreviewMove(context.Background(), c.caller, c.ids, c.parent, noneDeleting)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		got := ""
		if e.OwnerChanges > 0 {
			got += "owner"
			if e.NewOwner != "" {
				got += " " + e.NewOwner
			}
			got += ";"
		}
		if e.AudienceChanges && len(e.Changes) == 0 {
			got += "audience;"
		}
		for _, x := range e.Changes {
			got += x.Name + " " + x.From + ">" + x.To
			if x.Items != len(c.ids) {
				got += " some"
			}
			got += ";"
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if p := f.parentOf(t, f.plan); p != f.plans {
		t.Errorf("a preview moved something: now in %d", p)
	}
	if _, err := f.st.PreviewMove(context.Background(), f.bob, []int64{f.plan}, nil, noneDeleting); !errors.Is(err, ErrNotYoursToMove) {
		t.Errorf("preview of a refused move: %v", err)
	}
}
