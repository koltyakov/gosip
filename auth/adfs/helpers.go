package adfs

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/patrickmn/go-cache"

	"github.com/koltyakov/gosip/auth/internal/authutil"
	"github.com/koltyakov/gosip/templates"
)

var (
	storage = cache.New(5*time.Minute, 10*time.Minute)
)

// wapCookieTTL is EdgeAccessCookie cache lifetime, WAP doesn't provide the expiry
const wapCookieTTL = 30 * time.Minute // ToDO: move to settings or dynamically get

// GetAuth gets authentication
func GetAuth(c *AuthCnfg) (string, int64, error) {
	return getAuth(context.Background(), c, c.client.Get(nil))
}

func getAuth(ctx context.Context, c *AuthCnfg, client *http.Client) (string, int64, error) {
	host, err := authutil.SiteHost(c.SiteURL)
	if err != nil {
		return "", 0, err
	}

	cacheKey := c.cacheKey(host)
	if authCookie, exp, found := storage.GetWithExpiration(cacheKey); found {
		return authCookie.(string), exp.Unix(), nil
	}

	var authCookie string
	var expires time.Time
	if c.AdfsCookie == "EdgeAccessCookie" {
		authCookie, expires, err = wapAuthFlow(ctx, c, client)
	} else {
		authCookie, expires, err = adfsAuthFlow(ctx, c, client, "")
	}
	if err != nil {
		return "", 0, err
	}
	ttl := authutil.CacheTTL(expires)
	exp := time.Now().Add(ttl).Unix()
	if ttl > 0 {
		storage.Set(cacheKey, authCookie, ttl)
	}

	return authCookie, exp, nil
}

