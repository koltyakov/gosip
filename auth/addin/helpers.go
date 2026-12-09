package addin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/patrickmn/go-cache"

	"github.com/koltyakov/gosip/auth/internal/authutil"
)

var (
	stateMu      sync.Mutex // guards configured and discovered realms
	storage      = cache.New(5*time.Minute, 10*time.Minute)
	accEndpoints = map[spoEnv]string{
		spoProd:   "accounts.accesscontrol.windows.net",
		spoGerman: "login.microsoftonline.de",
		spoChina:  "accounts.accesscontrol.chinacloudapi.cn",
		spoUSGov:  "accounts.accesscontrol.windows.net",
		spoUSDef:  "accounts.accesscontrol.windows.net",
	}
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

	cacheKey := fmt.Sprintf("%q@addin@%q@%q@%q", parsedURL.Host, c.ClientID, authutil.SecretHash(c.ClientSecret), c.configuredRealm())
	if accessToken, exp, found := storage.GetWithExpiration(cacheKey); found {
		return accessToken.(string), exp.Unix(), nil
	}

	realm, err := getRealm(ctx, c, client)
	if err != nil {
		return "", 0, err
	}
	c.setRealm(realm)

	authURL, err := getAuthURL(ctx, c, client, realm)
	if err != nil {
		return "", 0, err
	}

	servicePrincipal := "00000003-0000-0ff1-ce00-000000000000" // TODO: move to constants
	resource := fmt.Sprintf("%s/%s@%s", servicePrincipal, parsedURL.Host, realm)
	fullClientID := fmt.Sprintf("%s@%s", c.ClientID, realm)

	params := url.Values{}
	params.Set("grant_type", "client_credentials")
	params.Set("client_id", fullClientID)
	params.Set("client_secret", c.ClientSecret)
	params.Set("resource", resource)

	req, err := http.NewRequestWithContext(ctx, "POST", authURL, strings.NewReader(params.Encode()))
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

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", 0, err
	}

	type getAuthResponse struct {
		// ExpiresOn   int32  `json:"expires_on,string"`
		// NotBefore   int32  `json:"not_before,string"`
		// Resource    string `json:"resource"`
		AccessToken string `json:"access_token"`
		TokenType   string `json:"token_type"`
		ExpiresIn   *int64 `json:"expires_in,string"`
		Error       string `json:"error_description"`
	}

	results := &getAuthResponse{}

	err = json.Unmarshal(data, results)
	if err != nil {
		return "", 0, err
	}

	if results.Error != "" {
		return "", 0, fmt.Errorf("%s", results.Error)
	}
	if results.AccessToken == "" {
		return "", 0, fmt.Errorf("no access token received, status: %d", resp.StatusCode)
	}

	expiry := authutil.FallbackTTL
	if results.ExpiresIn != nil {
		expiry = authutil.TTLSeconds(*results.ExpiresIn)
	}
	exp := time.Now().Add(expiry).Unix()

	if expiry > 0 {
		storage.Set(cacheKey, results.AccessToken, expiry)
	}

	return results.AccessToken, exp, nil
}

func getAuthURL(ctx context.Context, c *AuthCnfg, client *http.Client, realm string) (string, error) {
	accEndpoint := accEndpoints[resolveSPOEnv(c.SiteURL)] // "accounts.accesscontrol.windows.net"
	endpoint := fmt.Sprintf("https://%s/metadata/json/1?realm=%s", accEndpoint, url.QueryEscape(realm))

	cacheKey := endpoint
	if authURL, found := storage.Get(cacheKey); found {
		return authURL.(string), nil
	}

	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		return "", err
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	type getAuthURLResponse struct {
		Endpoints []struct {
			Protocol string `json:"protocol"`
			Location string `json:"location"`
		} `json:"endpoints"`
	}

	results := &getAuthURLResponse{}

	err = json.Unmarshal(data, results)
	if err != nil {
		return "", err
	}

	for _, endpoint := range results.Endpoints {
		if endpoint.Protocol == "OAuth2" {
			storage.Set(cacheKey, endpoint.Location, 60*time.Minute)
			return endpoint.Location, nil
		}
	}

	return "", errors.New("no OAuth2 protocol location found")
}

