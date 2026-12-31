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
		if f, err = svc.Replace(ctx, c, f, -1, "text/plain", strings.NewReader(s)); err != nil {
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
	open := func(c *Content, err error) string {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return read(c.Open(ctx))
	}
	f, err := svc.store.FileByID(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	out := open(svc.FileContent(ctx, f))
	vs, err := svc.store.Versions(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		out += open(svc.VersionContent(ctx, id, v.ID))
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
	must(t, svc.pruneVersions(ctx, time.Now()))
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
	couldntDelete(t, 1, svc.pruneVersions(ctx, time.Now()))
	if got := contents(t, svc, f.ID); got != "5432" {
		t.Errorf("what the provider won't delete isn't forgotten: %q", got)
	}
	fake.DeleteHook = nil
	must(t, svc.pruneVersions(ctx, time.Now()))
	if got := contents(t, svc, f.ID); got != "543" || !slices.Equal(fake.Deletes(), fake.Uploads()[:2]) {
		t.Errorf("then: %q, deletes %v of %v", got, fake.Deletes(), fake.Uploads())
	}
}

// Bringing a version back while the purger is at work never loses bytes.
func TestPruneAndRestoreDontMix(t *testing.T) {
	svc, st, fake, f, c := versionsFixture(t)
	ctx := context.Background()
	keepVersions(t, st, 2)
	excess, err := st.ExcessVersions(ctx, time.Now())
	if err != nil || len(excess) != 2 {
		t.Fatalf("%v %v", excess, err)
	}
	slices.SortFunc(excess, func(a, b store.StoredObject) int { return int(a.VersionID - b.VersionID) })
	// Brought back after the list was made.
	if _, err := svc.RestoreVersion(ctx, c, f.ID, excess[0].VersionID); err != nil {
		t.Fatal(err)
	}
	if n, err := svc.deleteVersions(ctx, excess); n != 1 || err != nil {
		t.Fatalf("deleted %d: %v", n, err) // DeleteVersion reports 0 as "not found"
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
	if _, err := svc.RestoreVersion(ctx, c, f.ID, vs[0].ID); !errors.Is(err, store.ErrNotFound) {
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

// during calls do while the content is being sent.
type during struct {
	io.Reader
	do func()
}

func (d *during) Read(p []byte) (int, error) {
	if d.do != nil {
		do := d.do
		d.do = nil
		do()
	}
	return d.Reader.Read(p)
}

// The name was free when the upload began, and isn't when it's through.
func TestUploadOverANameTakenMeanwhile(t *testing.T) {
	svc, st, _, f, c := versionsFixture(t)
	ctx := context.Background()
	over := func(name, content string, replace bool) (*store.File, bool) {
		t.Helper()
		body := &during{strings.NewReader(content), func() {
			if _, err := svc.Upload(ctx, c.UserID, f.ParentID, name, 5, "text/plain", strings.NewReader("other")); err != nil {
				t.Fatal(err)
			}
		}}
		got, replaced, err := svc.UploadOver(ctx, c, f.ParentID, name, int64(len(content)), "text/plain", replace, body)
		if err != nil {
			t.Fatal(err)
		}
		return got, replaced
	}
	if got, replaced := over("b.txt", "mine", false); got.Name != "b (2).txt" || replaced {
		t.Errorf("keep both: %q, replaced %v", got.Name, replaced)
	}
	got, replaced := over("c.txt", "mine", true)
	if got.Name != "c.txt" || !replaced || contents(t, svc, got.ID) != "mineother" {
		t.Errorf("replace: %q, replaced %v, %q", got.Name, replaced, contents(t, svc, got.ID))
	}
	if _, err := st.CreateFile(ctx, &store.File{UserID: c.UserID, ParentID: f.ParentID, Name: "dir", IsDir: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := svc.UploadOver(ctx, c, f.ParentID, "dir", 1, "text/plain", true, strings.NewReader("x")); !errors.Is(err, store.ErrNameTaken) {
		t.Errorf("over a folder: %v", err)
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
		must(t, svc.pruneVersions(ctx, time.Now().AddDate(10, 0, 0)))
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
	if _, err := svc.Replace(ctx, c, f, 1, "text/plain", strings.NewReader("6")); !errors.Is(err, store.ErrBeingDeleted) {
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
