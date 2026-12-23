// Package discovery indexes the content that already exists in connected
// provider accounts, so it can be browsed alongside files uploaded through
// UniDisk.
//
// A scan walks an account breadth-first, one folder page at a time, using
// only the provider's listing API (provider.Lister). It is read-only with
// respect to the provider: it never downloads, moves, renames, modifies or
// deletes anything there.
//
// Each page is committed in its own short transaction together with the
// scan's position (the folders still to list live in scan_queue), so an
// interrupted scan resumes where it stopped, and a failed scan leaves the
// existing index intact. Entries for objects that disappeared from the
// provider are only removed when a scan completes.
package discovery

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

const (
	// maxConcurrentScans bounds provider API load and SQLite write
	// contention; further scans wait their turn.
	maxConcurrentScans = 2
	// maxItemsPerScan stops a runaway scan (resource exhaustion guard).
	maxItemsPerScan = 2_000_000
	// maxNameBytes caps the length of an indexed name.
	maxNameBytes = 1024
	// pageAttempts is how many times a page request is tried before the
	// scan fails.
	pageAttempts = 4
	// maxEmptyPages stops a provider that keeps returning empty pages with
	// a next-page token (a paging loop) instead of finishing the folder.
	maxEmptyPages = 1000
)

// ErrNotSupported is returned when the account's provider cannot list its
// content.
var ErrNotSupported = errors.New("this provider does not support discovery")

// ErrNeedsReconnect is returned when the account's authorization has
// expired; a scan would fail immediately.
var ErrNeedsReconnect = errors.New("the account needs to be reconnected before it can be scanned")

// Scanner runs discovery scans in the background.
type Scanner struct {
	store    *store.Store
	pool     *pool.Service
	registry *provider.Registry

	sem chan struct{}

	// backoff returns the delay before retry attempt n (1-based). Tests
	// shorten it.
	backoff func(n int) time.Duration

	mu      sync.Mutex
	ctx     context.Context // cancelled by Shutdown
	stop    context.CancelFunc
	running map[int64]worker // by account id
	// pending holds a scan started while the account's previous worker was
	// still winding down (its scan already finished in the database); it is
	// launched as soon as that worker exits. By account id.
	pending map[int64]int64
	wg      sync.WaitGroup

	// afterRun, if set, runs after a scan returns but before its worker
	// exits. Tests use it to hold that window open.
	afterRun func()
}

// worker is the goroutine running an account's scan.
type worker struct {
	scanID int64
	cancel context.CancelFunc
}

// New builds a scanner. Call Resume once at startup and Shutdown on exit.
func New(st *store.Store, p *pool.Service, reg *provider.Registry) *Scanner {
	ctx, stop := context.WithCancel(context.Background())
	return &Scanner{
		store:    st,
		pool:     p,
		registry: reg,
		sem:      make(chan struct{}, maxConcurrentScans),
		backoff:  func(n int) time.Duration { return time.Duration(1<<n) * time.Second },
		ctx:      ctx,
		stop:     stop,
		running:  map[int64]worker{},
		pending:  map[int64]int64{},
	}
}

// Supported reports whether accounts of the named provider can be scanned.
func (s *Scanner) Supported(providerName string) bool {
	p, err := s.registry.Get(providerName)
	if err != nil {
		return false
	}
	_, ok := p.(provider.Lister)
	return ok
}

// Start queues a scan of the account and runs it in the background. If one
// is already queued or running, that scan is returned instead (with
// store.ErrScanActive), so repeated requests never run two at once.
func (s *Scanner) Start(ctx context.Context, accountID int64, requestedBy *int64) (*store.Scan, error) {
	acct, err := s.store.AccountByID(ctx, accountID)
	if err != nil {
		return nil, err
	}
	if !s.Supported(acct.Provider) {
		return nil, ErrNotSupported
	}
	if acct.Status == "error" {
		return nil, ErrNeedsReconnect
	}
	sc, err := s.store.CreateScan(ctx, accountID, requestedBy)
	if err != nil {
		return sc, err
	}
	s.launch(sc.ID, accountID)
	return sc, nil
}

