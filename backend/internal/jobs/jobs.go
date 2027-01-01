// Package jobs runs work in the background. What's to be done is stored in the
// database (see store/jobs.go), so it goes on after a restart, or a crash.
package jobs

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"runtime/debug"
	"sync"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// Handler does the work of a kind of job. It can be cut off at any point and
// run again, so doing the same twice must be harmless. When ctx ends it should
// stop soon.
type Handler func(ctx context.Context, payload string) error

const (
	poll        = 30 * time.Second // looking for due jobs
	atATime     = 4
	lease       = 5 * time.Minute // how long a crashed run holds its job
	extendEvery = time.Minute
	maxAttempts = 8 // of a job that's to run once
	firstRetry  = 5 * time.Minute
	lastRetry   = 6 * time.Hour
	maxReason   = 500
)

type kind struct {
	run   Handler
	every time.Duration // 0: once
	first time.Duration // after it was first added
}

// Runner runs the jobs that are due.
type Runner struct {
	store  *store.Store
	kinds  map[string]kind
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
	slots  chan struct{}
	wake   chan struct{}

	mu      sync.Mutex
	running map[int64]*store.Job

	now func() time.Time // replaced in tests
}

// New returns a runner that doesn't run yet. All kinds have to be registered
// before Start.
func New(s *store.Store) *Runner {
	r := &Runner{store: s, kinds: map[string]kind{}, slots: make(chan struct{}, atATime), wake: make(chan struct{}, 1),
		running: map[int64]*store.Job{}, now: time.Now}
	r.ctx, r.cancel = context.WithCancel(context.Background())
	return r
}

// Handle registers a kind of job that runs once for each Enqueue. If it fails
// it's tried again, for about ten hours in all.
func (r *Runner) Handle(name string, run Handler) { r.kinds[name] = kind{run: run} }

// Every registers a job that repeats for ever, for the first time after first.
// If it fails it's tried again sooner than usual.
func (r *Runner) Every(name string, every, first time.Duration, run Handler) {
	r.kinds[name] = kind{run: run, every: every, first: first}
}

// Enqueue adds a job to be run once, as soon as possible; see store.Enqueue.
func (r *Runner) Enqueue(ctx context.Context, name, payload string) error {
	if err := r.store.Enqueue(ctx, name, payload, r.now()); err != nil {
		return err
	}
	r.wakeUp()
	return nil
}

func (r *Runner) wakeUp() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Start runs jobs until Shutdown.
func (r *Runner) Start() error {
	if err := r.ensure(); err != nil {
		return err
	}
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		tick := time.NewTicker(poll)
		defer tick.Stop()
		for {
			// Again each time, as the clock may have been put right.
			if err := r.ensure(); err != nil && r.ctx.Err() == nil {
				log.Printf("jobs: %v", err)
			}
			r.runDue()
			select {
			case <-r.ctx.Done():
				return
			case <-tick.C:
			case <-r.wake:
			}
		}
	}()
	return nil
}

func (r *Runner) ensure() error {
	now := r.now()
	for name, k := range r.kinds {
		if k.every == 0 {
			continue
		}
		if err := r.store.EnsureJob(r.ctx, name, now, now.Add(k.first), now.Add(k.every), now.Add(lease)); err != nil {
			return fmt.Errorf("add job %s: %w", name, err)
		}
	}
	return nil
}

