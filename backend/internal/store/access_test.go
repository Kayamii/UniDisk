package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

// accessFixture: Alice owns a tree, Bob and Carol are other users. Bob is in
// the "Team" role, Carol in "Viewer".
//
//	Projects/            (Alice)
//	  Plans/             (Alice)
//	    plan.txt         (Alice)
//	    bob-notes.txt    (Bob, uploaded into Alice's folder)
//	alice.txt            (Alice, root)
//	bob.txt              (Bob, root)
//	Indexed/             (discovered: no owner)
//	  found.txt          (discovered)
type accessFixture struct {
	st                                     *Store
	alice, bob, carol                      Caller
	team, viewer                           int64
	projects, plans, plan, bobNotes        int64
	aliceRoot, bobRoot, indexed, foundFile int64
}

func newAccessFixture(t *testing.T) *accessFixture {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "unidisk.db"))
	if err != nil {
		t.Skipf("sqlite unavailable: %v", err) // CI requires sqlite; see the api tests
	}
	t.Cleanup(func() { _ = st.Close() })
	ctx := context.Background()
	if err := st.SeedRoles(ctx); err != nil {
		t.Fatal(err)
	}
	viewer, err := st.RoleByName(ctx, "Viewer")
	if err != nil {
		t.Fatal(err)
	}
	team, err := st.CreateRole(ctx, "Team", []Privilege{PrivFilesView})
	if err != nil {
		t.Fatal(err)
	}
	user := func(email string, role int64) Caller {
		u, err := st.CreateUser(ctx, email, "h", role, false)
		if err != nil {
			t.Fatal(err)
		}
		return Caller{UserID: u.ID, RoleID: role}
	}
	f := &accessFixture{st: st, team: team.ID, viewer: viewer.ID}
	f.alice = user("alice@x", viewer.ID)
	f.bob = user("bob@x", team.ID)
	f.carol = user("carol@x", viewer.ID)

	file := func(owner Caller, parent *int64, name string, dir bool) int64 {
		n, err := st.CreateFile(ctx, &File{UserID: owner.UserID, ParentID: parent, Name: name, IsDir: dir})
		if err != nil {
			t.Fatal(err)
		}
		return n.ID
	}
	f.projects = file(f.alice, nil, "Projects", true)
	f.plans = file(f.alice, &f.projects, "Plans", true)
	f.plan = file(f.alice, &f.plans, "plan.txt", false)
	f.bobNotes = file(f.bob, &f.plans, "bob-notes.txt", false)
	f.aliceRoot = file(f.alice, nil, "alice.txt", false)
	f.bobRoot = file(f.bob, nil, "bob.txt", false)
	res, err := st.db.Exec(`INSERT INTO files (user_id, name, is_dir, origin, account_id) VALUES (?, 'Indexed', 1, 'discovered', NULL)`, f.alice.UserID)
	if err != nil {
		t.Fatal(err)
	}
	f.indexed, _ = res.LastInsertId()
	res, err = st.db.Exec(`INSERT INTO files (user_id, parent_id, name, origin) VALUES (?, ?, 'found.txt', 'discovered')`, f.alice.UserID, f.indexed)
	if err != nil {
		t.Fatal(err)
	}
	f.foundFile, _ = res.LastInsertId()
	return f
}

func (f *accessFixture) level(t *testing.T, c Caller, id int64) AccessLevel {
	t.Helper()
	l, err := f.st.Access(context.Background(), c, id)
	if err != nil {
		t.Fatalf("Access(%+v, %d): %v", c, id, err)
	}
	return l
}

func (f *accessFixture) share(t *testing.T, id int64, kind string, principal int64, perm string) {
	t.Helper()
	if err := f.st.Share(context.Background(), id, kind, principal, perm, f.alice.UserID); err != nil {
		t.Fatal(err)
	}
}

