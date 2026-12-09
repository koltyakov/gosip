package device

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Azure/go-autorest/autorest/adal"

	"github.com/koltyakov/gosip/auth/internal/authutil"
	"github.com/koltyakov/gosip/cpass"
)

func manualToken(t *testing.T, clientID, resource string) *adal.ServicePrincipalToken {
	t.Helper()
	oauth, err := adal.NewOAuthConfig("https://login.microsoftonline.com", "tenant")
	if err != nil {
		t.Fatal(err)
	}
	token, err := adal.NewServicePrincipalTokenFromManualToken(*oauth, clientID, resource, adal.Token{
		AccessToken: "access-" + resource,
		ExpiresOn:   json.Number(fmt.Sprintf("%d", time.Now().Add(time.Hour).Unix())),
		Resource:    resource,
		Type:        "Bearer",
	})
	if err != nil {
		t.Fatal(err)
	}
	return token
}

func TestDiskCacheIsBoundToResource(t *testing.T) {
	isolateCache(t)

	siteA := &AuthCnfg{SiteURL: "https://a.sharepoint.com/sites/x", ClientID: "app", TenantID: "tenant"}
	siteB := &AuthCnfg{SiteURL: "https://b.sharepoint.com/sites/x", ClientID: "app", TenantID: "tenant"}

	// Token cache file written by older versions is keyed by app only
	raw, err := manualToken(t, "app", "https://a.sharepoint.com").MarshalJSON()
	if err != nil {
		t.Fatal(err)
	}
	enc, err := cpass.Cpass("").Encode(string(raw))
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := siteA.getLegacyTokenCachePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := authutil.WriteCacheFile(legacy, []byte(enc)); err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS != "windows" {
		if err := os.Chmod(legacy, 0644); err != nil {
			t.Fatal(err)
		}
	}
	if token, err := siteA.getTokenDiskCache("https://a.sharepoint.com"); err != nil || token.Token().AccessToken != "access-https://a.sharepoint.com" {
		t.Errorf("legacy token should be used for the same resource: %v", err)
	}
	if runtime.GOOS != "windows" {
		if info, err := os.Stat(legacy); err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("legacy file mode: %v, %v", info, err)
		}
	}
	differentTenant := *siteA
	differentTenant.TenantID = "other"
	if _, err := differentTenant.getTokenDiskCache("https://a.sharepoint.com"); err == nil {
		t.Fatal("accepted a legacy token from a different authority")
	}
	if err := differentTenant.CleanTokenCache(); !os.IsNotExist(err) {
		t.Fatalf("clean unrelated tenant: %v", err)
	}
	if _, err := siteB.getTokenDiskCache("https://b.sharepoint.com"); err == nil {
		t.Error("token of another resource should not be used")
	}

	// New cache files are keyed by resource, tenant and app
	if err := siteB.cacheTokenToDisk(manualToken(t, "app", "https://b.sharepoint.com")); err != nil {
		t.Fatal(err)
	}
	if token, err := siteB.getTokenDiskCache("https://b.sharepoint.com"); err != nil || token.Token().AccessToken != "access-https://b.sharepoint.com" {
		t.Errorf("cached token should be read: %v", err)
	}
	otherTenant := &AuthCnfg{SiteURL: siteB.SiteURL, ClientID: "app", TenantID: "other"}
	otherPath, err := otherTenant.getTokenCachePath("https://b.sharepoint.com")
	if err != nil {
		t.Fatal(err)
	}
	path, err := siteB.getTokenCachePath("https://b.sharepoint.com")
	if err != nil {
		t.Fatal(err)
	}
	if path == otherPath {
		t.Error("token cache path should depend on tenant")
	}

	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("token cache file permissions: %o", perm)
		}
		dirInfo, err := os.Stat(filepath.Dir(path))
		if err != nil {
			t.Fatal(err)
		}
		if perm := dirInfo.Mode().Perm(); perm != 0o700 {
			t.Errorf("token cache folder permissions: %o", perm)
		}
	}

	// Disk cached token is served from memory afterwards
	token, _, err := siteB.GetAuth()
	if err != nil || token != "access-https://b.sharepoint.com" {
		t.Errorf("unexpected token %q: %v", token, err)
	}
	if getCachedToken(siteB.tokenCacheKey("https://b.sharepoint.com")) == nil {
		t.Error("disk cached token should be put to memory cache")
	}
	if err := siteB.CleanTokenCache(); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("cleaning site B removed site A's token: %v", err)
	}
	if err := siteA.CleanTokenCache(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("matching legacy token still exists: %v", err)
	}
}

