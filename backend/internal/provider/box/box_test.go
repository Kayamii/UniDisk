package box

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"golang.org/x/oauth2"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func respond(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

// fakeBox emulates Box's single-use refresh tokens: each refresh token works
// exactly once and is replaced by a new one.
type fakeBox struct {
	mu        sync.Mutex
	validRT   string
	accessTok string
	n         int
	refreshes int
	apiAuth   []string
}

func (f *fakeBox) transport() http.RoundTripper {
	return roundTripFunc(func(r *http.Request) (*http.Response, error) {
		f.mu.Lock()
		defer f.mu.Unlock()
		if r.URL.Path == "/oauth2/token" {
			_ = r.ParseForm()
			if r.PostForm.Get("refresh_token") != f.validRT {
				return respond(http.StatusBadRequest, `{"error":"invalid_grant"}`), nil
			}
			f.n++
			f.refreshes++
			f.validRT = fmt.Sprintf("rt%d", f.n+1)
			f.accessTok = fmt.Sprintf("at%d", f.n)
			return respond(http.StatusOK, fmt.Sprintf(
				`{"access_token":%q,"refresh_token":%q,"token_type":"bearer","expires_in":3600}`,
				f.accessTok, f.validRT)), nil
		}
		f.apiAuth = append(f.apiAuth, r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer "+f.accessTok {
			return respond(http.StatusUnauthorized, `{}`), nil
		}
		return respond(http.StatusOK, `{"login":"me@example.com","space_amount":100,"space_used":10}`), nil
	})
}

func TestRotatedRefreshTokenIsReturnedAndReused(t *testing.T) {
	fb := &fakeBox{validRT: "rt1", accessTok: "not-yet-issued"}
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: fb.transport()})
	p := New("client", "secret")

	// Verify (account creation) refreshes once and must hand back the rotated
	// token for the caller to persist.
	res, creds, err := p.Verify(ctx, map[string]string{"refresh_token": "rt1"})
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if res.DisplayName != "me@example.com" {
		t.Fatalf("display name = %q", res.DisplayName)
	}
	if creds["refresh_token"] != "rt2" {
		t.Fatalf("Verify returned refresh_token %q; the rotated rt2 was lost", creds["refresh_token"])
	}

	// Later operations reuse the cached access token: no further refresh, so
	// nothing to lose.
	fresh, changed, err := p.FreshCredentials(ctx, creds)
	if err != nil || changed {
		t.Fatalf("FreshCredentials with a valid token: changed=%v err=%v", changed, err)
	}
	if _, err := p.Usage(ctx, fresh); err != nil {
		t.Fatalf("Usage: %v", err)
	}
	if fb.refreshes != 1 {
		t.Fatalf("refreshes = %d, want 1", fb.refreshes)
	}

	// The ORIGINAL token is spent — which is exactly why it must not be the
	// one we keep.
	if _, _, err := p.FreshCredentials(ctx, map[string]string{"refresh_token": "rt1"}); err == nil {
		t.Fatal("spent refresh token unexpectedly worked")
	}
}

// Operations must never refresh implicitly (the rotated token would be lost).
func TestOperationsDoNotRefreshImplicitly(t *testing.T) {
	fb := &fakeBox{validRT: "rt1", accessTok: "not-yet-issued"}
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: fb.transport()})
	p := New("client", "secret")

	// Only a refresh token, no access token: the call must fail rather than
	// quietly spend rt1.
	if _, err := p.Usage(ctx, map[string]string{"refresh_token": "rt1"}); err == nil {
		t.Fatal("Usage succeeded without an access token")
	}
	if fb.refreshes != 0 {
		t.Fatalf("operation refreshed implicitly (%d refreshes)", fb.refreshes)
	}
}

func TestExchangeCodeKeepsAccessToken(t *testing.T) {
	rt := roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return respond(http.StatusOK,
			`{"access_token":"at1","refresh_token":"rt1","token_type":"bearer","expires_in":3600}`), nil
	})
	ctx := context.WithValue(context.Background(), oauth2.HTTPClient, &http.Client{Transport: rt})
	creds, err := New("client", "secret").ExchangeCode(ctx, "http://localhost/cb", "code")
	if err != nil {
		t.Fatal(err)
	}
	if creds["refresh_token"] != "rt1" || creds["access_token"] != "at1" || creds["token_expiry"] == "" {
		t.Fatalf("ExchangeCode creds = %v", creds)
	}
}
