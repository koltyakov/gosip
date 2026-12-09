package ondemand

import (
	"context"
	"os"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// stubAuthFlow replaces the browser sign in, counting its calls
func stubAuthFlow(t *testing.T, value string) *atomic.Int32 {
	t.Helper()
	calls := &atomic.Int32{}
	prev := authFlow
	authFlow = func(_ *AuthCnfg, _ context.Context, _ *Cookies) (*Cookies, error) {
		calls.Add(1)
		time.Sleep(10 * time.Millisecond) // a slow sign in exposes concurrent flows
		return &Cookies{{Name: "FedAuth", Value: value, Expires: float64(time.Now().Add(time.Hour).Unix())}}, nil
	}
	t.Cleanup(func() { authFlow = prev })
	return calls
}

func TestChromeArgsSeparateCookies(t *testing.T) {
	isolateCache(t)
	stubAuthFlow(t, "browser")
	a := &AuthCnfg{SiteURL: "https://profile.sharepoint.com", ChromeArgs: &map[string]string{"--profile-directory": "profile-a"}}
	equivalent := &AuthCnfg{SiteURL: a.SiteURL, ChromeArgs: &map[string]string{"profile-directory": "profile-a"}}
	b := &AuthCnfg{SiteURL: a.SiteURL, ChromeArgs: &map[string]string{"profile-directory": "profile-b"}}
	if a.GoString() != equivalent.GoString() || a.GoString() == b.GoString() || strings.Contains(a.GoString(), "profile-a") {
		t.Fatal("ChromeArgs identity is not normalized, distinct and private")
	}
	if err := a.cacheCookieToDisk(&Cookies{{Name: "FedAuth", Value: "disk-a", Expires: -1}}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := equivalent.GetAuth(); err != nil || got != "FedAuth=disk-a" {
		t.Fatalf("equivalent profile: %q, %v", got, err)
	}
	if got, _, err := b.GetAuth(); err != nil || got != "FedAuth=browser" {
		t.Fatalf("different profile: %q, %v", got, err)
	}
	if err := b.CleanCookieCache(); err != nil {
		t.Fatal(err)
	}
	if err := a.CleanCookieCache(); err != nil {
		t.Fatal(err)
	}
}

func TestRefreshedCookiesAreCached(t *testing.T) {
	isolateCache(t)
	calls := stubAuthFlow(t, "fresh")

	c := &AuthCnfg{SiteURL: "https://refresh.sharepoint.com/sites/test"}
	expired := &Cookies{{Name: "FedAuth", Value: "stale", Expires: float64(time.Now().Add(-time.Hour).Unix())}}
	setCachedCookies("refresh.sharepoint.com", expired)

	for range 3 {
		cookie, _, err := c.GetAuth()
		if err != nil {
			t.Fatal(err)
		}
		if cookie != "FedAuth=fresh" {
			t.Errorf("unexpected cookie: %q", cookie)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("sign in should run once, got %d runs", n)
	}
	_ = c.CleanCookieCache()
}

func TestDiskCookiesAreCachedInMemory(t *testing.T) {
	isolateCache(t)
	calls := stubAuthFlow(t, "browser")

	c := &AuthCnfg{SiteURL: "https://disk.sharepoint.com/sites/test"}
	if err := c.cacheCookieToDisk(&Cookies{{Name: "FedAuth", Value: "disk", Expires: -1}}); err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS != "windows" {
		p, _ := c.getCookieCachePath()
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("cookie cache file permissions: %o", perm)
		}
	}

	if cookie, _, err := c.GetAuth(); err != nil || cookie != "FedAuth=disk" {
		t.Errorf("unexpected cookie %q: %v", cookie, err)
	}
	if getCachedCookies("disk.sharepoint.com") == nil {
		t.Error("disk cookies should be put to memory cache")
	}
	if calls.Load() != 0 {
		t.Error("sign in should not run with valid cached cookies")
	}
	if err := c.CleanCookieCache(); err != nil {
		t.Error(err)
	}
}

func TestConcurrentSignIn(t *testing.T) {
	isolateCache(t)
	calls := stubAuthFlow(t, "concurrent")

	c := &AuthCnfg{SiteURL: "https://concurrent.sharepoint.com/sites/test"}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if cookie, _, err := c.GetAuth(); err != nil || cookie != "FedAuth=concurrent" {
				t.Errorf("unexpected cookie %q: %v", cookie, err)
			}
		})
	}
	wg.Wait()
	if n := calls.Load(); n != 1 {
		t.Errorf("only one sign in window should be opened, got %d", n)
	}
	_ = c.CleanCookieCache()
}

func TestInvalidSiteURL(t *testing.T) {
	c := &AuthCnfg{SiteURL: "not a url"}
	if _, _, err := c.GetAuth(); err == nil {
		t.Error("site URL without host should be an error")
	}
	if err := c.CleanCookieCache(); err == nil {
		t.Error("site URL without host should be an error")
	}
}

func TestBrowserRejectsDeletedCookies(t *testing.T) {
	isolateCache(t)
	old := authFlow
	t.Cleanup(func() { authFlow = old })
	for _, cookie := range []Cookie{{Name: "FedAuth", Value: "", Expires: -1}, {Name: "EdgeAccessCookie", Value: "old", Expires: 1}} {
		authFlow = func(*AuthCnfg, context.Context, *Cookies) (*Cookies, error) {
			return &Cookies{cookie, {Name: "lang", Value: "en", Expires: -1}}, nil
		}
		c := &AuthCnfg{SiteURL: "https://deleted.sharepoint.com"}
		if _, _, err := c.GetAuth(); err == nil {
			t.Fatal("accepted a deleted browser credential")
		}
	}
}

func TestClearDuringBrowserLogin(t *testing.T) {
	isolateCache(t)
	old := authFlow
	t.Cleanup(func() { authFlow = old })
	c := &AuthCnfg{SiteURL: "https://clear.sharepoint.com"}
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		authFlow = func(*AuthCnfg, context.Context, *Cookies) (*Cookies, error) {
			<-release
			return &Cookies{{Name: "FedAuth", Value: "fresh", Expires: -1}}, nil
		}
		go func() {
			if _, _, err := c.GetAuth(); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		go func() {
			if err := c.CleanCookieCache(); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		close(release)
		synctest.Wait()
		if getCachedCookies("clear.sharepoint.com") != nil {
			t.Fatal("completed clear left a memory credential")
		}
		if _, err := c.getCookieDiskCache(); !os.IsNotExist(err) {
			t.Fatalf("disk cache after clear: %v", err)
		}
	})
}

func TestChromeArgs(t *testing.T) {
	args := chromeArgs(map[string]string{
		"headless":                    "new",
		"--host-resolver-rules":       "MAP * 127.0.0.1",
		"no-sandbox":                  "",
		"--ignore-certificate-errors": "true",
		"--":                          "ignored",
	})
	expected := []string{
		"--headless=new",
		"--host-resolver-rules=MAP * 127.0.0.1",
		"--ignore-certificate-errors=true",
		"--no-sandbox",
	}
	if !reflect.DeepEqual(args, expected) {
		t.Errorf("unexpected args: %q", args)
	}
}

func isolateCache(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, dir)
	}
}
