package pool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

const (
	verifyBatch       = 500  // per account and run
	verifyProblems    = 5000 // the same, when only looking at files with a problem again
	verifyConcurrency = 4    // per account
	verifyMaxFailures = 10   // in a row, before the rest of an account waits for the next run
	statTimeout       = 30 * time.Second
	rereadTimeout     = time.Hour
)

// verifyObjects asks the providers whether what UniDisk stored is still there,
// and flags what isn't. It never changes or deletes anything at a provider.
// With onlyProblems it looks again at what was flagged, and fails if it couldn't.
func (s *Service) verifyObjects(ctx context.Context, now time.Time, onlyProblems bool) error {
	accounts, err := s.store.ListAccounts(ctx)
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	errs := make([]error, len(accounts))
	for i, a := range accounts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.verifyAccount(ctx, a, now, onlyProblems); err != nil {
				errs[i] = fmt.Errorf("account %d: %w", a.ID, err)
			}
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (s *Service) verifyAccount(ctx context.Context, a *store.Account, now time.Time, onlyProblems bool) error {
	limit := verifyBatch
	if onlyProblems {
		limit = verifyProblems
	}
	objects, err := s.store.VerifiableObjects(ctx, a.ID, now, limit, onlyProblems)
	if err != nil || len(objects) == 0 {
		return err
	}
	p, creds, err := s.providerFor(ctx, a)
	if err != nil {
		return err
	}
	st, ok := p.(provider.Statter)
	if !ok {
		return nil
	}
	var (
		wg       sync.WaitGroup
		mu       sync.Mutex // for the following
		inARow   int        // failures
		failed   error
		problems int
		slots    = make(chan struct{}, verifyConcurrency)
	)
	giveUp := func() bool {
		mu.Lock()
		defer mu.Unlock()
		return ctx.Err() != nil || inARow >= verifyMaxFailures
	}
	for _, o := range objects {
		slots <- struct{}{}
		if giveUp() {
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			status, err := s.verify(ctx, st, creds, o, now)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				inARow++
				failed = err
				return
			}
			inARow = 0
			if status != store.ObjectAvailable && status != o.Status {
				problems++
			}
		}()
	}
	wg.Wait()
	if problems > 0 {
		log.Printf("integrity: %d more files on account %d are missing at their provider or were changed there", problems, a.ID)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if failed != nil {
		return fmt.Errorf("could not check all files: %w", failed)
	}
	return nil
}

// verify checks one object and records the result. An error says that it
// couldn't.
func (s *Service) verify(ctx context.Context, p provider.Statter, creds map[string]string, o store.Verifiable, now time.Time) (status string, err error) {
	statCtx, cancel := context.WithTimeout(ctx, statTimeout)
	defer cancel()
	info, err := p.Stat(statCtx, creds, o.RemoteID)
	status, hash := store.ObjectAvailable, info.Hash
	switch {
	case errors.Is(err, provider.ErrObjectNotFound):
		status = store.ObjectMissing
	case err != nil:
		return "", err
	default:
		same, err := s.sameContent(ctx, p, creds, o, info)
		if err != nil {
			return "", err
		}
		if !same {
			status = store.ObjectChanged
		}
	}
	if status != store.ObjectAvailable {
		hash = o.ProviderHash // still what it should have
	}
	return status, s.store.SetVerified(ctx, o, status, hash, now)
}

func (s *Service) sameContent(ctx context.Context, p provider.Statter, creds map[string]string, o store.Verifiable, info provider.ObjectInfo) (bool, error) {
	// Before 1.7.0, an upload that didn't say its size could be recorded with 0.
	if unknown := o.Size == 0 && o.SHA256 == ""; !unknown && info.Size != o.Size {
		return false, nil
	}
	was, _, _ := strings.Cut(o.ProviderHash, ":")
	kind, value, _ := strings.Cut(info.Hash, ":")
	switch {
	case kind == "sha256" && o.SHA256 != "":
		return strings.EqualFold(value, o.SHA256), nil
	case was == "" || was != kind || o.ProviderHash == info.Hash:
		return true, nil // the first one is what later ones are compared with
	case o.SHA256 == "":
		return false, nil
	}
	// Some providers' hashes also change when an object is copied, say to move a
	// bucket. Only the content tells.
	ctx, cancel := context.WithTimeout(ctx, rereadTimeout)
	defer cancel()
	body, err := p.Download(ctx, creds, o.RemoteID)
	if err != nil {
		return false, err
	}
	defer func() { _ = body.Close() }()
	sum := sha256.New()
	if _, err := io.Copy(sum, body); err != nil {
		return false, err
	}
	return hex.EncodeToString(sum.Sum(nil)) == o.SHA256, nil
}
