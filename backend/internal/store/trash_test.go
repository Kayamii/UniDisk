package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func (f *accessFixture) trash(t *testing.T, by Caller, id int64) {
	t.Helper()
	if err := f.st.TrashFile(context.Background(), id, by.UserID, time.Now(), noneDeleting); err != nil {
		t.Fatalf("trash %d: %v", id, err)
	}
}

func (f *accessFixture) bin(t *testing.T, c Caller, everyones bool) string {
	t.Helper()
	items, err := f.st.Trash(context.Background(), c, everyones, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, len(items))
	for i, it := range items {
		out[i] = fmt.Sprintf("%s>%s", it.Name, it.Folder)
		if it.CanPurge {
			out[i] += "!"
		}
	}
	return strings.Join(out, " ")
}

// Nothing but the bin shows a deleted item or anything in it, to anyone.
func TestTrashedItemsAreGoneEverywhere(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	admin := Caller{UserID: f.carol.UserID, All: true}
	f.share(t, f.plans, PrincipalUser, f.bob.UserID, PermissionEdit)
	for _, id := range []int64{f.plan, f.plans} {
		if err := f.st.AddFavorite(ctx, f.alice, id); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.st.RecordUse(ctx, f.alice.UserID, f.plan, UsedOpened); err != nil {
		t.Fatal(err)
	}
	mustExec(t, f.st.db, `UPDATE files SET size_bytes = 10 WHERE is_dir = 0`)
	link, err := f.st.CreatePresignedURL(ctx, &PresignedURL{Token: "tok", FileID: f.plan, CreatedBy: f.alice.UserID})
	if err != nil {
		t.Fatal(err)
	}

	// What each place shows, as one string to compare before and after.
	show := func() string {
		var b strings.Builder
		names := func(where string, files []*File, err error) {
			if err != nil {
				t.Fatalf("%s: %v", where, err)
			}
			fmt.Fprintf(&b, "%s:", where)
			for _, x := range files {
				b.WriteString(" " + x.Name)
			}
			b.WriteString("\n")
		}
		all, err := f.st.ListChildren(ctx, nil, Listing{})
		names("root", all, err)
		own, err := f.st.ListRootOwnedBy(ctx, f.alice.UserID, Listing{})
		names("home", own, err)
		in, err := f.st.ListChildren(ctx, &f.projects, Listing{})
		names("folder", in, err)
		for who, c := range map[string]Caller{"alice": f.alice, "bob": f.bob, "admin": admin} {
			found, _, err := f.st.Search(ctx, c, SearchQuery{Limit: 50, Sort: SortName})
			if err != nil {
				t.Fatal(err)
			}
			var hit []string
			for _, x := range found {
				hit = append(hit, x.Name)
			}
			t.Logf("%s finds %v", who, hit)
			if in := strings.Contains(strings.Join(hit, " "), "plan"); in != !strings.Contains(f.bin(t, f.alice, false), "Plans") {
				t.Errorf("%s: plan.txt found = %v", who, in)
			}
		}
		fav, err := f.st.Favorites(ctx, f.alice, Listing{})
		names("favorites", fav, err)
		recent, err := f.st.RecentFiles(ctx, admin, 10)
		if err != nil {
			t.Fatal(err)
		}
		mine, err := f.st.RecentFiles(ctx, f.alice, 10)
		if err != nil {
			t.Fatal(err)
		}
		with, err := f.st.SharedWithMe(ctx, f.bob, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		by, err := f.st.SharedByMe(ctx, f.alice, 10, 0)
		if err != nil {
			t.Fatal(err)
		}
		u, err := f.st.UserUsage(ctx, f.alice)
		if err != nil {
			t.Fatal(err)
		}
		bobs, err := f.st.UserUsage(ctx, f.bob)
		if err != nil {
			t.Fatal(err)
		}
		c, err := f.st.PoolContent(ctx)
		if err != nil {
			t.Fatal(err)
		}
		big, err := f.st.LargestFiles(ctx)
		if err != nil {
			t.Fatal(err)
		}
		totals, err := f.st.UsageByUser(ctx)
		if err != nil {
			t.Fatal(err)
		}
		alices := int64(-1)
		for _, x := range totals {
			if x.UserID == f.alice.UserID {
				alices = x.Files
			}
		}
		_, _, lerr := f.st.ResolvePresigned(ctx, link.Token)
		fmt.Fprintf(&b, "recent %d %d, with %d/%d, by %d/%d, usage %d (%d) types %v largest %d, pool %d+%d (%d) largest %d, by user %d, link %v\n",
			len(recent), len(mine), len(with), bobs.SharedWithMe, len(by), u.SharedByMe, u.Files, u.Trash.Files, u.Types, len(u.Largest),
			c.Files, c.Folders, c.Trash.Files, len(big), alices, lerr)
		return b.String()
	}

	before := show()
	want := "folder: Plans\nfavorites: Plans plan.txt\nrecent 0 1, with 1/1, by 1/1, usage 3 (0) types [{other 3 30}] largest 3, pool 5+3 (0) largest 5, by user 3, link <nil>\n"
	if !strings.HasSuffix(before, want) {
		t.Fatalf("before:\n%s\nwant it to end with\n%s", before, want)
	}
	f.trash(t, f.alice, f.plans)
	after := show()
	want = "folder:\nfavorites:\nrecent 0 0, with 0/0, by 0/0, usage 1 (2) types [{other 1 10}] largest 1, pool 3+2 (2) largest 3, by user 1, link not found\n"
	if !strings.HasSuffix(after, want) {
		t.Errorf("after:\n%s\nwant it to end with\n%s", after, want)
	}
	if strings.Contains(after, "Plans") {
		t.Errorf("the deleted folder shows, or moved to the top level:\n%s", after)
	}

	// Not by id either, nor to change it.
	for _, id := range []int64{f.plans, f.plan} {
		for _, c := range []Caller{f.alice, f.bob, admin} {
			if l, err := f.st.Access(ctx, c, id); !errors.Is(err, ErrNotFound) || l != AccessNone {
				t.Errorf("access to %d: %v %v", id, l, err)
			}
		}
		if _, err := f.st.FileByID(ctx, id); !errors.Is(err, ErrNotFound) {
			t.Errorf("FileByID(%d): %v", id, err)
		}
		for what, err := range map[string]error{
			"rename":   f.st.RenameFile(ctx, id, "x"),
			"share":    f.st.ChangeShares(ctx, []int64{id}, []ShareChange{{PrincipalKind: PrincipalEveryone}}, nil, false, 0),
			"move":     f.move(f.alice, nil, id),
			"trash":    f.st.TrashFile(ctx, id, f.alice.UserID, time.Now(), noneDeleting),
			"favorite": f.st.addFavorite(ctx, f.bob.UserID, id),
		} {
			if !errors.Is(err, ErrNotFound) {
				t.Errorf("%s of %d: %v, want not found", what, id, err)
			}
		}
	}
	if err := f.move(f.alice, &f.plans, f.aliceRoot); !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("move into a deleted folder: %v", err)
	}
	if _, err := f.st.CreateFile(ctx, &File{UserID: f.alice.UserID, ParentID: &f.plans, Name: "late.txt"}); !errors.Is(err, ErrFolderNotFound) {
		t.Errorf("upload finishing in a deleted folder: %v", err)
	}
	if got := f.bin(t, f.alice, false); got != "Plans>Projects!" {
		t.Errorf("bin = %q", got)
	}

	// Restoring brings all of it back, under the same ids.
	if _, err := f.st.RestoreFile(ctx, f.alice, f.plans, noneDeleting); err != nil {
		t.Fatal(err)
	}
	if got := show(); got != before {
		t.Errorf("after restoring:\n%s\nwant\n%s", got, before)
	}
	if l := f.level(t, f.bob, f.plan); l != AccessEdit {
		t.Errorf("Bob's share after restoring: %v", l)
	}
	if got := f.bin(t, f.alice, false); got != "" {
		t.Errorf("bin after restoring = %q", got)
	}
}

func TestRestoreGoesBackOrToTheTop(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	restore := func(c Caller, id int64, want string) {
		t.Helper()
		r, err := f.st.RestoreFile(ctx, c, id, noneDeleting)
		if err != nil {
			t.Fatalf("restore %d: %v", id, err)
		}
		if got := r.Name + ">" + r.Folder; got != want {
			t.Errorf("restored to %q, want %q", got, want)
		}
		n, err := f.st.FileByID(ctx, id)
		if err != nil || n.Name != r.Name || (n.ParentID == nil) != (r.FolderID == nil) {
			t.Errorf("the row says %+v (%v)", n, err)
		}
	}

	// The name is taken by now, twice.
	for i := range 3 {
		n, err := f.st.CreateFile(ctx, &File{UserID: f.alice.UserID, ParentID: &f.plans, Name: "photo.jpg"})
		if err != nil {
			t.Fatal(err)
		}
		f.trash(t, f.alice, n.ID)
		defer func() {
			if at, _ := f.st.TrashedAt(ctx, n.ID); at != 0 {
				t.Errorf("%d is still in the bin", n.ID)
			}
		}()
		_ = i
	}
	ids, err := f.st.TrashOf(ctx, f.alice.UserID)
	if err != nil || len(ids) != 3 {
		t.Fatalf("%v %v", ids, err)
	}
	restore(f.alice, ids[0].ID, "photo.jpg>Plans")
	restore(f.alice, ids[1].ID, "photo (restored).jpg>Plans")
	restore(f.alice, ids[2].ID, "photo (restored 2).jpg>Plans")

	// Bob's file was in Alice's folder, which is deleted next: it goes to the
	// top level of Alice, whose it is, though Bob uploaded and deleted it.
	f.share(t, f.plans, PrincipalUser, f.bob.UserID, PermissionEdit)
	f.trash(t, f.bob, f.bobNotes)
	if a, b := f.bin(t, f.alice, false), f.bin(t, f.bob, false); a != "bob-notes.txt>Plans!" || b != "bob-notes.txt>Plans" {
		t.Errorf("bins: Alice %q, Bob %q; want it in both, and only hers to delete", a, b)
	}
	f.trash(t, f.alice, f.plans)
	if got := f.bin(t, f.bob, false); got != "" {
		t.Errorf("Bob's bin once the folder is gone = %q", got)
	}
	if _, err := f.st.RestoreFile(ctx, f.bob, f.bobNotes, noneDeleting); !errors.Is(err, ErrNotFound) {
		t.Errorf("Bob restores to Alice's top level: %v", err)
	}
	restore(f.alice, f.bobNotes, "bob-notes.txt>")
	if l := f.level(t, f.bob, f.bobNotes); l != AccessNone {
		t.Errorf("Bob's access to what's now private to Alice: %v", l)
	}
	if l := f.level(t, f.alice, f.bobNotes); l != AccessFull {
		t.Errorf("Alice's access: %v", l)
	}

	// The folder was deleted for good: what was deleted from it before stays.
	restore(f.alice, f.plans, "Plans>Projects")
	f.trash(t, f.alice, f.plan)
	f.trash(t, f.alice, f.plans)
	if err := f.st.DeleteFile(ctx, f.plans); err != nil {
		t.Fatal(err)
	}
	if got := f.bin(t, f.alice, false); got != "plan.txt>!" {
		t.Errorf("bin = %q", got)
	}
	restore(f.alice, f.plan, "plan.txt>")

	// Its folder belongs to someone else now: restoring there would give it away.
	docs := f.folder(t, f.alice, nil, "Docs")
	if err := f.move(f.alice, &docs, f.plan); err != nil {
		t.Fatal(err)
	}
	f.trash(t, f.alice, f.plan)
	mustExec(t, f.st.db, `UPDATE files SET user_id = ? WHERE id = ?`, f.bob.UserID, docs)
	f.share(t, docs, PrincipalUser, f.alice.UserID, PermissionEdit)
	restore(f.alice, f.plan, "plan.txt>")
}

func TestWhoSeesTheTrash(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	admin := Caller{UserID: f.carol.UserID, All: true}
	f.share(t, f.projects, PrincipalUser, f.bob.UserID, PermissionEdit)
	f.trash(t, f.bob, f.plan)
	f.trash(t, f.alice, f.aliceRoot)
	f.trash(t, f.bob, f.bobRoot)
	if got := f.bin(t, f.alice, false); got != "alice.txt>! plan.txt>Plans!" {
		t.Errorf("Alice's bin = %q", got)
	}
	if got := f.bin(t, f.bob, false); got != "bob.txt>! plan.txt>Plans" {
		t.Errorf("Bob's bin = %q", got)
	}
	if got := f.bin(t, admin, false); got != "" {
		t.Errorf("the admin's own bin = %q", got)
	}
	if got := f.bin(t, admin, true); got != "bob.txt>! alice.txt>! plan.txt>Plans!" {
		t.Errorf("everyone's bin = %q", got)
	}
	if got := f.bin(t, f.bob, true); got != "bob.txt>! plan.txt>Plans" {
		t.Errorf("Bob asks for everyone's bin and gets %q", got)
	}
	if err := f.st.Unshare(ctx, f.projects, PrincipalUser, f.bob.UserID); err != nil {
		t.Fatal(err)
	}
	if got := f.bin(t, f.bob, false); got != "bob.txt>!" {
		t.Errorf("Bob's bin without the share = %q", got)
	}
	if _, err := f.st.RestoreFile(ctx, f.bob, f.plan, noneDeleting); !errors.Is(err, ErrNotFound) {
		t.Errorf("Bob restores without the share: %v", err)
	}

	// A removed user's items go to someone else, in the bin too.
	if err := f.st.DeleteUser(ctx, f.alice.UserID, f.bob.UserID); err != nil {
		t.Fatal(err)
	}
	if got := f.bin(t, f.bob, false); got != "bob.txt>! alice.txt>! plan.txt>Plans!" {
		t.Errorf("Bob's bin with Alice's items = %q", got)
	}
}

// Its folder is deleted at the very moment a file is recorded: that's not a
// failed upload, after which the bytes would be deleted while the file waits in
// the bin.
func TestCreateFileInAFolderBeingTrashed(t *testing.T) {
	f := newAccessFixture(t)
	f.trash(t, f.alice, f.aliceRoot)
	mustExec(t, f.st.db, fmt.Sprintf(`CREATE TRIGGER at_once AFTER INSERT ON files BEGIN
		UPDATE files SET trash_id = %d WHERE id = NEW.id; END`, f.aliceRoot))
	n, err := f.st.CreateFile(context.Background(), &File{UserID: f.alice.UserID, ParentID: &f.plans, Name: "new.txt"})
	if err != nil || n.Name != "new.txt" {
		t.Fatalf("%+v, %v", n, err)
	}
}

func TestTrashExpiresAsPromised(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	at := func(day int) time.Time { return start.AddDate(0, 0, day) }
	days := func(n int) {
		t.Helper()
		if err := f.st.ChangeSettings(ctx, SettingsChange{TrashRetentionDays: &n}); err != nil {
			t.Fatal(err)
		}
	}
	expired := func(day int) string {
		t.Helper()
		items, err := f.st.ExpiredTrash(ctx, at(day))
		if err != nil {
			t.Fatal(err)
		}
		ids := []int64{}
		for _, i := range items {
			ids = append(ids, i.ID)
		}
		return fmt.Sprint(ids)
	}
	if err := f.st.TrashFile(ctx, f.plan, f.alice.UserID, start, noneDeleting); err != nil {
		t.Fatal(err)
	}
	days(2) // doesn't shorten what plan.txt was given
	if err := f.st.TrashFile(ctx, f.aliceRoot, f.alice.UserID, start, noneDeleting); err != nil {
		t.Fatal(err)
	}
	if a, b, c := expired(1), expired(2), expired(30); a != "[]" || b != fmt.Sprint([]int64{f.aliceRoot}) || c != fmt.Sprint([]int64{f.aliceRoot, f.plan}) {
		t.Errorf("expired after 1, 2 and 30 days: %s %s %s", a, b, c)
	}
	days(0)
	if err := f.st.TrashFile(ctx, f.bobRoot, f.bob.UserID, start, noneDeleting); !errors.Is(err, ErrTrashOff) {
		t.Errorf("with the bin off: %v", err)
	}
	for _, bad := range []int{-1, MaxTrashDays + 1} {
		if err := f.st.ChangeSettings(ctx, SettingsChange{TrashRetentionDays: &bad}); err == nil {
			t.Errorf("%d days were accepted", bad)
		}
	}
	days(5)
	if err := f.st.TrashFile(ctx, f.foundFile, f.alice.UserID, start, noneDeleting); !errors.Is(err, ErrReadOnlyItem) {
		t.Errorf("an indexed file: %v", err)
	}
	busy := func(id int64) bool { return id == f.projects }
	if err := f.st.TrashFile(ctx, f.bobNotes, f.bob.UserID, start, busy); !errors.Is(err, ErrBeingDeleted) {
		t.Errorf("while its top folder is being deleted for good: %v", err)
	}
}

func TestRestoredName(t *testing.T) {
	long := strings.Repeat("é", 127) // 254 bytes
	for _, c := range []struct {
		name  string
		isDir bool
		n     int
		want  string
	}{
		{"a.txt", false, 1, "a (restored).txt"},
		{"a.txt", false, 2, "a (restored 2).txt"},
		{"v1.2", true, 1, "v1.2 (restored)"},
		{".env", false, 1, ".env (restored)"},
		{"README", false, 1, "README (restored)"},
		{long, true, 1, strings.Repeat("é", 122) + " (restored)"},
	} {
		if got := restoredName(c.name, c.isDir, c.n); got != c.want || len(got) > 255 {
			t.Errorf("restoredName(%q) = %q (%d bytes), want %q", c.name, got, len(got), c.want)
		}
	}
}

// Searching must read only the index, or a million files take seconds.
func TestSearchIndexCoversWithoutTheTrash(t *testing.T) {
	f := newAccessFixture(t)
	// By size, because SQLite doesn't say COVERING when the time, an expression,
	// is asked for, although it doesn't read the table then either.
	rows, err := f.st.db.Query(`EXPLAIN QUERY PLAN SELECT id FROM files INDEXED BY idx_files_search
		WHERE trash_id IS NULL AND name LIKE '%a%' AND is_dir = 0 AND size_bytes > 1 AND account_id = 1 AND origin = 'managed' AND mime_type LIKE 'image/%'
		ORDER BY size_bytes DESC, id DESC`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var a, b, c int
		var plan string
		if err := rows.Scan(&a, &b, &c, &plan); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(plan, "SCAN") && !strings.Contains(plan, "USING COVERING INDEX idx_files_search") {
			t.Errorf("plan: %s", plan)
		}
	}
	if r, err := f.st.db.Query(`SELECT id FROM files INDEXED BY idx_files_search`); err == nil {
		_ = r.Close()
		t.Error("a query that forgets the bin can use the search index")
	}
}

// From a 1.5.0 database: everything is still there, and nothing is deleted.
func TestMigrateFromBeforeTheRecycleBin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "unidisk.db")
	all := migrations
	defer func() { migrations = all }()
	migrations = all[:7]
	st, err := Open(path)
	if err != nil {
		t.Skipf("sqlite unavailable: %v", err)
	}
	mustExec(t, st.db, `INSERT INTO users (id, email, password_hash) VALUES (1, 'a@x', 'h')`)
	mustExec(t, st.db, `INSERT INTO files (id, user_id, parent_id, name, is_dir) VALUES (1, 1, NULL, 'Docs', 1), (2, 1, 1, 'a.txt', 0)`)
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	migrations = all
	if st, err = Open(path); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close() }()
	ctx := context.Background()
	set, err := st.GetSettings(ctx)
	if err != nil || set.TrashRetentionDays != 30 || set.VersionsKeep != 10 || set.VersionsMaxAgeDays != 0 {
		t.Errorf("settings = %+v (%v), want 30 days, and 10 versions of any age", set, err)
	}
	f, err := st.FileByID(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := st.CurrentVersion(ctx, f); err != nil || v.UploadedBy != "a@x" || v.UploadedAt.Unix() != f.CreatedAt.Unix() {
		t.Errorf("content from before: %+v, %v", v, err)
	}
	found, _, err := st.Search(ctx, Caller{UserID: 1}, SearchQuery{Limit: 10})
	if err != nil || len(found) != 2 {
		t.Errorf("search finds %d items (%v), want 2", len(found), err)
	}
	if b, _ := filepath.Glob(fmt.Sprintf("%s.pre-v%d-*.bak", path, SchemaVersion())); len(b) != 1 {
		t.Errorf("backups: %v", b)
	}
}