func TestAccessOwnershipAndPrivacy(t *testing.T) {
	f := newAccessFixture(t)
	cases := []struct {
		name   string
		caller Caller
		id     int64
		want   AccessLevel
	}{
		{"owner, own root item", f.alice, f.aliceRoot, AccessFull},
		{"owner, deep in own tree", f.alice, f.plan, AccessFull},
		{"tree's owner, item someone else uploaded into it", f.alice, f.bobNotes, AccessFull},
		{"uploader inside someone else's tree gets nothing without a share", f.bob, f.bobNotes, AccessNone},
		{"uploader can't reach the folder above", f.bob, f.plans, AccessNone},
		{"other user, private item", f.carol, f.aliceRoot, AccessNone},
		{"other user, private tree", f.carol, f.plan, AccessNone},
		{"discovered items have no owner", f.alice, f.foundFile, AccessNone},
		{"files.all reaches everything", Caller{UserID: f.carol.UserID, All: true}, f.plan, AccessFull},
		{"files.all reaches discovered items", Caller{UserID: f.carol.UserID, All: true}, f.foundFile, AccessFull},
	}
	for _, c := range cases {
		if got := f.level(t, c.caller, c.id); got != c.want {
			t.Errorf("%s: access = %d, want %d", c.name, got, c.want)
		}
	}
	if _, err := f.st.Access(context.Background(), f.alice, 999999); err != ErrNotFound {
		t.Errorf("missing file: err = %v, want ErrNotFound", err)
	}
}

func TestAccessThroughShares(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()

	// A user share applies to the item and everything below it, to that user only.
	f.share(t, f.projects, PrincipalUser, f.carol.UserID, PermissionView)
	if got := f.level(t, f.carol, f.plan); got != AccessView {
		t.Errorf("user share inherited down: %d, want view", got)
	}
	if got := f.level(t, f.bob, f.plans); got != AccessNone {
		t.Errorf("user share leaked to another user: %d", got)
	}

	// The highest matching permission wins (view on the top, edit lower down).
	f.share(t, f.plans, PrincipalUser, f.carol.UserID, PermissionEdit)
	if got := f.level(t, f.carol, f.plan); got != AccessEdit {
		t.Errorf("max(view, edit) = %d, want edit", got)
	}
	if got := f.level(t, f.carol, f.projects); got != AccessView {
		t.Errorf("an edit share lower down doesn't raise the top: %d, want view", got)
	}

	// A role share applies to the role's members; changing role takes it away.
	f.share(t, f.aliceRoot, PrincipalRole, f.team, PermissionView)
	if got := f.level(t, f.bob, f.aliceRoot); got != AccessView {
		t.Errorf("role share: %d, want view", got)
	}
	if err := f.st.SetUserRole(ctx, f.bob.UserID, f.viewer); err != nil {
		t.Fatal(err)
	}
	if got := f.level(t, Caller{UserID: f.bob.UserID, RoleID: f.viewer}, f.aliceRoot); got != AccessNone {
		t.Errorf("after leaving the role: %d, want none", got)
	}

	// Everyone means every user.
	f.share(t, f.indexed, PrincipalEveryone, 0, PermissionView)
	for _, c := range []Caller{f.alice, f.bob, f.carol} {
		if got := f.level(t, c, f.foundFile); got != AccessView {
			t.Errorf("everyone share for user %d: %d, want view", c.UserID, got)
		}
	}

	// Sharing again changes the permission instead of adding an entry.
	f.share(t, f.indexed, PrincipalEveryone, 0, PermissionEdit)
	var n int
	if err := f.st.db.QueryRow(`SELECT COUNT(*) FROM file_access WHERE file_id = ?`, f.indexed).Scan(&n); err != nil || n != 1 {
		t.Errorf("entries after re-sharing: %d (%v), want 1", n, err)
	}
}

func TestSharesGoAwayWithTheirUserOrRole(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	f.share(t, f.aliceRoot, PrincipalUser, f.carol.UserID, PermissionView)
	f.share(t, f.aliceRoot, PrincipalRole, f.team, PermissionView)
	if err := f.st.DeleteUser(ctx, f.carol.UserID, f.alice.UserID); err != nil {
		t.Fatal(err)
	}
	if err := f.st.SetUserRole(ctx, f.bob.UserID, f.viewer); err != nil {
		t.Fatal(err)
	}
	if err := f.st.DeleteRole(ctx, f.team); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.st.db.QueryRow(`SELECT COUNT(*) FROM file_access`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("entries left after deleting their user and role: %d (%v)", n, err)
	}
	// A new user or role reusing an id must not inherit old shares.
	if got := f.level(t, Caller{UserID: f.carol.UserID}, f.aliceRoot); got != AccessNone {
		t.Errorf("deleted user's share still applies: %d", got)
	}
}

