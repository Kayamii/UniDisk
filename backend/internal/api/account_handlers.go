package api

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"

	"github.com/unidisk/unidisk/internal/discovery"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// handleListProviders returns the credential-free provider descriptors used to
// build the "add provider" picker and dynamic form in the dashboard.
func (s *Server) handleListProviders(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.registry.Descriptors())
}

// accountRef is all that users who don't manage the pool learn about an
// account: enough to say which provider an indexed item is in.
type accountRef struct {
	ID       int64  `json:"id"`
	Provider string `json:"provider"`
}

// handleListAccounts lists the connected accounts. Names (often someone's
// email address), status and capacity are only for those who may see the pool.
func (s *Server) handleListAccounts(w http.ResponseWriter, r *http.Request) {
	accounts, err := s.store.ListAccounts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list accounts")
		return
	}
	if !seesPool(r) {
		refs := make([]accountRef, len(accounts))
		for i, a := range accounts {
			refs[i] = accountRef{ID: a.ID, Provider: a.Provider}
		}
		writeJSON(w, http.StatusOK, refs)
		return
	}
	s.countFileUsage(r.Context(), accounts)
	scans, err := s.store.LatestScans(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list accounts")
		return
	}
	latest := make(map[int64]*store.Scan, len(scans))
	for _, sc := range scans {
		latest[sc.AccountID] = sc
	}
	waiting, err := s.store.WaitingByAccount(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list accounts")
		return
	}
	views := make([]accountView, len(accounts))
	for i, a := range accounts {
		views[i].Account = a
		views[i].WaitingFiles = waiting[a.ID]
		if at, ok := discovery.NextSync(a, latest[a.ID]); ok {
			views[i].NextSyncAt = &at
		}
	}
	writeJSON(w, http.StatusOK, views)
}

// accountView is an account as its managers see it.
type accountView struct {
	*store.Account
	// NextSyncAt is when it's scanned again by itself, if it is.
	NextSyncAt *time.Time `json:"next_sync_at,omitempty"`
	// WaitingFiles is how many files sent for upload requests wait there for
	// review. Disconnecting the account loses them.
	WaitingFiles int64 `json:"waiting_files,omitempty"`
}

// Limits of sync_interval_minutes: an hour, so that scans don't use up a
// provider's request quota, to 30 days.
const (
	minSyncMinutes = 60
	maxSyncMinutes = 30 * 24 * 60
)

// handleUpdateAccount changes how often an account is scanned again
// (PUT /api/accounts/{id}); 0 turns it off.
func (s *Server) handleUpdateAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var body struct {
		SyncIntervalMinutes *int `json:"sync_interval_minutes"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	minutes := body.SyncIntervalMinutes
	if minutes == nil || *minutes != 0 && (*minutes < minSyncMinutes || *minutes > maxSyncMinutes) {
		writeError(w, http.StatusBadRequest,
			fmt.Sprintf("sync_interval_minutes must be 0 (off) or %d to %d", minSyncMinutes, maxSyncMinutes))
		return
	}
	if *minutes == 0 {
		minutes = nil
	}
	err := s.store.SetSyncInterval(r.Context(), id, minutes)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "account not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save the interval")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type addAccountBody struct {
	Provider    string            `json:"provider"`
	DisplayName string            `json:"display_name"`
	Credentials map[string]string `json:"credentials"`
}

// handleAddAccount verifies the submitted credentials with a live provider
// call and, only on success, persists the account into the pool. This is the
// "choose provider → enter credentials → confirm & verify → added" flow.
func (s *Server) handleAddAccount(w http.ResponseWriter, r *http.Request) {
	var body addAccountBody
	if !decodeJSON(w, r, &body) {
		return
	}
	p, err := s.registry.Get(body.Provider)
	if err != nil {
		writeError(w, http.StatusBadRequest, "unknown provider")
		return
	}

	// Verify against the live provider before storing anything.
	result, creds, err := p.Verify(r.Context(), body.Credentials)
	if err != nil {
		writeError(w, http.StatusBadRequest, "verification failed: "+err.Error())
		return
	}

	credsJSON, err := provider.EncodeCreds(creds)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not store credentials")
		return
	}
	credsJSON, err = s.crypto.Encrypt(credsJSON)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not encrypt credentials")
		return
	}

	name := body.DisplayName
	if name == "" {
		name = result.DisplayName
	}
	account, err := s.store.CreateAccount(r.Context(), &store.Account{
		UserID:          userID(r),
		Provider:        body.Provider,
		DisplayName:     name,
		CredentialsJSON: credsJSON,
		Status:          "active",
		QuotaBytes:      result.Usage.QuotaBytes,
		UsedBytes:       result.Usage.UsedBytes,
		Priority:        100,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not save account")
		return
	}
	s.scanNewAccount(r.Context(), account.ID, userID(r))
	writeJSON(w, http.StatusCreated, account)
}

func (s *Server) handleDeleteAccount(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	// Stop indexing first; the account's discovered index is removed with it.
	s.scanner.Cancel(id)
	s.pool.AbortUploadsTo(r.Context(), id)
	// Finished also if the client stops waiting: a large index takes a while.
	err := s.store.DeleteAccount(context.WithoutCancel(r.Context()), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "account not found")
		return
	}
	if err != nil {
		// The account stays; pick its interrupted scan back up.
		if rerr := s.scanner.Resume(context.WithoutCancel(r.Context())); rerr != nil {
			log.Printf("resume scans after failed account delete: %v", rerr)
		}
		writeError(w, http.StatusInternalServerError, "could not delete account")
		return
	}
	s.content.clear()
	w.WriteHeader(http.StatusNoContent)
}