// Resume relaunches scans that were queued or running when the process last
// stopped. They continue from their recorded position.
func (s *Scanner) Resume(ctx context.Context) error {
	scans, err := s.store.ActiveScans(ctx)
	if err != nil {
		return err
	}
	for _, sc := range scans {
		log.Printf("discovery: resuming scan %d of account %d", sc.ID, sc.AccountID)
		s.launch(sc.ID, sc.AccountID)
	}
	return nil
}

// Cancel stops the account's running scan, if any (used before the account
// is deleted). The scan row goes away with the account; if the deletion
// fails, the caller should Resume so the scan is picked up again.
func (s *Scanner) Cancel(accountID int64) {
	s.mu.Lock()
	w, ok := s.running[accountID]
	delete(s.pending, accountID)
	s.mu.Unlock()
	if ok {
		w.cancel()
	}
}

// Stop ends the account's queued or running scan for good, keeping what it has
// indexed so far. store.ErrNotFound means there was none.
func (s *Scanner) Stop(ctx context.Context, accountID int64) (*store.Scan, error) {
	sc, err := s.store.ActiveScan(ctx, accountID)
	if err != nil {
		return nil, err
	}
	// Recorded first: from then on the worker can't record anything more,
	// wherever it is (store.ErrScanEnded).
	err = s.store.CancelScan(ctx, sc.ID, accountID)
	if err != nil && !errors.Is(err, store.ErrScanEnded) { // ended by itself just now
		return nil, err
	}
	s.mu.Lock()
	// It can be both, if Resume launched it again while it was running.
	if s.pending[accountID] == sc.ID {
		delete(s.pending, accountID)
	}
	if w, ok := s.running[accountID]; ok && w.scanID == sc.ID {
		w.cancel()
	}
	s.mu.Unlock()
	return s.store.ScanByID(ctx, sc.ID)
}

// Shutdown stops all scans and waits for them to return. Interrupted scans
// stay "running" in the database and are resumed by the next Resume.
func (s *Scanner) Shutdown(ctx context.Context) {
	s.stop()
	done := make(chan struct{})
	go func() { s.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-ctx.Done():
	}
}

// Wait blocks until every launched scan has returned (for tests).
func (s *Scanner) Wait() { s.wg.Wait() }

func (s *Scanner) launch(scanID, accountID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return // shutting down
	}
	if _, busy := s.running[accountID]; busy {
		// The account's worker is still exiting. A new scan row can only
		// exist once the previous scan finished, so run it next. The newest
		// counts: an older one has been stopped since it was created.
		s.pending[accountID] = max(s.pending[accountID], scanID)
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.running[accountID] = worker{scanID, cancel}
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		defer func() {
			s.mu.Lock()
			delete(s.running, accountID)
			next, ok := s.pending[accountID]
			delete(s.pending, accountID)
			s.mu.Unlock()
			cancel()
			if ok {
				s.launch(next, accountID)
			}
		}()
		select {
		case s.sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		func() {
			defer func() { <-s.sem }()
			s.run(ctx, scanID, accountID)
		}()
		if s.afterRun != nil {
			s.afterRun()
		}
	}()
}

