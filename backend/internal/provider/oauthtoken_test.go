package provider

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/oauth2"
)

// tokenServer fakes an OAuth token endpoint that returns status and body,
// counting how many refreshes it served.
func tokenServer(t *testing.T, status int, body string) (*oauth2.Config, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		if got := r.PostForm.Get("grant_type"); got != "refresh_token" {
			t.Errorf("grant_type = %q, want refresh_token", got)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	cfg := &oauth2.Config{
		ClientID: "id", ClientSecret: "secret",
		Endpoint: oauth2.Endpoint{TokenURL: srv.URL, AuthStyle: oauth2.AuthStyleInParams},
	}
	return cfg, &calls
}

func TestRefreshIfNeededReusesValidToken(t *testing.T) {
	cfg, calls := tokenServer(t, http.StatusOK, `{}`)
	creds := map[string]string{
		CredRefreshToken: "rt1",
		CredAccessToken:  "at1",
		CredTokenExpiry:  time.Now().Add(time.Hour).UTC().Format(time.RFC3339),
	}
	got, changed, err := RefreshIfNeeded(context.Background(), cfg, creds)
	if err != nil {
		t.Fatal(err)
	}
	if changed || calls.Load() != 0 {
		t.Fatalf("refreshed a valid token (changed=%v, calls=%d)", changed, calls.Load())
	}
	if got[CredAccessToken] != "at1" {
		t.Fatalf("access token = %q, want at1", got[CredAccessToken])
	}
}

func TestRefreshIfNeededRotatesAndKeepsOtherCreds(t *testing.T) {
	cfg, calls := tokenServer(t, http.StatusOK,
		`{"access_token":"at2","refresh_token":"rt2","token_type":"Bearer","expires_in":3600}`)
	for name, creds := range map[string]map[string]string{
		"only refresh token": {CredRefreshToken: "rt1", "client_id": "keep-me"},
		"expired access":     {CredRefreshToken: "rt1", "client_id": "keep-me", CredAccessToken: "old", CredTokenExpiry: time.Now().Add(-time.Minute).Format(time.RFC3339)},
		"expiring soon":      {CredRefreshToken: "rt1", "client_id": "keep-me", CredAccessToken: "old", CredTokenExpiry: time.Now().Add(time.Minute).Format(time.RFC3339)},
	} {
		t.Run(name, func(t *testing.T) {
			before := calls.Load()
			got, changed, err := RefreshIfNeeded(context.Background(), cfg, creds)
			if err != nil {
				t.Fatal(err)
			}
			if !changed || calls.Load() != before+1 {
				t.Fatalf("expected exactly one refresh (changed=%v, calls=%d)", changed, calls.Load()-before)
			}
			if got[CredRefreshToken] != "rt2" || got[CredAccessToken] != "at2" {
				t.Fatalf("rotated token not stored: %v", got)
			}
			if got["client_id"] != "keep-me" {
				t.Fatalf("other credentials lost: %v", got)
			}
			exp, err := time.Parse(time.RFC3339, got[CredTokenExpiry])
			if err != nil || time.Until(exp) < 50*time.Minute {
				t.Fatalf("expiry not stored correctly: %q", got[CredTokenExpiry])
			}
			if creds[CredRefreshToken] != "rt1" {
				t.Fatal("input credentials were mutated")
			}
		})
	}
}

// Providers that don't rotate omit refresh_token from the response; the
// existing one must be kept.
func TestRefreshIfNeededKeepsRefreshTokenWhenNotRotated(t *testing.T) {
	cfg, _ := tokenServer(t, http.StatusOK, `{"access_token":"at2","token_type":"Bearer","expires_in":3600}`)
	got, _, err := RefreshIfNeeded(context.Background(), cfg, map[string]string{CredRefreshToken: "rt1"})
	if err != nil {
		t.Fatal(err)
	}
	if got[CredRefreshToken] != "rt1" {
		t.Fatalf("refresh token = %q, want rt1", got[CredRefreshToken])
	}
}

func TestRefreshIfNeededClassifiesFailures(t *testing.T) {
	ctx := context.Background()
	creds := map[string]string{CredRefreshToken: "rt1"}

	cfg, _ := tokenServer(t, http.StatusBadRequest, `{"error":"invalid_grant"}`)
	if _, _, err := RefreshIfNeeded(ctx, cfg, creds); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("invalid_grant: got %v, want ErrReauthRequired", err)
	}

	cfg, _ = tokenServer(t, http.StatusServiceUnavailable, `{"error":"temporarily_unavailable"}`)
	_, _, err := RefreshIfNeeded(ctx, cfg, creds)
	if err == nil || errors.Is(err, ErrReauthRequired) {
		t.Fatalf("503: got %v, want a transient (non-reauth) error", err)
	}

	if _, _, err := RefreshIfNeeded(ctx, cfg, map[string]string{}); !errors.Is(err, ErrReauthRequired) {
		t.Fatalf("no refresh token: got %v, want ErrReauthRequired", err)
	}
}

// StaticClient must never call the token endpoint, even with an expired token.
func TestStaticClientNeverRefreshes(t *testing.T) {
	_, calls := tokenServer(t, http.StatusOK, `{}`)
	var gotAuth string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
	}))
	defer api.Close()

	creds := map[string]string{
		CredRefreshToken: "rt1",
		CredAccessToken:  "at1",
		CredTokenExpiry:  time.Now().Add(-time.Hour).Format(time.RFC3339),
	}
	resp, err := StaticClient(context.Background(), creds).Get(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if calls.Load() != 0 {
		t.Fatal("StaticClient called the token endpoint")
	}
	if gotAuth != "Bearer at1" {
		t.Fatalf("Authorization = %q, want Bearer at1", gotAuth)
	}
}
