package pool

import (
	"context"
	"errors"
	"log"
	"maps"
	"slices"
	"time"

	"github.com/unidisk/unidisk/internal/jobs"
)

const (
	cleanEvery = time.Hour
	cleanFirst = time.Minute // after the first start
	// jobVerifyFlagged checks files with a problem again, on request.
	jobVerifyFlagged = "verify_flagged"
	jobCompress      = "compress"
)

// UseJobs registers the pool's work in the background: it empties the recycle
// bin, deletes older versions, gives up uploads that nobody continues, checks
// what's stored, and compresses files. Call it before the server starts.
func (s *Service) UseJobs(ctx context.Context, r *jobs.Runner) error {
	at := func(run func(context.Context, time.Time) error) jobs.Handler {
		return func(ctx context.Context, _ string) error { return run(ctx, time.Now()) }
	}
	r.Every("purge_trash", cleanEvery, cleanFirst, at(s.purgeExpired))
	r.Every("prune_versions", cleanEvery, cleanFirst, at(s.pruneVersions))
	r.Every("clean_uploads", cleanEvery, cleanFirst, at(s.cleanUploads))
	r.Every("forget_links", cleanEvery, cleanFirst, at(func(ctx context.Context, now time.Time) error {
		return errors.Join(s.store.ForgetLinks(ctx, now), s.store.ForgetUploadRequests(ctx, now))
	}))
	r.Every("verify_objects", cleanEvery, cleanFirst, at(func(ctx context.Context, now time.Time) error {
		failed, err := s.verifyObjects(ctx, now, false)
		logUnreachable(failed)
		return err // the accounts that failed get their turn in an hour
	}))
	r.Every("clean_objects", cleanEvery, cleanFirst, at(s.cleanObjects))
	// Also right away when somebody asks for it; see Compress.
	s.removeCompressTemp()
	r.Every(jobCompress, cleanEvery, cleanFirst, at(func(ctx context.Context, _ time.Time) error { return s.compressQueued(ctx) }))
	// Tried only once: somebody is waiting, and can ask again.
	r.Handle(jobVerifyFlagged, at(func(ctx context.Context, now time.Time) error {
		failed, err := s.verifyObjects(ctx, now, true)
		if ctx.Err() != nil {
			return err
		}
		logUnreachable(failed)
		if err != nil {
			log.Printf("integrity: %v", err)
		}
		s.unreachable.Store(slices.Sorted(maps.Keys(failed)))
		return nil
	}))
	s.jobs = r
	// Deletions that the last shutdown cut off; see store.ClaimDeletion.
	return s.store.KeepAllObjects(ctx)
}

func logUnreachable(failed map[int64]error) {
	for id, err := range failed {
		log.Printf("integrity: account %d could not be checked: %v", id, err)
	}
}

// CheckAgain has the files with a problem checked again, in the background.
func (s *Service) CheckAgain(ctx context.Context) error {
	return s.jobs.Enqueue(ctx, jobVerifyFlagged, "{}")
}

// CheckingAgain reports whether that is still to be done, and which accounts
// couldn't be reached the last time, since the start.
func (s *Service) CheckingAgain(ctx context.Context) (checking bool, unreachable []int64, err error) {
	unreachable, _ = s.unreachable.Load().([]int64)
	checking, err = s.store.JobPending(ctx, jobVerifyFlagged, "{}")
	return checking, unreachable, err
}
