package jobs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// fixture is a runner whose clock only moves when the test says so.
type fixture struct {
	*Runner
	t     *testing.T
	clock time.Time
}

func open(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "unidisk.db"))
	if err != nil {
		if strings.Contains(err.Error(), "CGO_ENABLED=0") && os.Getenv("UNIDISK_REQUIRE_SQLITE") == "" {
			t.Skip("sqlite3 driver unavailable (built without cgo)")
		}
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func newFixture(t *testing.T, st *store.Store) *fixture {
	f := &fixture{Runner: New(st), t: t, clock: time.Unix(1_800_000_000, 0)}
	f.now = func() time.Time { return f.clock }
	t.Cleanup(f.cancel)
	return f
}

// after moves the clock and runs what's due then.
func (f *fixture) after(d time.Duration) {
	f.t.Helper()
	f.clock = f.clock.Add(d)
	f.runDue()
	f.wg.Wait()
}

func (f *fixture) status(kind string) (status, lastError string) {
	f.t.Helper()
	err := f.store.DB().QueryRow(`SELECT status, last_error FROM jobs WHERE kind = ?`, kind).Scan(&status, &lastError)
	if err != nil {
		return "none", ""
	}
	return status, lastError
}

func TestRepeatingJob(t *testing.T) {
	f := newFixture(t, open(t))
	runs := 0
	var fail error
	f.Every("tidy", time.Hour, time.Minute, func(context.Context, string) error { runs++; return fail })
	for range 2 { // as at each start: it's there only once
		if err := f.ensure(); err != nil {
			t.Fatal(err)
		}
	}
	step := func(d time.Duration, want int, what string) {
		t.Helper()
		if f.after(d); runs != want {
			t.Fatalf("%s: ran %d times, want %d", what, runs, want)
		}
	}
	step(59*time.Second, 0, "too early")
	step(time.Second, 1, "the first time")
	step(59*time.Minute, 1, "not again yet")
	step(time.Minute, 2, "an hour later")
	fail = errors.New("no luck")
	step(time.Hour, 3, "it fails")
	if s, e := f.status("tidy"); s != "queued" || e != "no luck" {
		t.Errorf("%s, %q", s, e)
	}
	step(5*time.Minute, 4, "sooner than usual")
	step(9*time.Minute, 4, "then it waits for longer")
	step(time.Minute, 5, "twice as long")
	for range 10 { // never given up, and never less often than usual
		runs = 0
		step(time.Hour, 1, "keeps trying")
	}
	fail = nil
	step(time.Hour, 2, "succeeds")
	if s, e := f.status("tidy"); s != "queued" || e != "" {
		t.Errorf("%s, %q", s, e)
	}
	step(59*time.Minute, 2, "back to normal")
	step(time.Minute, 3, "back to normal")
}

func TestJobThatRunsOnce(t *testing.T) {
	f := newFixture(t, open(t))
	ctx := context.Background()
	var got []string
	fail := errors.New("no luck")
	f.Handle("copy", func(_ context.Context, payload string) error { got = append(got, payload); return fail })
	enqueue := func(payload string) {
		t.Helper()
		if err := f.Enqueue(ctx, "copy", payload); err != nil {
			t.Fatal(err)
		}
	}
	enqueue(`{"a":1}`)
	enqueue(`{"a":1}`)
	f.after(0)
	if len(got) != 1 || got[0] != `{"a":1}` {
		t.Fatalf("ran for %v", got)
	}
	for range 2 * maxAttempts {
		f.after(lastRetry)
	}
	if s, e := f.status("copy"); s != "failed" || e != "no luck" || len(got) != maxAttempts {
		t.Fatalf("%s (%s) after %d attempts, want it given up after %d", s, e, len(got), maxAttempts)
	}
	fail, got = nil, nil
	enqueue(`{"a":1}`) // starts over
	f.after(0)
	if s, _ := f.status("copy"); s != "none" || len(got) != 1 {
		t.Errorf("%s after %d runs, want it done", s, len(got))
	}
}

// UniDisk was killed during a job: the next one takes over once the lease is
// over, and what the first run says after that doesn't count.
func TestCrashDuringAJob(t *testing.T) {
	st := open(t)
	crashed, next := newFixture(t, st), newFixture(t, st)
	ctx := context.Background()
	if err := crashed.Enqueue(ctx, "copy", "{}"); err != nil {
		t.Fatal(err)
	}
	lost, err := st.ClaimJob(ctx, "one", crashed.clock, crashed.clock.Add(lease))
	if err != nil || lost == nil {
		t.Fatalf("claim: %v, %v", lost, err)
	}
	runs := 0
	next.Handle("copy", func(context.Context, string) error {
		runs++
		if err := st.FinishJob(ctx, lost, next.clock); !errors.Is(err, store.ErrJobLost) {
			t.Errorf("finished by the run that lost it: %v", err)
		}
		if err := st.ExtendJob(ctx, lost, next.clock.Add(time.Hour)); !errors.Is(err, store.ErrJobLost) {
			t.Errorf("extended by the run that lost it: %v", err)
		}
		return nil
	})
	if next.after(lease - time.Second); runs != 0 {
		t.Fatal("taken over while the first may still be at it")
	}
	if next.after(time.Second); runs != 1 {
		t.Fatalf("ran %d times after the lease was over", runs)
	}
	if s, _ := next.status("copy"); s != "none" {
		t.Errorf("%s, want it done", s)
	}

	// One that brings UniDisk down each time isn't tried for ever.
	if err := next.Enqueue(ctx, "copy", "{}"); err != nil {
		t.Fatal(err)
	}
	for range maxAttempts {
		if j, err := st.ClaimJob(ctx, "crash", next.clock, next.clock.Add(lease)); err != nil || j == nil {
			t.Fatalf("claim: %v, %v", j, err)
		}
		next.clock = next.clock.Add(lease)
	}
	next.after(0)
	if s, _ := next.status("copy"); s != "failed" || runs != 1 {
		t.Errorf("%s after %d runs, want it given up", s, runs)
	}
}

func TestShutdownGivesJobsBack(t *testing.T) {
	st := open(t)
	f := newFixture(t, st)
	started := make(chan struct{})
	f.Every("tidy", time.Hour, 0, func(ctx context.Context, _ string) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	})
	if err := f.Start(); err != nil {
		t.Fatal(err)
	}
	<-started
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if f.Shutdown(ctx); ctx.Err() != nil {
		t.Fatal("it didn't stop")
	}
	// The next start goes on right away, and it doesn't count as a failure.
	next := newFixture(t, st)
	runs := 0
	next.Every("tidy", time.Hour, 0, func(context.Context, string) error { runs++; return nil })
	if s, e := next.status("tidy"); s != "queued" || e != "" {
		t.Errorf("%s, %q", s, e)
	}
	if next.after(0); runs != 1 {
		t.Errorf("ran %d times", runs)
	}
}

