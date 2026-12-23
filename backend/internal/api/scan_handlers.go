package api

import (
	"context"
	"errors"
	"log"
	"net/http"

	"github.com/unidisk/unidisk/internal/discovery"
	"github.com/unidisk/unidisk/internal/store"
)

// handleStartScan queues a discovery scan of an account
// (POST /api/accounts/{id}/scan). It answers 202 with the new scan, or 200
// with the scan already in progress, so repeating the request is safe.
func (s *Server) handleStartScan(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	uid := userID(r)
	sc, err := s.scanner.Start(r.Context(), id, &uid)
	switch {
	case errors.Is(err, store.ErrScanActive):
		writeJSON(w, http.StatusOK, sc)
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "account not found")
	case errors.Is(err, discovery.ErrNotSupported), errors.Is(err, discovery.ErrNeedsReconnect):
		writeError(w, http.StatusConflict, err.Error())
	case err != nil:
		log.Printf("start scan of account %d: %v", id, err)
		writeError(w, http.StatusInternalServerError, "could not start the scan")
	default:
		writeJSON(w, http.StatusAccepted, sc)
	}
}

// handleStopScan ends the scan in progress (DELETE /api/accounts/{id}/scan) and
// answers with it. What it indexed so far stays; nothing is removed.
func (s *Server) handleStopScan(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	sc, err := s.scanner.Stop(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, http.StatusNotFound, "no scan is in progress for this account")
		return
	}
	if err != nil {
		log.Printf("stop scan of account %d: %v", id, err)
		writeError(w, http.StatusInternalServerError, "could not stop the scan")
		return
	}
	writeJSON(w, http.StatusOK, sc)
}

// handleListScans returns the latest scan of every account (GET /api/scans),
// which is what the dashboard needs to show status and progress.
func (s *Server) handleListScans(w http.ResponseWriter, r *http.Request) {
	scans, err := s.store.LatestScans(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not list scans")
		return
	}
	writeJSON(w, http.StatusOK, scans)
}

// scanNewAccount starts the first discovery scan of a just-connected
// account. It is best-effort: connecting must not fail because indexing
// could not start, and the user can always start a scan by hand.
func (s *Server) scanNewAccount(ctx context.Context, accountID, requestedBy int64) {
	if _, err := s.scanner.Start(ctx, accountID, &requestedBy); err != nil &&
		!errors.Is(err, discovery.ErrNotSupported) && !errors.Is(err, store.ErrScanActive) {
		log.Printf("could not start the first scan of account %d: %v", accountID, err)
	}
}