func TestSearchAndRootListingOnlyShowReachableItems(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	names := func(files []*File) []string {
		var out []string
		for _, x := range files {
			out = append(out, x.Name)
		}
		sort.Strings(out)
		return out
	}
	search := func(c Caller) []string {
		t.Helper()
		res, _, err := f.st.Search(ctx, c, SearchQuery{Name: ".txt", Limit: 100})
		if err != nil {
			t.Fatal(err)
		}
		return names(res)
	}
	eq := func(what string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Errorf("%s = %v, want %v", what, got, want)
			return
		}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("%s = %v, want %v", what, got, want)
				return
			}
		}
	}

	eq("alice's search", search(f.alice), "alice.txt", "bob-notes.txt", "plan.txt")
	eq("bob's search (his file in Alice's tree is Alice's)", search(f.bob), "bob.txt")
	eq("carol's search", search(f.carol))
	eq("files.all search", search(Caller{UserID: f.carol.UserID, All: true}),
		"alice.txt", "bob-notes.txt", "bob.txt", "found.txt", "plan.txt")

	f.share(t, f.plans, PrincipalRole, f.viewer, PermissionView)
	f.share(t, f.indexed, PrincipalEveryone, 0, PermissionView)
	eq("carol's search with shares", search(f.carol), "bob-notes.txt", "found.txt", "plan.txt")

	root, err := f.st.ListRootOwnedBy(ctx, f.alice.UserID, Listing{})
	if err != nil {
		t.Fatal(err)
	}
	eq("alice's root", names(root), "Projects", "alice.txt")
	root, err = f.st.ListRootOwnedBy(ctx, f.carol.UserID, Listing{})
	if err != nil {
		t.Fatal(err)
	}
	eq("carol's root (shares appear under Shared with me, not here)", names(root))
}