// Shutdown stops the jobs and waits for them until ctx ends. The next start
// goes on with those it interrupted.
func (r *Runner) Shutdown(ctx context.Context) {
	r.cancel()
	done := make(chan struct{})
	go func() { r.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// runDue starts the jobs that are due, several at a time.
func (r *Runner) runDue() {
	for {
		select {
		case <-r.ctx.Done():
			return
		case r.slots <- struct{}{}:
		}
		r.extendAll()
		now := r.now()
		j, err := r.store.ClaimJob(r.ctx, rand.Text(), now, now.Add(lease))
		if err != nil || j == nil {
			<-r.slots
			if err != nil && r.ctx.Err() == nil {
				log.Printf("jobs: %v", err)
			}
			return
		}
		r.mu.Lock()
		r.running[j.ID] = j
		r.mu.Unlock()
		r.wg.Add(1)
		go func() {
			defer func() { <-r.slots; r.wg.Done() }()
			r.run(j)
			r.mu.Lock()
			delete(r.running, j.ID)
			r.mu.Unlock()
		}()
	}
}

// extendAll extends the jobs running here before others are claimed: after the
// computer slept, or the clock jumped, they'd look as if nobody held them.
func (r *Runner) extendAll() {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, j := range r.running {
		_ = r.store.ExtendJob(r.ctx, j, r.now().Add(lease)) // if it's lost, extend notices
	}
}

func (r *Runner) run(j *store.Job) {
	// Also when shutting down, so that it's known how it ended.
	record := func(err error) {
		if err != nil {
			log.Printf("job %s: %v", j.Kind, err)
		}
	}
	bg := context.WithoutCancel(r.ctx)
	k, ok := r.kinds[j.Kind]
	if !ok { // from an earlier version
		record(r.store.FailJob(bg, j, "this version doesn't know this kind of job", r.now()))
		return
	}
	if k.every == 0 && j.Attempts > maxAttempts { // it crashed UniDisk each time
		record(r.store.FailJob(bg, j, "it was cut off too often", r.now()))
		return
	}

	ctx, stop := context.WithCancelCause(r.ctx)
	defer stop(nil)
	go r.extend(ctx, j, stop)
	err := protect(ctx, k.run, j.Payload)
	now := r.now()
	switch {
	case errors.Is(context.Cause(ctx), store.ErrJobLost):
		log.Printf("job %s: stopped, as another run has taken it over", j.Kind)
	case err != nil && r.ctx.Err() != nil:
		record(r.store.ReleaseJob(bg, j, now))
	case err == nil && k.every == 0:
		record(r.store.FinishJob(bg, j, now))
		r.wakeUp() // it may have been asked for once more
	case err == nil:
		record(r.store.RepeatJob(bg, j, now.Add(k.every), now))
		r.wakeUp() // as above
	case k.every == 0 && j.Attempts >= maxAttempts:
		log.Printf("job %s: given up: %v", j.Kind, err)
		record(r.store.FailJob(bg, j, reason(err), now))
	default:
		wait := retryIn(j.Attempts)
		if k.every > 0 {
			wait = min(wait, k.every)
		}
		log.Printf("job %s: %v; trying again in %v", j.Kind, err, wait)
		record(r.store.RetryJob(bg, j, reason(err), now.Add(wait), now))
	}
}

// extend holds on to a job while it's running, and stops it if it was lost.
func (r *Runner) extend(ctx context.Context, j *store.Job, stop context.CancelCauseFunc) {
	tick := time.NewTicker(extendEvery)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			err := r.store.ExtendJob(ctx, j, r.now().Add(lease))
			if errors.Is(err, store.ErrJobLost) {
				stop(err)
				return
			}
			if err != nil && ctx.Err() == nil {
				log.Printf("job %s: %v", j.Kind, err) // there are more tries before the lease ends
			}
		}
	}
}

// protect turns a panic into an error: one broken job shouldn't end UniDisk.
func protect(ctx context.Context, run Handler, payload string) (err error) {
	defer func() {
		if p := recover(); p != nil {
			log.Printf("job panicked: %v\n%s", p, debug.Stack())
			err = fmt.Errorf("panic: %v", p)
		}
	}()
	return run(ctx, payload)
}

// retryIn doubles the wait after each attempt.
func retryIn(attempts int) time.Duration {
	wait := firstRetry
	for i := 1; i < attempts && wait < lastRetry; i++ {
		wait *= 2
	}
	return min(wait, lastRetry)
}

func reason(err error) string {
	s := []rune(err.Error())
	return string(s[:min(len(s), maxReason)])
}
