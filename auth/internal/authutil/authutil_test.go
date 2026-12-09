package authutil

import (
	"context"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"testing/synctest"
	"time"
)

func TestCredentialLifetimeBounds(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ttl, max time.Duration
		expired  bool
	}{
		{"distant past", CacheTTL(ParseExpiry("1601-01-01T00:00:00Z")), 0, true},
		{"distant future", CacheTTL(ParseExpiry("9999-12-31T23:59:59Z")), maxLifetime, false},
		{"large seconds", TTLSeconds(math.MaxInt64), maxLifetime, false},
		{"negative seconds", TTLSeconds(math.MinInt64), 0, true},
		{"five seconds", CacheTTL(time.Now().Add(5 * time.Second)), 5 * time.Second, false},
	} {
		if tc.expired && tc.ttl != 0 || !tc.expired && (tc.ttl <= 0 || tc.ttl > tc.max || time.Now().Add(tc.ttl).UnixNano() <= 0) {
			t.Errorf("%s: TTL %v, maximum %v", tc.name, tc.ttl, tc.max)
		}
	}
}

func TestLiveCookieSelection(t *testing.T) {
	resp := &http.Response{Header: http.Header{}}
	for _, value := range []string{"Other=", "FedAuth=; Path=/", "FedAuth=x; Max-Age=0", "FedAuth=x; Expires=Sat, 01 Jan 2000 00:00:00 GMT"} {
		resp.Header.Add("Set-Cookie", value)
	}
	if c := FindCookie(resp, ""); c != nil {
		t.Fatalf("accepted unusable cookie: %v", c)
	}
	resp.Header.Add("Set-Cookie", "Custom=session; Path=/")
	if c := FindCookie(resp, "FedAuth"); c != nil {
		t.Fatalf("substituted %v for FedAuth", c)
	}
	if c := FindCookie(resp, ""); c == nil || CookiePair(c) != "Custom=session" {
		t.Fatalf("session cookie: %v", c)
	}
}

func TestUntrustedTempCache(t *testing.T) {
	tmp, profile := t.TempDir(), t.TempDir()
	for _, key := range []string{"TMPDIR", "TEMP", "TMP"} {
		t.Setenv(key, tmp)
	}
	for _, key := range []string{"HOME", "XDG_CACHE_HOME", "LocalAppData"} {
		t.Setenv(key, profile)
	}
	cacheDir := filepath.Join(tmp, "gosip")
	if err := os.Mkdir(cacheDir, 0755); err != nil {
		t.Fatal(err)
	}
	path, err := CachePath("device_app")
	if err != nil || filepath.Dir(path) != cacheDir {
		t.Fatalf("owned cache: %q, %v", path, err)
	}
	if err := os.Remove(cacheDir); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if runtime.GOOS == "windows" {
		// Creating symlinks can require elevated privileges on Windows.
		if err := os.WriteFile(cacheDir, nil, 0600); err != nil {
			t.Fatal(err)
		}
	} else if err := os.Symlink(other, cacheDir); err != nil {
		t.Fatal(err)
	}
	path, err = CachePath("device_app")
	base, baseErr := os.UserCacheDir()
	if err != nil || baseErr != nil || path != filepath.Join(base, "gosip", "device_app") {
		t.Fatalf("fallback: %q, %v, %v", path, err, baseErr)
	}
	if entries, err := os.ReadDir(other); err != nil || len(entries) != 0 {
		t.Fatalf("symlink target changed: %v, %v", entries, err)
	}
}

func TestWaitersAndClear(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g Flows
		const key = "one"
		ctx, cancel := context.WithCancel(t.Context())
		release := make(chan struct{})
		published := false
		login := func(ctx context.Context) (string, int64, error) {
			select {
			case <-ctx.Done():
				return "", 0, ctx.Err()
			case <-release:
				published = true
				return "cookie", 1, nil
			}
		}
		go func() {
			if _, _, err := g.Do(ctx, key, login); !errors.Is(err, context.Canceled) {
				t.Errorf("first caller: %v", err)
			}
		}()
		synctest.Wait()
		go func() {
			if v, _, err := g.Do(t.Context(), key, nil); err != nil || v != "cookie" {
				t.Errorf("second caller: %q, %v", v, err)
			}
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(g.active) != 1 {
			t.Fatal("cancellation stopped another caller's sign-in")
		}
		go func() {
			err := g.Clear(key, func() error {
				if !published {
					return errors.New("clear ran before publication")
				}
				published = false
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		close(release)
		synctest.Wait()
		if published || len(g.active) != 0 {
			t.Fatal("clear left a credential or a flow behind")
		}
	})
}

func TestLastWaiterStopsLogin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var g Flows
		ctx, cancel := context.WithCancel(t.Context())
		go func() {
			_, _, _ = g.Do(ctx, "one", func(work context.Context) (string, int64, error) {
				<-work.Done()
				return "", 0, work.Err()
			})
		}()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if len(g.active) != 0 {
			t.Fatal("cancelled flow still active")
		}
	})
}
