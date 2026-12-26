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
// refused with ErrDeleting once the item is being deleted for good.
func (s *Service) Restore(ctx context.Context, c store.Caller, fileID int64) (*store.TrashItem, error) {
	if _, busy := s.deleting.LoadOrStore(fileID, true); busy {
		return nil, ErrDeleting
	}
	defer s.deleting.Delete(fileID)
	return s.store.RestoreFile(ctx, c, fileID)
}

// Purge deletes items in the recycle bin for good, from the providers and
// then from UniDisk. What a provider won't delete stays in the bin and is
// counted in the *DeleteError. Items that are gone, restored or being deleted
// already are skipped. It stops between two items when ctx ends.
func (s *Service) Purge(ctx context.Context, ids []int64) error {
	run := s.newDeletion() // one for all, so a failing account isn't tried for each
	defer run.refreshUsage()
	sum := &DeleteError{}
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		var failed *DeleteError
		switch err := run.delete(ctx, id, true); {
		case errors.As(err, &failed):
			sum.Failed += failed.Failed
			sum.Total += failed.Total
		case err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, ErrDeleting):
			return err
		}
	}
	if sum.Failed > 0 {
		return sum
	}
	return nil
}

const (
	purgeEvery = time.Hour
	purgeFirst = time.Minute // after the start
)

// Purger deletes items for good when their time in the recycle bin is over.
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
				next.Reset(purgeEvery)
			}
		}
	}()
	return p
}

// Shutdown stops purging after the item being deleted, and waits for that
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
	ids, err := s.store.ExpiredTrash(ctx, now)
	if err != nil {
		log.Printf("recycle bin: list expired items: %v", err)
		return
	}
	if len(ids) == 0 {
		return
	}
	if err := s.Purge(ctx, ids); err != nil && ctx.Err() == nil {
		log.Printf("recycle bin: %v; trying again in an hour", err)
		return
	}
	log.Printf("recycle bin: deleted %d expired items for good", len(ids))
}