func getRealm(ctx context.Context, c *AuthCnfg, client *http.Client) (string, error) {
	if realm := c.getRealm(); realm != "" {
		return realm, nil
	}

	parsedURL, err := url.Parse(c.SiteURL)
	if err != nil {
		return "", err
	}

	cacheKey := parsedURL.Host + "@realm" + "@addinonly@" + c.ClientID + "@" + c.ClientSecret
	if realm, found := storage.Get(cacheKey); found {
		return realm.(string), nil
	}

	endpoint := c.SiteURL + "/_vti_bin/client.svc"
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, nil)
	if err != nil {
		return "", err
	}

	req.Header.Set("Authorization", "Bearer ")

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() {
		if resp != nil && resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()

	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return "", err
	}

	authHeader := strings.Join(resp.Header.Values("WWW-Authenticate"), ",")

	if realm := parseRealm(authHeader); realm != "" {
		storage.Set(cacheKey, realm, 60*time.Minute)
		return realm, nil
	}

	return "", errors.New("wasn't able to get Realm")
}

// parseRealm extracts realm from `WWW-Authenticate: Bearer realm="...",client_id="..."` header
func parseRealm(authHeader string) string {
	bearer := false
	for authHeader != "" {
		// A comma inside a quoted parameter is not a challenge separator.
		i, quoted := 0, false
	scan:
		for ; i < len(authHeader); i++ {
			switch authHeader[i] {
			case '\\':
				if quoted && i+1 < len(authHeader) {
					i++
				}
			case '"':
				quoted = !quoted
			case ',':
				if !quoted {
					break scan
				}
			}
		}
		part := strings.TrimSpace(authHeader[:i])
		authHeader = strings.TrimPrefix(authHeader[i:], ",")
		first := strings.IndexAny(part, " \t=")
		if first < 0 {
			bearer = strings.EqualFold(part, "Bearer")
			continue
		}
		rest := strings.TrimSpace(part[first:])
		if !strings.HasPrefix(rest, "=") {
			bearer = strings.EqualFold(part[:first], "Bearer")
			part = rest
		}
		key, value, ok := strings.Cut(part, "=")
		if ok && bearer && strings.EqualFold(strings.TrimSpace(key), "realm") {
			if realm := realmValue(strings.TrimSpace(value)); realm != "" {
				return realm
			}
		}
	}
	return ""
}

// RFC 9110 quoted-pair escapes the next byte, including a quote or backslash.
func realmValue(value string) string {
	if !strings.HasPrefix(value, `"`) {
		return value
	}
	var realm strings.Builder
	for i := 1; i < len(value); i++ {
		switch value[i] {
		case '\\':
			i++
			if i == len(value) {
				return ""
			}
		case '"':
			if i == len(value)-1 {
				return realm.String()
			}
			return ""
		}
		realm.WriteByte(value[i])
	}
	return ""
}

// getRealm reads Realm, which is resolved at runtime when not provided
func (c *AuthCnfg) getRealm() string {
	stateMu.Lock()
	defer stateMu.Unlock()
	return c.Realm
}

// setRealm stores resolved realm, so it's not requested again
func (c *AuthCnfg) setRealm(realm string) {
	stateMu.Lock()
	defer stateMu.Unlock()
	if c.Realm == "" {
		c.Realm = realm
		c.discoveredRealm = realm
	}
}

func (c *AuthCnfg) configuredRealm() string {
	stateMu.Lock()
	defer stateMu.Unlock()
	if c.discoveredRealm == c.Realm {
		return ""
	}
	return c.Realm
}
