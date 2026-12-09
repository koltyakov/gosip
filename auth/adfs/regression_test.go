package adfs

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/koltyakov/gosip"
	"github.com/koltyakov/gosip/auth/internal/authutil"
	h "github.com/koltyakov/gosip/test/helpers"
	u "github.com/koltyakov/gosip/test/utils"
)

// Auth flows must not change redirect policy of the client used for API requests
func TestSetAuthKeepsClientRedirects(t *testing.T) {
	checked := 0
	for _, cnfgPath := range cnfgPaths {
		if !h.ConfigExists(cnfgPath) {
			continue
		}
		checked++
		cnfg := &AuthCnfg{}
		if err := cnfg.ReadConfig(u.ResolveCnfgPath(cnfgPath)); err != nil {
			t.Fatal(err)
		}
		_ = cnfg.CleanAuthCache()
		client := &gosip.SPClient{AuthCnfg: cnfg}

		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				req, _ := http.NewRequest("GET", cnfg.SiteURL, nil)
				if err := cnfg.SetAuth(req, client); err != nil {
					t.Errorf("%s: %s", cnfg.AdfsCookie, err)
				}
			})
		}
		wg.Wait()

		if client.CheckRedirect == nil || client.CheckRedirect(nil, nil) != http.ErrUseLastResponse {
			t.Errorf("%s: SetAuth should not modify SPClient's CheckRedirect", cnfg.RelyingParty)
		}

		// Cached auth cookie must have a proper expiration
		_, exp, err := cnfg.GetAuth()
		if err != nil {
			t.Fatal(err)
		}
		limit := 24 * time.Hour
		if cnfg.AdfsCookie == "EdgeAccessCookie" {
			limit = wapCookieTTL
		}
		if ttl := time.Until(time.Unix(exp, 0)); ttl <= 0 || ttl > limit {
			t.Errorf("%s: unexpected auth cookie expiry: %s", cnfg.RelyingParty, ttl)
		}
	}
	if checked == 0 {
		t.Skip("No auth config(s) provided")
	}
}

func TestPickCookie(t *testing.T) {
	rec := httptest.NewRecorder()
	http.SetCookie(rec, &http.Cookie{Name: "Other", Value: "1", Path: "/"})
	http.SetCookie(rec, &http.Cookie{Name: "FedAuth", Value: "fed", Path: "/", HttpOnly: true})
	resp := rec.Result()

	if c := authutil.FindCookie(resp, "FedAuth"); c == nil || authutil.CookiePair(c) != "FedAuth=fed" {
		t.Errorf("unexpected cookie: %q", c)
	}
	if c := authutil.FindCookie(resp, "Missing"); c != nil {
		t.Errorf("expected no cookie, got: %q", c)
	}
	if c := authutil.FindCookie(httptest.NewRecorder().Result(), "FedAuth"); c != nil {
		t.Errorf("expected no cookie, got: %q", c)
	}
}

func TestExpiryGuards(t *testing.T) {
	if ttl := authutil.CacheTTL(authutil.ParseExpiry("")); ttl != authutil.FallbackTTL {
		t.Errorf("unknown expiry should use fallback TTL, got %s", ttl)
	}
	if ttl := authutil.CacheTTL(time.Now().Add(-time.Hour)); ttl != 0 {
		t.Errorf("expired credential TTL must be zero, got %s", ttl)
	}
	exp := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	if ttl := authutil.CacheTTL(authutil.ParseExpiry(exp)); ttl < 55*time.Minute || ttl > time.Hour {
		t.Errorf("unexpected TTL: %s", ttl)
	}
}

func TestConfiguredCookieAndDefault(t *testing.T) {
	c := new(AuthCnfg)
	resp := &http.Response{Header: http.Header{"Set-Cookie": []string{"Other=custom", "FedAuth=deleted; Max-Age=0"}}}
	if err := c.ParseConfig([]byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	if got := c.pickCookie(resp); got == nil || got.Name != "Other" {
		t.Fatalf("no name configured: %v", got)
	}
	defaultKey := c.cacheKey("host")
	if err := c.ParseConfig([]byte(`{"adfsCookie":"FedAuth"}`)); err != nil {
		t.Fatal(err)
	}
	if c.pickCookie(resp) != nil || c.cacheKey("host") == defaultKey {
		t.Fatal("explicit FedAuth accepted the default fallback")
	}
}

func TestGoStringHidesSecrets(t *testing.T) {
	cnfg := &AuthCnfg{SiteURL: "https://contoso.com", Username: "user", Password: "secret-password"}
	if s := fmt.Sprintf("%#v", cnfg); strings.Contains(s, "secret-password") {
		t.Errorf("GoString should not expose secrets: %s", s)
	}
}
