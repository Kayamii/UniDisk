package api

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// redirectURI builds the provider callback URL from the request's base URL
// (honoring UNIDISK_PUBLIC_URL / proxy headers / the host that was hit). It
// must exactly match a redirect URI registered on the OAuth client, so when
// using OAuth the operator should register the URL they actually access at.
func (s *Server) redirectURI(r *http.Request, providerName string) string {
	return fmt.Sprintf("%s/api/oauth/%s/callback", s.baseURL(r), providerName)
}

// oauthProvider resolves a provider and asserts it supports OAuth.
func (s *Server) oauthProvider(name string) (provider.OAuthProvider, bool) {
	p, err := s.registry.Get(name)
	if err != nil {
		return nil, false
	}
	op, ok := p.(provider.OAuthProvider)
	if !ok || !op.SupportsOAuth() {
		return nil, false
	}
	return op, true
}

// handleOAuthStart returns the provider consent URL for the authenticated
// user to visit. The frontend opens it; the user authorizes; Google redirects
// to handleOAuthCallback. State carries the signed user identity.
func (s *Server) handleOAuthStart(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("provider")
	op, ok := s.oauthProvider(name)
	if !ok {
		writeError(w, http.StatusBadRequest, "provider does not support OAuth on this instance")
		return
	}
	// ?account=<id> re-authorizes an existing account (e.g. after its refresh
	// token expired) instead of adding a new one, so files stored on it keep
	// their link to it.
	var accountID int64
	if raw := r.URL.Query().Get("account"); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid account id")
			return
		}
		acct, err := s.store.AccountByID(r.Context(), id)
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "account not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "could not load account")
			return
		}
		if acct.Provider != name {
			writeError(w, http.StatusBadRequest, "account belongs to a different provider")
			return
		}
		accountID = id
	}
	state, err := s.tokens.IssueState(userID(r), accountID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not start OAuth")
		return
	}
	url := op.AuthCodeURL(s.redirectURI(r, name), state)
	writeJSON(w, http.StatusOK, map[string]string{"url": url})
}

// handleOAuthCallback is the provider redirect target. It is unauthenticated
// (it's a top-level browser navigation from Google), so the user identity comes
// from the signed state. It exchanges the code, verifies, saves the account,
// then redirects the browser back to the dashboard.
func (s *Server) handleOAuthCallback(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("provider")

	// Surface a provider-side denial cleanly.
	if e := r.URL.Query().Get("error"); e != "" {
		s.redirectToDashboard(w, r, "error", e)
		return
	}

	op, ok := s.oauthProvider(name)
	if !ok {
		s.redirectToDashboard(w, r, "error", "unsupported_provider")
		return
	}

	uid, reconnectID, err := s.tokens.ValidateState(r.URL.Query().Get("state"))
	if err != nil {
		s.redirectToDashboard(w, r, "error", "invalid_state")
		return
	}
	code := r.URL.Query().Get("code")
	if code == "" {
		s.redirectToDashboard(w, r, "error", "missing_code")
		return
	}

	creds, err := op.ExchangeCode(r.Context(), s.redirectURI(r, name), code)
	if err != nil {
		s.redirectToDashboard(w, r, "error", "exchange_failed")
		return
	}

	result, creds, err := op.Verify(r.Context(), creds)
	if err != nil {
		s.redirectToDashboard(w, r, "error", "verify_failed")
		return
	}

	credsJSON, err := provider.EncodeCreds(creds)
	if err != nil {
		s.redirectToDashboard(w, r, "error", "store_failed")
		return
	}
	credsJSON, err = s.crypto.Encrypt(credsJSON)
	if err != nil {
		s.redirectToDashboard(w, r, "error", "store_failed")
		return
	}

	if reconnectID != 0 {
		s.finishReconnect(w, r, name, reconnectID, result, credsJSON)
		return
	}

	account, err := s.store.CreateAccount(r.Context(), &store.Account{
		UserID:          uid,
		Provider:        name,
		DisplayName:     result.DisplayName,
		CredentialsJSON: credsJSON,
		Status:          "active",
		QuotaBytes:      result.Usage.QuotaBytes,
		UsedBytes:       result.Usage.UsedBytes,
		Priority:        100,
	})
	if err != nil {
		s.redirectToDashboard(w, r, "error", "save_failed")
		return
	}
	s.scanNewAccount(r.Context(), account.ID, uid)

	s.redirectToDashboard(w, r, "connected", name)
}

// finishReconnect stores fresh credentials on an existing account. The user
// must authorize the SAME provider login the account was created with:
// otherwise the files recorded against it would point at objects that don't
// exist in the newly connected account.
func (s *Server) finishReconnect(w http.ResponseWriter, r *http.Request, providerName string, accountID int64, result provider.VerifyResult, encryptedCreds string) {
	acct, err := s.store.AccountByID(r.Context(), accountID)
	if err != nil || acct.Provider != providerName {
		s.redirectToDashboard(w, r, "error", "account_not_found")
		return
	}
	if !strings.EqualFold(strings.TrimSpace(acct.DisplayName), strings.TrimSpace(result.DisplayName)) {
		s.redirectToDashboard(w, r, "error", "different_account")
		return
	}
	if err := s.store.UpdateAccountCredentials(r.Context(), accountID, encryptedCreds); err != nil {
		s.redirectToDashboard(w, r, "error", "save_failed")
		return
	}
	// Also marks the account active again.
	if err := s.store.UpdateAccountUsage(r.Context(), accountID, result.Usage.QuotaBytes, result.Usage.UsedBytes); err != nil {
		s.redirectToDashboard(w, r, "error", "save_failed")
		return
	}
	s.redirectToDashboard(w, r, "reconnected", providerName)
}

// redirectToDashboard sends the browser back to the providers page with a
// status query param the SPA can read to show a toast/message. The value is
// URL-encoded so a provider-supplied error string can't break or inject into
// the redirect URL.
func (s *Server) redirectToDashboard(w http.ResponseWriter, r *http.Request, key, value string) {
	q := url.Values{key: {value}}
	http.Redirect(w, r, "/providers?"+q.Encode(), http.StatusFound)
}
