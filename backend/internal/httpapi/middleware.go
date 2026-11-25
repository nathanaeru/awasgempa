package httpapi

import (
	"crypto/rand"
	"encoding/hex"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// statusWriter records status/size and whether headers were sent.
type statusWriter struct {
	http.ResponseWriter
	status int
	bytes  int
	code   string
	wrote  bool
}

func (s *statusWriter) WriteHeader(code int) {
	if s.wrote {
		return
	}
	s.wrote = true
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusWriter) Write(b []byte) (int, error) {
	if !s.wrote {
		s.WriteHeader(http.StatusOK)
	}
	n, err := s.ResponseWriter.Write(b)
	s.bytes += n
	return n, err
}

func (s *statusWriter) Unwrap() http.ResponseWriter { return s.ResponseWriter }

var idFallback atomic.Uint64

// newRequestID always generates a server-side ID; incoming headers are ignored.
func newRequestID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		n := idFallback.Add(1)
		for i := 0; i < 8; i++ {
			b[15-i] = byte(n >> (8 * i))
		}
	}
	return hex.EncodeToString(b[:])
}

// ---- rate limiter -------------------------------------------------------

const (
	limiterRate  = 2.0 // tokens/second = 120/min
	limiterBurst = 30.0
	limiterCap   = 10000
	limiterTTL   = 10 * time.Minute
)

type bucket struct {
	tokens float64
	last   time.Time
}

// limiter is a bounded in-memory per-key token bucket. Single-instance scope.
type limiter struct {
	mu        sync.Mutex
	m         map[netip.Addr]*bucket
	rate      float64
	burst     float64
	cap       int
	ttl       time.Duration
	lastSweep time.Time
}

func newLimiter() *limiter {
	return &limiter{m: make(map[netip.Addr]*bucket), rate: limiterRate, burst: limiterBurst, cap: limiterCap, ttl: limiterTTL}
}

func (l *limiter) sweep(now time.Time) {
	for k, b := range l.m {
		if now.Sub(b.last) >= l.ttl {
			delete(l.m, k)
		}
	}
	l.lastSweep = now
}

// allow returns whether the request may proceed, and a Retry-After in seconds.
func (l *limiter) allow(key netip.Addr, now time.Time) (bool, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.m[key]
	if !ok {
		if len(l.m) >= l.cap || now.Sub(l.lastSweep) >= time.Minute {
			l.sweep(now)
		}
		if len(l.m) >= l.cap {
			return false, 60 // table full: reject new keys rather than grow
		}
		b = &bucket{tokens: l.burst, last: now}
		l.m[key] = b
	}
	if d := now.Sub(b.last); d > 0 {
		b.tokens += d.Seconds() * l.rate
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.last = now
	}
	if b.tokens >= 1 {
		b.tokens--
		return true, 0
	}
	wait := int((1-b.tokens)/l.rate) + 1
	return false, wait
}

// clientKey uses RemoteAddr only; forwarded headers are never trusted.
// IPv6 addresses are grouped by /64.
func clientKey(remote string) netip.Addr {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		host = remote
	}
	host = strings.TrimSpace(host)
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	addr = addr.Unmap()
	if addr.Is6() {
		if p, err := addr.Prefix(64); err == nil {
			return p.Addr()
		}
	}
	return addr
}

// ---- CORS ---------------------------------------------------------------

const (
	corsAllowHeaders = "Content-Type, Authorization"
	corsMaxAge       = "600"
)

func (a *API) originAllowed(origin string) bool {
	if origin == "" {
		return false
	}
	_, ok := a.origins[origin]
	return ok
}

// applyCORS sets exact-match, credential-less CORS headers on actual requests.
func (a *API) applyCORS(w http.ResponseWriter, r *http.Request) {
	if len(a.origins) == 0 {
		return
	}
	h := w.Header()
	h.Add("Vary", "Origin")
	if o := r.Header.Get("Origin"); a.originAllowed(o) {
		h.Set("Access-Control-Allow-Origin", o)
		h.Set("Access-Control-Expose-Headers", "X-Request-ID, Retry-After")
	}
}

func headersAllowed(v string) bool {
	if strings.TrimSpace(v) == "" {
		return true
	}
	for _, p := range strings.Split(v, ",") {
		switch strings.ToLower(strings.TrimSpace(p)) {
		case "content-type", "authorization":
		default:
			return false
		}
	}
	return true
}

// preflight handles OPTIONS before method routing.
func (a *API) preflight(w http.ResponseWriter, r *http.Request, id string, rt *route) {
	if rt == nil {
		writeAPIError(w, id, errNotFound())
		return
	}
	origin := r.Header.Get("Origin")
	method := r.Header.Get("Access-Control-Request-Method")
	h := w.Header()
	h.Add("Vary", "Origin")
	h.Add("Vary", "Access-Control-Request-Method")
	h.Add("Vary", "Access-Control-Request-Headers")
	if !a.originAllowed(origin) || !rt.allows(method) ||
		!headersAllowed(r.Header.Get("Access-Control-Request-Headers")) {
		writeAPIError(w, id, apiError{status: http.StatusForbidden, code: "cors_denied", message: "cross-origin request not allowed"})
		return
	}
	h.Set("Access-Control-Allow-Origin", origin)
	h.Set("Access-Control-Allow-Methods", strings.Join(rt.methods, ", "))
	h.Set("Access-Control-Allow-Headers", corsAllowHeaders)
	h.Set("Access-Control-Max-Age", corsMaxAge)
	w.WriteHeader(http.StatusNoContent)
}
