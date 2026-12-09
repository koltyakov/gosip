package fba

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/patrickmn/go-cache"

	"github.com/koltyakov/gosip/auth/internal/authutil"
	"github.com/koltyakov/gosip/templates"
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
	if authCookie, exp, found := storage.GetWithExpiration(cacheKey); found {
		return authCookie.(string), exp.Unix(), nil
	}

	endpoint := fmt.Sprintf("%s://%s/_vti_bin/authentication.asmx", parsedURL.Scheme, parsedURL.Host)
	soapBody, err := templates.FbaWsTemplate(c.Username, c.Password)
	if err != nil {
		return "", 0, err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewBuffer([]byte(soapBody)))
	if err != nil {
		return "", 0, err
	}

	req.Header.Set("Content-Type", "text/xml;charset=utf-8")

	resp, err := client.Do(req)
	if err != nil {
		return "", 0, err
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()

	res, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", 0, err
	}

	// fmt.Printf("FBA: %s\n", string(res))

	type fbaResponse struct {
		ErrorCode      string `xml:"Body>LoginResponse>LoginResult>ErrorCode"`
		CookieName     string `xml:"Body>LoginResponse>LoginResult>CookieName"`
		TimeoutSeconds int64  `xml:"Body>LoginResponse>LoginResult>TimeoutSeconds"`
	}
	result := &fbaResponse{}
	if err := xml.Unmarshal(res, &result); err != nil {
		return "", 0, fmt.Errorf("unexpected FBA authentication response, status: %d: %w", resp.StatusCode, err)
	}

	switch result.ErrorCode {
	case "NoError":
	case "PasswordNotMatch":
		return "", 0, errors.New("password doesn't match")
	case "":
		return "", 0, fmt.Errorf("unexpected FBA authentication response, status: %d", resp.StatusCode)
	default:
		return "", 0, errors.New(result.ErrorCode)
	}

	cookie := authutil.FindCookie(resp, result.CookieName)
	if cookie == nil {
		return "", 0, fmt.Errorf("no authentication cookie received, status: %d", resp.StatusCode)
	}

	authCookie := authutil.CookiePair(cookie)
	expiry := authutil.FallbackTTL // FBA can omit or return zero for a session timeout
	if result.TimeoutSeconds != 0 {
		expiry = authutil.TTLSeconds(result.TimeoutSeconds)
	}
	if expires := authutil.CookieExpiry(cookie); !expires.IsZero() {
		expiry = min(expiry, authutil.CacheTTL(expires))
	}
	exp := time.Now().Add(expiry).Unix()

	if expiry > 0 {
		storage.Set(cacheKey, authCookie, expiry)
	}

	return authCookie, exp, nil
}
