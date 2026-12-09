// Package authutil contains helpers shared by gosip auth strategies
package authutil

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/koltyakov/gosip"
)

const (
	// ExpiryMargin is subtracted from credential expiry so cached credentials are renewed before they expire
	ExpiryMargin = 60 * time.Second
	// FallbackTTL is a cache lifetime for credentials with an unknown expiry
	FallbackTTL = 5 * time.Minute
	// Bound remote lifetimes before converting to durations or go-cache Unix nanoseconds.
	maxLifetime = 365 * 24 * time.Hour
)

// CacheTTL resolves how long a credential valid until expires can be cached.
// A zero TTL means skip the cache, never pass zero to go-cache (its default TTL).
func CacheTTL(expires time.Time) time.Duration {
	if expires.IsZero() {
		return FallbackTTL
	}
	return cacheLifetime(time.Until(expires))
}

func cacheLifetime(lifetime time.Duration) time.Duration {
	if lifetime <= ExpiryMargin {
		return max(0, lifetime/2)
	}
	return min(lifetime, maxLifetime) - ExpiryMargin
}

func TTLSeconds(seconds int64) time.Duration {
	seconds = max(0, min(seconds, int64(maxLifetime/time.Second)))
	return cacheLifetime(time.Duration(seconds) * time.Second)
}

func JWTCacheTTL(exp *int64) time.Duration {
	if exp == nil {
		return FallbackTTL
	}
	// Clamp before time.Unix; not every int64 epoch fits in a time.Time.
	seconds := max(0, min(*exp, time.Now().Add(maxLifetime).Unix()))
	return CacheTTL(time.Unix(seconds, 0))
}

// BoundClient remembers the first client (including the default chosen by GetAuth).
type BoundClient struct{ client *http.Client }

var bindMu sync.Mutex

// InitLock serializes initialization for one config without embedding a used
// sync.Mutex in a value callers can copy. Only allocation takes the shared lock.
type InitLock struct{ mu *sync.Mutex }

var initMu sync.Mutex

func (l *InitLock) Mutex() *sync.Mutex {
	initMu.Lock()
	defer initMu.Unlock()
	if l.mu == nil {
		l.mu = new(sync.Mutex)
	}
	return l.mu
}

func (b *BoundClient) Get(sp *gosip.SPClient) *http.Client {
	bindMu.Lock()
	defer bindMu.Unlock()
	if b.client == nil {
		if sp == nil {
			b.client = &http.Client{}
		} else {
			b.client = &sp.Client
		}
	}
	return b.client
}

// FirstExpiry returns the earlier known expiry; zero means unspecified.
func FirstExpiry(a, b time.Time) time.Time {
	if a.IsZero() || (!b.IsZero() && b.Before(a)) {
		return b
	}
	return a
}

func LiveCookie(c *http.Cookie) bool {
	return c.Value != "" && c.MaxAge >= 0 && (c.Expires.IsZero() || c.Expires.After(time.Now()))
}

func CookieExpiry(c *http.Cookie) time.Time {
	exp := c.Expires
	if c.MaxAge > 0 {
		seconds := min(int64(c.MaxAge), int64(maxLifetime/time.Second))
		exp = FirstExpiry(exp, time.Now().Add(time.Duration(seconds)*time.Second))
	}
	return exp
}

func FindCookie(resp *http.Response, name string) *http.Cookie {
	for _, c := range resp.Cookies() {
		if (name == "" || c.Name == name) && LiveCookie(c) {
			return c
		}
	}
	return nil
}

func CookiePair(c *http.Cookie) string {
	return (&http.Cookie{Name: c.Name, Value: c.Value, Quoted: c.Quoted}).String()
}

// ParseExpiry parses RFC3339 timestamps returned by token services, zero time when not parsable
func ParseExpiry(value string) time.Time {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(value))
	if err != nil {
		return time.Time{}
	}
	return t
}

// NoRedirect returns a shallow copy of the client which doesn't follow redirects.
// The copy shares Transport, Jar and Timeout; the original client is not modified.
func NoRedirect(client *http.Client) *http.Client {
	if client == nil {
		client = &http.Client{}
	}
	hc := *client
	hc.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &hc
}

// SiteHost parses site URL host, failing for URLs without a host
func SiteHost(siteURL string) (string, error) {
	u, err := url.Parse(siteURL)
	if err != nil {
		return "", err
	}
	if u.Host == "" {
		return "", errors.New("site URL must be absolute, host is missing: " + siteURL)
	}
	return u.Host, nil
}

// SecretHash is a short, non-reversible fingerprint of a secret, used to distinguish
// configs in identity strings without exposing secret values
func SecretHash(secret string) string {
	if secret == "" {
		return ""
	}
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:8])
}
