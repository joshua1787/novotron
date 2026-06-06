package ratelimit

import (
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Limiter applies a small fixed-window request limit per client IP.
type Limiter struct {
	limit  int
	window time.Duration
	now    func() time.Time

	mu      sync.Mutex
	clients map[string]clientWindow
}

type clientWindow struct {
	count    int
	resetAt  time.Time
	lastSeen time.Time
}

// New creates a fixed-window limiter. Invalid limits return a pass-through limiter.
func New(limit int, window time.Duration) *Limiter {
	return &Limiter{
		limit:   limit,
		window:  window,
		now:     time.Now,
		clients: map[string]clientWindow{},
	}
}

// Middleware rejects requests once a client exceeds the configured window.
func (l *Limiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		allowed, remaining, retryAfter := l.allow(r)
		if !allowed {
			w.Header().Set("Retry-After", strconv.Itoa(int(retryAfter.Seconds())))
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(l.limit))
			w.Header().Set("X-RateLimit-Remaining", "0")
			http.Error(w, http.StatusText(http.StatusTooManyRequests), http.StatusTooManyRequests)
			return
		}

		if l != nil && l.limit > 0 {
			w.Header().Set("X-RateLimit-Limit", strconv.Itoa(l.limit))
			w.Header().Set("X-RateLimit-Remaining", strconv.Itoa(remaining))
		}
		next.ServeHTTP(w, r)
	})
}

func (l *Limiter) allow(r *http.Request) (bool, int, time.Duration) {
	if l == nil || l.limit <= 0 || l.window <= 0 {
		return true, 0, 0
	}

	nowFunc := l.now
	if nowFunc == nil {
		nowFunc = time.Now
	}
	now := nowFunc()
	key := clientIP(r)
	if key == "" {
		key = "unknown"
	}

	l.mu.Lock()
	defer l.mu.Unlock()

	l.cleanup(now)
	window := l.clients[key]
	if window.resetAt.IsZero() || !now.Before(window.resetAt) {
		window = clientWindow{resetAt: now.Add(l.window)}
	}
	window.count++
	window.lastSeen = now
	l.clients[key] = window

	remaining := l.limit - window.count
	if remaining < 0 {
		remaining = 0
	}
	if window.count > l.limit {
		return false, 0, window.resetAt.Sub(now)
	}

	return true, remaining, 0
}

func (l *Limiter) cleanup(now time.Time) {
	for key, window := range l.clients {
		if now.Sub(window.lastSeen) > 2*l.window {
			delete(l.clients, key)
		}
	}
}

func clientIP(r *http.Request) string {
	if r == nil {
		return ""
	}
	if forwarded := firstForwardedFor(r.Header.Get("X-Forwarded-For")); forwarded != "" {
		return forwarded
	}
	if realIP := parseIP(r.Header.Get("X-Real-IP")); realIP != "" {
		return realIP
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil {
		return parseIP(host)
	}
	return parseIP(r.RemoteAddr)
}

func firstForwardedFor(value string) string {
	for _, part := range strings.Split(value, ",") {
		if ip := parseIP(part); ip != "" {
			return ip
		}
	}
	return ""
}

func parseIP(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if ip := net.ParseIP(value); ip != nil {
		return ip.String()
	}
	return ""
}
