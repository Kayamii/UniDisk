package discovery

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// scheduleTick is how often the schedule looks for accounts to scan again.
const scheduleTick = time.Minute

// NextSync returns when the schedule scans an account again, given its latest
// scan (nil if it never had one). ok is false when it won't: no interval is
// set, a scan is in progress, or the account needs to be reconnected.
func NextSync(a *store.Account, latest *store.Scan) (at time.Time, ok bool) {
	if a.SyncIntervalMinutes == nil || a.Status == "error" {
		return time.Time{}, false
	}
	if latest == nil {
		return a.CreatedAt, true
	}
	if latest.FinishedAt == nil {
		return time.Time{}, false
	}
	return latest.FinishedAt.Add(time.Duration(*a.SyncIntervalMinutes) * time.Minute), true
}

// RunSchedule scans accounts again at their interval, until Shutdown. Call it
// once, after Resume.
func (s *Scanner) RunSchedule() {
	s.wg.Add(1)
	go func() {
		defer s.wg.Done()
		tick := time.NewTicker(scheduleTick)
		defer tick.Stop()
		for {
			select {
			case <-s.ctx.Done():
				return
			case now := <-tick.C:
				s.startDue(s.ctx, now)
			}
		}
	}()
}

// startDue starts a scan of every account whose turn it is. They queue behind
// the scans in progress like any other (maxConcurrentScans). Whatever the
// last scan came to, the next one waits for the full interval, so an account
// that keeps failing isn't tried every minute.
func (s *Scanner) startDue(ctx context.Context, now time.Time) {
	accounts, err := s.store.ListAccounts(ctx)
	if err != nil {
		log.Printf("discovery: schedule: list accounts: %v", err)
		return
	}
	scans, err := s.store.LatestScans(ctx)
	if err != nil {
		log.Printf("discovery: schedule: list scans: %v", err)
		return
	}
	latest := make(map[int64]*store.Scan, len(scans))
	for _, sc := range scans {
		latest[sc.AccountID] = sc
	}
	for _, a := range accounts {
		if at, ok := NextSync(a, latest[a.ID]); !ok || at.After(now) {
			continue
		}
		if _, err := s.Start(ctx, a.ID, nil); err != nil &&
			!errors.Is(err, store.ErrScanActive) && !errors.Is(err, ErrNotSupported) {
			log.Printf("discovery: schedule: scan account %d: %v", a.ID, err)
		}
	}
}
