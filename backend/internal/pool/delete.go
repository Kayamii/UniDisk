package pool

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

const (
	deleteBatch       = 100 // files between saving what's been deleted
	deleteConcurrency = 4   // provider calls at a time
	deleteTries       = 3   // per file; providers answer "too many requests" to bursts
	deleteRetryWait   = 500 * time.Millisecond
	deleteTimeout     = 30 * time.Second // per try
	// deleteMaxFailures is how many files may fail on one account before the
	// rest of its files are left for another attempt.
	deleteMaxFailures = 10
)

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
func (s *Service) Delete(ctx context.Context, fileID int64) error {
	f, err := s.store.FileByID(ctx, fileID)
	if err != nil {
		return err
	}
	if f.Discovered() {
		return ErrReadOnly
	}
	// Finish what was started even if the client stops waiting.
	ctx = context.WithoutCancel(ctx)
	run := deletion{Service: s, failures: map[int64]int{}}
	total := 0
	for {
		// Listed again after each round, for files added meanwhile.
		objects, err := s.store.StoredUnder(ctx, fileID)
		if err != nil {
			return err
		}
		if len(objects) == 0 {
			break
		}
		total += len(objects)
		failed := 0
		for len(objects) > 0 {
			batch := objects[:min(deleteBatch, len(objects))]
			objects = objects[len(batch):]
			deleted := run.batch(ctx, batch)
			failed += len(batch) - len(deleted)
			if !f.IsDir && failed == 0 {
				return s.store.DeleteFile(ctx, fileID)
			}
			if err := s.store.DeleteFiles(ctx, deleted); err != nil {
				return err
			}
		}
		if failed > 0 {
			return &DeleteError{Failed: failed, Total: total}
		}
	}
	return s.store.DeleteFile(ctx, fileID)
}

// deletion is one Delete call; failures counts failed files per account.
type deletion struct {
	*Service
	failures map[int64]int
}

// batch deletes objects from their providers and returns the ids of the
// files whose bytes are gone.
func (d *deletion) batch(ctx context.Context, objects []store.StoredObject) []int64 {
	type access struct {
		p     provider.Provider
		creds map[string]string
		gone  bool // the account was disconnected; there's nothing to delete with
	}
	// Per batch, so that tokens are renewed during a long deletion.
	accounts := map[int64]access{}
	for _, o := range objects {
		if _, ok := accounts[o.AccountID]; ok || d.failures[o.AccountID] >= deleteMaxFailures {
			continue
		}
		var a access
		acct, err := d.store.AccountByID(ctx, o.AccountID)
		if errors.Is(err, store.ErrNotFound) {
			a.gone = true
		} else {
			if err == nil {
				a.p, a.creds, err = d.providerFor(ctx, acct)
			}
			if err != nil {
				log.Printf("delete: account %d can't be used: %v", o.AccountID, err)
				d.failures[o.AccountID] = deleteMaxFailures
				continue
			}
		}
		accounts[o.AccountID] = a
	}

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		deleted []int64
		slots   = make(chan struct{}, deleteConcurrency)
	)
	for _, o := range objects {
		slots <- struct{}{}
		mu.Lock()
		skip := d.failures[o.AccountID] >= deleteMaxFailures
		mu.Unlock()
		if skip {
			<-slots
			continue
		}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			var err error
			if a := accounts[o.AccountID]; !a.gone {
				err = deleteObject(ctx, a.p, a.creds, o.RemoteID)
			}
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				log.Printf("delete: file %d on account %d: %v", o.FileID, o.AccountID, err)
				d.failures[o.AccountID]++
				return
			}
			deleted = append(deleted, o.FileID)
		}()
	}
	wg.Wait()
	return deleted
}

// deleteObject deletes one object, trying again when the provider fails.
func deleteObject(ctx context.Context, p provider.Provider, creds map[string]string, remoteID string) error {
	for try := 1; ; try++ {
		tryCtx, cancel := context.WithTimeout(ctx, deleteTimeout)
		err := p.Delete(tryCtx, creds, remoteID)
		cancel()
		if err == nil || try == deleteTries {
			return err
		}
		time.Sleep(deleteRetryWait << (try - 1))
	}
}
