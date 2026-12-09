// Package ondemand implements On-Demand Auth Flow
// Amongst supported platform versions are:
//   - SharePoint Online
//   - SharePoint On-Premises (cookie-based auths)
package ondemand

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"sync"

	"github.com/koltyakov/gosip"
	"github.com/koltyakov/gosip/auth/internal/authutil"
	"github.com/koltyakov/gosip/cpass"
)

var (
	cacheMu     sync.Mutex              // guards cookieCache
	cookieCache = map[string]*Cookies{} // by site host
	flows       authutil.Flows

	// authFlow is the interactive sign in, replaceable in tests
	authFlow = (*AuthCnfg).onDemandAuthFlow
)

// AuthCnfg - On-Demand auth config structure
/* Config sample:
{
  "siteUrl": "https://contoso.sharepoint.com/sites/test",
}
*/
type AuthCnfg struct {
	SiteURL    string             `json:"siteUrl"`    // SPSite or SPWeb URL, which is the context target for the API calls
	ChromeArgs *map[string]string `json:"chromeArgs"` // Arbitrary parameters to be used with embedded browser (see more: https://www.chromium.org/developers/how-tos/run-chromium-with-flags/, https://peter.sh/experiments/chromium-command-line-switches/)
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
	config := &AuthCnfg{SiteURL: c.SiteURL}
	file, _ := json.MarshalIndent(config, "", "  ")
	return os.WriteFile(privateFile, file, 0644)
}

// GetAuth authenticates, receives access token
func (c *AuthCnfg) GetAuth() (string, int64, error) {
	return c.getAuth(context.Background())
}

func (c *AuthCnfg) getAuth(ctx context.Context) (string, int64, error) {
	host, err := c.cacheKey()
	if err != nil {
		return "", 0, err
	}

	// Check cached cookie per host
	if cookies := getCachedCookies(host); cookies != nil && !cookies.isExpired() {
		return cookies.toString(), cookies.getExpire(), nil
	}

	return flows.Do(ctx, host, func(work context.Context) (string, int64, error) {
		return c.signIn(work, host)
	})
}

func (c *AuthCnfg) signIn(ctx context.Context, host string) (string, int64, error) {
	cookies := getCachedCookies(host)

	// Check disk cache
	if cookies == nil {
		cookies, _ = c.getCookieDiskCache()
	}

	if cookies != nil {
		// Return cached cookie if not expired
		if !cookies.isExpired() {
			setCachedCookies(host, cookies)
			return cookies.toString(), cookies.getExpire(), nil
		}
		// Expired, try to refresh
		refreshed, err := authFlow(c, ctx, cookies)
		if err == nil && refreshed.usable() {
			// Cache refreshed cookie
			_ = c.cacheCookieToDisk(refreshed)
			setCachedCookies(host, refreshed)
			// Return refreshed token
			return refreshed.toString(), refreshed.getExpire(), nil
		}
		// Failed to refresh, initiating for the device auth flow
	}

	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	cookies, err := authFlow(c, ctx, nil)
	if err != nil {
		return "", 0, err
	}
	if !cookies.usable() {
		return "", 0, fmt.Errorf("no live authentication cookies received")
	}

	_ = c.cacheCookieToDisk(cookies)

	setCachedCookies(host, cookies)
	return cookies.toString(), cookies.getExpire(), nil
}

func getCachedCookies(host string) *Cookies {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	return cookieCache[host]
}

func setCachedCookies(host string, cookies *Cookies) {
	cacheMu.Lock()
	defer cacheMu.Unlock()
	cookieCache[host] = cookies
}

func (c *AuthCnfg) argsHash() string {
	if c.ChromeArgs == nil {
		return ""
	}
	args := chromeArgs(*c.ChromeArgs)
	if len(args) == 0 {
		return ""
	}
	raw, _ := json.Marshal(args)
	return authutil.SecretHash(string(raw))
}

func (c *AuthCnfg) cacheKey() (string, error) {
	host, err := authutil.SiteHost(c.SiteURL)
	if err != nil {
		return "", err
	}
	if hash := c.argsHash(); hash != "" {
		return host + "@" + hash, nil
	}
	return host, nil
}

// GetSiteURL gets SharePoint siteURL
func (c *AuthCnfg) GetSiteURL() string { return c.SiteURL }

// GetStrategy gets auth strategy name
func (c *AuthCnfg) GetStrategy() string { return "ondemand" }

// GoString provides a stable representation of the config for `%#v` formatting.
// gosip caches digests by `%#v` of auth configs; runtime state must not be part of it
// and secrets are represented by a hash only.
// Embedding strategies with additional identity fields must override GoString.
func (c *AuthCnfg) GoString() string {
	return fmt.Sprintf("&ondemand.AuthCnfg{SiteURL:%q, ChromeArgsHash:%q}", c.SiteURL, c.argsHash())
}

// SetAuth authenticates request
// noinspection ALL
func (c *AuthCnfg) SetAuth(req *http.Request, httpClient *gosip.SPClient) error {
	authCookie, _, err := c.getAuth(req.Context())
	if err != nil {
		return err
	}
	req.Header.Set("Cookie", authCookie)
	return nil
}

// === File system cookie caching helpers === //

// CleanCookieCache removes cookie information
func (c *AuthCnfg) CleanCookieCache() error {
	cookieCachePath, err := c.getCookieCachePath()
	if err != nil {
		return err
	}
	host, err := c.cacheKey()
	if err != nil {
		return err
	}

	return flows.Clear(host, func() error {
		cacheMu.Lock()
		delete(cookieCache, host)
		cacheMu.Unlock()
		return os.Remove(cookieCachePath)
	})
}

// cacheCookieToDisk writes serialized cookies to temporary cache file
func (c *AuthCnfg) cacheCookieToDisk(cookies *Cookies) error {
	cookieCachePath, err := c.getCookieCachePath()
	if err != nil {
		return err
	}

	cookieCache, err := json.Marshal(cookies)
	if err != nil {
		return err
	}
	cookieCacheE, err := cpass.Cpass("").Encode(string(cookieCache))
	if err != nil {
		return err
	}

	return authutil.WriteCacheFile(cookieCachePath, []byte(cookieCacheE))
}

// getCookieDiskCache reads cookies from temporary cache file
func (c *AuthCnfg) getCookieDiskCache() (*Cookies, error) {
	cookieCachePath, err := c.getCookieCachePath()
	if err != nil {
		return nil, err
	}

	cookieCache, err := authutil.ReadCacheFile(cookieCachePath)
	if err != nil {
		return nil, err
	}
	cookieCacheD, err := cpass.Cpass("").Decode(string(cookieCache))
	if err != nil {
		return nil, err
	}
	cookieCache = []byte(cookieCacheD)

	cookies := &Cookies{}

	if err := json.Unmarshal(cookieCache, &cookies); err != nil {
		return nil, err
	}
	return cookies, nil
}

// getCookieCachePath gets local file system file path with token cache
func (c *AuthCnfg) getCookieCachePath() (string, error) {
	host, err := c.cacheKey()
	if err != nil {
		return "", err
	}
	return authutil.CachePath(c.GetStrategy() + "_" + authutil.SafeComponent(host))
}
