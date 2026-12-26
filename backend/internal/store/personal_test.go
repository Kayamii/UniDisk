package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func (f *accessFixture) recent(t *testing.T, c Caller) string {
	t.Helper()
	files, err := f.st.RecentFiles(context.Background(), c, 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range files {
		out = append(out, r.Name+":"+r.Used)
	}
	return strings.Join(out, " ")
}

func (f *accessFixture) favorites(t *testing.T, c Caller) string {
	t.Helper()
	files, err := f.st.Favorites(context.Background(), c, Listing{})
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range files {
		out = append(out, r.Name)
	}
	return strings.Join(out, " ")
}

func TestRecentFiles(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	use := func(c Caller, id int64, used string) {
		t.Helper()
		if err := f.st.RecordUse(ctx, c.UserID, id, used); err != nil {
			t.Fatal(err)
		}
	}
	use(f.alice, f.plan, UsedUploaded)
	use(f.alice, f.aliceRoot, UsedOpened)
	use(f.alice, f.plan, UsedDownloaded) // again: once in the list, at the top
	use(f.alice, 99999, UsedOpened)      // gone: ignored
	if got := f.recent(t, f.alice); got != "plan.txt:downloaded alice.txt:opened" {
		t.Errorf("alice's = %q", got)
	}
	if got := f.recent(t, f.bob); got != "" {
		t.Errorf("bob sees someone else's activity: %q", got)
	}

	// Only while they can reach it.
	f.share(t, f.projects, PrincipalUser, f.bob.UserID, PermissionView)
	use(f.bob, f.plan, UsedOpened)
	if got := f.recent(t, f.bob); got != "plan.txt:opened" {
		t.Errorf("bob's = %q", got)
	}
	if err := f.st.Unshare(ctx, f.projects, PrincipalUser, f.bob.UserID); err != nil {
		t.Fatal(err)
	}
	if got := f.recent(t, f.bob); got != "" {
		t.Errorf("bob still sees a file no longer shared: %q", got)
	}

	// Deleted files, and the oldest over the limit, go.
	if err := f.st.DeleteFile(ctx, f.projects); err != nil {
		t.Fatal(err)
	}
	if got := f.recent(t, f.alice); got != "alice.txt:opened" {
		t.Errorf("after deleting: %q", got)
	}
	for i := range RecentKept {
		n, err := f.st.CreateFile(ctx, &File{UserID: f.alice.UserID, Name: fmt.Sprintf("f%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		use(f.alice, n.ID, UsedUploaded)
	}
	var kept int
	var oldest bool
	if err := f.st.db.QueryRow(`SELECT COUNT(*), SUM(file_id = ?) FROM recent_files WHERE user_id = ?`,
		f.aliceRoot, f.alice.UserID).Scan(&kept, &oldest); err != nil {
		t.Fatal(err)
	}
	if kept != RecentKept || oldest {
		t.Errorf("kept %d, the oldest among them: %v", kept, oldest)
	}
	if got, _ := f.st.RecentFiles(ctx, f.alice, 3); len(got) != 3 || got[0].Name != fmt.Sprintf("f%d", RecentKept-1) {
		t.Errorf("limit 3: %d files", len(got))
	}
}

func TestFavorites(t *testing.T) {
	f := newAccessFixture(t)
	ctx := context.Background()
	add := func(c Caller, id int64) {
		t.Helper()
		if err := f.st.AddFavorite(ctx, c, id); err != nil {
			t.Fatal(err)
		}
	}
	add(f.alice, f.plan)
	add(f.alice, f.plan) // twice is once
	add(f.alice, f.plans)
	add(f.bob, f.bobRoot)
	add(f.bob, f.plan) // not reachable for bob: never listed
	if got := f.favorites(t, f.alice); got != "Plans plan.txt" {
		t.Errorf("alice's = %q", got)
	}
	if got := f.favorites(t, f.bob); got != "bob.txt" {
		t.Errorf("bob's = %q", got)
	}
	f.share(t, f.plans, PrincipalRole, f.team, PermissionView)
	if got := f.favorites(t, f.bob); got != "bob.txt plan.txt" {
		t.Errorf("once shared, bob's = %q", got)
	}
	if err := f.st.RemoveFavorite(ctx, f.alice.UserID, f.plans); err != nil {
		t.Fatal(err)
	}
	if ids, err := f.st.FavoriteIDs(ctx, f.alice.UserID); err != nil || len(ids) != 1 || !ids[f.plan] {
		t.Errorf("ids = %v, %v", ids, err)
	}
	if err := f.st.AddFavorite(ctx, f.alice, 99999); !errors.Is(err, ErrNotFound) {
		t.Errorf("a file that doesn't exist: %v", err)
	}

	// Lists go with their user and with the file.
	if err := f.st.DeleteFile(ctx, f.plans); err != nil {
		t.Fatal(err)
	}
	mustExec(t, f.st.db, fmt.Sprintf(`DELETE FROM users WHERE id = %d`, f.bob.UserID))
	var left int
	if err := f.st.db.QueryRow(`SELECT COUNT(*) FROM favorites`).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d left, %v", left, err)
	}

	for i := range MaxFavorites {
		n, err := f.st.CreateFile(ctx, &File{UserID: f.alice.UserID, Name: fmt.Sprintf("f%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		add(f.alice, n.ID)
	}
	if err := f.st.AddFavorite(ctx, f.alice, f.aliceRoot); !errors.Is(err, ErrTooManyFavorites) {
		t.Errorf("over the limit: %v", err)
	}
	// One they can't reach any more doesn't keep a place.
	mustExec(t, f.st.db, fmt.Sprintf(`UPDATE files SET user_id = %d WHERE name = 'f0'`, f.carol.UserID))
	add(f.alice, f.aliceRoot)
	if ids, err := f.st.FavoriteIDs(ctx, f.alice.UserID); err != nil || len(ids) != MaxFavorites || !ids[f.aliceRoot] {
		t.Errorf("after making room: %d, %v", len(ids), err)
	}

	// One in the recycle bin leaves its place to another, and comes back.
	f.trash(t, f.alice, f.aliceRoot)
	n, err := f.st.CreateFile(ctx, &File{UserID: f.alice.UserID, Name: "another"})
	if err != nil {
		t.Fatal(err)
	}
	add(f.alice, n.ID)
	if err := f.st.AddFavorite(ctx, f.alice, f.bobRoot); err == nil {
		t.Error("over the limit again")
	}
	if _, err := f.st.RestoreFile(ctx, f.alice, f.aliceRoot, noneDeleting); err != nil {
		t.Fatal(err)
	}
	if ids, err := f.st.FavoriteIDs(ctx, f.alice.UserID); err != nil || !ids[f.aliceRoot] || !ids[n.ID] {
		t.Errorf("a restored item isn't a favorite any more (%v)", err)
	}
}