func adfsAuthFlow(ctx context.Context, c *AuthCnfg, client *http.Client, edgeCookie string) (string, time.Time, error) {
	parsedAdfsURL, err := url.Parse(c.AdfsURL)
	if err != nil {
		return "", time.Time{}, err
	}

	usernameMixedURL := fmt.Sprintf("%s://%s/adfs/services/trust/13/usernamemixed", parsedAdfsURL.Scheme, parsedAdfsURL.Host)
	samlBody, err := templates.AdfsSamlWsfedTemplate(usernameMixedURL, c.Username, c.Password, c.RelyingParty)
	if err != nil {
		return "", time.Time{}, err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", usernameMixedURL, bytes.NewBuffer([]byte(samlBody)))
	if err != nil {
		return "", time.Time{}, err
	}

	req.Header.Set("Content-Type", "application/soap+xml;charset=utf-8")
	if edgeCookie != "" {
		req.Header.Set("Cookie", edgeCookie)
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	res, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", time.Time{}, err
	}

	// fmt.Printf("ADFS: %s\n", string(res))

	type samlAssertion struct {
		Fault    string `xml:"Body>Fault>Reason>Text"`
		Response struct {
			Token struct {
				Inner      []byte `xml:",innerxml"`
				Conditions struct {
					NotBefore    string `xml:"NotBefore,attr"`
					NotOnOrAfter string `xml:"NotOnOrAfter,attr"`
				} `xml:"Assertion>Conditions"`
			} `xml:"RequestedSecurityToken"`
			// This is for WPA (urn:AppProxy:com)
			Lifetime struct {
				Created string `xml:"Created"`
				Expires string `xml:"Expires"`
			} `xml:"Lifetime"`
		} `xml:"Body>RequestSecurityTokenResponseCollection>RequestSecurityTokenResponse"`
	}
	result := &samlAssertion{}
	if err := xml.Unmarshal(res, &result); err != nil {
		return "", time.Time{}, err
	}

	if result.Fault != "" {
		return "", time.Time{}, errors.New(result.Fault)
	}

	created := result.Response.Token.Conditions.NotBefore
	if created == "" {
		created = result.Response.Lifetime.Created
	}

	expires := result.Response.Token.Conditions.NotOnOrAfter
	if expires == "" {
		expires = result.Response.Lifetime.Expires
	}

	wresult, err := templates.AdfsSamlTokenTemplate(result.Response.Token.Inner, created, expires, c.RelyingParty)
	if err != nil {
		return "", time.Time{}, err
	}

	parsedURL, err := url.Parse(c.SiteURL)
	if err != nil {
		return "", time.Time{}, err
	}

	rootSiteURL := fmt.Sprintf("%s://%s", parsedURL.Scheme, parsedURL.Host)

	params := url.Values{}
	params.Set("wa", "wsignin1.0")
	params.Set("wctx", rootSiteURL+"/_layouts/Authenticate.aspx?Source=%2F")
	params.Set("wresult", wresult)

	req, err = http.NewRequestWithContext(ctx, "POST", rootSiteURL+"/_trust/", strings.NewReader(params.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if edgeCookie != "" {
		req.Header.Set("Cookie", edgeCookie)
	}

	// The sign in response is a redirect with FedAuth cookie, it must not be followed
	resp, err = authutil.NoRedirect(client).Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", time.Time{}, err
	}

	cookie := c.pickCookie(resp)
	if cookie == nil {
		return "", time.Time{}, fmt.Errorf("no authentication cookie received from SharePoint sign in, status: %d", resp.StatusCode)
	}

	return authutil.CookiePair(cookie), authutil.FirstExpiry(authutil.ParseExpiry(expires), authutil.CookieExpiry(cookie)), nil
}

func (c *AuthCnfg) pickCookie(resp *http.Response) *http.Cookie {
	name := c.configuredCookie()
	if name == "" {
		if fed := authutil.FindCookie(resp, "FedAuth"); fed != nil {
			return fed
		}
	}
	return authutil.FindCookie(resp, name)
}

// WAP auth flow - TODO: refactor
func wapAuthFlow(ctx context.Context, c *AuthCnfg, client *http.Client) (string, time.Time, error) {
	// Disabling redirect so response 302 location can be resolved,
	// a copy is used so the client of API requests is not affected
	noRedirectClient := authutil.NoRedirect(client)

	req, err := http.NewRequestWithContext(ctx, "GET", c.SiteURL, nil)
	if err != nil {
		return "", time.Time{}, err
	}
	resp, err := noRedirectClient.Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", time.Time{}, err
	}

	// Response location with WAP login endpoint is used to send form auth request
	redirect, err := resp.Location()
	if err != nil {
		return "", time.Time{}, err
	}

	redirectURL := redirect.String()

	params := url.Values{}
	params.Set("UserName", c.Username)
	params.Set("Password", c.Password)
	params.Set("AuthMethod", "FormsAuthentication")

	req, err = http.NewRequestWithContext(ctx, "POST", redirectURL, strings.NewReader(params.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err = noRedirectClient.Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", time.Time{}, err
	}

	// Request to redirect URL using MSISAuth
	req, err = http.NewRequestWithContext(ctx, "GET", redirectURL, nil)
	if err != nil {
		return "", time.Time{}, err
	}
	msisAuthCookie := authutil.FindCookie(resp, "MSISAuth")

	if msisAuthCookie == nil {
		err = errors.New("msisAuthCookie is empty, that might be the result of incorrect username and password")
		return "", time.Time{}, err
	}

	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/71.0.3578.98 Safari/537.36")
	req.Header.Set("Cookie", authutil.CookiePair(msisAuthCookie))

	resp, err = noRedirectClient.Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", time.Time{}, err
	}

	// Yet another redirect using JWT at this point (spUrl?authToken=JWT&client-request-id=)
	redirect, err = resp.Location()
	if err != nil {
		return "", time.Time{}, err
	}
	redirectURL = redirect.String()

	req, err = http.NewRequestWithContext(ctx, "GET", redirectURL, nil)
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/71.0.3578.98 Safari/537.36")
	// req.Header.Set("Cookie", authutil.CookiePair(msisAuthCookie)) // brakes it all

	resp, err = noRedirectClient.Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", time.Time{}, err
	}

	edge := authutil.FindCookie(resp, "EdgeAccessCookie")
	if edge == nil {
		return "", time.Time{}, fmt.Errorf("no EdgeAccessCookie received from WAP, status: %d", resp.StatusCode)
	}

	authCookie := authutil.CookiePair(edge)
	expires := authutil.CookieExpiry(edge)
	if expires.IsZero() {
		expires = time.Now().Add(wapCookieTTL)
	}

	// ADFS behind WAP scenario, similar to the ordinary ADFS but requires EdgeAccessCookie
	if redirect, err := resp.Location(); err == nil {
		if strings.Contains(redirect.String(), "/_layouts/15/Authenticate.aspx") {
			redirectURL = redirect.String()

			req, err = http.NewRequestWithContext(ctx, "GET", redirectURL, nil)
			if err != nil {
				return "", time.Time{}, err
			}
			req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/71.0.3578.98 Safari/537.36")
			req.Header.Set("Cookie", authCookie)

			follow := *client
			follow.CheckRedirect = nil
			resp, err = follow.Do(req) // final URL contains the relying party
			if err != nil {
				return "", time.Time{}, err
			}
			_, err = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				return "", time.Time{}, err
			}

			cc := &AuthCnfg{
				SiteURL:      c.SiteURL,
				Username:     c.Username,
				Password:     c.Password,
				AdfsURL:      c.AdfsURL,
				RelyingParty: resp.Request.URL.Query().Get("wtrealm"),
				AdfsCookie:   "FedAuth",
			}

			fedAuthCookie, expire, err := adfsAuthFlow(ctx, cc, client, authCookie)
			if err != nil {
				return "", time.Time{}, err
			}

			expires = authutil.FirstExpiry(expires, expire)
			authCookie += "; " + fedAuthCookie
		}
	}

	return authCookie, expires, nil
}

// CleanAuthCache removes auth cache
func (c *AuthCnfg) CleanAuthCache() error {
	parsedURL, err := url.Parse(c.SiteURL)
	if err != nil {
		return err
	}
	cacheKey := c.cacheKey(parsedURL.Host)
	storage.Delete(cacheKey)
	return nil
}

func (c *AuthCnfg) cacheKey(host string) string {
	return fmt.Sprintf("%q@adfs@%q@%q@%q@%q@%q", host, c.Username, authutil.SecretHash(c.Password), c.AdfsURL, c.RelyingParty, c.configuredCookie())
}
