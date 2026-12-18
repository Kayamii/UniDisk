package api

import (
	"fmt"
	"log"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Brute-force protection for password checks (sign-in, change password).
//
// Attempts are counted per (client, account) and per client over a fixed
// window that starts at a key's first counted attempt (so up to about twice
// the limit can land around a window boundary). An attempt is counted when
// it is admitted — check and count happen under one lock, so a burst of
// concurrent guesses can't all slip past the check — and a success takes it
// back: the account counter is cleared and the client's is decremented.
// Once a key reaches its limit, attempts are refused with 429 until the
// window ends, even with the right password, so a guesser can't tell.
//
// A "client" is an IPv4 address or an IPv6 /64 (one host usually controls a
// whole /64, so per-address keys would be trivial to rotate).
const (
	failWindow       = 15 * time.Minute
	maxFailsPerKey   = 5  // per (client, account), and per user for change-password
	maxFailsPerIP    = 30 // per client, across accounts
	maxTrackedKeys   = 100_000
	retryAfterHeader = "Retry-After"
)

type failCount struct {
	n     int
	reset time.Time
}

type failLimiter struct {
	mu        sync.Mutex
	now       func() time.Time
	keys      map[string]*failCount
	lastPurge time.Time
	lastFull  time.Time // last "table full" log line
}

func newFailLimiter() *failLimiter {
	return &failLimiter{now: time.Now, keys: map[string]*failCount{}}
}

// admit checks every key against its limit and, if none is over, counts
// the attempt against all of them — atomically. It returns how long to wait
// when refused.
func (l *failLimiter) admit(keys map[string]int) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var wait time.Duration
	for k, limit := range keys {
		if c := l.keys[k]; c != nil && now.Before(c.reset) && c.n >= limit {
			wait = max(wait, c.reset.Sub(now))
		}
	}
	if wait > 0 {
		return false, wait
	}
	for k := range keys {
		c := l.keys[k]
		if c == nil || !now.Before(c.reset) {
			if c == nil && len(l.keys) >= maxTrackedKeys {
				// A full scan at most once a minute, so a flood of new
				// keys can't make every request O(table size).
				if now.Sub(l.lastPurge) >= time.Minute {
					l.purge(now)
					l.lastPurge = now
				}
				if len(l.keys) >= maxTrackedKeys {
					// Bounded memory: new keys go untracked until expired
					// ones can be purged (existing keys still apply).
					// Refusing instead would lock out every new client.
					if now.Sub(l.lastFull) >= time.Minute {
						log.Printf("security: sign-in throttling table is full (%d keys); new clients are not being counted", len(l.keys))
						l.lastFull = now
					}
					continue
				}
			}
			c = &failCount{reset: now.Add(failWindow)}
			l.keys[k] = c
		}
		c.n++
	}
	return true, 0
}

// succeeded takes back an admitted attempt: the account key is forgotten,
// and the client key loses the attempt that admit counted.
func (l *failLimiter) succeeded(accountKey, clientKey string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.keys, accountKey)
	if c := l.keys[clientKey]; c != nil && c.n > 0 {
		c.n--
	}
}

func (l *failLimiter) purge(now time.Time) {
	for k, c := range l.keys {
		if !now.Before(c.reset) {
			delete(l.keys, k)
		}
	}
}

// passwordGuard wraps one password check.
type passwordGuard struct {
	limiter    *failLimiter
	accountKey string
	clientKey  string // empty when only the account is limited
}

// loginGuard limits sign-in per (client, account) and per client.
func (s *Server) loginGuard(r *http.Request, email string) passwordGuard {
	client := s.clientKey(r)
	return passwordGuard{
		limiter:    s.limiter,
		accountKey: "login:" + client + "|" + strings.ToLower(strings.TrimSpace(email)),
		clientKey:  "client:" + client,
	}
}

// userGuard limits checks of a signed-in user's current password per user,
// whatever the client: the caller already holds a session, so this can't
// lock anyone else out, and changing address doesn't buy more guesses.
func (s *Server) userGuard(userID int64) passwordGuard {
	return passwordGuard{limiter: s.limiter, accountKey: "user:" + strconv.FormatInt(userID, 10)}
}

