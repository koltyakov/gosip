package azurecert

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Azure/go-autorest/autorest"

	"github.com/koltyakov/gosip/auth/internal/authutil"
)

func TestCertPathResolving(t *testing.T) {
	dir := t.TempDir()
	privateFile := filepath.Join(dir, "private.json")
	absCert := filepath.Join(t.TempDir(), "abs.pfx")

	write := func(certPath string) {
		data := fmt.Sprintf(`{"siteUrl":"https://contoso.sharepoint.com","certPath":%q}`, certPath)
		if err := os.WriteFile(privateFile, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	write("cert.pfx")
	c := &AuthCnfg{}
	if err := c.ReadConfig(privateFile); err != nil {
		t.Fatal(err)
	}
	if expected := filepath.Join(dir, "cert.pfx"); c.CertPath != expected {
		t.Errorf("relative path: got %q, expected %q", c.CertPath, expected)
	}

	// Parsing a config without certPath again must not resolve the path twice
	if err := c.ParseConfig([]byte(`{"siteUrl":"https://contoso.sharepoint.com"}`)); err != nil {
		t.Fatal(err)
	}
	if expected := filepath.Join(dir, "cert.pfx"); c.CertPath != expected {
		t.Errorf("repeated parsing: got %q, expected %q", c.CertPath, expected)
	}

	write(absCert)
	c = &AuthCnfg{}
	if err := c.ReadConfig(privateFile); err != nil {
		t.Fatal(err)
	}
	if c.CertPath != absCert {
		t.Errorf("absolute path: got %q, expected %q", c.CertPath, absCert)
	}

	// Without a private file, paths are used as provided
	c = &AuthCnfg{}
	if err := c.ParseConfig([]byte(fmt.Sprintf(`{"certPath":%q}`, absCert))); err != nil {
		t.Fatal(err)
	}
	if c.CertPath != absCert {
		t.Errorf("parse only: got %q, expected %q", c.CertPath, absCert)
	}
}

// staticAuthorizer sets a fixed bearer token
type staticAuthorizer string

func (a staticAuthorizer) WithAuthorization() autorest.PrepareDecorator {
	return autorest.WithHeader("Authorization", "Bearer "+string(a))
}

func jwtWithClaims(claims string) string {
	enc := base64.RawURLEncoding.EncodeToString
	return enc([]byte(`{"alg":"none"}`)) + "." + enc([]byte(claims)) + ".sig"
}

func TestTokenExpiryGuard(t *testing.T) {
	cases := []struct {
		name   string
		claims string
		ttl    time.Duration
	}{
		{"NoExp", `{}`, authutil.FallbackTTL},
		{"Expired", fmt.Sprintf(`{"exp":%d}`, time.Now().Add(-time.Hour).Unix()), 0},
		{"Valid", fmt.Sprintf(`{"exp":%d}`, time.Now().Add(time.Hour).Unix()), time.Hour - authutil.ExpiryMargin},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &AuthCnfg{SiteURL: "https://expiry-" + strings.ToLower(tc.name) + ".sharepoint.com", TenantID: "t", ClientID: "c"}
			_, exp, err := c.getToken(staticAuthorizer(jwtWithClaims(tc.claims)))
			if err != nil {
				t.Fatal(err)
			}
			ttl := time.Until(time.Unix(exp, 0))
			if ttl > tc.ttl+time.Second || ttl < tc.ttl-5*time.Second {
				t.Errorf("unexpected expiry %s, expected ~%s", ttl, tc.ttl)
			}
			if tc.ttl == 0 {
				next := jwtWithClaims(`{"exp":0,"retry":true}`)
				if got, _, err := c.getToken(staticAuthorizer(next)); err != nil || got != next {
					t.Fatalf("expired token survived in cache: %v", err)
				}
			}
		})
	}
}

func TestInvalidSiteURL(t *testing.T) {
	c := &AuthCnfg{SiteURL: "not a url"}
	if _, _, err := c.GetAuth(); err == nil {
		t.Error("site URL without host should be an error")
	}
	req, _ := http.NewRequest("GET", "http://localhost", nil)
	if err := c.SetAuth(req, nil); err == nil {
		t.Error("site URL without host should be an error")
	}
}

func TestTokenCacheUsesCertificateIdentity(t *testing.T) {
	storage.Flush()
	c := &AuthCnfg{SiteURL: "https://certificates.sharepoint.com", ClientID: "app", TenantID: "tenant", CertPath: "a.pfx"}
	for i, setup := range []struct{ path, pass string }{{"a.pfx", "one"}, {"b.pfx", "one"}, {"b.pfx", "two"}} {
		c.CertPath, c.CertPass = setup.path, setup.pass
		want := jwtWithClaims(fmt.Sprintf(`{"i":%d}`, i))
		got, _, err := c.getToken(staticAuthorizer(want))
		if err != nil || got != want {
			t.Fatalf("credential %d got %q, %v", i, got, err)
		}
	}
}

func TestGoStringHidesSecrets(t *testing.T) {
	c := &AuthCnfg{SiteURL: "https://contoso.sharepoint.com", CertPass: "secret-pass"}
	if s := fmt.Sprintf("%#v", c); strings.Contains(s, "secret-pass") {
		t.Errorf("GoString should not expose secrets: %s", s)
	}
}
