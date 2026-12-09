package saml

import (
	"bytes"
	"context"
	"encoding/json"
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
	storage        = cache.New(5*time.Minute, 10*time.Minute)
	loginEndpoints = map[spoEnv]string{
		spoProd:   "login.microsoftonline.com",
		spoGerman: "login.microsoftonline.de",
		spoChina:  "login.chinacloudapi.cn",
		spoUSGov:  "login-us.microsoftonline.com",
		spoUSDef:  "login-us.microsoftonline.com",
	}
)

// GetAuth gets authentication
func GetAuth(c *AuthCnfg) (string, int64, error) {
	return getAuth(context.Background(), c, c.client.Get(nil))
}

func getAuth(ctx context.Context, c *AuthCnfg, client *http.Client) (string, int64, error) {
	host, err := authutil.SiteHost(c.SiteURL)
	if err != nil {
		return "", 0, err
	}

	cacheKey := host + "@" + c.GetStrategy() + "@" + c.Username + "@" + c.Password
	if authToken, exp, found := storage.GetWithExpiration(cacheKey); found {
		return authToken.(string), exp.Unix(), nil
	}

	authCookie, notAfter, err := getSecurityToken(ctx, c, client)
	if err != nil {
		return "", 0, err
	}

	ttl := authutil.CacheTTL(notAfter)
	if ttl > 0 {
		storage.Set(cacheKey, authCookie, ttl)
	}

	return authCookie, time.Now().Add(ttl).Unix(), nil
}

func getSecurityToken(ctx context.Context, c *AuthCnfg, client *http.Client) (string, time.Time, error) {
	// Auth flow requests don't follow redirects, a copy of the client is used
	// so the client of API requests is not affected
	client = authutil.NoRedirect(client)

	loginEndpoint := loginEndpoints[resolveSPOEnv(c.SiteURL)]
	endpoint := fmt.Sprintf("https://%s/GetUserRealm.srf", loginEndpoint)

	params := url.Values{}
	params.Set("login", c.Username)

	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(params.Encode()))
	if err != nil {
		return "", time.Time{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	resp, err := client.Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	data, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", time.Time{}, err
	}

	type userReadlmResponse struct {
		NameSpaceType       string `json:"NameSpaceType"`
		DomainName          string `json:"DomainName"`
		FederationBrandName string `json:"FederationBrandName"`
		CloudInstanceName   string `json:"CloudInstanceName"`
		State               int    `json:"State"`
		UserState           int    `json:"UserState"`
		Login               string `json:"Login"`
		AuthURL             string `json:"AuthURL"`
	}

	userRealm := &userReadlmResponse{}
	if err := json.Unmarshal(data, userRealm); err != nil {
		return "", time.Time{}, err
	}

	if userRealm.NameSpaceType == "" {
		return "", time.Time{}, errors.New("unable to define namespace type for Online authentiation")
	}

	if userRealm.NameSpaceType == "Managed" {
		return getSecurityTokenWithOnline(ctx, c, client)
	}

	if userRealm.NameSpaceType == "Federated" {
		return getSecurityTokenWithAdfs(ctx, userRealm.AuthURL, c, client)
	}

	return "", time.Time{}, fmt.Errorf("unable to resolve namespace authentiation type. Type received: %s", userRealm.NameSpaceType)
}

func getSecurityTokenWithOnline(ctx context.Context, c *AuthCnfg, client *http.Client) (string, time.Time, error) {
	parsedURL, err := url.Parse(c.SiteURL)
	if err != nil {
		return "", time.Time{}, err
	}

	formsEndpoint := fmt.Sprintf("%s://%s/_forms/default.aspx?wa=wsignin1.0", parsedURL.Scheme, parsedURL.Host)
	samlBody, err := templates.OnlineSamlWsfedTemplate(formsEndpoint, c.Username, c.Password)
	if err != nil {
		return "", time.Time{}, err
	}

	loginEndpoint := loginEndpoints[resolveSPOEnv(c.SiteURL)]
	stsEndpoint := fmt.Sprintf("https://%s/extSTS.srf", loginEndpoint)

	req, err := http.NewRequestWithContext(ctx, "POST", stsEndpoint, bytes.NewBuffer([]byte(samlBody)))
	if err != nil {
		return "", time.Time{}, err
	}

	req.Header.Set("Content-Type", "application/soap+xml;charset=utf-8")

	resp, err := client.Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	xmlResponse, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", time.Time{}, err
	}

	type samlAssertion struct {
		Fault    string `xml:"Body>Fault>Reason>Text"`
		Response struct {
			BinaryToken string `xml:"RequestedSecurityToken>BinarySecurityToken"`
			Lifetime    struct {
				Created string `xml:"Created"`
				Expires string `xml:"Expires"`
			} `xml:"Lifetime"`
		} `xml:"Body>RequestSecurityTokenResponse"`
	}
	result := &samlAssertion{}
	if err := xml.Unmarshal(xmlResponse, &result); err != nil {
		return "", time.Time{}, err
	}

	if result.Fault != "" {
		return "", time.Time{}, errors.New(result.Fault)
	}
	if result.Response.BinaryToken == "" {
		return "", time.Time{}, fmt.Errorf("can't extract binary token, STS response status: %d", resp.StatusCode)
	}

	resp, err = postForm(ctx, client, formsEndpoint, result.Response.BinaryToken)
	if err != nil {
		return "", time.Time{}, err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", time.Time{}, err
	}

	return authCookies(resp, authutil.ParseExpiry(result.Response.Lifetime.Expires))
}

