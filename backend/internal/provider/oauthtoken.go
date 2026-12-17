package provider

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"time"

	"golang.org/x/oauth2"
)

// Credential keys used to persist an OAuth token alongside an account's other
// credentials. refresh_token is the long-lived secret; access_token and
// token_expiry cache the short-lived token so it is reused until it expires
// instead of being refreshed on every operation.
const (
	CredRefreshToken = "refresh_token"
	CredAccessToken  = "access_token"
	CredTokenExpiry  = "token_expiry"
)

// tokenRefreshMargin is how much remaining lifetime an access token needs to be
// reused. Anything closer to expiry is refreshed up front, so a token never
// expires mid-operation (when a refresh could not be persisted).
const tokenRefreshMargin = 5 * time.Minute

// ErrReauthRequired wraps a refresh failure that the user can only fix by
// reconnecting the account (e.g. the refresh token was revoked or expired).
var ErrReauthRequired = errors.New("provider authorization expired; reconnect the account")

// TokenRefresher is implemented by providers whose OAuth refresh tokens rotate
// (each refresh returns a new refresh token and may invalidate the old one).
// The pool calls FreshCredentials before using an account, under a
// per-account lock, and persists the result when changed is true. Without this,
// a rotated token is lost and the account eventually stops working.
type TokenRefresher interface {
	FreshCredentials(ctx context.Context, creds map[string]string) (fresh map[string]string, changed bool, err error)
}

// TokenFromCreds rebuilds the OAuth token stored in creds.
func TokenFromCreds(creds map[string]string) *oauth2.Token {
	tok := &oauth2.Token{
		RefreshToken: creds[CredRefreshToken],
		AccessToken:  creds[CredAccessToken],
		TokenType:    "Bearer",
	}
	if s := creds[CredTokenExpiry]; s != "" {
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			tok.Expiry = t
		}
	}
	return tok
}

// CredsWithToken returns a copy of creds with tok's fields stored. A token
// without a refresh token keeps the existing one (providers that don't rotate
// omit it from refresh responses).
func CredsWithToken(creds map[string]string, tok *oauth2.Token) map[string]string {
	out := make(map[string]string, len(creds)+3)
	maps.Copy(out, creds)
	if tok.RefreshToken != "" {
		out[CredRefreshToken] = tok.RefreshToken
	}
	out[CredAccessToken] = tok.AccessToken
	if tok.Expiry.IsZero() {
		delete(out, CredTokenExpiry)
	} else {
		out[CredTokenExpiry] = tok.Expiry.UTC().Format(time.RFC3339)
	}
	return out
}

// usableToken reports whether the cached access token can be used as-is.
func usableToken(tok *oauth2.Token, now time.Time) bool {
	return tok.AccessToken != "" && !tok.Expiry.IsZero() && tok.Expiry.After(now.Add(tokenRefreshMargin))
}

// RefreshIfNeeded returns creds holding an access token valid for at least
// tokenRefreshMargin, refreshing through cfg when the cached one is missing or
// close to expiry. changed is true when creds were updated and must be saved —
// for rotating providers the old refresh token may already be invalid.
func RefreshIfNeeded(ctx context.Context, cfg *oauth2.Config, creds map[string]string) (map[string]string, bool, error) {
	tok := TokenFromCreds(creds)
	if usableToken(tok, time.Now()) {
		return creds, false, nil
	}
	if tok.RefreshToken == "" {
		return nil, false, fmt.Errorf("%w: no refresh token stored", ErrReauthRequired)
	}
	// A token source seeded with only the refresh token always refreshes.
	fresh, err := cfg.TokenSource(ctx, &oauth2.Token{RefreshToken: tok.RefreshToken}).Token()
	if err != nil {
		var re *oauth2.RetrieveError
		if errors.As(err, &re) && re.Response != nil &&
			(re.Response.StatusCode == http.StatusBadRequest || re.Response.StatusCode == http.StatusUnauthorized) {
			// invalid_grant and friends: the token is dead, not a network blip.
			return nil, false, fmt.Errorf("%w (%s)", ErrReauthRequired, re.ErrorCode)
		}
		return nil, false, fmt.Errorf("refresh access token: %w", err)
	}
	return CredsWithToken(creds, fresh), true, nil
}

// StaticClient returns an HTTP client that sends the stored access token and
// never refreshes it. Rotating providers must use this after RefreshIfNeeded:
// an implicit refresh inside the transport would rotate the refresh token with
// nowhere to save the new one. With no access token stored, requests fail
// with 401 rather than silently consuming the refresh token.
func StaticClient(ctx context.Context, creds map[string]string) *http.Client {
	return oauth2.NewClient(ctx, oauth2.StaticTokenSource(TokenFromCreds(creds)))
}