// admit counts the attempt, or writes 429 and returns false.
func (g passwordGuard) admit(w http.ResponseWriter) bool {
	keys := map[string]int{g.accountKey: maxFailsPerKey}
	if g.clientKey != "" {
		keys[g.clientKey] = maxFailsPerIP
	}
	ok, wait := g.limiter.admit(keys)
	if ok {
		return true
	}
	minutes := int((wait + time.Minute - 1) / time.Minute)
	w.Header().Set(retryAfterHeader, strconv.Itoa(int((wait+time.Second-1)/time.Second)))
	writeError(w, http.StatusTooManyRequests,
		fmt.Sprintf("too many failed attempts; try again in %d minute%s", minutes, plural(minutes)))
	return false
}

// succeeded takes the admitted attempt back after a correct password.
func (g passwordGuard) succeeded() { g.limiter.succeeded(g.accountKey, g.clientKey) }

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// clientKey identifies the client: its IPv4 address or IPv6 /64.
func (s *Server) clientKey(r *http.Request) string {
	a := s.clientIP(r)
	if !a.IsValid() {
		return r.RemoteAddr
	}
	if a.Is6() {
		return netip.PrefixFrom(a, 64).Masked().String()
	}
	return a.String()
}

// clientIP is the address of the client. X-Forwarded-For is used only when
// the direct peer is a trusted proxy (UNIDISK_TRUSTED_PROXIES); then the
// right-most address that is not itself a trusted proxy is the client.
// Otherwise anyone could pick their own "IP" and dodge the limits.
func (s *Server) clientIP(r *http.Request) netip.Addr {
	peer := parseHost(r.RemoteAddr)
	if !peer.IsValid() {
		return peer
	}
	fwd := r.Header.Values("X-Forwarded-For")
	if !s.trusted(peer) {
		if len(fwd) > 0 && len(s.trustedProxies) == 0 && (peer.IsPrivate() || peer.IsLoopback()) {
			s.warnUntrustedProxy.Do(func() {
				log.Printf("security: requests from %s carry X-Forwarded-For but UNIDISK_TRUSTED_PROXIES is not set, "+
					"so every client behind that proxy shares one sign-in limit (anyone could lock all users out). "+
					"Set UNIDISK_TRUSTED_PROXIES to the proxy's address.", peer)
			})
		}
		return peer
	}
	hops := strings.Split(strings.Join(fwd, ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a := parseHost(strings.TrimSpace(hops[i]))
		if !a.IsValid() {
			break // malformed: stop at the last address we could trust
		}
		if !s.trusted(a) {
			return a
		}
		peer = a
	}
	return peer
}

// parseHost parses "ip", "ip:port" or "[ipv6]:port", dropping any zone and
// unmapping IPv4-in-IPv6.
func parseHost(v string) netip.Addr {
	if host, _, err := net.SplitHostPort(v); err == nil {
		v = host
	}
	a, err := netip.ParseAddr(strings.Trim(v, "[]"))
	if err != nil {
		return netip.Addr{}
	}
	return a.WithZone("").Unmap()
}

func (s *Server) trusted(a netip.Addr) bool {
	for _, p := range s.trustedProxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// ParseTrustedProxies parses UNIDISK_TRUSTED_PROXIES: comma-separated IPs
// or CIDR ranges (e.g. "172.18.0.5, 10.0.0.0/24").
func ParseTrustedProxies(v string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.Split(v, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if strings.Contains(f, "/") {
			p, err := netip.ParsePrefix(f)
			if err != nil {
				return nil, fmt.Errorf("UNIDISK_TRUSTED_PROXIES: %q is not an IP or CIDR range", f)
			}
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(f)
		if err != nil {
			return nil, fmt.Errorf("UNIDISK_TRUSTED_PROXIES: %q is not an IP or CIDR range", f)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

// SetTrustedProxies sets the reverse proxies whose X-Forwarded-For is
// believed when identifying clients for rate limiting.
func (s *Server) SetTrustedProxies(p []netip.Prefix) { s.trustedProxies = p }
