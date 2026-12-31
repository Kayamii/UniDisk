package pool

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
	"github.com/unidisk/unidisk/internal/store"
)

// trashFixture is the pool with one fake account and n files deleted now.
func trashFixture(t *testing.T, n int) (*Service, *store.Store, *providertest.Fake, []store.Trashed, store.Caller) {
	t.Helper()
	base := newFixture(t)
	fake := providertest.New("fake")
	svc := NewService(base.store, provider.NewRegistry(fake), base.box)
	ctx := context.Background()
	if err := base.store.DeleteAccount(ctx, base.account.ID); err != nil { // uploads go to the fake one
		t.Fatal(err)
	}
	acct, err := base.store.CreateAccount(ctx, &store.Account{
		UserID: base.account.UserID, Provider: "fake", DisplayName: "f", CredentialsJSON: encryptCreds(t, base.box, nil), Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := range n {
		name := fmt.Sprintf("%02d.txt", i)
		remote := fake.AddFile("", name, []byte("x"))
		f, err := base.store.CreateFile(ctx, &store.File{UserID: acct.UserID, Name: name, SizeBytes: 1, AccountID: &acct.ID, RemoteID: &remote})
		if err != nil {
			t.Fatal(err)
		}
		if err := svc.Trash(ctx, f.ID, acct.UserID); err != nil {
			t.Fatal(err)
		}
	}
	items, err := base.store.AllTrash(ctx)
	if err != nil {
		t.Fatal(err)
	}
	return svc, base.store, fake, items, store.Caller{UserID: acct.UserID}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// couldntDelete is for when a provider refuses to delete n files.
func couldntDelete(t *testing.T, n int, err error) {
	t.Helper()
	var failed *DeleteError
	if !errors.As(err, &failed) || failed.Failed != n {
		t.Fatalf("%v, want %d failures", err, n)
	}
}

func inBin(t *testing.T, st *store.Store) int {
	t.Helper()
	ids, err := st.AllTrash(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return len(ids)
}

func TestPurgerDeletesWhatExpiredAndRetries(t *testing.T) {
	svc, st, fake, ids, _ := trashFixture(t, 2)
	ctx := context.Background()
	late := time.Now().AddDate(0, 0, store.DefaultTrashDays).Add(time.Minute)

	must(t, svc.purgeExpired(ctx, time.Now().AddDate(0, 0, store.DefaultTrashDays-1)))
	if n := len(fake.Deletes()); n != 0 || inBin(t, st) != 2 {
		t.Fatalf("a day early: %d provider deletes, %d left in the bin", n, inBin(t, st))
	}

	first, err := st.AnyFileByID(ctx, ids[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	fake.DeleteHook = func(id string) error {
		if id == *first.RemoteID {
			return &provider.StatusError{Code: 403}
		}
		return nil
	}
	couldntDelete(t, 1, svc.purgeExpired(ctx, late))
	if inBin(t, st) != 1 {
		t.Fatalf("%d left in the bin, want the one its provider refused", inBin(t, st))
	}
	if _, err := st.AnyFileByID(ctx, ids[0].ID); err != nil {
		t.Errorf("a file was forgotten while its provider still has it: %v", err)
	}
	fake.DeleteHook = nil
	must(t, svc.purgeExpired(ctx, late))
	if inBin(t, st) != 0 || len(fake.Deletes()) != 2 {
		t.Errorf("after the second run: %d in the bin, deletes %v", inBin(t, st), fake.Deletes())
	}
}

// A provider that's down isn't tried again for every single file in the bin.
func TestPurgeGivesUpOnAFailingAccount(t *testing.T) {
	svc, st, fake, ids, _ := trashFixture(t, 20)
	var calls atomic.Int64
	fake.DeleteHook = func(string) error { calls.Add(1); return &provider.StatusError{Code: 403} }
	err := svc.Purge(context.Background(), ids)
	var failed *DeleteError
	if !errors.As(err, &failed) || failed.Failed != 20 {
		t.Errorf("purge: %v, want 20 failures", err)
	}
	// Those already under way when it gives up are finished.
	if n := calls.Load(); n < deleteMaxFailures || n >= deleteMaxFailures+deleteConcurrency {
		t.Errorf("%d calls, want about %d", n, deleteMaxFailures)
	}
	if inBin(t, st) != 20 {
		t.Errorf("%d in the bin", inBin(t, st))
	}
}

func TestPurgeAndRestoreDontMix(t *testing.T) {
	svc, st, fake, ids, c := trashFixture(t, 2)
	ctx := context.Background()
	deleting, carryOn := make(chan struct{}), make(chan struct{})
	fake.DeleteHook = func(string) error { close(deleting); <-carryOn; return nil }
	done := make(chan error)
	go func() { done <- svc.Purge(ctx, ids[:1]) }()
	<-deleting
	if _, err := svc.Restore(ctx, c, ids[0].ID); !errors.Is(err, ErrDeleting) {
		t.Errorf("restore while its bytes are being deleted: %v", err)
	}
	if err := svc.Purge(ctx, ids[:1]); !errors.Is(err, ErrDeleting) {
		t.Errorf("a second purge meanwhile: %v", err)
	}
	close(carryOn)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// Restored before its turn came: it stays.
	if _, err := svc.Restore(ctx, c, ids[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Purge(ctx, ids); err != nil {
		t.Errorf("purge of a restored item: %v", err)
	}
	if _, err := st.FileByID(ctx, ids[1].ID); err != nil || len(fake.Deletes()) != 1 {
		t.Errorf("a restored file was purged: %v %v", err, fake.Deletes())
	}
	// Deleted again since the list was made: its time in the bin starts anew.
	if err := st.TrashFile(ctx, ids[1].ID, c.UserID, time.Now().Add(time.Hour), svc.isDeleting); err != nil {
		t.Fatal(err)
	}
	if err := svc.Purge(ctx, ids); err != nil || inBin(t, st) != 1 || len(fake.Deletes()) != 1 {
		t.Errorf("purge of an item that was deleted again: %v, %d in the bin, %v", err, inBin(t, st), fake.Deletes())
	}
	if _, err := svc.Restore(ctx, c, ids[1].ID); err != nil {
		t.Fatal(err)
	}
	// And Delete is for items outside the bin.
	if err := svc.Trash(ctx, ids[1].ID, c.UserID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, ids[1].ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Delete of an item in the bin: %v", err)
	}
}

// What goes back into a folder that's being deleted for good would be deleted
// with it, though its restoring was confirmed.
func TestRestoreIntoAFolderBeingDeleted(t *testing.T) {
	svc, st, fake, ids, c := trashFixture(t, 1)
	ctx := context.Background()
	kept := ids[0].ID
	if _, err := svc.Restore(ctx, c, kept); err != nil {
		t.Fatal(err)
	}
	var folders [2]*store.File
	for i := range folders {
		n := &store.File{UserID: c.UserID, Name: "folder", IsDir: true}
		if i > 0 {
			n.ParentID = &folders[0].ID
		}
		var err error
		if folders[i], err = st.CreateFile(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	file, err := st.FileByID(ctx, kept)
	if err != nil {
		t.Fatal(err)
	}
	remote := fake.AddFile("", "other.txt", []byte("x"))
	if _, err := st.CreateFile(ctx, &store.File{UserID: c.UserID, ParentID: &folders[1].ID, Name: "other.txt", SizeBytes: 1, AccountID: file.AccountID, RemoteID: &remote}); err != nil {
		t.Fatal(err)
	}
	if err := svc.Move(ctx, c, []int64{kept}, &folders[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Trash(ctx, kept, c.UserID); err != nil {
		t.Fatal(err)
	}

	deleting, carryOn := make(chan struct{}), make(chan struct{})
	fake.DeleteHook = func(string) error { close(deleting); <-carryOn; return nil }
	done := make(chan error)
	go func() { done <- svc.Delete(ctx, folders[0].ID) }()
	<-deleting
	if _, err := svc.Restore(ctx, c, kept); !errors.Is(err, store.ErrBeingDeleted) {
		t.Errorf("restore into a folder being deleted: %v", err)
	}
	close(carryOn)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	r, err := svc.Restore(ctx, c, kept)
	if err != nil || r.FolderID != nil || len(fake.Deletes()) != 1 {
		t.Errorf("restore after that: %+v, %v; deletes %v", r, err, fake.Deletes())
	}
}

// Single files are deleted several at a time, but not more than a folder's.
func TestPurgeDeletesSeveralAtATime(t *testing.T) {
	svc, st, fake, ids, _ := trashFixture(t, 3*deleteConcurrency)
	var now, most atomic.Int64
	fake.DeleteHook = func(string) error {
		n := now.Add(1)
		defer now.Add(-1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		return nil
	}
	if err := svc.Purge(context.Background(), ids); err != nil || inBin(t, st) != 0 {
		t.Fatalf("%v, %d left", err, inBin(t, st))
	}
	if m := most.Load(); m < 2 || m > deleteConcurrency {
		t.Errorf("%d at a time, want up to %d", m, deleteConcurrency)
	}
}

// v1.0.0 could record two files for one object at OneDrive or pCloud. Deleting
// one of them leaves the other its content.
func TestDeletingOneOfTwoWithTheSameObject(t *testing.T) {
	svc, st, fake, _, c := trashFixture(t, 0)
	ctx := context.Background()
	first, err := svc.Upload(ctx, c.UserID, nil, "a.txt", 4, "text/plain", strings.NewReader("same"))
	if err != nil {
		t.Fatal(err)
	}
	second, err := st.CreateFile(ctx, &store.File{UserID: c.UserID, Name: "b.txt", SizeBytes: 4, AccountID: first.AccountID, RemoteID: first.RemoteID})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.FileByID(ctx, first.ID); !errors.Is(err, store.ErrNotFound) || len(fake.Deletes()) != 0 {
		t.Fatalf("the first one: %v, deleted at the provider: %v", err, fake.Deletes())
	}
	if got := contents(t, svc, second.ID); got != "same" {
		t.Errorf("the second one has %q", got)
	}
	if err := svc.Delete(ctx, second.ID); err != nil || len(fake.Deletes()) != 1 {
		t.Errorf("then the second one: %v, %v", err, fake.Deletes())
	}
	if err := st.CheckObjects(ctx); err != nil {
		t.Error(err)
	}
}
