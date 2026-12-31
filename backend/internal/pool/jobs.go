package pool

import (
	"context"
	"errors"
	"time"

	"github.com/unidisk/unidisk/internal/jobs"
)

const (
	cleanEvery = time.Hour
	cleanFirst = time.Minute // after the first start
	// jobVerifyFlagged checks files with a problem again, on request.
	jobVerifyFlagged = "verify_flagged"
)

// UseJobs registers the pool's work in the background: it empties the recycle
// bin, deletes older versions, gives up uploads that nobody continues, and
// checks what's stored. Call it before the server starts.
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
		return s.verifyObjects(ctx, now, false)
	}))
	r.Handle(jobVerifyFlagged, at(func(ctx context.Context, now time.Time) error {
		return s.verifyObjects(ctx, now, true)
	}))
	s.jobs = r
	// Deletions that the last shutdown cut off; see store.ClaimDeletion.
	return s.store.KeepAllObjects(ctx)
}

// CheckAgain has the files with a problem checked again, in the background.
func (s *Service) CheckAgain(ctx context.Context) error {
	return s.jobs.Enqueue(ctx, jobVerifyFlagged, "{}")
}

// CheckingAgain reports whether that is still to be done.
func (s *Service) CheckingAgain(ctx context.Context) (bool, error) {
	return s.store.JobPending(ctx, jobVerifyFlagged, "{}")
}