// run executes one scan to completion, failure, or interruption.
func (s *Scanner) run(ctx context.Context, scanID, accountID int64) {
	fail := func(userMsg string, err error) {
		if errors.Is(err, store.ErrScanEnded) {
			return // stopped meanwhile
		}
		log.Printf("discovery: scan %d of account %d failed: %v", scanID, accountID, err)
		// The scan's context may be the reason we're failing; record the
		// failure regardless.
		bg, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if ferr := s.store.FailScan(bg, scanID, accountID, userMsg); ferr != nil && !errors.Is(ferr, store.ErrScanEnded) {
			log.Printf("discovery: could not record failure of scan %d: %v", scanID, ferr)
		}
	}

	acct, err := s.store.AccountByID(ctx, accountID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return // account deleted; its scans went with it
		}
		if ctx.Err() == nil {
			fail("could not load the account", err)
		}
		return
	}
	if err := s.store.MarkScanRunning(ctx, scanID); err != nil {
		if ctx.Err() == nil {
			fail("could not start the scan", err)
		}
		return
	}
	if _, err := s.store.EnsureAccountRoot(ctx, scanID, acct); err != nil {
		if ctx.Err() == nil {
			fail("could not prepare the index", err)
		}
		return
	}
	// Continue the item count of a resumed scan, so the cap is per scan.
	sc, err := s.store.ScanByID(ctx, scanID)
	if err != nil {
		if ctx.Err() == nil && !errors.Is(err, store.ErrNotFound) {
			fail("could not read scan progress", err)
		}
		return
	}

	if sc.Status != store.ScanRunning {
		return // stopped before it began
	}

	var (
		items      = sc.ItemsSeen
		emptyPages int
	)
	for {
		if ctx.Err() != nil {
			return // interrupted: resumed later from the recorded position
		}
		folder, token, ok, err := s.store.NextScanFolder(ctx, scanID)
		if err != nil {
			if ctx.Err() == nil && !errors.Is(err, store.ErrNotFound) {
				fail("could not read scan progress", err)
			}
			return
		}
		if !ok {
			break
		}

		page, next, err := s.listPage(ctx, acct, folder, token)
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, provider.ErrFolderNotFound):
			// Deleted in the provider mid-scan; its index entries will be
			// swept when the scan completes.
			if err := s.store.SkipScanFolder(ctx, scanID, folder); err != nil && ctx.Err() == nil {
				fail("could not record scan progress", err)
				return
			}
			continue
		case err != nil:
			fail(userMessage(err), err)
			return
		}
		if next != "" && (next == token || len(next) > 4096) {
			fail("the provider returned an invalid page token", fmt.Errorf("page token loop or oversize in folder %q", folder))
			return
		}
		if len(page) == 0 && next != "" {
			if emptyPages++; emptyPages > maxEmptyPages {
				fail("the provider kept returning empty pages", fmt.Errorf("%d consecutive empty pages", emptyPages))
				return
			}
		} else {
			emptyPages = 0
		}

		_, err = s.store.CommitScanPage(ctx, store.ScanPage{
			ScanID:    scanID,
			Account:   acct,
			Folder:    folder,
			Items:     sanitize(page),
			NextToken: next,
		})
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, store.ErrNotFound) {
				// The folder's own index entry is gone (e.g. the account
				// was deleted); nothing to attach the page to.
				if serr := s.store.SkipScanFolder(ctx, scanID, folder); serr != nil {
					fail("could not record scan progress", serr)
					return
				}
				continue
			}
			fail("could not save scan results", err)
			return
		}
		items += int64(len(page))
		if items > maxItemsPerScan {
			fail(fmt.Sprintf("stopped after %d items: the account is larger than a single scan allows", maxItemsPerScan),
				errors.New("item limit reached"))
			return
		}
	}

	if err := s.store.FinishScan(ctx, scanID, accountID); err != nil {
		if ctx.Err() == nil {
			fail("could not finish the scan", err)
		}
		return
	}
	log.Printf("discovery: scan %d of account %d completed (%d items)", scanID, accountID, items)
}

