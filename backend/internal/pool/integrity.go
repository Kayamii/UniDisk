package pool

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

const (
	verifyBatch       = 500  // objects per account and run
	verifyProblems    = 5000 // the same, when only looking at those with a problem again
	verifyConcurrency = 4    // per account
	verifyMaxFailures = 10   // in a row, before the rest of an account waits for the next run
	verifySignIn      = 100  // objects before credentials are renewed
	statTimeout       = 30 * time.Second

	// Objects are read again if only the content can tell whether it's the same.
	rereadMax     = 10 << 30 // larger ones aren't
	rereadPerRun  = 50 << 30 // and account
	rereadTimeout = time.Hour
)

// verifyObjects asks the providers whether what UniDisk stored is still there,
// and flags what isn't. It never changes or deletes anything at a provider.
// With onlyProblems it looks again at what was flagged. It returns the accounts
// that couldn't be asked, and why.
func (s *Service) verifyObjects(ctx context.Context, now time.Time, onlyProblems bool) (map[int64]error, error) {
	accounts, err := s.store.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	var (
		wg     sync.WaitGroup
		mu     sync.Mutex
		failed = map[int64]error{}
	)
	for _, a := range accounts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := s.verifyAccount(ctx, a, now, onlyProblems); err != nil {
				mu.Lock()
				defer mu.Unlock()
				failed[a.ID] = err
			}
		}()
	}
	wg.Wait()
	return failed, ctx.Err()
}

// recovered turns a panic into an error: a check shouldn't end UniDisk.
func recovered(err *error) {
	if p := recover(); p != nil {
		log.Printf("integrity: panic: %v\n%s", p, debug.Stack())
		*err = fmt.Errorf("panic: %v", p)
	}
}

// verification is a run for one account.
type verification struct {
	*Service
	account *store.Account
	now     time.Time

	p     provider.Statter
	creds map[string]string
	stat  provider.Stat

	mu       sync.Mutex // for the following
	inARow   int        // failures
	failures int
	last     error // failure
	problems int   // new ones

	works     func() error // whether the account as a whole can be used
	rereading sync.Mutex   // one at a time
	reread    int64        // bytes
}

func (s *Service) verifyAccount(ctx context.Context, a *store.Account, now time.Time, onlyProblems bool) (err error) {
	defer recovered(&err)
	limit := verifyBatch
	if onlyProblems {
		limit = verifyProblems
	}
	objects, err := s.store.VerifiableObjects(ctx, a.ID, now, limit, onlyProblems)
	if err != nil || len(objects) == 0 {
		return err
	}
	v := &verification{Service: s, account: a, now: now}
	v.works = sync.OnceValue(func() error {
		ctx, cancel := context.WithTimeout(ctx, statTimeout)
		defer cancel()
		_, err := v.p.Usage(ctx, v.creds)
		return err
	})
	for len(objects) > 0 && err == nil {
		part := objects[:min(verifySignIn, len(objects))]
		objects = objects[len(part):]
		var known bool
		if known, err = v.signIn(ctx); !known {
			return err
		}
		err = v.check(ctx, part)
	}
	if v.problems > 0 {
		log.Printf("integrity: %d more files on account %d are missing at their provider or were changed there", v.problems, a.ID)
	}
	if v.failures > 0 && ctx.Err() == nil {
		log.Printf("integrity: %d files on account %d could not be checked, the last one because: %v", v.failures, a.ID, v.last)
	}
	return err
}

// signIn gets ready to ask about objects. It returns false if that's not
// possible, or not supported.
func (v *verification) signIn(ctx context.Context) (bool, error) {
	p, creds, err := v.providerFor(ctx, v.account)
	if err != nil {
		return false, err
	}
	st, ok := p.(provider.Statter)
	if !ok {
		return false, nil
	}
	v.p, v.creds = st, creds
	v.stat, err = st.Statter(ctx, creds)
	return err == nil, err
}

// check checks objects, several at a time. An error says that the account seems
// to be unusable: that one of them can't be checked isn't one.
func (v *verification) check(ctx context.Context, objects []store.Verifiable) error {
	var wg sync.WaitGroup
	slots := make(chan struct{}, verifyConcurrency)
	giveUp := func() error {
		v.mu.Lock()
		defer v.mu.Unlock()
		if v.inARow >= verifyMaxFailures {
			return v.last
		}
		return ctx.Err()
	}
	for _, o := range objects {
		slots <- struct{}{}
		if giveUp() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			status, err := v.verify(ctx, o)
			if err != nil && ctx.Err() == nil {
				// Others get their turn first, or a few that never work would
				// keep all the others from being checked.
				if err := v.store.CheckLater(ctx, o, v.now); err != nil {
					log.Printf("integrity: %v", err)
				}
			}
			v.mu.Lock()
			defer v.mu.Unlock()
			switch {
			case errors.Is(err, errRereadLater):
			case err != nil:
				v.inARow++
				v.failures++
				v.last = err
			default:
				v.inARow = 0
				if status != store.ObjectAvailable && status != o.Status {
					v.problems++
				}
			}
		}()
	}
	wg.Wait()
	return giveUp()
}

// verify checks one object and records the result. An error says that it
// couldn't.
func (v *verification) verify(ctx context.Context, o store.Verifiable) (status string, err error) {
	defer recovered(&err)
	statCtx, cancel := context.WithTimeout(ctx, statTimeout)
	defer cancel()
	info, err := v.stat(statCtx, o.RemoteID)
	switch {
	case errors.Is(err, provider.ErrObjectNotFound):
		// Not if the whole account is gone, say because a licence ended.
		if err := v.works(); err != nil {
			return "", fmt.Errorf("the account can't be used: %w", err)
		}
		status = store.ObjectMissing
	case err != nil:
		return "", err
	default:
		same, err := v.sameContent(ctx, o, info)
		if err != nil {
			return "", err
		}
		if same {
			status, o.ChangedHash = store.ObjectAvailable, ""
			if info.Hash != "" {
				o.ProviderHash = info.Hash // what later ones are compared with
			}
		} else {
			status, o.ChangedHash = store.ObjectChanged, info.Hash
		}
	}
	return status, v.store.SetVerified(ctx, o, status, v.now)
}

// errRereadLater says that enough was read in this run.
var errRereadLater = errors.New("the content is compared another time")

func (v *verification) sameContent(ctx context.Context, o store.Verifiable, info provider.ObjectInfo) (bool, error) {
	// Before 1.7.0, an upload that didn't say its size could be recorded with 0.
	if unknown := o.Size == 0 && o.SHA256 == ""; !unknown && info.Size != o.Size {
		return false, nil
	}
	was, _, _ := strings.Cut(o.ProviderHash, ":")
	kind, _, _ := strings.Cut(info.Hash, ":")
	switch {
	case info.Hash == "" || was != kind || o.ProviderHash == info.Hash:
		return true, nil // nothing to compare, or the same
	case o.SHA256 == "" || o.ChangedHash == info.Hash:
		return false, nil
	case o.Size > rereadMax:
		// The size is right, so it was most likely just copied.
		log.Printf("integrity: object %d on account %d has a new checksum, but is too large to compare its content", o.ID, o.AccountID)
		return true, nil
	}
	// Some providers' hashes also change when an object is copied, say to move a
	// bucket. Only the content tells.
	v.rereading.Lock()
	defer v.rereading.Unlock()
	if v.reread+o.Size > rereadPerRun {
		return false, errRereadLater
	}
	v.reread += o.Size
	ctx, cancel := context.WithTimeout(ctx, rereadTimeout)
	defer cancel()
	body, err := v.p.Download(ctx, v.creds, o.RemoteID)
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
