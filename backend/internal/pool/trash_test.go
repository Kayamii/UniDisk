package pool

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/provider/providertest"
	"github.com/unidisk/unidisk/internal/store"
)

// trashFixture is the pool with one fake account and n files deleted now.
func trashFixture(t *testing.T, n int) (*Service, *store.Store, *providertest.Fake, []int64, store.Caller) {
	t.Helper()
	base := newFixture(t)
	fake := providertest.New("fake")
	svc := NewService(base.store, provider.NewRegistry(fake), base.box)
	ctx := context.Background()
	acct, err := base.store.CreateAccount(ctx, &store.Account{
		UserID: base.account.UserID, Provider: "fake", DisplayName: "f", CredentialsJSON: encryptCreds(t, base.box, nil), Status: "active",
	})
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]int64, n)
	for i := range ids {
		name := fmt.Sprintf("%02d.txt", i)
		remote := fake.AddFile("", name, []byte("x"))
		f, err := base.store.CreateFile(ctx, &store.File{UserID: acct.UserID, Name: name, SizeBytes: 1, AccountID: &acct.ID, RemoteID: &remote})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = f.ID
		if err := svc.Trash(ctx, f.ID, acct.UserID); err != nil {
			t.Fatal(err)
		}
	}
	return svc, base.store, fake, ids, store.Caller{UserID: acct.UserID}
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

	svc.purgeExpired(ctx, time.Now().AddDate(0, 0, store.DefaultTrashDays-1))
	if n := len(fake.Deletes()); n != 0 || inBin(t, st) != 2 {
		t.Fatalf("a day early: %d provider deletes, %d left in the bin", n, inBin(t, st))
	}

	first, err := st.AnyFileByID(ctx, ids[0])
	if err != nil {
		t.Fatal(err)
	}
	fake.DeleteHook = func(id string) error {
		if id == *first.RemoteID {
			return &provider.StatusError{Code: 403}
		}
		return nil
	}
	svc.purgeExpired(ctx, late)
	if inBin(t, st) != 1 {
		t.Fatalf("%d left in the bin, want the one its provider refused", inBin(t, st))
	}
	if _, err := st.AnyFileByID(ctx, ids[0]); err != nil {
		t.Errorf("a file was forgotten while its provider still has it: %v", err)
	}
	fake.DeleteHook = nil
	svc.purgeExpired(ctx, late)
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
	if n := calls.Load(); n != deleteMaxFailures {
		t.Errorf("%d calls, want %d", n, deleteMaxFailures)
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
	if _, err := svc.Restore(ctx, c, ids[0]); !errors.Is(err, ErrDeleting) {
		t.Errorf("restore while its bytes are being deleted: %v", err)
	}
	close(carryOn)
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	// Restored before its turn came: it stays.
	if _, err := svc.Restore(ctx, c, ids[1]); err != nil {
		t.Fatal(err)
	}
	if err := svc.Purge(ctx, ids); err != nil {
		t.Errorf("purge of a restored item: %v", err)
	}
	if _, err := st.FileByID(ctx, ids[1]); err != nil || len(fake.Deletes()) != 1 {
		t.Errorf("a restored file was purged: %v %v", err, fake.Deletes())
	}
	// And Delete is for items outside the bin.
	if err := svc.Trash(ctx, ids[1], c.UserID); err != nil {
		t.Fatal(err)
	}
	if err := svc.Delete(ctx, ids[1]); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Delete of an item in the bin: %v", err)
	}
}

func TestPurgerStops(t *testing.T) {
	svc, _, _, _, _ := trashFixture(t, 0)
	p := svc.StartPurger()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p.Shutdown(ctx)
	if ctx.Err() != nil {
		t.Error("the purger didn't stop")
	}
}