func TestCacheFilenameAndRemovalError(t *testing.T) {
	isolateCache(t)
	c := &AuthCnfg{SiteURL: "https://a.sharepoint.com", ClientID: `a/../../other\app`, TenantID: "tenant"}
	path, err := c.getTokenCachePath("https://a.sharepoint.com")
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := c.getLegacyTokenCachePath()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{path, legacy} {
		if filepath.Dir(p) != filepath.Join(os.TempDir(), "gosip") || strings.ContainsAny(filepath.Base(p), `/\`) {
			t.Fatalf("unsafe cache path: %q", p)
		}
	}
	if err := os.Mkdir(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	if err := authutil.WriteCacheFile(path, []byte("remove me")); err != nil {
		t.Fatal(err)
	}
	if err := c.CleanTokenCache(); err == nil || os.IsNotExist(err) {
		t.Fatalf("legacy cache failure was hidden: %v", err)
	}
}

func TestConcurrentGetAuth(t *testing.T) {
	isolateCache(t)
	c := &AuthCnfg{SiteURL: "https://concurrent.sharepoint.com", ClientID: "app", TenantID: "tenant"}
	if err := c.cacheTokenToDisk(manualToken(t, "app", "https://concurrent.sharepoint.com")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if token, _, err := c.GetAuth(); err != nil || !strings.HasPrefix(token, "access-") {
				t.Errorf("unexpected token %q: %v", token, err)
			}
		})
	}
	wg.Wait()
	if err := c.CleanTokenCache(); err != nil {
		t.Fatal(err)
	}
}

func TestClearAndCancelDuringRefresh(t *testing.T) {
	isolateCache(t)
	c := &AuthCnfg{SiteURL: "https://refresh.sharepoint.com", ClientID: "app", TenantID: "tenant"}
	resource := c.SiteURL
	oauth, err := adal.NewOAuthConfig("https://login.microsoftonline.com", c.TenantID)
	if err != nil {
		t.Fatal(err)
	}
	token, err := adal.NewServicePrincipalTokenFromManualToken(*oauth, c.ClientID, resource, adal.Token{ExpiresOn: "1"})
	if err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		release := make(chan struct{})
		token.SetCustomRefreshFunc(func(ctx context.Context, _ string) (*adal.Token, error) {
			select {
			case <-release:
				return &adal.Token{AccessToken: "fresh", ExpiresOn: "4102444800"}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		})
		key := c.tokenCacheKey(resource)
		setCachedToken(key, token)
		go func() {
			if got, _, err := c.GetAuth(); err != nil || got != "fresh" {
				t.Errorf("refresh: %q, %v", got, err)
			}
		}()
		synctest.Wait()
		ctx, cancel := context.WithCancel(t.Context())
		waiter := make(chan error, 1)
		go func() { _, _, err := c.getAuth(ctx); waiter <- err }()
		synctest.Wait()
		cancel()
		if err := <-waiter; err != context.Canceled {
			t.Fatalf("cancelled waiter: %v", err)
		}
		go func() {
			if err := c.CleanTokenCache(); err != nil {
				t.Error(err)
			}
		}()
		synctest.Wait()
		close(release)
		synctest.Wait()
		if getCachedToken(key) != nil {
			t.Fatal("completed clear left a memory credential")
		}
		if _, err := c.getTokenDiskCache(resource); !os.IsNotExist(err) {
			t.Fatalf("disk cache after clear: %v", err)
		}
	})
}

func TestInvalidSiteURL(t *testing.T) {
	c := &AuthCnfg{SiteURL: "not a url", ClientID: "app"}
	if _, _, err := c.GetAuth(); err == nil {
		t.Error("site URL without host should be an error")
	}
}

func isolateCache(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(key, dir)
	}
}
