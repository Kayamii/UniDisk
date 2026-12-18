package api

import (
	"fmt"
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
// Failures are counted per (client IP, account) and per client IP over a
// fixed window. Once a key reaches its limit, further attempts are refused
// with 429 until the window ends — even with the right password, so a
// guesser can't tell when they hit it. A success clears that account's
// counter for the IP (not the IP-wide one).
const (
	failWindow       = 15 * time.Minute
	maxFailsPerKey   = 5  // per (IP, account)
	maxFailsPerIP    = 30 // per IP, across accounts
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
}

func newFailLimiter() *failLimiter {
	return &failLimiter{now: time.Now, keys: map[string]*failCount{}}
}

// blocked reports whether any of keys is over its limit, and for how long.
func (l *failLimiter) blocked(keys map[string]int) (bool, time.Duration) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	var wait time.Duration
	for k, limit := range keys {
		if c := l.keys[k]; c != nil && now.Before(c.reset) && c.n >= limit {
			wait = max(wait, c.reset.Sub(now))
		}
	}
	return wait > 0, wait
}

// fail records a failed attempt against every key.
func (l *failLimiter) fail(keys ...string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	for _, k := range keys {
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
					// Bounded memory under a wide attack: stop tracking new
					// keys rather than grow without limit. Existing keys
					// (and the per-IP ones already tracked) still apply.
					continue
				}
			}
			c = &failCount{reset: now.Add(failWindow)}
			l.keys[k] = c
		}
		c.n++
	}
}

// clear forgets a key (after a successful attempt).
func (l *failLimiter) clear(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.keys, key)
}

func (l *failLimiter) purge(now time.Time) {
	for k, c := range l.keys {
		if !now.Before(c.reset) {
			delete(l.keys, k)
		}
	}
}

// passwordGuard wraps one password check: it refuses (429) when the
// client or account is over the limit, and records the outcome.
type passwordGuard struct {
	limiter *failLimiter
	keyKey  string // per (IP, account)
	ipKey   string
}

func (s *Server) guardFor(r *http.Request, account string) passwordGuard {
	ip := s.clientIP(r)
	return passwordGuard{
		limiter: s.limiter,
		keyKey:  "acct:" + ip + "|" + strings.ToLower(strings.TrimSpace(account)),
		ipKey:   "ip:" + ip,
	}
}

// refuse writes 429 and returns true when the attempt must not proceed.
func (g passwordGuard) refuse(w http.ResponseWriter) bool {
	blocked, wait := g.limiter.blocked(map[string]int{g.keyKey: maxFailsPerKey, g.ipKey: maxFailsPerIP})
	if !blocked {
		return false
	}
	minutes := int((wait + time.Minute - 1) / time.Minute)
	w.Header().Set(retryAfterHeader, strconv.Itoa(int((wait+time.Second-1)/time.Second)))
	writeError(w, http.StatusTooManyRequests,
		fmt.Sprintf("too many failed attempts; try again in %d minute%s", minutes, plural(minutes)))
	return true
}

func (g passwordGuard) failed()    { g.limiter.fail(g.keyKey, g.ipKey) }
func (g passwordGuard) succeeded() { g.limiter.clear(g.keyKey) }

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// clientIP is the address of the client. X-Forwarded-For is used only when
// the direct peer is a trusted proxy (UNIDISK_TRUSTED_PROXIES); then the
// right-most address that is not itself a trusted proxy is the client.
// Otherwise anyone could pick their own "IP" and dodge the limits.
func (s *Server) clientIP(r *http.Request) string {
	peer := remoteAddr(r)
	if !peer.IsValid() {
		return r.RemoteAddr
	}
	if !s.trusted(peer) {
		return peer.String()
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break // malformed: stop at the last address we could trust
		}
		a = a.Unmap()
		if !s.trusted(a) {
			return a.String()
		}
		peer = a
	}
	return peer.String()
}

func (s *Server) trusted(a netip.Addr) bool {
	for _, p := range s.trustedProxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func remoteAddr(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return a.Unmap()
}

// ParseTrustedProxies parses UNIDISK_TRUSTED_PROXIES: comma-separated IPs
// or CIDR ranges (e.g. "10.0.0.0/8, 172.16.0.0/12, ::1").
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
