package server

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"
)

// keyedLimiter is an in-process token bucket per key (client IP, email, ...). It bounds memory by
// pruning idle keys. Limits are per control-plane instance.
type keyedLimiter struct {
	mu    sync.Mutex
	m     map[string]*limEntry
	every rate.Limit
	burst int
}

type limEntry struct {
	l    *rate.Limiter
	seen time.Time
}

func newKeyedLimiter(every time.Duration, burst int) *keyedLimiter {
	return &keyedLimiter{m: map[string]*limEntry{}, every: rate.Every(every), burst: burst}
}

func (k *keyedLimiter) Allow(key string) bool {
	now := time.Now()
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.m) > 10000 {
		for key, e := range k.m {
			if now.Sub(e.seen) > 15*time.Minute {
				delete(k.m, key)
			}
		}
	}
	e := k.m[key]
	if e == nil {
		e = &limEntry{l: rate.NewLimiter(k.every, k.burst)}
		k.m[key] = e
	}
	e.seen = now
	return e.l.AllowN(now, 1)
}

// clientIP is the TCP peer address. X-Forwarded-For is deliberately ignored: it is client-controlled
// unless a trusted proxy rewrites it, which this release does not configure.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// loginLimiter throttles password attempts per client IP and per account.
type loginLimiter struct{ byIP, byEmail *keyedLimiter }

func newLoginLimiter() *loginLimiter {
	return &loginLimiter{byIP: newKeyedLimiter(2*time.Second, 30), byEmail: newKeyedLimiter(6*time.Second, 10)}
}

func (l *loginLimiter) Allow(r *http.Request, email string) bool {
	okIP := l.byIP.Allow(clientIP(r))
	okEmail := l.byEmail.Allow(strings.ToLower(strings.TrimSpace(email)))
	return okIP && okEmail
}
