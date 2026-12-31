package pool

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/jobs"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

func problems(t *testing.T, st *store.Store) string {
	t.Helper()
	i, err := st.Integrity(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, p := range i.Problems {
		s := p.Name + " " + p.Status
		if p.OldVersion {
			s += " (old)"
		}
		out = append(out, s)
	}
	if int(i.Affected) != len(out) {
		t.Errorf("%d affected, but %v", i.Affected, out)
	}
	return strings.Join(out, ", ")
}

// verify runs a check and returns the accounts that couldn't be asked.
func verify(t *testing.T, svc *Service, now time.Time, onlyProblems bool) map[int64]error {
	t.Helper()
	failed, err := svc.verifyObjects(context.Background(), now, onlyProblems)
	must(t, err)
	return failed
}

func TestVerifyFlagsWhatIsMissingOrChanged(t *testing.T) {
	svc, st, fake, _, c := trashFixture(t, 0)
	ctx := context.Background()
	remote := map[string]string{}
	for _, name := range []string{"changed", "fine", "gone", "rewritten", "same size"} {
		f, err := svc.Upload(ctx, c.UserID, nil, name, 5, "text/plain", strings.NewReader("12345"))
		if err != nil {
			t.Fatal(err)
		}
		remote[name] = *f.RemoteID
	}
	f, err := svc.Upload(ctx, c.UserID, nil, "versions", 1, "text/plain", strings.NewReader("1"))
	if err != nil {
		t.Fatal(err)
	}
	remote["old version"] = *f.RemoteID
	if _, err := svc.Replace(ctx, c, f, 1, "text/plain", strings.NewReader("2")); err != nil {
		t.Fatal(err)
	}
	// Found by a scan: expected to change, so not checked.
	found := fake.AddFile("", "found", []byte("x"))
	if _, err := st.CreateFile(ctx, &store.File{UserID: c.UserID, Name: "found", SizeBytes: 1, AccountID: f.AccountID, RemoteID: &found}); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{`UPDATE files SET origin = 'discovered' WHERE remote_id = ?`, `UPDATE objects SET owned = 0 WHERE remote_id = ?`} {
		if _, err := st.DB().Exec(q, found); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	check := func(what, want string) {
		t.Helper()
		if failed := verify(t, svc, now, false); len(failed) > 0 {
			t.Errorf("%s: %v", what, failed)
		}
		if got := problems(t, st); got != want {
			t.Errorf("%s: %q, want %q", what, got, want)
		}
	}
	check("at first", "")
	var asked atomic.Int64
	fake.StatHook = func(string) error { asked.Add(1); return nil }
	if check("again right away", ""); asked.Load() != 0 {
		t.Errorf("%d files checked again right away", asked.Load())
	}

	fake.Remove(found)
	fake.Remove(remote["gone"])
	fake.Remove(remote["old version"])
	fake.Edit(remote["changed"], []byte("123456"))
	fake.Edit(remote["same size"], []byte("54321"))
	fake.Edit(remote["rewritten"], []byte("12345")) // another ETag, say
	now = now.Add(31 * 24 * time.Hour)
	all := "changed changed, gone missing, same size changed, versions missing (old)"
	check("after a month", all)
	if len(fake.Deletes()) != 0 {
		t.Errorf("deleted %v", fake.Deletes())
	}
	// A provider that doesn't answer says nothing about the files.
	fake.StatHook = func(string) error { return &provider.StatusError{Code: 500} }
	now = now.Add(31 * 24 * time.Hour)
	verify(t, svc, now, false)
	if got := problems(t, st); got != all {
		t.Errorf("provider down: %q", got)
	}
	// Put back, and checked again before its turn.
	fake.StatHook = nil
	fake.Edit(remote["changed"], []byte("12345"))
	fake.Edit(remote["same size"], []byte("12345"))
	verify(t, svc, now, true)
	if got := problems(t, st); got != "gone missing, versions missing (old)" {
		t.Errorf("put back: %q", got)
	}
	if err := st.CheckObjects(ctx); err != nil {
		t.Error(err)
	}
	// What's missing can be deleted like anything else.
	files, err := st.AllTrash(ctx)
	if err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	i, _ := st.Integrity(ctx, 100)
	for _, p := range i.Problems {
		must(t, svc.Delete(ctx, *p.FileID))
	}
	if got := problems(t, st); got != "" {
		t.Errorf("after deleting them: %q", got)
	}
}

// A provider that's down isn't asked about every single file.
func TestVerifyGivesUpOnAFailingAccount(t *testing.T) {
	svc, _, fake, _, _ := trashFixture(t, 3*verifyMaxFailures)
	var calls atomic.Int64
	fake.StatHook = func(string) error { calls.Add(1); return errors.New("down") }
	if failed := verify(t, svc, time.Now(), false); len(failed) != 1 {
		t.Errorf("failed: %v", failed)
	}
	if n := calls.Load(); n < verifyMaxFailures || n >= verifyMaxFailures+verifyConcurrency {
		t.Errorf("%d calls, want about %d", n, verifyMaxFailures)
	}
}

// An object that's deleted or replaced during a check isn't flagged.
func TestVerifyWhileDeleting(t *testing.T) {
	svc, st, fake, _, c := trashFixture(t, 0)
	ctx := context.Background()
	f, err := svc.Upload(ctx, c.UserID, nil, "a", 1, "text/plain", strings.NewReader("1"))
	if err != nil {
		t.Fatal(err)
	}
	item := []store.StoredObject{{FileID: f.ID, AccountID: *f.AccountID, RemoteID: *f.RemoteID}}
	fake.StatHook = func(string) error {
		if remove, _, err := st.ClaimDeletion(ctx, item); err != nil || len(remove) != 1 {
			t.Errorf("claim: %v, %v", remove, err)
		}
		return provider.ErrObjectNotFound
	}
	verify(t, svc, time.Now(), false)
	if got := problems(t, st); got != "" {
		t.Errorf("being deleted: %q", got)
	}
	must(t, st.KeepObjects(ctx, item))
	fake.StatHook = nil
	verify(t, svc, time.Now(), false) // it's checked soon after
	if i, err := st.Integrity(ctx, 1); err != nil || i.Checked != 1 {
		t.Errorf("%+v, %v", i, err)
	}
}

// What used to be the purger, through the jobs.
func TestPoolJobs(t *testing.T) {
	svc, st, fake, _, _ := trashFixture(t, 2)
	ctx := context.Background()
	if _, err := st.DB().Exec(`UPDATE trash SET expires_at = 1`); err != nil {
		t.Fatal(err)
	}
	r := jobs.New(st)
	must(t, svc.UseJobs(ctx, r))
	must(t, svc.CheckAgain(ctx))
	if pending, _, err := svc.CheckingAgain(ctx); err != nil || !pending {
		t.Errorf("asked for a check: pending %v, %v", pending, err)
	}
	must(t, r.Start())
	defer r.Shutdown(ctx)
	until := func(what string, done func() bool) {
		t.Helper()
		for end := time.Now().Add(10 * time.Second); !done(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: not done in time", what)
			}
		}
	}
	until("check", func() bool { pending, _, _ := svc.CheckingAgain(ctx); return !pending })
	if inBin(t, st) != 2 {
		t.Error("purged within the first minute")
	}
	if _, err := st.DB().Exec(`UPDATE jobs SET next_run_at = 1`); err != nil {
		t.Fatal(err)
	}
	must(t, svc.CheckAgain(ctx)) // wakes the runner
	until("purge", func() bool { return inBin(t, st) == 0 })
	if len(fake.Deletes()) != 2 {
		t.Errorf("deleted %v", fake.Deletes())
	}
}

// A few objects that can never be checked don't keep the others from it.
func TestVerifyGetsPastObjectsThatFail(t *testing.T) {
	const bad = verifyMaxFailures + verifyConcurrency
	svc, st, fake, _, _ := trashFixture(t, bad+5)
	first := map[string]bool{}
	rows, err := st.DB().Query(`SELECT remote_id FROM objects ORDER BY id LIMIT ?`, bad)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id string
		must(t, rows.Scan(&id))
		first[id] = true
	}
	_ = rows.Close()
	fake.StatHook = func(id string) error {
		if first[id] {
			panic("oh no") // as bad as it gets
		}
		return nil
	}
	now := time.Now()
	for range 3 {
		verify(t, svc, now, false)
		now = now.Add(time.Hour)
	}
	if i, err := st.Integrity(context.Background(), 1); err != nil || i.Checked != 5 || i.Affected != 0 {
		t.Errorf("%+v, %v: want the 5 others checked", i, err)
	}
}