// listPage fetches one page, retrying transient failures with backoff.
// Credentials are resolved per attempt so long scans keep a fresh OAuth
// token (and persist rotated refresh tokens).
func (s *Scanner) listPage(ctx context.Context, acct *store.Account, folder, token string) ([]provider.RemoteItem, string, error) {
	var lastErr error
	for attempt := 1; attempt <= pageAttempts; attempt++ {
		if attempt > 1 {
			select {
			case <-time.After(s.backoff(attempt - 1)):
			case <-ctx.Done():
				return nil, "", ctx.Err()
			}
		}
		p, creds, err := s.pool.ProviderFor(ctx, acct)
		if err != nil {
			if errors.Is(err, provider.ErrReauthRequired) {
				return nil, "", err
			}
			lastErr = err
			continue
		}
		lister, ok := p.(provider.Lister)
		if !ok {
			return nil, "", ErrNotSupported
		}
		items, next, err := lister.ListFolder(ctx, creds, folder, token)
		if err == nil {
			return items, next, nil
		}
		if errors.Is(err, provider.ErrFolderNotFound) || errors.Is(err, provider.ErrReauthRequired) || ctx.Err() != nil {
			return nil, "", err
		}
		lastErr = err
	}
	return nil, "", lastErr
}

// userMessage turns a provider error into a short message safe to show in
// the UI; provider responses can contain identifiers or other details that
// belong in the server log only.
func userMessage(err error) string {
	switch {
	case errors.Is(err, provider.ErrReauthRequired):
		return "authorization expired: reconnect the account and scan again"
	case errors.Is(err, ErrNotSupported):
		return ErrNotSupported.Error()
	}
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "429") || strings.Contains(msg, "rate"):
		return "the provider is rate-limiting requests; try again later"
	case strings.Contains(msg, "401") || strings.Contains(msg, "403"):
		return "the provider refused access to the account's files"
	default:
		return "the provider returned an error while listing files"
	}
}

// sanitize converts provider items to index entries, treating every value
// as untrusted: names are made valid UTF-8, stripped of control characters
// and bounded in length; sizes are clamped; unknown MIME types are guessed
// from the extension.
func sanitize(items []provider.RemoteItem) []store.DiscoveredItem {
	out := make([]store.DiscoveredItem, 0, len(items))
	for _, it := range items {
		if it.ID == "" || len(it.ID) > 2048 {
			continue
		}
		name := cleanName(it.Name)
		d := store.DiscoveredItem{
			RemoteID:     it.ID,
			Name:         name,
			IsDir:        it.IsDir,
			Downloadable: !it.IsDir && it.Downloadable,
		}
		if it.IsDir {
			d.MimeType = "inode/directory"
		} else {
			if it.Size > 0 {
				d.Size = it.Size
			}
			d.MimeType = cleanMime(it.MimeType)
			if d.MimeType == "" {
				d.MimeType = provider.MimeByExtension(name)
			}
			if d.MimeType == "" {
				d.MimeType = "application/octet-stream"
			}
		}
		if !it.CreatedAt.IsZero() {
			t := it.CreatedAt.UTC()
			d.CreatedAt = &t
		}
		if !it.ModifiedAt.IsZero() {
			t := it.ModifiedAt.UTC()
			d.ModifiedAt = &t
		}
		out = append(out, d)
	}
	return out
}

func cleanName(name string) string {
	name = strings.ToValidUTF8(name, "�")
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if len(name) > maxNameBytes {
		cut := maxNameBytes
		for cut > 0 && !utf8.RuneStart(name[cut]) {
			cut--
		}
		name = name[:cut]
	}
	if name == "" {
		name = "(unnamed)"
	}
	return name
}

// cleanMime keeps a provider MIME type only if it looks like "type/subtype"
// made of token characters; anything else is discarded (and later guessed
// from the extension).
func cleanMime(m string) string {
	m = strings.ToLower(strings.TrimSpace(m))
	if i := strings.IndexByte(m, ';'); i >= 0 {
		m = strings.TrimSpace(m[:i])
	}
	if len(m) > 255 || strings.Count(m, "/") != 1 {
		return ""
	}
	for _, r := range m {
		if !isMimeRune(r) {
			return ""
		}
	}
	if strings.HasPrefix(m, "/") || strings.HasSuffix(m, "/") {
		return ""
	}
	return m
}

func isMimeRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("/.+-_", r)
}