func TestJobsRunSeveralAtATimeAndPanicsStayInside(t *testing.T) {
	f := newFixture(t, open(t))
	var now, most atomic.Int64
	for _, name := range []string{"a", "b", "c", "d", "e", "f"} {
		f.Every(name, time.Hour, 0, func(context.Context, string) error {
			n := now.Add(1)
			defer now.Add(-1)
			for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
			}
			time.Sleep(50 * time.Millisecond)
			if name == "c" {
				panic("oh no")
			}
			return nil
		})
	}
	if err := f.ensure(); err != nil {
		t.Fatal(err)
	}
	f.after(0)
	if m := most.Load(); m < 2 || m > atATime {
		t.Errorf("%d at a time, want up to %d", m, atATime)
	}
	if s, e := f.status("c"); s != "queued" || e != "panic: oh no" {
		t.Errorf("%s, %q", s, e)
	}
	// Left by another version.
	if err := f.Enqueue(context.Background(), "unknown", "{}"); err != nil {
		t.Fatal(err)
	}
	f.after(0)
	if s, _ := f.status("unknown"); s != "failed" {
		t.Errorf("an unknown kind: %s", s)
	}
}

func TestClockThatWasWrong(t *testing.T) {
	f := newFixture(t, open(t))
	runs := 0
	f.Every("tidy", time.Hour, 0, func(context.Context, string) error { runs++; return nil })
	right := f.clock
	f.clock = right.AddDate(20, 0, 0)
	if err := f.ensure(); err != nil {
		t.Fatal(err)
	}
	f.after(0)
	f.clock = right
	if err := f.ensure(); err != nil {
		t.Fatal(err)
	}
	if f.after(time.Hour); runs != 2 {
		t.Errorf("ran %d times, want it to go on after the clock was put right", runs)
	}
	// Given up by a version that didn't know it.
	if _, err := f.store.DB().Exec(`UPDATE jobs SET status = 'failed', next_run_at = 1`); err != nil {
		t.Fatal(err)
	}
	if err := f.ensure(); err != nil {
		t.Fatal(err)
	}
	if f.after(0); runs != 3 {
		t.Errorf("ran %d times, want it to run again", runs)
	}
}

// The clock jumps, or the computer slept: a job that's still running isn't
// started again. And one that's asked for meanwhile runs once more.
func TestJobRunsOnlyOnceAtATime(t *testing.T) {
	f := newFixture(t, open(t))
	ctx := context.Background()
	started, carryOn := make(chan struct{}, 9), make(chan struct{})
	f.Handle("copy", func(context.Context, string) error { started <- struct{}{}; <-carryOn; return nil })
	enqueue := func() {
		if err := f.Enqueue(ctx, "copy", "{}"); err != nil {
			t.Fatal(err)
		}
	}
	enqueue()
	f.runDue()
	<-started
	f.clock = f.clock.Add(24 * time.Hour)
	f.runDue()
	enqueue()
	f.runDue()
	if len(started) != 0 {
		t.Fatal("started twice")
	}
	close(carryOn)
	f.wg.Wait()
	if s, _ := f.status("copy"); s != "queued" {
		t.Fatalf("%s, want it queued once more", s)
	}
	f.after(0)
	if s, _ := f.status("copy"); s != "none" || len(started) != 1 {
		t.Errorf("%s, ran %d more times", s, len(started))
	}
}

// Asking for a repeating job runs it right away, also if it's running already:
// it may have looked before there was something to do.
func TestRepeatingJobAskedFor(t *testing.T) {
	f := newFixture(t, open(t))
	runs := 0
	f.Every("tidy", time.Hour, time.Hour, func(ctx context.Context, _ string) error {
		if runs++; runs == 1 {
			return f.Enqueue(ctx, "tidy", "{}")
		}
		return nil
	})
	if err := f.ensure(); err != nil {
		t.Fatal(err)
	}
	if err := f.Enqueue(context.Background(), "tidy", "{}"); err != nil {
		t.Fatal(err)
	}
	f.after(0)
	f.after(0)
	if runs != 2 {
		t.Errorf("%d runs, want one more as it was asked for during the first", runs)
	}
	f.after(59 * time.Minute)
	if runs != 2 {
		t.Errorf("%d runs before the hour was over", runs)
	}
	f.after(time.Minute)
	if runs != 3 {
		t.Errorf("%d runs after an hour", runs)
	}
}
