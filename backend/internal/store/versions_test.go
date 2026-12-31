package store

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

type versionFixture struct {
	*accessFixture
	acct *Account
	now  time.Time
}

func newVersionFixture(t *testing.T) *versionFixture {
	f := newAccessFixture(t)
	acct, err := f.st.CreateAccount(context.Background(), &Account{UserID: f.alice.UserID, Provider: "s3", DisplayName: "b", CredentialsJSON: "x", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	mustExec(t, f.st.db, fmt.Sprintf(`UPDATE files SET account_id = %d, remote_id = 'first' || id, size_bytes = 1 WHERE is_dir = 0 AND origin = 'managed'`, acct.ID))
	recordObjects(t, f.st)
	return &versionFixture{f, acct, time.Now().Add(time.Hour).Truncate(time.Second)}
}

// replace gives a file the content "remote", a minute after the last one.
func (f *versionFixture) replace(t *testing.T, id int64, by Caller, remote string, size int64) {
	t.Helper()
	f.now = f.now.Add(time.Minute)
	n, err := f.st.ReplaceContent(context.Background(), by, id, FileContent{f.acct.ID, remote, size, "text/plain", "sum of " + remote, "", 0}, f.now, noneDeleting)
	if err != nil {
		t.Fatal(err)
	}
	if n.ID != id || *n.RemoteID != remote || n.SizeBytes != size || !n.UpdatedAt.Equal(f.now) {
		t.Fatalf("after replacing: %+v", n)
	}
}

// content is "current < version < version", each "remote by uploader".
func (f *versionFixture) content(t *testing.T, id int64) string {
	t.Helper()
	ctx := context.Background()
	n, err := f.st.AnyFileByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := f.st.CurrentVersion(ctx, n)
	if err != nil {
		t.Fatal(err)
	}
	out := []string{*n.RemoteID + " by " + cur.UploadedBy}
	vs, err := f.st.Versions(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	sums := [][2]string{{*n.RemoteID, cur.SHA256}}
	for _, v := range vs {
		out = append(out, v.RemoteID+" by "+v.UploadedBy)
		sums = append(sums, [2]string{v.RemoteID, v.SHA256})
	}
	for _, s := range sums { // the first content came without a checksum
		if want := "sum of " + s[0]; s[1] != want && (s[1] != "" || !strings.HasPrefix(s[0], "first")) {
			t.Errorf("the checksum of %s is %q", s[0], s[1])
		}
	}
	return strings.Join(out, " < ")
}

func (f *versionFixture) want(t *testing.T, what string, id int64, want string) {
	t.Helper()
	if got := f.content(t, id); got != want {
		t.Errorf("%s: %s\nwant %s", what, got, want)
	}
}

func TestReplaceAndRestoreContent(t *testing.T) {
	f := newVersionFixture(t)
	ctx := context.Background()
	id := f.plan
	first := fmt.Sprintf("first%d", id)
	f.share(t, f.plans, "user", f.bob.UserID, "edit")
	f.want(t, "at first", id, first+" by alice@x")
	f.replace(t, id, f.bob, "two", 20)
	f.replace(t, id, f.alice, "three", 300)
	f.want(t, "replaced twice", id, "three by alice@x < two by bob@x < "+first+" by alice@x")

	vs, _ := f.st.Versions(ctx, id)
	if v := vs[0]; v.SizeBytes != 20 || !v.UploadedAt.Equal(f.now.Add(-time.Minute)) || !v.ReplacedAt.Equal(f.now) {
		t.Errorf("the second content: %+v", v)
	}
	gone := vs[1].ID
	if _, err := f.st.RestoreVersion(ctx, f.bob, f.bobNotes, gone, f.now, noneDeleting, noneDeleting); !errors.Is(err, ErrNotFound) {
		t.Errorf("another file's version: %v", err)
	}
	if _, err := f.st.RestoreVersion(ctx, f.alice, id, gone, f.now, noneDeleting, func(v int64) bool { return v == gone }); !errors.Is(err, ErrNotFound) {
		t.Errorf("a version whose bytes are being deleted: %v", err)
	}
	f.want(t, "nothing restored", id, "three by alice@x < two by bob@x < "+first+" by alice@x")
	n, err := f.st.RestoreVersion(ctx, f.alice, id, gone, f.now, noneDeleting, noneDeleting)
	if err != nil || n.SizeBytes != 1 || n.Name != "plan.txt" {
		t.Fatalf("restore: %+v, %v", n, err)
	}
	f.want(t, "the first one restored", id, first+" by alice@x < three by alice@x < two by bob@x")
	if _, err := f.st.RestoreVersion(ctx, f.alice, id, gone, f.now, noneDeleting, noneDeleting); !errors.Is(err, ErrNotFound) {
		t.Errorf("restored twice: %v", err)
	}

	// Who uploaded what outlives neither the user nor turns into someone else.
	if err := f.st.DeleteUser(ctx, f.alice.UserID, f.carol.UserID); err != nil {
		t.Fatal(err)
	}
	f.want(t, "Alice is gone", id, first+" by  < three by  < two by bob@x")
}

// A file that never got new content has its uploader in user_id, which says
// whose it is and can change.
func TestTheFirstUploaderIsRemembered(t *testing.T) {
	f := newVersionFixture(t)
	ctx := context.Background()
	first := func(id int64, by string) string { return fmt.Sprintf("first%d by %s", id, by) }
	created, err := f.st.FileByID(ctx, f.bobNotes)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.move(f.alice, nil, f.bobNotes); err != nil {
		t.Fatal(err)
	}
	f.want(t, "Bob's, now at Alice's top level", f.bobNotes, first(f.bobNotes, "bob@x"))
	if v, err := f.st.CurrentVersion(ctx, created); err != nil || !v.UploadedAt.Equal(created.CreatedAt.Truncate(time.Second)) {
		t.Errorf("uploaded at %v (%v), want %v", v.UploadedAt, err, created.CreatedAt)
	}
	if err := f.st.DeleteUser(ctx, f.alice.UserID, f.carol.UserID); err != nil {
		t.Fatal(err)
	}
	f.want(t, "Alice is gone", f.aliceRoot, first(f.aliceRoot, ""))
	f.want(t, "Alice is gone, Bob isn't", f.bobNotes, first(f.bobNotes, "bob@x"))
}

// Access may be gone by the time an upload is through.
func TestReplaceNeedsAccess(t *testing.T) {
	f := newVersionFixture(t)
	ctx := context.Background()
	try := func(c Caller) error {
		_, err := f.st.ReplaceContent(ctx, c, f.plan, FileContent{f.acct.ID, "x", 1, "text/plain", "", "", 0}, f.now, noneDeleting)
		return err
	}
	if err := try(f.bob); !errors.Is(err, ErrNotFound) {
		t.Errorf("without access: %v", err)
	}
	f.share(t, f.plan, "user", f.bob.UserID, "edit")
	if err := try(f.bob); !errors.Is(err, ErrCantChange) {
		t.Errorf("the file itself shared to edit: %v", err) // as for renaming
	}
	f.share(t, f.plans, "user", f.bob.UserID, "view")
	if err := try(f.bob); !errors.Is(err, ErrCantChange) {
		t.Errorf("the folder shared to view: %v", err)
	}
	f.share(t, f.plans, "user", f.bob.UserID, "edit")
	if err := try(f.bob); err != nil {
		t.Errorf("the folder shared to edit: %v", err)
	}
}

func TestReplaceIsRefused(t *testing.T) {
	f := newVersionFixture(t)
	ctx := context.Background()
	c := FileContent{f.acct.ID, "new", 1, "text/plain", "sum of new", "", 0}
	inFolder := func(id int64) bool { return id == f.projects }
	for _, tc := range []struct {
		what     string
		id       int64
		deleting func(int64) bool
		want     error
	}{
		{"a folder", f.plans, noneDeleting, ErrNotAFile},
		{"an indexed item", f.indexed, noneDeleting, ErrReadOnlyItem},
		{"nothing", 9999, noneDeleting, ErrNotFound},
		{"in a folder being deleted", f.plan, inFolder, ErrBeingDeleted},
	} {
		if _, err := f.st.ReplaceContent(ctx, f.alice, tc.id, c, f.now, tc.deleting); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", tc.what, err, tc.want)
		}
	}
	f.trash(t, f.alice, f.projects)
	if _, err := f.st.ReplaceContent(ctx, f.alice, f.plan, c, f.now, noneDeleting); !errors.Is(err, ErrNotFound) {
		t.Errorf("in the recycle bin: %v", err)
	}
	var n int
	if err := f.st.db.QueryRow(`SELECT COUNT(*) FROM file_versions`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d versions, %v", n, err)
	}
}

func TestVersionsToDrop(t *testing.T) {
	f := newVersionFixture(t)
	ctx := context.Background()
	for i := range 5 {
		f.replace(t, f.plan, f.alice, fmt.Sprintf("p%d", i), 1)
		f.replace(t, f.aliceRoot, f.alice, fmt.Sprintf("r%d", i), 1)
	}
	set := func(keep, days int) {
		t.Helper()
		if err := f.st.ChangeSettings(ctx, SettingsChange{VersionsKeep: &keep, VersionsMaxAgeDays: &days}); err != nil {
			t.Fatal(err)
		}
	}
	excess := func(at time.Time) string {
		t.Helper()
		list, err := f.st.ExcessVersions(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		slices.SortFunc(list, func(a, b StoredObject) int { return int(a.VersionID - b.VersionID) })
		var out []string
		for _, o := range list {
			if o.VersionID == 0 || o.AccountID != f.acct.ID {
				t.Errorf("%+v", o)
			}
			out = append(out, o.RemoteID)
		}
		return strings.Join(out, " ")
	}
	firstP, firstR := fmt.Sprintf("first%d", f.plan), fmt.Sprintf("first%d", f.aliceRoot)
	if got := excess(f.now); got != "" {
		t.Errorf("by default: %q", got)
	}
	set(2, 0)
	if got := excess(f.now); got != firstP+" "+firstR+" p0 r0 p1 r1" {
		t.Errorf("keep 2: %q", got)
	}
	f.trash(t, f.alice, f.projects) // with the plan
	if got := excess(f.now); got != firstR+" r0 r1" {
		t.Errorf("in the recycle bin they stay: %q", got)
	}
	set(100, 1)
	if got := excess(f.now.Add(23 * time.Hour)); got != "" {
		t.Errorf("not a day old: %q", got)
	}
	// Replaced 8, 6, 4, 2 and 0 minutes before now: the age counts from there.
	if got := excess(f.now.Add(24*time.Hour - 5*time.Minute)); got != firstR+" r0" {
		t.Errorf("a day old: %q", got)
	}
	for _, bad := range []SettingsChange{{VersionsKeep: new(int)}, {VersionsMaxAgeDays: ptr(-1)}} {
		if err := f.st.ChangeSettings(ctx, bad); err == nil {
			t.Error("bad settings were accepted")
		}
	}
}

func ptr[T any](v T) *T { return &v }

func TestVersionsAreStoredAndCounted(t *testing.T) {
	f := newVersionFixture(t)
	ctx := context.Background()
	other, err := f.st.CreateAccount(ctx, &Account{UserID: f.alice.UserID, Provider: "s3", DisplayName: "c", CredentialsJSON: "x", Status: "active"})
	if err != nil {
		t.Fatal(err)
	}
	f.replace(t, f.plan, f.alice, "two", 20)
	if _, err := f.st.ReplaceContent(ctx, f.alice, f.plan, FileContent{other.ID, "three", 300, "text/plain", "", "", 0}, f.now, noneDeleting); err != nil {
		t.Fatal(err)
	}
	stored := func() string {
		t.Helper()
		list, err := f.st.StoredUnder(ctx, f.projects)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, o := range list {
			out = append(out, o.RemoteID)
		}
		return strings.Join(out, " ")
	}
	firstP, notes := fmt.Sprintf("first%d", f.plan), fmt.Sprintf("first%d", f.bobNotes)
	if got := stored(); got != firstP+" two three "+notes {
		t.Errorf("stored: %q", got)
	}
	used, err := f.st.FileBytesByAccount(ctx, []int64{f.acct.ID, other.ID})
	if err != nil || used[f.acct.ID] != 24 || used[other.ID] != 300 { // four files or versions, one of 20
		t.Errorf("used: %v, %v", used, err)
	}
	usage := func(c Caller) Totals {
		t.Helper()
		u, err := f.st.UserUsage(ctx, c)
		if err != nil {
			t.Fatal(err)
		}
		return u.Versions
	}
	check := func(what string) {
		t.Helper()
		if a, b := usage(f.alice), usage(f.bob); a != (Totals{2, 21}) || b != (Totals{}) {
			t.Errorf("%s: Alice %v, Bob %v", what, a, b)
		}
		if c, err := f.st.PoolContent(ctx); err != nil || c.Versions != (Totals{2, 21}) {
			t.Errorf("%s: pool %+v, %v", what, c, err)
		}
	}
	check("live")
	f.trash(t, f.alice, f.projects)
	check("in the recycle bin")
	if _, err := f.st.RestoreFile(ctx, f.alice, f.projects, noneDeleting); err != nil {
		t.Fatal(err)
	}

	// A file whose only bytes are an older version's isn't swept away.
	if err := f.st.Forget(ctx, []StoredObject{{FileID: f.bobNotes}}); err != nil {
		t.Fatal(err)
	}
	if err := f.st.DeleteAccount(ctx, other.ID); err != nil {
		t.Fatal(err)
	}
	if done, err := f.st.DeleteEmptied(ctx, f.projects); done || err != nil {
		t.Errorf("deleted with versions left: %v %v", done, err)
	}
	// Its content can't be reached any more, so it doesn't become a version.
	f.replace(t, f.plan, f.alice, "four", 4)
	f.want(t, "after its account was disconnected", f.plan, "four by alice@x < two by alice@x < "+firstP+" by alice@x")
	if err := f.st.DeleteAccount(ctx, f.acct.ID); err != nil {
		t.Fatal(err)
	}
	if done, err := f.st.DeleteEmptied(ctx, f.projects); !done || err != nil {
		t.Errorf("nothing is left: %v %v", done, err)
	}
}

func TestNameConflicts(t *testing.T) {
	f := newVersionFixture(t)
	ctx := context.Background()
	names := func(c Caller, parent *int64, names ...string) string {
		t.Helper()
		list, err := f.st.NameConflicts(ctx, c.UserID, parent, names)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, c := range list {
			out = append(out, fmt.Sprintf("%s%d%v", c.Name, c.ID, c.IsDir))
		}
		return strings.Join(out, " ")
	}
	if got, want := names(f.alice, &f.plans, "plan.txt", "x", "bob-notes.txt"), fmt.Sprintf("bob-notes.txt%dfalse plan.txt%dfalse", f.bobNotes, f.plan); got != want {
		t.Errorf("in a folder: %q, want %q", got, want)
	}
	if got := names(f.alice, nil, "bob.txt", "plan.txt", "Indexed"); got != "" {
		t.Errorf("at her top level: %q; other people's, deeper and indexed items aren't there", got)
	}
	// Names may repeat at the top level: the last changed file counts.
	again, err := f.st.CreateFile(ctx, &File{UserID: f.alice.UserID, Name: "alice.txt"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.st.CreateFile(ctx, &File{UserID: f.alice.UserID, Name: "alice.txt", IsDir: true}); err != nil {
		t.Fatal(err)
	}
	if got, want := names(f.alice, nil, "alice.txt"), fmt.Sprintf("alice.txt%dfalse", again.ID); got != want {
		t.Errorf("the newer: %q, want %q", got, want)
	}
	f.replace(t, f.aliceRoot, f.alice, "two", 2)
	if got, want := names(f.alice, nil, "alice.txt"), fmt.Sprintf("alice.txt%dfalse", f.aliceRoot); got != want {
		t.Errorf("the changed: %q, want %q", got, want)
	}
	f.trash(t, f.alice, f.aliceRoot)
	if got, want := names(f.alice, nil, "alice.txt"), fmt.Sprintf("alice.txt%dfalse", again.ID); got != want {
		t.Errorf("not in the bin: %q, want %q", got, want)
	}

	if n, err := f.st.FreeName(ctx, f.alice.UserID, &f.plans, "plan.txt"); err != nil || n != "plan (2).txt" {
		t.Errorf("free name: %q, %v", n, err)
	}
	if _, err := f.st.CreateFile(ctx, &File{UserID: f.alice.UserID, ParentID: &f.plans, Name: "plan (2).txt"}); err != nil {
		t.Fatal(err)
	}
	if n, _ := f.st.FreeName(ctx, f.alice.UserID, &f.plans, "plan.txt"); n != "plan (3).txt" {
		t.Errorf("free name: %q", n)
	}
	if n, _ := f.st.FreeName(ctx, f.alice.UserID, &f.plans, "new.txt"); n != "new.txt" {
		t.Errorf("free name: %q", n)
	}
}
