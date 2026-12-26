package pool

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
	"github.com/unidisk/unidisk/internal/store"
)

// versionsFixture is a file in a folder with the contents "1" (oldest) to "5".
func versionsFixture(t *testing.T) (*Service, *store.Store, *providertest.Fake, *store.File, store.Caller) {
	t.Helper()
	svc, st, fake, _, c := trashFixture(t, 0)
	ctx := context.Background()
	folder, err := st.CreateFile(ctx, &store.File{UserID: c.UserID, Name: "folder", IsDir: true})
	if err != nil {
		t.Fatal(err)
	}
	f, err := svc.Upload(ctx, c.UserID, &folder.ID, "a.txt", 1, "text/plain", strings.NewReader("1"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"2", "3", "4", "5"} {
		if f, err = svc.Replace(ctx, c.UserID, f, -1, "text/plain", strings.NewReader(s)); err != nil {
			t.Fatal(err)
		}
	}
	return svc, st, fake, f, c
}

// contents reads everything a file has back from the provider, newest first.
func contents(t *testing.T, svc *Service, id int64) string {
	t.Helper()
	ctx := context.Background()
	read := func(rc io.ReadCloser, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(rc)
		return string(b)
	}
	_, rc, err := svc.Download(ctx, id)
	out := read(rc, err)
	vs, err := svc.store.Versions(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		_, rc, err := svc.DownloadVersion(ctx, id, v.ID)
		out += read(rc, err)
	}
	return out
}

func keepVersions(t *testing.T, st *store.Store, n int) {
	t.Helper()
	if err := st.ChangeSettings(context.Background(), store.SettingsChange{VersionsKeep: &n}); err != nil {
		t.Fatal(err)
	}
}

func TestVersionsArePruned(t *testing.T) {
	svc, st, fake, f, _ := versionsFixture(t)
	ctx := context.Background()
	svc.pruneVersions(ctx, time.Now())
	if got := contents(t, svc, f.ID); got != "54321" || len(fake.Deletes()) != 0 {
		t.Fatalf("by default: %q, deletes %v", got, fake.Deletes())
	}
	keepVersions(t, st, 2)
	second := fake.Uploads()[1]
	fake.DeleteHook = func(id string) error {
		if id == second {
			return &provider.StatusError{Code: 403}
		}
		return nil
	}
	svc.pruneVersions(ctx, time.Now())
	if got := contents(t, svc, f.ID); got != "5432" {
		t.Errorf("what the provider won't delete isn't forgotten: %q", got)
	}
	fake.DeleteHook = nil
	svc.pruneVersions(ctx, time.Now())
	if got := contents(t, svc, f.ID); got != "543" || !slices.Equal(fake.Deletes(), fake.Uploads()[:2]) {
		t.Errorf("then: %q, deletes %v of %v", got, fake.Deletes(), fake.Uploads())
	}
}

// Bringing a version back while the purger is at work never loses bytes.
func TestPruneAndRestoreDontMix(t *testing.T) {
	svc, st, fake, f, _ := versionsFixture(t)
	ctx := context.Background()
	keepVersions(t, st, 2)
	excess, err := st.ExcessVersions(ctx, time.Now())
	if err != nil || len(excess) != 2 {
		t.Fatalf("%v %v", excess, err)
	}
	// Brought back after the list was made.
	if _, err := svc.RestoreVersion(ctx, f.ID, excess[0].VersionID); err != nil {
		t.Fatal(err)
	}
	if err := svc.deleteVersions(ctx, excess); err != nil {
		t.Fatal(err)
	}
	if got := contents(t, svc, f.ID); got != "1543" {
		t.Errorf("after the restore: %q", got)
	}

	// And while its bytes are being deleted.
	vs, _ := st.Versions(ctx, f.ID)
	deleting, carryOn := make(chan struct{}), make(chan struct{})
	fake.DeleteHook = func(string) error { close(deleting); <-carryOn; return nil }
	done := make(chan error)
	go func() { done <- svc.DeleteVersion(ctx, f.ID, vs[0].ID) }()
	<-deleting
	if _, err := svc.RestoreVersion(ctx, f.ID, vs[0].ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("restore of a version being deleted: %v", err)
	}
	if err := svc.DeleteVersion(ctx, f.ID, vs[0].ID); !errors.Is(err, ErrDeleting) {
		t.Errorf("deleting it twice: %v", err)
	}
	close(carryOn)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := contents(t, svc, f.ID); got != "143" {
		t.Errorf("after deleting one: %q", got)
	}
}

func TestDeletingAFileDeletesItsVersions(t *testing.T) {
	for _, folder := range []bool{false, true} {
		svc, st, fake, f, c := versionsFixture(t)
		ctx := context.Background()
		id := f.ID
		if folder {
			id = *f.ParentID
		}
		// One version can't be deleted: the file stays, with its content.
		third := fake.Uploads()[2]
		fake.DeleteHook = func(rid string) error {
			if rid == third {
				return &provider.StatusError{Code: 403}
			}
			return nil
		}
		var failed *DeleteError
		if err := svc.Delete(ctx, id); !errors.As(err, &failed) || *failed != (DeleteError{1, 1}) {
			t.Fatalf("folder %v: %v", folder, err)
		}
		if got := contents(t, svc, f.ID); got != "53" {
			t.Errorf("folder %v: %q is left", folder, got)
		}
		fake.DeleteHook = nil
		if err := svc.Trash(ctx, id, c.UserID); err != nil {
			t.Fatal(err)
		}
		svc.pruneVersions(ctx, time.Now().AddDate(10, 0, 0))
		items, _ := st.AllTrash(ctx)
		if err := svc.Purge(ctx, items); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AnyFileByID(ctx, id); !errors.Is(err, store.ErrNotFound) {
			t.Errorf("folder %v: still there: %v", folder, err)
		}
		got, want := fake.Deletes(), fake.Uploads()
		slices.Sort(got)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Errorf("folder %v: deleted %v of %v", folder, got, want)
		}
	}
}

// New content for a file that is deleted meanwhile is taken back.
func TestReplaceWhileDeleting(t *testing.T) {
	svc, _, fake, f, c := versionsFixture(t)
	ctx := context.Background()
	deleting, carryOn := make(chan struct{}), make(chan struct{})
	first := fake.Uploads()[0]
	fake.DeleteHook = func(id string) error {
		if id == first {
			close(deleting)
			<-carryOn
		}
		return nil
	}
	done := make(chan error)
	go func() { done <- svc.Delete(ctx, *f.ParentID) }()
	<-deleting
	if _, err := svc.Replace(ctx, c.UserID, f, 1, "text/plain", strings.NewReader("6")); !errors.Is(err, store.ErrBeingDeleted) {
		t.Errorf("replace in a folder being deleted: %v", err)
	}
	close(carryOn)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if up, del := len(fake.Uploads()), len(fake.Deletes()); up != 6 || del != 6 {
		t.Errorf("%d objects uploaded, %d deleted", up, del)
	}
}