// When an account as a whole is gone, its provider doesn't find any file.
func TestVerifyDoesntFlagAWholeAccount(t *testing.T) {
	svc, st, fake, _, _ := trashFixture(t, 3)
	fake.StatHook = func(string) error { return provider.ErrObjectNotFound }
	fake.UsageHook = func() error { return &provider.StatusError{Code: 404} }
	verify(t, svc, time.Now(), false)
	if got := problems(t, st); got != "" {
		t.Errorf("the account can't be used: %q", got)
	}
}

func TestVerifyHashes(t *testing.T) {
	svc, st, fake, _, c := trashFixture(t, 0)
	ctx := context.Background()
	f, err := svc.Upload(ctx, c.UserID, nil, "a", 5, "text/plain", strings.NewReader("12345"))
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	fake.ReadHook = func(_ string, r io.Reader) io.Reader { reads++; return r }
	now := time.Now()
	check := func(what, want string, wantReads int) {
		t.Helper()
		verify(t, svc, now, false)
		if got := problems(t, st); got != want || reads != wantReads {
			t.Errorf("%s: %q after %d reads, want %q after %d", what, got, reads, want, wantReads)
		}
		now = now.Add(31 * 24 * time.Hour)
	}
	check("first", "", 0)
	fake.NoHash = true
	check("no hash this time", "", 0)
	fake.NoHash = false
	fake.Edit(*f.RemoteID, []byte("54321"))
	check("changed", "a changed", 1)
	check("still changed", "a changed", 1)
	fake.Edit(*f.RemoteID, []byte("12345"))
	check("put back", "", 2)
	check("and fine since", "", 2)
}

// The answer of a check that took longer than a later one doesn't count.
func TestVerifyTwiceAtOnce(t *testing.T) {
	svc, st, fake, _, c := trashFixture(t, 0)
	if _, err := svc.Upload(context.Background(), c.UserID, nil, "a", 1, "text/plain", strings.NewReader("1")); err != nil {
		t.Fatal(err)
	}
	fake.StatHook = func(string) error {
		fake.StatHook = nil
		verify(t, svc, time.Now(), false)
		return provider.ErrObjectNotFound
	}
	verify(t, svc, time.Now(), false)
	if got := problems(t, st); got != "" {
		t.Errorf("%q, want the later result", got)
	}
}
