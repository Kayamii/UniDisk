package pool

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

const (
	deleteBatch       = 25 // files between saving what's been deleted
	deleteConcurrency = 4  // provider calls at a time
	deleteTries       = 3  // per file
	deleteRetryWait   = 500 * time.Millisecond
	deleteTimeout     = 30 * time.Second // per try
	// Providers answer "too many requests" to bursts; that takes longer to
	// pass than a glitch.
	deleteLimitedTries   = 5
	deleteLimitedMaxWait = time.Minute
	// deleteMaxFailures is how many files in a row may fail on one account
	// before the rest of its files are left for another attempt.
	deleteMaxFailures = 10
)

// ErrDeleting is returned for a node that is already being deleted.
var ErrDeleting = errors.New("this item is already being deleted")

// Move puts nodes into another folder (nil for the top level); see
// store.MoveFiles. Nothing moves into or out of a folder that is being
// deleted: it would be deleted too, or the folder would be left half empty.
func (s *Service) Move(ctx context.Context, c store.Caller, ids []int64, parent *int64) error {
	return s.store.MoveFiles(ctx, c, ids, parent, s.isDeleting)
}

// PreviewMove says what Move would change, or why it would be refused.
func (s *Service) PreviewMove(ctx context.Context, c store.Caller, ids []int64, parent *int64) (*store.MoveEffects, error) {
	return s.store.PreviewMove(ctx, c, ids, parent, s.isDeleting)
}

func (s *Service) isDeleting(id int64) bool {
	_, busy := s.deleting.Load(id)
	return busy
}

// DeleteError says that some files couldn't be deleted from their provider.
// They, and the folders they're in, are still in UniDisk.
type DeleteError struct {
	Failed, Total int
}

func (e *DeleteError) Error() string {
	return fmt.Sprintf("%d of %d files could not be deleted from their provider", e.Failed, e.Total)
}

// Delete removes a file, or a folder with everything in it, from the
// providers and then from UniDisk. A file whose provider won't delete it
// stays in UniDisk, so it isn't forgotten while it still takes up space; the
// rest is deleted and a *DeleteError returned. Discovered nodes are refused:
// UniDisk never deletes provider content it did not create.
//
// It's for items that aren't in the recycle bin; see Purge for those.
func (s *Service) Delete(ctx context.Context, fileID int64) error {
	run := s.newDeletion()
	defer run.refreshUsage()
	return run.delete(ctx, fileID, 0)
}

// delete does what Delete says, for an item that is in the recycle bin since
// trashedAt, or not in it if that's 0.
func (d *deletion) delete(ctx context.Context, fileID, trashedAt int64) error {
	s := d.Service
	// Finish what was started even if the client stops waiting.
	ctx = context.WithoutCancel(ctx)
	if _, busy := s.deleting.LoadOrStore(fileID, true); busy {
		return ErrDeleting
	}
	defer s.deleting.Delete(fileID)
	// Only now, as the item may have been restored a moment ago, and even
	// deleted again: then it has its full time in the bin once more.
	if at, err := s.store.TrashedAt(ctx, fileID); err != nil {
		return err
	} else if at != trashedAt {
		return store.ErrNotFound
	}
	f, err := s.store.AnyFileByID(ctx, fileID)
	if err != nil {
		return err
	}
	if f.Discovered() {
		return ErrReadOnly
	}
	total := map[int64]bool{} // files
	for {
		// Listed again after each round, for files added meanwhile.
		objects, err := s.store.StoredUnder(ctx, fileID)
		if err != nil {
			return err
		}
		if len(objects) == 0 {
			done, err := s.store.DeleteEmptied(ctx, fileID)
			if done || err != nil {
				return err
			}
			// Either a file was added just now, or the node is gone.
			if _, err := s.store.AnyFileByID(ctx, fileID); err != nil {
				return err
			}
			continue
		}
		// Older versions first: a file is only forgotten with its last one.
		current := slices.IndexFunc(objects, func(o store.StoredObject) bool { return o.VersionID == 0 })
		if current < 0 {
			current = len(objects)
		}
		failed := map[int64]bool{}
		for _, part := range [][]store.StoredObject{objects[:current], objects[current:]} {
			for len(part) > 0 {
				batch := make([]store.StoredObject, 0, deleteBatch)
				for _, o := range part[:min(deleteBatch, len(part))] {
					total[o.FileID] = true
					if !failed[o.FileID] {
						batch = append(batch, o)
					}
				}
				part = part[min(deleteBatch, len(part)):]
				deleted := d.batch(ctx, batch)
				for _, o := range batch {
					if !slices.Contains(deleted, o) {
						failed[o.FileID] = true
					}
				}
				if err := s.store.Forget(ctx, deleted); err != nil {
					return err
				}
			}
		}
		if len(failed) > 0 {
			return &DeleteError{Failed: len(failed), Total: len(total)}
		}
		if !f.IsDir && current < len(objects) {
			return nil // nothing can be added to it meanwhile
		}
	}
}

