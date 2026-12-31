package api

import (
	"log"
	"net/http"

	"github.com/unidisk/unidisk/internal/store"
)

const integrityList = 200 // problems listed

// handleIntegrity says how far the checks of what's stored are, and which files
// have a problem. Their names are for those who can see all files.
func (s *Server) handleIntegrity(w http.ResponseWriter, r *http.Request) {
	state, err := s.store.Integrity(r.Context(), integrityList)
	checking, unreachable := false, []int64(nil)
	if err == nil {
		checking, unreachable, err = s.pool.CheckingAgain(r.Context())
	}
	if err != nil {
		log.Printf("integrity: %v", err)
		writeError(w, http.StatusInternalServerError, "could not load the results of the checks")
		return
	}
	if !effectiveHas(r, store.PrivFilesAll) {
		state.Problems = []store.Problem{}
	}
	writeJSON(w, http.StatusOK, struct {
		*store.Integrity
		Checking bool `json:"checking"`
		// Accounts that the last "check again" couldn't reach.
		Unreachable []int64 `json:"unreachable"`
	}{state, checking, append([]int64{}, unreachable...)})
}

// handleCheckAgain has the files with a problem checked again soon.
func (s *Server) handleCheckAgain(w http.ResponseWriter, r *http.Request) {
	if err := s.pool.CheckAgain(r.Context()); err != nil {
		log.Printf("integrity: %v", err)
		writeError(w, http.StatusInternalServerError, "could not start the check")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}
