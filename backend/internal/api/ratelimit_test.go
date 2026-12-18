package api

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"testing"
	"time"

	"github.com/unidisk/unidisk/internal/auth"
	"github.com/unidisk/unidisk/internal/provider"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time          { return c.t }
func (c *clock) advance(d time.Duration) { c.t = c.t.Add(d) }

// limitEnv is a server on a real store with a controllable clock.
type limitEnv struct {
	*testEnv
	srv   *Server
	h     http.Handler
	clock *clock
}

func newLimitEnv(t *testing.T) *limitEnv {
	e := newTestEnv(t) // skips without sqlite
	srv := NewServer(e.store, auth.NewService(e.store, e.tokens), e.tokens, provider.NewRegistry(), nil, nil, nil, "")
	c := &clock{t: time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)}
	srv.limiter.now = c.now
	return &limitEnv{testEnv: e, srv: srv, h: srv.Handler(nil), clock: c}
}

func (e *limitEnv) login(email, password, remote, xff string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"email": email, "password": password})
	req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(body))
	req.RemoteAddr = remote
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

const admin = "admin@test.local"

func TestLoginIsThrottledPerClientAndAccount(t *testing.T) {
	e := newLimitEnv(t)
	for i := 1; i <= maxFailsPerKey; i++ {
		if rec := e.login(admin, "wrong", "203.0.113.7:5000", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	// Over the limit: refused even with the right password, without a check.
	rec := e.login(admin, "password123", "203.0.113.7:5001", "")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("6th attempt: %d %s", rec.Code, rec.Body)
	}
	if ra, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || ra <= 0 || ra > int(failWindow/time.Second) {
		t.Fatalf("Retry-After = %q", rec.Header().Get("Retry-After"))
	}
	// Another client, or another account from this client, is unaffected.
	if rec := e.login(admin, "password123", "198.51.100.9:1", ""); rec.Code != http.StatusOK {
		t.Fatalf("other client: %d %s", rec.Code, rec.Body)
	}
	if rec := e.login("nobody@test.local", "x", "203.0.113.7:5002", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("other account from the same client: %d", rec.Code)
	}
	// After the window, the right password works again and clears the count.
	e.clock.advance(failWindow + time.Second)
	if rec := e.login(admin, "password123", "203.0.113.7:5003", ""); rec.Code != http.StatusOK {
		t.Fatalf("after the window: %d %s", rec.Code, rec.Body)
	}
}

func TestSuccessfulLoginResetsTheAccountCounter(t *testing.T) {
	e := newLimitEnv(t)
	for i := 0; i < maxFailsPerKey-1; i++ {
		e.login(admin, "wrong", "203.0.113.7:1", "")
	}
	if rec := e.login(admin, "password123", "203.0.113.7:1", ""); rec.Code != http.StatusOK {
		t.Fatalf("login: %d", rec.Code)
	}
	for i := 0; i < maxFailsPerKey-1; i++ {
		if rec := e.login(admin, "wrong", "203.0.113.7:1", ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("counter was not reset: attempt %d got %d", i+1, rec.Code)
		}
	}
}

func TestPerIPLimitAcrossAccounts(t *testing.T) {
	e := newLimitEnv(t)
	for i := 0; i < maxFailsPerIP; i++ {
		e.login("user"+strconv.Itoa(i)+"@test.local", "x", "203.0.113.50:1", "")
	}
	if rec := e.login(admin, "password123", "203.0.113.50:1", ""); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("after %d failures across accounts: %d", maxFailsPerIP, rec.Code)
	}
}

func TestForwardedForIsTrustedOnlyFromConfiguredProxies(t *testing.T) {
	e := newLimitEnv(t)
	// Untrusted peer: X-Forwarded-For is ignored, so rotating it doesn't help.
	for i := 0; i < maxFailsPerKey; i++ {
		e.login(admin, "wrong", "203.0.113.7:1", "10.9.9."+strconv.Itoa(i))
	}
	if rec := e.login(admin, "password123", "203.0.113.7:1", "10.9.9.200"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("spoofed X-Forwarded-For was believed: %d", rec.Code)
	}

	// Behind a trusted proxy, the client is the right-most untrusted hop;
	// a client-supplied left part can't change it.
	proxies, err := ParseTrustedProxies("172.16.0.0/12, ::1")
	if err != nil {
		t.Fatal(err)
	}
	e.srv.SetTrustedProxies(proxies)
	for i := 0; i < maxFailsPerKey; i++ {
		e.login(admin, "wrong", "172.18.0.2:1", "1.1.1."+strconv.Itoa(i)+", 198.51.100.4")
	}
	if rec := e.login(admin, "password123", "172.18.0.2:1", "198.51.100.4"); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("client behind proxy not throttled: %d", rec.Code)
	}
	if rec := e.login(admin, "password123", "172.18.0.2:1", "198.51.100.5"); rec.Code != http.StatusOK {
		t.Fatalf("another client behind the proxy was throttled: %d", rec.Code)
	}
}

func TestChangePasswordIsThrottled(t *testing.T) {
	e := newLimitEnv(t)
	try := func(current string) int {
		body, _ := json.Marshal(map[string]string{"current_password": current, "new_password": "another-password"})
		req := httptest.NewRequest(http.MethodPost, "/api/auth/change-password", bytes.NewReader(body))
		req.RemoteAddr = "203.0.113.7:1"
		req.Header.Set("Authorization", "Bearer "+e.token)
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		return rec.Code
	}
	for i := 0; i < maxFailsPerKey; i++ {
		if c := try("wrong"); c != http.StatusBadRequest {
			t.Fatalf("attempt %d: %d", i+1, c)
		}
	}
	if c := try("password123"); c != http.StatusTooManyRequests {
		t.Fatalf("after %d wrong current passwords: %d", maxFailsPerKey, c)
	}
}

func TestParseTrustedProxies(t *testing.T) {
	p, err := ParseTrustedProxies(" 10.0.0.0/8 ,192.168.1.10, ::1,")
	if err != nil || len(p) != 3 {
		t.Fatalf("%v %v", p, err)
	}
	for _, bad := range []string{"10.0.0.0/33", "proxy.local", "1.2.3"} {
		if _, err := ParseTrustedProxies(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if p, _ := ParseTrustedProxies(""); len(p) != 0 {
		t.Fatal("empty value should trust nothing")
	}
	if !p[1].Contains(netip.MustParseAddr("192.168.1.10")) {
		t.Fatal("single IP not parsed as a /32")
	}
}

func TestLimiterMemoryIsBounded(t *testing.T) {
	l := newFailLimiter()
	for i := 0; i < maxTrackedKeys+500; i++ {
		l.fail("ip:" + strconv.Itoa(i))
	}
	if len(l.keys) > maxTrackedKeys {
		t.Fatalf("tracked %d keys, cap is %d", len(l.keys), maxTrackedKeys)
	}
}
