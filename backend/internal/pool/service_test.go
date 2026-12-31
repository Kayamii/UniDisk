package pool

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/unidisk/unidisk/internal/crypto"
	"github.com/unidisk/unidisk/internal/provider"
	"github.com/unidisk/unidisk/internal/store"
)

// rotatingProvider emulates a provider whose refresh tokens are single-use
// (like Box): refreshing with anything but the current token fails.
type rotatingProvider struct {
	mu        sync.Mutex
	validRT   string
	n         int
	refreshes int
	dead      bool // every refresh fails with ErrReauthRequired
}

func (p *rotatingProvider) Name() string                                 { return "rotating" }
func (p *rotatingProvider) Title() string                                { return "Rotating" }
func (p *rotatingProvider) CredentialSchema() []provider.CredentialField { return nil }
func (p *rotatingProvider) Verify(context.Context, map[string]string) (provider.VerifyResult, map[string]string, error) {
	return provider.VerifyResult{}, nil, nil
}
func (p *rotatingProvider) Usage(context.Context, map[string]string) (provider.Usage, error) {
	return provider.Usage{}, nil
}
func (p *rotatingProvider) Upload(context.Context, map[string]string, string, int64, io.Reader) (string, error) {
	return "", nil
}
func (p *rotatingProvider) Download(context.Context, map[string]string, string) (io.ReadCloser, error) {
	return nil, nil
}
func (p *rotatingProvider) Delete(context.Context, map[string]string, string) error { return nil }

func (p *rotatingProvider) FreshCredentials(_ context.Context, creds map[string]string) (map[string]string, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.dead {
		return nil, false, fmt.Errorf("%w (invalid_grant)", provider.ErrReauthRequired)
	}
	if creds[provider.CredAccessToken] != "" {
		return creds, false, nil // still valid in this fake
	}
	if creds[provider.CredRefreshToken] != p.validRT {
		return nil, false, fmt.Errorf("%w (refresh token already used)", provider.ErrReauthRequired)
	}
	p.n++
	p.refreshes++
	p.validRT = fmt.Sprintf("rt%d", p.n+1)
	out := map[string]string{
		provider.CredRefreshToken: p.validRT,
		provider.CredAccessToken:  fmt.Sprintf("at%d", p.n),
	}
	return out, true, nil
}

type fixture struct {
	svc     *Service
	store   *store.Store
	box     *crypto.Box
	prov    *rotatingProvider
	account *store.Account
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "unidisk.db"))
	if err != nil {
		if strings.Contains(err.Error(), "CGO_ENABLED=0") && os.Getenv("UNIDISK_REQUIRE_SQLITE") == "" {
			t.Skip("sqlite3 driver unavailable (built without cgo)")
		}
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		if err := st.CheckObjects(context.Background()); err != nil {
			t.Errorf("at the end: %v", err)
		}
		_ = st.Close()
	})
	ctx := context.Background()
	if err := st.SeedRoles(ctx); err != nil {
		t.Fatal(err)
	}
	admin, err := st.RoleByName(ctx, "Admin")
	if err != nil {
		t.Fatal(err)
	}
	user, err := st.CreateUser(ctx, "a@test.local", "x", admin.ID, false)
	if err != nil {
		t.Fatal(err)
	}

	box, err := crypto.New("test-encryption-key")
	if err != nil {
		t.Fatal(err)
	}
	prov := &rotatingProvider{validRT: "rt1"}
	enc := encryptCreds(t, box, map[string]string{provider.CredRefreshToken: "rt1"})
	acct, err := st.CreateAccount(ctx, &store.Account{
		UserID: user.ID, Provider: "rotating", DisplayName: "r", CredentialsJSON: enc, Status: "active", Priority: 100,
	})
	if err != nil {
		t.Fatal(err)
	}
	return &fixture{
		svc: NewService(st, provider.NewRegistry(prov), box), store: st, box: box, prov: prov, account: acct,
	}
}

func encryptCreds(t *testing.T, box *crypto.Box, creds map[string]string) string {
	t.Helper()
	s, err := provider.EncodeCreds(creds)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := box.Encrypt(s)
	if err != nil {
		t.Fatal(err)
	}
	return enc
}

func (f *fixture) storedCreds(t *testing.T) (map[string]string, *store.Account) {
	t.Helper()
	a, err := f.store.AccountByID(context.Background(), f.account.ID)
	if err != nil {
		t.Fatal(err)
	}
	plain, err := f.box.Decrypt(a.CredentialsJSON)
	if err != nil {
		t.Fatal(err)
	}
	creds, err := provider.DecodeCreds(plain)
	if err != nil {
		t.Fatal(err)
	}
	return creds, a
}

// Many concurrent operations on one account, all holding the same stale
// account row, must refresh exactly once and all succeed. Without the lock
// and re-read, the second refresh would spend an already-used token.
func TestProviderForRefreshesOnceAndPersists(t *testing.T) {
	f := newFixture(t)
	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, creds, err := f.svc.providerFor(context.Background(), f.account) // stale copy
			if err == nil && creds[provider.CredAccessToken] != "at1" {
				err = fmt.Errorf("got access token %q, want at1", creds[provider.CredAccessToken])
			}
			errs <- err
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if f.prov.refreshes != 1 {
		t.Fatalf("refreshes = %d, want 1", f.prov.refreshes)
	}

	creds, acct := f.storedCreds(t)
	if creds[provider.CredRefreshToken] != "rt2" {
		t.Fatalf("stored refresh token = %q, want the rotated rt2", creds[provider.CredRefreshToken])
	}
	if acct.CredentialsJSON == "" || strings.Contains(acct.CredentialsJSON, "rt2") {
		t.Fatal("credentials are not stored encrypted")
	}
	if acct.Status != "active" {
		t.Fatalf("status = %q, want active", acct.Status)
	}
}

func TestProviderForMarksAccountOnReauthError(t *testing.T) {
	f := newFixture(t)
	f.prov.dead = true
	_, _, err := f.svc.providerFor(context.Background(), f.account)
	if !errors.Is(err, provider.ErrReauthRequired) {
		t.Fatalf("err = %v, want ErrReauthRequired", err)
	}
	if _, acct := f.storedCreds(t); acct.Status != "error" {
		t.Fatalf("status = %q, want error", acct.Status)
	}
	// The router skips non-active accounts, so uploads avoid it.
	accounts, err := f.store.ListAccounts(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Route(accounts, 80, 10, 0); !errors.Is(err, ErrNoCapacity) {
		t.Fatalf("Route picked an account needing reconnection: %v", err)
	}
}