// Upgrading keeps everything visible to everyone (decision D-7, option A):
// each top-level item gets an "everyone: view" entry; nothing below does.
func TestMigrationSharesExistingRootItemsWithEveryone(t *testing.T) {
	path := v100Database(t)
	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	rows, err := st.db.Query(`SELECT file_id, principal_kind, principal_id, permission FROM file_access ORDER BY file_id`)
	if err != nil {
		t.Fatal(err)
	}
	var got []int64
	for rows.Next() {
		var id, pid int64
		var kind, perm string
		if err := rows.Scan(&id, &kind, &pid, &perm); err != nil {
			t.Fatal(err)
		}
		if kind != PrincipalEveryone || pid != 0 || perm != PermissionView {
			t.Errorf("entry on %d = %s/%d/%s, want everyone/0/view", id, kind, pid, perm)
		}
		got = append(got, id)
	}
	_ = rows.Close()
	// Root items of the v1.0.0 fixture: 1, 2, 3 and 5 (4 and 6 are inside folder 1).
	if len(got) != 4 || got[0] != 1 || got[1] != 2 || got[2] != 3 || got[3] != 5 {
		t.Fatalf("migrated entries on %v, want [1 2 3 5]", got)
	}
	// Another user reaches the old files to view, not to change.
	ctx := context.Background()
	if err := st.SeedRoles(ctx); err != nil {
		t.Fatal(err)
	}
	u, err := st.CreateUser(ctx, "later@x", "h", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if l, err := st.Access(ctx, Caller{UserID: u.ID}, 4); err != nil || l != AccessView {
		t.Fatalf("another user's access to an old file = %d (%v), want view", l, err)
	}
}

// What someone creates inside a shared folder belongs to that tree's owner:
// once the share is revoked, its creator keeps nothing.
func TestRevokingAShareRevokesWhatTheGranteeCreatedInside(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	f.share(t, f.projects, PrincipalUser, f.bob.UserID, PermissionEdit)
	g, err := f.st.CreateFile(ctx, &File{UserID: f.bob.UserID, ParentID: &f.projects, Name: "BobsFolder", IsDir: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := f.level(t, f.bob, g.ID); got != AccessEdit {
		t.Fatalf("grantee's own folder inside the share: %d, want edit (through the share)", got)
	}
	if got := f.level(t, f.alice, g.ID); got != AccessFull {
		t.Fatalf("tree owner on the grantee's folder: %d, want full", got)
	}
	if _, err := f.st.db.Exec(`DELETE FROM file_access WHERE file_id = ?`, f.projects); err != nil {
		t.Fatal(err)
	}
	if got := f.level(t, f.bob, g.ID); got != AccessNone {
		t.Fatalf("after revoking: %d, want none", got)
	}
	res, _, err := f.st.Search(ctx, f.bob, SearchQuery{Name: "Bobs", Limit: 10})
	if err != nil || len(res) != 0 {
		t.Fatalf("after revoking, search finds %v (%v)", res, err)
	}
}

// Parent links forming a cycle (a rescan racing with moves in the provider
// could cause one) must not make access checks run forever.
func TestAccessTerminatesOnAParentCycle(t *testing.T) {
	f := newAccessFixture(t)
	// Projects -> Plans -> Projects
	if _, err := f.st.db.Exec(`UPDATE files SET parent_id = ? WHERE id = ?`, f.plans, f.projects); err != nil {
		t.Fatal(err)
	}
	done := make(chan AccessLevel, 1)
	go func() {
		l, _ := f.st.Access(context.Background(), f.carol, f.plan)
		done <- l
	}()
	select {
	case got := <-done:
		if got != AccessNone {
			t.Fatalf("access in a cycle = %d, want none", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Access did not terminate on a parent cycle")
	}
}

// A role entry can't use id 0, which users without a role would match.
func TestRoleShareWithIDZeroIsRejected(t *testing.T) {
	f := newAccessFixture(t)
	if err := f.st.Share(context.Background(), f.aliceRoot, PrincipalRole, 0, PermissionView, f.alice.UserID); err == nil {
		t.Fatal("a role share with id 0 was accepted")
	}
	if err := f.st.Share(context.Background(), f.aliceRoot, PrincipalUser, 0, PermissionView, f.alice.UserID); err == nil {
		t.Fatal("a user share with id 0 was accepted")
	}
	// A user without a role matches no role entries.
	f.share(t, f.aliceRoot, PrincipalRole, f.team, PermissionView)
	if got := f.level(t, Caller{UserID: f.carol.UserID}, f.aliceRoot); got != AccessNone {
		t.Fatalf("role-less user: %d, want none", got)
	}
}

// Deleting a user keeps their files (and accounts): they go to the admin.
func TestDeletingAUserTransfersTheirFiles(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	if err := f.st.DeleteUser(ctx, f.bob.UserID, f.alice.UserID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []int64{f.bobRoot, f.bobNotes} {
		file, err := f.st.FileByID(ctx, id)
		if err != nil {
			t.Fatalf("Bob's file %d is gone: %v", id, err)
		}
		if file.UserID != f.alice.UserID {
			t.Fatalf("file %d owner = %d, want the admin %d", id, file.UserID, f.alice.UserID)
		}
	}
	if err := f.st.DeleteUser(ctx, f.alice.UserID, f.alice.UserID); err == nil {
		t.Fatal("transferring to the deleted user was accepted")
	}
}

// Upgrading a v1.2.0 database (schema 2, with indexed content): every
// top-level item, managed or discovered, gets "everyone: view".
func TestMigrationFromV120SharesRootsIncludingIndexedAccounts(t *testing.T) {
	// A schema-2 database as v1.1.0 to v1.2.0 leave it: the v1.0.0 fixture
	// with migrations 1 and 2 applied, plus an indexed account's root folder.
	path := v100Database(t)
	db := openRaw(t, path)
	ctx := context.Background()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, up := range []func(context.Context, *sql.Tx) error{migrateFilesDiscovery, migrateScans} {
		if err := up(ctx, tx); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `INSERT INTO files (user_id, name, is_dir, origin) VALUES (1, 'Indexed account', 1, 'discovered')`)
	mustExec(t, db, `PRAGMA user_version = 2`)
	_ = db.Close()

	st, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	var n, discovered int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM file_access a JOIN files f ON f.id = a.file_id
		WHERE a.principal_kind = 'everyone' AND f.parent_id IS NULL`).Scan(&n); err != nil || n != 5 {
		t.Fatalf("everyone entries on roots = %d (%v), want 5 (4 managed + the indexed account)", n, err)
	}
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM file_access a JOIN files f ON f.id = a.file_id
		WHERE f.origin = 'discovered'`).Scan(&discovered); err != nil || discovered != 1 {
		t.Fatalf("entries on the indexed account root = %d (%v), want 1", discovered, err)
	}
	set, err := st.GetSettings(ctx)
	if err != nil || set.DefaultUploadVisibility != VisibilityPrivate {
		t.Fatalf("default upload visibility after upgrading = %+v (%v), want private", set, err)
	}
	if backups, _ := filepath.Glob(path + ".pre-v*.bak"); len(backups) != 1 {
		t.Fatalf("backups = %v, want one", backups)
	}
}
