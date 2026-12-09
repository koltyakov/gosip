package tmg

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/patrickmn/go-cache"

	"github.com/koltyakov/gosip/auth/internal/authutil"
)

var (
	storage = cache.New(5*time.Minute, 10*time.Minute)
)

// GetAuth gets authentication
func GetAuth(c *AuthCnfg) (string, int64, error) {
	return getAuth(context.Background(), c, c.client.Get(nil))
}

func getAuth(ctx context.Context, c *AuthCnfg, client *http.Client) (string, int64, error) {
	parsedURL, err := url.Parse(c.SiteURL)
	if err != nil {
		return "", 0, err
	}
	if parsedURL.Host == "" {
		return "", 0, fmt.Errorf("site URL must be absolute, host is missing: %s", c.SiteURL)
	}

	cacheKey := parsedURL.Host + "@" + c.GetStrategy() + "@" + c.Username + "@" + c.Password
	if accessToken, exp, found := storage.GetWithExpiration(cacheKey); found {
		return accessToken.(string), exp.Unix(), nil
	}

	// Auth flow requests don't follow redirects, a copy of the client is used
	// so the client of API requests is not affected
	client = authutil.NoRedirect(client)

	redirect, err := detectCookieAuthURL(ctx, client, c.SiteURL)
	if err != nil {
		return "", 0, err
	}

	endpoint := fmt.Sprintf("%s://%s/CookieAuth.dll?Logon", parsedURL.Scheme, parsedURL.Host)

	// Redirect query is in "GetLogon?curl=Z2F&reason=0&formdir=3" form, values are passed as is
	params, _ := url.ParseQuery(strings.Replace(redirect.RawQuery, "GetLogon?", "", 1))
	params.Set("username", c.Username)
	params.Set("password", c.Password)

	// TODO: keepalive agent for https

	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(params.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()

	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return "", 0, err
	}

	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if strings.HasPrefix(strings.ToLower(c.Name), "cadata") && authutil.LiveCookie(c) {
			cookie = c
			break
		}
	}
	if cookie == nil {
		return "", 0, fmt.Errorf("no authentication cookie received from TMG, status: %d", resp.StatusCode)
	}

	authCookie := authutil.CookiePair(cookie)
	expiry := time.Hour
	if expires := authutil.CookieExpiry(cookie); !expires.IsZero() {
		expiry = min(expiry, authutil.CacheTTL(expires))
	}
	exp := time.Now().Add(expiry).Unix()
	if expiry > 0 {
		storage.Set(cacheKey, authCookie, expiry)
	}

	return authCookie, exp, nil
}

func detectCookieAuthURL(ctx context.Context, client *http.Client, siteURL string) (*url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", siteURL, nil)
	if err != nil {
		return nil, err
	}

	// req.Header.Set("Accept", "text/html,application/xhtml+xml,application/xml;q=0.9,image/webp,image/apng,*/*;q=0.8")
	// req.Header.Set("Upgrade-Insecure-Requests", "1")
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/71.0.3578.98 Safari/537.36")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()

	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return nil, err
	}

	redirect, err := resp.Location()
	if err != nil {
		return nil, err
	}

	return redirect, nil
}