// TODO: test the method, it possibly contains issues and extra complexity
func getSecurityTokenWithAdfs(ctx context.Context, adfsURL string, c *AuthCnfg, client *http.Client) (string, time.Time, error) {
	parsedAdfsURL, err := url.Parse(adfsURL)
	if err != nil {
		return "", time.Time{}, err
	}

	// proxyURL, _ := url.Parse("http://127.0.0.1:8888")
	// http.DefaultTransport = &http.Transport{Proxy: http.ProxyURL(proxyURL), TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}

	usernameMixedURL := fmt.Sprintf("%s://%s/adfs/services/trust/13/usernamemixed", parsedAdfsURL.Scheme, parsedAdfsURL.Host)
	samlBody, err := templates.AdfsSamlWsfedTemplate(usernameMixedURL, c.Username, c.Password, "urn:federation:MicrosoftOnline")
	if err != nil {
		return "", time.Time{}, err
	}

	req, err := http.NewRequestWithContext(ctx, "POST", usernameMixedURL, bytes.NewBuffer([]byte(samlBody)))
	if err != nil {
		return "", time.Time{}, err
	}

	req.Header.Set("Content-Type", "application/soap+xml;charset=utf-8")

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
		Response struct {
			Fault string `xml:"Fault>Reason>Text"`
			Token struct {
				Inner      []byte `xml:",innerxml"`
				Conditions struct {
					NotBefore    string `xml:"NotBefore,attr"`
					NotOnOrAfter string `xml:"NotOnOrAfter,attr"`
				} `xml:"Assertion>Conditions"`
			} `xml:"RequestSecurityTokenResponseCollection>RequestSecurityTokenResponse>RequestedSecurityToken"`
		} `xml:"Body"`
	}

	result := &samlAssertion{}
	if err := xml.Unmarshal(res, &result); err != nil {
		return "", time.Time{}, err
	}

	// fmt.Printf("Token: %s", result.Response.Token.Inner)

	if result.Response.Fault != "" {
		return "", time.Time{}, errors.New(result.Response.Fault)
	}

	// parsedURL, err := url.Parse(adfsURL)
	parsedURL, err := url.Parse(c.SiteURL)
	if err != nil {
		return "", time.Time{}, err
	}

	rootSite := fmt.Sprintf("%s://%s", parsedURL.Scheme, parsedURL.Host)
	tokenRequest, err := templates.OnlineSamlWsfedAdfsTemplate(rootSite, string(result.Response.Token.Inner))
	if err != nil {
		return "", time.Time{}, err
	}

	// fmt.Printf("tokenRequest: %s\n", tokenRequest)

	stsEndpoint := "https://login.microsoftonline.com/extSTS.srf" // TODO: mapping

	req, err = http.NewRequestWithContext(ctx, "POST", stsEndpoint, bytes.NewBuffer([]byte(tokenRequest)))
	if err != nil {
		return "", time.Time{}, err
	}

	req.Header.Set("Content-Type", "application/soap+xml;charset=utf-8")

	resp, err = client.Do(req)
	if err != nil {
		return "", time.Time{}, err
	}
	xmlResponse, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", time.Time{}, err
	}

	// fmt.Printf("token: %s\n", xmlResponse)

	type tokenAssertion struct {
		Fault    string `xml:"Body>Fault>Reason>Text"`
		Response struct {
			BinaryToken string `xml:"RequestedSecurityToken>BinarySecurityToken"`
			Lifetime    struct {
				Created string `xml:"Created"`
				Expires string `xml:"Expires"`
			} `xml:"Lifetime"`
		} `xml:"Body>RequestSecurityTokenResponse"`
	}

	tokenResult := &tokenAssertion{}
	if err := xml.Unmarshal(xmlResponse, &tokenResult); err != nil {
		return "", time.Time{}, err
	}

	if tokenResult.Fault != "" {
		return "", time.Time{}, errors.New(tokenResult.Fault)
	}
	if tokenResult.Response.BinaryToken == "" {
		return "", time.Time{}, errors.New("can't extract binary token")
	}

	formsEndpoint := fmt.Sprintf("%s://%s/_forms/default.aspx?wa=wsignin1.0", parsedURL.Scheme, parsedURL.Host)
	resp, err = postForm(ctx, client, formsEndpoint, tokenResult.Response.BinaryToken)
	if err != nil {
		return "", time.Time{}, err
	}
	_, err = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if err != nil {
		return "", time.Time{}, err
	}

	return authCookies(resp, authutil.ParseExpiry(tokenResult.Response.Lifetime.Expires))
}

// postForm posts a binary token to SharePoint sign in endpoint
func postForm(ctx context.Context, client *http.Client, endpoint string, body string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, "POST", endpoint, strings.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return client.Do(req)
}

// authCookies builds Cookie header value from FedAuth and rtFa cookies of SharePoint sign in response.
// Only name=value pairs are used, Set-Cookie attributes are not valid in a Cookie header.
func authCookies(resp *http.Response, expires time.Time) (string, time.Time, error) {
	var authCookie string
	for _, coo := range resp.Cookies() {
		if (coo.Name == "rtFa" || coo.Name == "FedAuth") && authutil.LiveCookie(coo) {
			authCookie += authutil.CookiePair(coo) + "; "
			expires = authutil.FirstExpiry(expires, authutil.CookieExpiry(coo))
		}
	}
	if authCookie == "" {
		return "", time.Time{}, fmt.Errorf("no authentication cookies received from SharePoint sign in, status: %d", resp.StatusCode)
	}
	return authCookie, expires, nil
}