// deletion deletes one or more items for good, also several at the same time.
type deletion struct {
	*Service
	slots    chan struct{}    // provider calls at a time
	mu       sync.Mutex       // for the maps
	failures map[int64]int    // per account: files that failed in a row
	used     map[int64]access // accounts something was deleted from
}

func (s *Service) newDeletion() *deletion {
	return &deletion{
		Service: s, slots: make(chan struct{}, deleteConcurrency),
		failures: map[int64]int{}, used: map[int64]access{},
	}
}

// access is what it takes to delete from an account.
type access struct {
	account *store.Account
	p       provider.Provider
	creds   map[string]string
	gone    bool // the account was disconnected; there's nothing to delete with
}

// refreshUsage reads in the background how full the accounts are now, so
// uploads can use the space that was freed. Accounts whose usage is counted
// from the files need no reading.
func (d *deletion) refreshUsage() {
	go func() {
		for _, a := range d.used {
			if _, counted := a.p.(provider.FileCountedUsage); counted {
				continue
			}
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			d.Service.refreshUsage(ctx, a.account, a.p, a.creds)
			cancel()
		}
	}()
}

// batch deletes objects from their providers and returns those whose bytes are
// gone, or needn't go as something else has the same; see store.ClaimDeletion.
func (d *deletion) batch(ctx context.Context, objects []store.StoredObject) []store.StoredObject {
	objects, done, err := d.store.ClaimDeletion(ctx, objects)
	if err != nil {
		log.Printf("delete: %v", err)
		return nil
	}
	deleted := d.remove(ctx, objects)
	var kept []store.StoredObject
	for _, o := range objects {
		if !slices.Contains(deleted, o) {
			kept = append(kept, o)
		}
	}
	if err := d.store.KeepObjects(ctx, kept); err != nil {
		log.Printf("delete: %v", err) // the next start does it
	}
	return append(done, deleted...)
}

func (d *deletion) remove(ctx context.Context, objects []store.StoredObject) []store.StoredObject {
	// Per batch, so that tokens are renewed during a long deletion.
	accounts := map[int64]access{}
	for _, o := range objects {
		if _, ok := accounts[o.AccountID]; ok || d.givenUp(o.AccountID) {
			continue
		}
		var a access
		var err error
		if a.account, err = d.store.AccountByID(ctx, o.AccountID); err == nil {
			a.p, a.creds, err = d.providerFor(ctx, a.account)
		}
		a.gone = errors.Is(err, store.ErrNotFound)
		if err != nil && !a.gone {
			log.Printf("delete: account %d can't be used: %v", o.AccountID, err)
			d.mu.Lock()
			d.failures[o.AccountID] = deleteMaxFailures
			d.mu.Unlock()
			continue
		}
		accounts[o.AccountID] = a
	}

	var (
		wg      sync.WaitGroup
		deleted []store.StoredObject
	)
	for _, o := range objects {
		a, usable := accounts[o.AccountID]
		d.slots <- struct{}{}
		if !usable || d.givenUp(o.AccountID) {
			<-d.slots
			continue
		}
		wg.Add(1)
		go func() {
			defer func() { <-d.slots; wg.Done() }()
			var err error
			if !a.gone {
				err = deleteObject(ctx, a.p, a.creds, o.RemoteID)
			}
			d.mu.Lock()
			defer d.mu.Unlock()
			if err != nil {
				log.Printf("delete: file %d on account %d: %v", o.FileID, o.AccountID, err)
				d.failures[o.AccountID]++
				return
			}
			d.failures[o.AccountID] = 0
			if !a.gone {
				d.used[o.AccountID] = a
			}
			deleted = append(deleted, o)
		}()
	}
	wg.Wait()
	return deleted
}

// givenUp reports whether an account failed too often to try the rest of its files.
func (d *deletion) givenUp(accountID int64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.failures[accountID] >= deleteMaxFailures
}

// deleteObject deletes one object. It tries again after a failure, more
// patiently when the provider asks to slow down, and not at all when the
// provider refuses (no permission, say).
func deleteObject(ctx context.Context, p provider.Provider, creds map[string]string, remoteID string) error {
	for try := 1; ; try++ {
		tryCtx, cancel := context.WithTimeout(ctx, deleteTimeout)
		err := p.Delete(tryCtx, creds, remoteID)
		cancel()
		if err == nil {
			return nil
		}
		tries, wait := deleteTries, deleteRetryWait<<(try-1)
		var se *provider.StatusError
		if errors.As(err, &se) {
			switch {
			case se.Code == http.StatusTooManyRequests:
				tries = deleteLimitedTries
				wait = max(provider.ChunkBackoff(try), min(se.RetryAfter, deleteLimitedMaxWait))
			case se.Code/100 == 4 && se.Code != http.StatusRequestTimeout:
				return err
			}
		}
		if try >= tries {
			return err
		}
		time.Sleep(wait)
	}
}
