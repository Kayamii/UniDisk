package pool

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// The recycle bin; see store/trash.go. What's in it still takes up space at
// its provider until it's purged.

// Trash puts an item into the recycle bin; see store.TrashFile.
func (s *Service) Trash(ctx context.Context, fileID, by int64) error {
	return s.store.TrashFile(ctx, fileID, by, time.Now(), s.isDeleting)
}

// Restore takes an item out of the recycle bin; see store.RestoreFile. It's
// refused with ErrDeleting once the item is being deleted for good, and with
// store.ErrBeingDeleted while the folder it goes back to is.
func (s *Service) Restore(ctx context.Context, c store.Caller, fileID int64) (*store.TrashItem, error) {
	if _, busy := s.deleting.LoadOrStore(fileID, true); busy {
		return nil, ErrDeleting
	}
	defer s.deleting.Delete(fileID)
	return s.store.RestoreFile(ctx, c, fileID, s.isDeleting)
}

// Purge deletes items in the recycle bin for good, from the providers and
// then from UniDisk. What a provider won't delete stays in the bin and is
// counted in the *DeleteError. Items that are gone or were restored since they
// were listed are skipped, also if they're back in the bin by now. ErrDeleting
// says that some are being deleted already. When ctx ends, it finishes the
// items it has started.
func (s *Service) Purge(ctx context.Context, items []store.Trashed) error {
	run := s.newDeletion() // one for all, so a failing account isn't tried for each
	defer run.refreshUsage()
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		sum  DeleteError
		busy bool
		next = make(chan store.Trashed)
	)
	// Several at a time: the bin is often many single files.
	for range min(deleteConcurrency, len(items)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for t := range next {
				err := run.delete(ctx, t.ID, t.DeletedAt)
				var failed *DeleteError
				mu.Lock()
				switch {
				case errors.As(err, &failed):
					sum.Failed += failed.Failed
					sum.Total += failed.Total
				case errors.Is(err, ErrDeleting):
					busy = true
				case err != nil && !errors.Is(err, store.ErrNotFound):
					stop(err)
				}
				mu.Unlock()
			}
		}()
	}
	for _, t := range items {
		if ctx.Err() != nil {
			break
		}
		next <- t
	}
	close(next)
	wg.Wait()
	switch {
	case ctx.Err() != nil:
		return context.Cause(ctx)
	case sum.Failed > 0:
		return &sum
	case busy:
		return ErrDeleting
	}
	return nil
}

const (
	purgeEvery = time.Hour
	purgeFirst = time.Minute // after the start
)

// Purger deletes items for good when their time in the recycle bin is over, and
// older versions of files that aren't to be kept, and gives up uploads that
// weren't continued.
type Purger struct {
	pool   *Service
	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// StartPurger purges every hour, until Shutdown. Whatever fails is tried again
// the next time.
func (s *Service) StartPurger() *Purger {
	p := &Purger{pool: s}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	if err := s.store.KeepAllObjects(p.ctx); err != nil {
		log.Printf("objects: %v", err)
	}
	p.wg.Add(1)
	go func() {
		defer p.wg.Done()
		next := time.NewTimer(purgeFirst)
		defer next.Stop()
		for {
			select {
			case <-p.ctx.Done():
				return
			case <-next.C:
				s.purgeExpired(p.ctx, time.Now())
				s.pruneVersions(p.ctx, time.Now())
				s.cleanUploads(p.ctx, time.Now())
				if err := s.store.ForgetLinks(p.ctx, time.Now()); err != nil {
					log.Printf("public links: forget old ones: %v", err)
				}
				if err := s.store.ForgetUploadRequests(p.ctx, time.Now()); err != nil {
					log.Printf("upload requests: forget old ones: %v", err)
				}
				next.Reset(purgeEvery)
			}
		}
	}()
	return p
}

// Shutdown stops purging after the items being deleted, and waits for those
// until ctx ends. Being cut off is harmless: an item stays in the bin until
// its bytes are gone.
func (p *Purger) Shutdown(ctx context.Context) {
	p.cancel()
	done := make(chan struct{})
	go func() { p.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

func (s *Service) purgeExpired(ctx context.Context, now time.Time) {
	items, err := s.store.ExpiredTrash(ctx, now)
	if err != nil {
		log.Printf("recycle bin: list expired items: %v", err)
		return
	}
	if len(items) == 0 {
		return
	}
	if err := s.Purge(ctx, items); err != nil && ctx.Err() == nil {
		log.Printf("recycle bin: %v; trying again in an hour", err)
		return
	}
	log.Printf("recycle bin: deleted %d expired items for good", len(items))
}
