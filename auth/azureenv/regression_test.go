package azureenv

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Azure/go-autorest/autorest"
	"github.com/Azure/go-autorest/autorest/adal"
)

func TestEnvPathResolving(t *testing.T) {
	dir := t.TempDir()
	privateFile := filepath.Join(dir, "private.json")
	absCert := filepath.Join(t.TempDir(), "abs.pfx")
	data := fmt.Sprintf(`{"siteUrl":"https://contoso.sharepoint.com","env":{"AZURE_CERTIFICATE_PATH":"cert.pfx","AZURE_AUTH_LOCATION":%q}}`, absCert)
	if err := os.WriteFile(privateFile, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}

	c := &AuthCnfg{}
	if err := c.ReadConfig(privateFile); err != nil {
		t.Fatal(err)
	}
	if expected := filepath.Join(dir, "cert.pfx"); c.Env["AZURE_CERTIFICATE_PATH"] != expected {
		t.Errorf("relative path: got %q, expected %q", c.Env["AZURE_CERTIFICATE_PATH"], expected)
	}
	if c.Env["AZURE_AUTH_LOCATION"] != absCert {
		t.Errorf("absolute path: got %q, expected %q", c.Env["AZURE_AUTH_LOCATION"], absCert)
	}

	// Parsing again must not resolve the paths twice
	if err := c.ParseConfig([]byte(`{"env":{"AZURE_TENANT_ID":"tenant"}}`)); err != nil {
		t.Fatal(err)
	}
	if expected := filepath.Join(dir, "cert.pfx"); c.Env["AZURE_CERTIFICATE_PATH"] != expected {
		t.Errorf("repeated parsing: got %q, expected %q", c.Env["AZURE_CERTIFICATE_PATH"], expected)
	}
}

func TestIdentityCapturesAmbientCredentials(t *testing.T) {
	t.Setenv("AZURE_ENVIRONMENT", "")
	t.Setenv("AZURE_CLIENT_ID", "app")
	t.Setenv("AZURE_TENANT_ID", "tenant")
	t.Setenv("AZURE_CLIENT_SECRET", "first")
	c := &AuthCnfg{SiteURL: "https://example.sharepoint.com"}
	before := c.GoString()
	if _, err := c.getAuthorizer(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AZURE_CLIENT_SECRET", "second")
	other := &AuthCnfg{SiteURL: c.SiteURL}
	if before != c.GoString() || before == other.GoString() {
		t.Fatal("digest identity did not follow the authorizer's credentials")
	}
	// A warm lookup cannot require the process environment lock.
	envMu.Lock()
	defer envMu.Unlock()
	done := make(chan error, 1)
	go func() { _, err := c.getAuthorizer(); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("warm authorizer waited for an unrelated environment operation")
	}
}

func TestManagedIdentityRefreshUsesCapturedSecret(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("secret"); got != strings.TrimPrefix(r.URL.Path, "/") {
			t.Error("managed identity refresh used another credential")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"access_token":"token","expires_in":"3600","expires_on":"2147483647","token_type":"Bearer"}`)
	}))
	defer srv.Close()
	for _, key := range []string{"AZURE_ENVIRONMENT", "AZURE_CLIENT_SECRET", "AZURE_CERTIFICATE_PATH", "AZURE_USERNAME", "AZURE_PASSWORD", "AZURE_CLIENT_ID"} {
		t.Setenv(key, "")
	}
	t.Setenv("MSI_SECRET", "ambient")
	for _, secret := range []string{"ambient", "override"} {
		c := &AuthCnfg{SiteURL: "https://example.sharepoint.com", Env: map[string]string{"MSI_ENDPOINT": srv.URL + "/" + secret}}
		if secret == "override" {
			c.Env["MSI_SECRET"] = secret
		}
		a, err := c.getAuthorizer()
		if err != nil {
			t.Fatal(err)
		}
		t.Setenv("MSI_SECRET", "changed")
		token := a.(*autorest.BearerAuthorizer).TokenProvider().(*adal.ServicePrincipalToken)
		if err := token.RefreshWithContext(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func TestConcurrentEnvVars(t *testing.T) {
	const key = "GOSIP_TEST_AZUREENV_VAR"
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			val := fmt.Sprintf("value-%d", i)
			c := &AuthCnfg{Env: map[string]string{key: val}}
			err := withEnv(c.Env, func() error {
				if got := os.Getenv(key); got != val {
					return fmt.Errorf("factory sees %q instead of %q", got, val)
				}
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, set := os.LookupEnv(key); set {
		t.Error("environment variable should be restored")
	}
}

func TestInvalidSiteURL(t *testing.T) {
	c := &AuthCnfg{SiteURL: "not a url"}
	if _, _, err := c.GetAuth(); err == nil {
		t.Error("site URL without host should be an error")
	}
}

func TestGoStringHidesSecrets(t *testing.T) {
	c := &AuthCnfg{SiteURL: "https://contoso.sharepoint.com", Env: map[string]string{
		"AZURE_CLIENT_SECRET": "secret-value",
		"AZURE_CLIENT_ID":     "client",
		"AZURE_TENANT_ID":     "tenant",
	}}
	s := fmt.Sprintf("%#v", c)
	if strings.Contains(s, "secret-value") {
		t.Errorf("GoString should not expose secrets: %s", s)
	}
	for range 5 {
		if s != fmt.Sprintf("%#v", c) {
			t.Fatal("GoString should be stable")
		}
	}
}
