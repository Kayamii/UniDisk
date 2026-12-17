package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/unidisk/unidisk/internal/auth"
	"github.com/unidisk/unidisk/internal/crypto"
	"github.com/unidisk/unidisk/internal/discovery"
	"github.com/unidisk/unidisk/internal/pool"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// fakeOAuth is an OAuth provider whose "login" (the account identity
// returned by Verify) is controlled by the test.
type fakeOAuth struct{ login string }

func (f *fakeOAuth) Name() string                                 { return "fake" }
func (f *fakeOAuth) Title() string                                { return "Fake" }
func (f *fakeOAuth) CredentialSchema() []provider.CredentialField { return nil }
func (f *fakeOAuth) SupportsOAuth() bool                          { return true }
func (f *fakeOAuth) AuthCodeURL(_, state string) string {
	return "https://fake.example/authorize?state=" + url.QueryEscape(state)
}
func (f *fakeOAuth) ExchangeCode(_ context.Context, _, code string) (map[string]string, error) {
	return map[string]string{"refresh_token": "new-" + code}, nil
}
func (f *fakeOAuth) Verify(_ context.Context, creds map[string]string) (provider.VerifyResult, map[string]string, error) {
	return provider.VerifyResult{DisplayName: f.login, Usage: provider.Usage{QuotaBytes: 1000, UsedBytes: 10}}, creds, nil
}
func (f *fakeOAuth) Usage(context.Context, map[string]string) (provider.Usage, error) {
	return provider.Usage{}, nil
}
func (f *fakeOAuth) Upload(context.Context, map[string]string, string, int64, io.Reader) (string, error) {
	return "", nil
}
func (f *fakeOAuth) Download(context.Context, map[string]string, string) (io.ReadCloser, error) {
	return nil, nil
}
func (f *fakeOAuth) Delete(context.Context, map[string]string, string) error { return nil }

type oauthEnv struct {
	*testEnv
	fake    *fakeOAuth
	box     *crypto.Box
	account *store.Account
}

// newOAuthEnv builds a server with the fake provider and one existing,
// broken account for login "me@example.com".
func newOAuthEnv(t *testing.T) *oauthEnv {
	t.Helper()
	base := newTestEnv(t) // skips without sqlite
	fake := &fakeOAuth{login: "me@example.com"}
	box, err := crypto.New("test-encryption-key")
	if err != nil {
		t.Fatal(err)
	}
	reg := provider.NewRegistry(fake)
	ps := pool.NewService(base.store, reg, box)
	srv := NewServer(base.store, auth.NewService(base.store, base.tokens), base.tokens, reg,
		ps, discovery.New(base.store, ps, reg), box, "")
	base.handler = srv.Handler(nil)

	enc, _ := box.Encrypt(`{"refresh_token":"dead"}`)
	acct, err := base.store.CreateAccount(context.Background(), &store.Account{
		UserID: base.adminID, Provider: "fake", DisplayName: "me@example.com",
		CredentialsJSON: enc, Status: "error", Priority: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &oauthEnv{testEnv: base, fake: fake, box: box, account: acct}
}

// startAndCallback runs the full browser round trip and returns the redirect
// location the callback sent the browser to.
func (e *oauthEnv) startAndCallback(startQuery string) string {
	e.t.Helper()
	rec := e.do(http.MethodGet, "/api/oauth/fake/start"+startQuery, nil, nil)
	if rec.Code != http.StatusOK {
		e.t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	var out struct{ URL string }
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		e.t.Fatal(err)
	}
	u, _ := url.Parse(out.URL)
	cb := httptest.NewRequest(http.MethodGet,
		"/api/oauth/fake/callback?code=abc&state="+url.QueryEscape(u.Query().Get("state")), nil)
	cbRec := httptest.NewRecorder()
	e.handler.ServeHTTP(cbRec, cb)
	if cbRec.Code != http.StatusFound {
		e.t.Fatalf("callback: %d %s", cbRec.Code, cbRec.Body)
	}
	return cbRec.Header().Get("Location")
}

func (e *oauthEnv) accounts() []*store.Account {
	e.t.Helper()
	list, err := e.store.ListAccounts(context.Background())
	if err != nil {
		e.t.Fatal(err)
	}
	return list
}

func TestReconnectUpdatesExistingAccount(t *testing.T) {
	e := newOAuthEnv(t)
	loc := e.startAndCallback("?account=" + itoa(e.account.ID))
	if loc != "/providers?reconnected=fake" {
		t.Fatalf("redirect = %q", loc)
	}
	list := e.accounts()
	if len(list) != 1 {
		t.Fatalf("reconnect created a new account: %d accounts", len(list))
	}
	got := list[0]
	if got.ID != e.account.ID || got.Status != "active" || got.QuotaBytes != 1000 {
		t.Fatalf("account not repaired: %+v", got)
	}
	plain, err := e.box.Decrypt(got.CredentialsJSON)
	if err != nil || plain != `{"refresh_token":"new-abc"}` {
		t.Fatalf("credentials = %q, %v", plain, err)
	}
}

// Authorizing a different login must not hijack the account: its files
// would point at objects that don't exist there.
func TestReconnectRejectsDifferentLogin(t *testing.T) {
	e := newOAuthEnv(t)
	e.fake.login = "someone-else@example.com"
	if loc := e.startAndCallback("?account=" + itoa(e.account.ID)); loc != "/providers?error=different_account" {
		t.Fatalf("redirect = %q", loc)
	}
	got := e.accounts()[0]
	if got.Status != "error" || got.CredentialsJSON != e.account.CredentialsJSON {
		t.Fatalf("account was modified: %+v", got)
	}
}

func TestConnectWithoutAccountStillCreatesOne(t *testing.T) {
	e := newOAuthEnv(t)
	if loc := e.startAndCallback(""); loc != "/providers?connected=fake" {
		t.Fatalf("redirect = %q", loc)
	}
	if n := len(e.accounts()); n != 2 {
		t.Fatalf("accounts = %d, want 2", n)
	}
}

func TestReconnectStartValidatesAccount(t *testing.T) {
	e := newOAuthEnv(t)
	if rec := e.do(http.MethodGet, "/api/oauth/fake/start?account=9999", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown account: %d", rec.Code)
	}
	if rec := e.do(http.MethodGet, "/api/oauth/fake/start?account=abc", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("bad id: %d", rec.Code)
	}
	enc, _ := e.box.Encrypt(`{}`)
	other, err := e.store.CreateAccount(context.Background(), &store.Account{
		UserID: e.adminID, Provider: "s3", DisplayName: "bucket", CredentialsJSON: enc, Status: "active", Priority: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rec := e.do(http.MethodGet, "/api/oauth/fake/start?account="+itoa(other.ID), nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("provider mismatch: %d", rec.Code)
	}
}
