package api

import (
	"context"
	"log"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/unidisk/unidisk/internal/store"
)

// poolStats is the storage-overview payload for the dashboard.
type poolStats struct {
	TotalBytes     int64            `json:"total_bytes"`
	UsedBytes      int64            `json:"used_bytes"`
	AvailableBytes int64            `json:"available_bytes"`
	AccountCount   int              `json:"account_count"`
	Accounts       []accountSummary `json:"accounts"`
	Content        *poolContent     `json:"content,omitempty"` // missing if it couldn't be read
}

// poolContent is what the pool holds. Largest names other people's files, so
// it's left out for callers without files.all.
type poolContent struct {
	*store.Content
	Largest []store.LargeFile `json:"largest,omitzero"`
}

// The pool's content isn't added up again for contentWait times as long as
// it took, a minute at most: a small pool is always up to date, and a huge
// one doesn't keep the database busy.
const (
	contentWait   = 50
	contentMaxAge = time.Minute
)

// contentCache keeps the last store.PoolContent. The lock is held while it's
// read, so requests that arrive together wait for one result.
type contentCache struct {
	mu      sync.Mutex
	content *store.Content
	until   time.Time // when to read it again
}

func (c *contentCache) get(ctx context.Context, s *store.Store) (*store.Content, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.content != nil && time.Now().Before(c.until) {
		return c.content, nil
	}
	// Finished even if the client leaves, or reloading would start it over.
	start := time.Now()
	content, err := s.PoolContent(context.WithoutCancel(ctx))
	if err != nil {
		return nil, err
	}
	c.content, c.until = content, time.Now().Add(min(contentWait*time.Since(start), contentMaxAge))
	return content, nil
}

// clear is for changes too big to show up to a minute late.
func (c *contentCache) clear() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.content = nil
}

type accountSummary struct {
	ID          int64  `json:"id"`
	Provider    string `json:"provider"`
	DisplayName string `json:"display_name"`
	Status      string `json:"status"`
	QuotaBytes  int64  `json:"quota_bytes"`
	UsedBytes   int64  `json:"used_bytes"`
}

// seesPool reports whether the caller may see the connected accounts and how
// full they are: whoever manages all files or the accounts themselves.
func seesPool(r *http.Request) bool {
	return effectiveHas(r, store.PrivFilesAll) || effectiveHas(r, store.PrivProvidersManage)
}

// requirePool lets only callers who may see the pool through.
func (s *Server) requirePool(next http.HandlerFunc) http.HandlerFunc {
	return s.requirePrivilege(store.PrivFilesView, func(w http.ResponseWriter, r *http.Request) {
		if !seesPool(r) {
			writeError(w, http.StatusForbidden,
				"pool capacity is for people who manage all files or storage accounts; see /api/me/usage for your own")
			return
		}
		next(w, r)
	})
}

// myUsage is a user's own storage use, plus how much room is left for
// everyone, as one figure: nothing about the accounts behind it.
type myUsage struct {
	*store.Usage
	AvailableBytes int64 `json:"available_bytes"`
	// Unlimited: some of the storage has no size limit that UniDisk knows of.
	Unlimited bool `json:"unlimited"`
}

func (s *Server) handleMyUsage(w http.ResponseWriter, r *http.Request) {
	usage, err := s.store.UserUsage(r.Context(), s.caller(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load your storage use")
		return
	}
	accounts, err := s.store.ListAccounts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load your storage use")
		return
	}
	// Uploads only go to active accounts, so only their room counts.
	accounts = slices.DeleteFunc(accounts, func(a *store.Account) bool { return a.Status != "active" })
	resp := myUsage{Usage: usage, AvailableBytes: availableBytes(accounts)}
	for _, a := range accounts {
		resp.Unlimited = resp.Unlimited || a.QuotaBytes <= 0
	}
	writeJSON(w, http.StatusOK, resp)
}

// handleUserStats lists how much each user stores.
func (s *Server) handleUserStats(w http.ResponseWriter, r *http.Request) {
	users, err := s.store.UsageByUser(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load usage by user")
		return
	}
	writeJSON(w, http.StatusOK, users)
}

// availableBytes adds up free space. It exists only on accounts with a
// quota, and each account's is its own: usage on accounts without one (S3)
// or over their quota doesn't take room away from the others.
func availableBytes(accounts []*store.Account) int64 {
	var n int64
	for _, a := range accounts {
		if a.QuotaBytes > 0 && a.QuotaBytes > a.UsedBytes {
			n += a.QuotaBytes - a.UsedBytes
		}
	}
	return n
}

// handleStats aggregates every connected account into a single pool view —
// the "Total / Used / Available" figures from the dashboard spec.
func (s *Server) handleStats(w http.ResponseWriter, r *http.Request) {
	accounts, err := s.store.ListAccounts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load stats")
		return
	}
	s.countFileUsage(r.Context(), accounts)
	stats := poolStats{AccountCount: len(accounts), Accounts: []accountSummary{}}
	for _, a := range accounts {
		stats.TotalBytes += a.QuotaBytes
		stats.UsedBytes += a.UsedBytes
		stats.Accounts = append(stats.Accounts, accountSummary{
			ID: a.ID, Provider: a.Provider, DisplayName: a.DisplayName,
			Status: a.Status, QuotaBytes: a.QuotaBytes, UsedBytes: a.UsedBytes,
		})
	}
	stats.AvailableBytes = availableBytes(accounts)
	if stats.Content, err = s.poolContent(r); err != nil {
		log.Printf("read the pool's content: %v", err) // the capacity still helps
	}
	writeJSON(w, http.StatusOK, stats)
}

func (s *Server) poolContent(r *http.Request) (*poolContent, error) {
	content, err := s.content.get(r.Context(), s.store)
	if err != nil {
		return nil, err
	}
	c := &poolContent{Content: content}
	// Not kept: a file that was just deleted shouldn't be listed.
	if effectiveHas(r, store.PrivFilesAll) {
		if c.Largest, err = s.store.LargestFiles(r.Context()); err != nil {
			return nil, err
		}
	}
	return c, nil
}
