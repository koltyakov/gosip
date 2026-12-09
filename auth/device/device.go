// Package device implements AAD Device Auth Flow
// See more: https://docs.microsoft.com/en-us/azure/developer/go/azure-sdk-authorization#use-device-token-authentication
// Amongst supported platform versions are:
//   - SharePoint Online + Azure
package device

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Azure/go-autorest/autorest"
	"github.com/Azure/go-autorest/autorest/adal"
	"github.com/Azure/go-autorest/autorest/azure/auth"
	"github.com/koltyakov/gosip"
	"github.com/koltyakov/gosip/auth/internal/authutil"
	"github.com/koltyakov/gosip/cpass"
)

var (
	cacheMu    sync.Mutex                                 // guards tokenCache
	tokenCache = map[string]*adal.ServicePrincipalToken{} // by tokenCacheKey
	flows      authutil.Flows
)

// tokenExpiryMargin is how long before expiry a cached token is refreshed
const tokenExpiryMargin = time.Minute

// AuthCnfg - AAD Device Flow auth config structure
/* Config sample:
{
  "siteUrl": "https://contoso.sharepoint.com/sites/test",
	"clientId": "61367a97-562c-4372-a9ee-b35307abdd26",
	"tenantId": "3f83fe32-29b2-488e-8c3f-c8b7a2e19a2f"
}
*/
type AuthCnfg struct {
	SiteURL  string `json:"siteUrl"`  // SPSite or SPWeb URL, which is the context target for the API calls
	ClientID string `json:"clientId"` // Azure AD App Registration Client ID
	TenantID string `json:"tenantId"` // Azure AD App Registration Tenant ID
}

// ReadConfig reads private config with auth options
func (c *AuthCnfg) ReadConfig(privateFile string) error {
	f, err := os.Open(privateFile)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	byteValue, _ := io.ReadAll(f)
	return c.ParseConfig(byteValue)
}

// ParseConfig parses credentials from a provided JSON byte array content
func (c *AuthCnfg) ParseConfig(byteValue []byte) error {
	return json.Unmarshal(byteValue, &c)
}

// WriteConfig writes private config with auth options
func (c *AuthCnfg) WriteConfig(privateFile string) error {
	config := &AuthCnfg{
		SiteURL:  c.SiteURL,
		ClientID: c.ClientID,
		TenantID: c.TenantID,
	}
	file, _ := json.MarshalIndent(config, "", "  ")
	return os.WriteFile(privateFile, file, 0644)
}

// GetAuth authenticates, receives access token
func (c *AuthCnfg) GetAuth() (string, int64, error) {
	return c.getAuth(context.Background())
}

func (c *AuthCnfg) getAuth(ctx context.Context) (string, int64, error) {
	resource, err := c.resource()
	if err != nil {
		return "", 0, err
	}
	key := c.tokenCacheKey(resource)

	// Even Token() takes ADAL's refresh lock. Read it inside the shared
	// flow so a waiter can cancel while another caller is refreshing.
	return flows.Do(ctx, key, func(work context.Context) (string, int64, error) {
		return c.signIn(work, key, resource)
	})
}

func (c *AuthCnfg) signIn(ctx context.Context, key, resource string) (string, int64, error) {
	token := getCachedToken(key)

	// Check disk cache
	if token == nil {
		if token, _ = c.getTokenDiskCache(resource); token != nil {
			setCachedToken(key, token)
		}
	}

	if token != nil {
		// Return cached token if not expired
		if current := token.Token(); !current.WillExpireIn(tokenExpiryMargin) {
			return current.AccessToken, current.Expires().Unix(), nil
		}
		// Expired, try to refresh
		if err := token.RefreshWithContext(ctx); err == nil {
			// Cache refreshed token
			_ = c.cacheTokenToDisk(token)
			// Return refreshed token
			return token.Token().AccessToken, token.Token().Expires().Unix(), nil
		}
		// Failed to refresh, initiating for the device auth flow
	}

	config := auth.NewDeviceFlowConfig(c.ClientID, c.TenantID)
	config.Resource = resource

	token, err := deviceLogin(ctx, config)
	if err != nil {
		return "", 0, err
	}

	_ = c.cacheTokenToDisk(token)

	setCachedToken(key, token)
	return token.Token().AccessToken, token.Token().Expires().Unix(), nil
}

