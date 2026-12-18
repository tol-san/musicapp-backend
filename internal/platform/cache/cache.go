// Package cache holds the API's shared, disposable Redis state.
package cache

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"musicapp/internal/platform/httpx"
)

type Store struct {
	Client       *redis.Client
	Prefix       string
	TrustedProxy netip.Prefix
}

func Open(ctx context.Context, rawURL string) (*Store, error) {
	opts, err := redis.ParseURL(rawURL)
	if err != nil {
		return nil, fmt.Errorf("invalid REDIS_URL")
	}
	opts.DialTimeout = time.Second
	opts.ReadTimeout = 500 * time.Millisecond
	opts.WriteTimeout = 500 * time.Millisecond
	opts.MaxRetries = -1
	opts.ContextTimeoutEnabled = true
	client := redis.NewClient(opts)
	if err := client.Ping(ctx).Err(); err != nil {
		client.Close()
		return nil, fmt.Errorf("redis ping: %w", err)
	}
	return &Store{Client: client, Prefix: "music:v1:"}, nil
}

// The increment and expiry must be atomic. Blocked attempts never extend the window.
var limitScript = redis.NewScript(`
local n=redis.call('INCR',KEYS[1])
if n==1 then redis.call('PEXPIRE',KEYS[1],ARGV[1]) end
if n>tonumber(ARGV[2]) then return math.max(redis.call('PTTL',KEYS[1]),1) end
return 0`)

func (s *Store) Allow(w http.ResponseWriter, r *http.Request, scope, subject string, max int, window time.Duration) bool {
	// Isolated service tests can omit Redis. API startup always supplies a store.
	if s == nil {
		return true
	}
	key := fmt.Sprintf("%slimit:%s:%x", s.Prefix, scope, sha256.Sum256([]byte(subject)))
	wait, err := limitScript.Run(r.Context(), s.Client, []string{key}, window.Milliseconds(), max).Int64()
	if err != nil {
		w.Header().Set("Retry-After", "5")
		httpx.Error(w, 503, "rate limiter unavailable")
		return false
	}
	if wait > 0 {
		w.Header().Set("Retry-After", strconv.FormatInt((wait+999)/1000, 10))
		httpx.Error(w, 429, "too many requests, try later")
		return false
	}
	return true
}

func (s *Store) ByIP(scope string, max int, window time.Duration) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			host, _, err := net.SplitHostPort(r.RemoteAddr)
			if err != nil {
				host = r.RemoteAddr
			}
			if s != nil {
				host = s.clientIP(host, r.Header.Get("X-Real-IP"))
			}
			if s.Allow(w, r, scope, host, max, window) {
				next.ServeHTTP(w, r)
			}
		})
	}
}

// Only a configured proxy that overwrites X-Real-IP may supply the client IP.
func (s *Store) clientIP(host, forwarded string) string {
	peer, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	if s.TrustedProxy.Contains(peer.Unmap()) {
		if ip, err := netip.ParseAddr(forwarded); err == nil {
			return ip.Unmap().String()
		}
	}
	return peer.Unmap().String()
}
