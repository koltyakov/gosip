package azurecreds

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Azure/go-autorest/autorest"

	"github.com/koltyakov/gosip/auth/internal/authutil"
)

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

func TestGoStringHidesSecrets(t *testing.T) {
	c := &AuthCnfg{SiteURL: "https://contoso.sharepoint.com", Password: "secret-pass"}
	if s := fmt.Sprintf("%#v", c); strings.Contains(s, "secret-pass") {
		t.Errorf("GoString should not expose secrets: %s", s)
	}
}