// resource is the token audience, SharePoint host root
func (c *AuthCnfg) resource() (string, error) {
	host, err := authutil.SiteHost(c.SiteURL)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("https://%s", host), nil
}

// tokenCacheKey identifies a token by resource, tenant and app
func (c *AuthCnfg) tokenCacheKey(resource string) string {
	return fmt.Sprintf("%q@%q@%q", resource, c.TenantID, c.ClientID)
}

func getCachedToken(key string) *adal.ServicePrincipalToken {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	return tokenCache[key]
}

func setCachedToken(key string, token *adal.ServicePrincipalToken) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	tokenCache[key] = token
}

// Use the context-aware operations underlying DeviceFlowConfig.ServicePrincipalToken.
func deviceLogin(ctx context.Context, config auth.DeviceFlowConfig) (*adal.ServicePrincipalToken, error) {
	oauth, err := adal.NewOAuthConfig(config.AADEndpoint, config.TenantID)
	if err != nil {
		return nil, err
	}
	client := &autorest.Client{}
	code, err := adal.InitiateDeviceAuthWithContext(ctx, client, *oauth, config.ClientID, config.Resource)
	if err != nil {
		return nil, err
	}
	if code.Interval == nil {
		return nil, fmt.Errorf("device code response has no polling interval")
	}
	if code.Message != nil {
		log.Print(*code.Message)
	}
	token, err := adal.WaitForUserCompletionWithContext(ctx, client, code)
	if err != nil {
		return nil, err
	}
	return adal.NewServicePrincipalTokenFromManualToken(*oauth, config.ClientID, config.Resource, *token)
}

// GetSiteURL gets SharePoint siteURL
func (c *AuthCnfg) GetSiteURL() string { return c.SiteURL }

// GetStrategy gets auth strategy name
func (c *AuthCnfg) GetStrategy() string { return "device" }

// GoString provides a stable representation of the config for `%#v` formatting.
// gosip caches digests by `%#v` of auth configs; runtime state must not be part of it
// and secrets are represented by a hash only.
// Embedding strategies with additional identity fields must override GoString.
func (c *AuthCnfg) GoString() string {
	return fmt.Sprintf("&device.AuthCnfg{SiteURL:%q, TenantID:%q, ClientID:%q}", c.SiteURL, c.TenantID, c.ClientID)
}

// SetAuth authenticates request
// noinspection GoUnusedParameter
func (c *AuthCnfg) SetAuth(req *http.Request, httpClient *gosip.SPClient) error {
	accessToken, _, err := c.getAuth(req.Context())
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	return nil
}

// === File system token caching helpers === //

// CleanTokenCache removes token information
func (c *AuthCnfg) CleanTokenCache() error {
	resource, err := c.resource()
	if err != nil {
		return err
	}
	key := c.tokenCacheKey(resource)
	return flows.Clear(key, func() error {
		cacheMu.Lock()
		delete(tokenCache, key)
		cacheMu.Unlock()
		path, err := c.getTokenCachePath(resource)
		if err != nil {
			return err
		}
		currentErr := os.Remove(path)
		legacy, err := c.getLegacyTokenCachePath()
		if err != nil {
			return err
		}
		_, legacyErr := c.readTokenFile(legacy, resource)
		switch {
		case legacyErr == nil:
			legacyErr = os.Remove(legacy)
		case errors.Is(legacyErr, errOtherIdentity):
			legacyErr = os.ErrNotExist
		}
		if os.IsNotExist(currentErr) && os.IsNotExist(legacyErr) {
			return currentErr
		}
		if os.IsNotExist(currentErr) {
			currentErr = nil
		}
		if os.IsNotExist(legacyErr) {
			legacyErr = nil
		}
		return errors.Join(currentErr, legacyErr)
	})
}

// cacheTokenToDisk writes serialized token to temporary cache file
func (c *AuthCnfg) cacheTokenToDisk(token *adal.ServicePrincipalToken) error {
	resource, err := c.resource()
	if err != nil {
		return err
	}

	tokenCache, err := token.MarshalJSON()
	if err != nil {
		return err
	}
	tokenCacheE, err := cpass.Cpass("").Encode(string(tokenCache))
	if err != nil {
		return err
	}

	path, err := c.getTokenCachePath(resource)
	if err != nil {
		return err
	}
	return authutil.WriteCacheFile(path, []byte(tokenCacheE))
}

// getTokenDiskCache reads token from temporary cache file.
// Older files are keyed by app only. Check their audience and authority before reuse.
func (c *AuthCnfg) getTokenDiskCache(resource string) (*adal.ServicePrincipalToken, error) {
	path, err := c.getTokenCachePath(resource)
	if err != nil {
		return nil, err
	}
	token, err := c.readTokenFile(path, resource)
	if err == nil {
		return token, nil
	}
	if !os.IsNotExist(err) {
		return nil, err
	}
	legacy, err := c.getLegacyTokenCachePath()
	if err != nil {
		return nil, err
	}
	return c.readTokenFile(legacy, resource)
}

var errOtherIdentity = errors.New("cached token is issued for another resource, tenant or app")

func (c *AuthCnfg) readTokenFile(tokenCachePath string, resource string) (*adal.ServicePrincipalToken, error) {
	tokenCache, err := authutil.ReadCacheFile(tokenCachePath)
	if err != nil {
		return nil, err
	}
	tokenCacheD, err := cpass.Cpass("").Decode(string(tokenCache))
	if err != nil {
		return nil, err
	}
	tokenCache = []byte(tokenCacheD)

	meta := struct {
		ClientID string           `json:"clientID"`
		OAuth    adal.OAuthConfig `json:"oauth"`
		Secret   map[string]any   `json:"secret"`
		Resource string           `json:"resource"`
	}{}
	if err := json.Unmarshal(tokenCache, &meta); err != nil {
		return nil, err
	}
	config := auth.NewDeviceFlowConfig(c.ClientID, c.TenantID)
	expected, err := adal.NewOAuthConfig(config.AADEndpoint, c.TenantID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(meta.OAuth.AuthorityEndpoint.String(), expected.AuthorityEndpoint.String()) || !strings.EqualFold(meta.OAuth.TokenEndpoint.String(), expected.TokenEndpoint.String()) || !strings.EqualFold(strings.TrimSuffix(meta.Resource, "/"), resource) || meta.ClientID != c.ClientID {
		return nil, errOtherIdentity
	}

	if meta.Secret == nil {
		return nil, errors.New("invalid cached device credential")
	}
	token := &adal.ServicePrincipalToken{}
	if err := token.UnmarshalJSON(tokenCache); err != nil {
		return nil, err
	}
	return token, nil
}

// getTokenCachePath gets local file system file path with token cache
func (c *AuthCnfg) getTokenCachePath(resource string) (string, error) {
	name := c.GetStrategy() + "_" + authutil.SafeComponent(c.ClientID) + "_" + authutil.SecretHash(c.tokenCacheKey(resource))
	return authutil.CachePath(name)
}

// getLegacyTokenCachePath gets token cache file path used by older versions
func (c *AuthCnfg) getLegacyTokenCachePath() (string, error) {
	return authutil.CachePath(c.GetStrategy() + "_" + authutil.SafeComponent(c.ClientID))
}
