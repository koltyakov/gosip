// Package azurecert implements AAD Certificate Auth Flow
// See more:
//   - https://docs.microsoft.com/en-us/azure/developer/go/azure-sdk-authorization#use-file-based-authentication
//
// Amongst supported platform versions are:
//   - SharePoint Online + Azure
package azurecert

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Azure/go-autorest/autorest"
	"github.com/Azure/go-autorest/autorest/azure"
	"github.com/Azure/go-autorest/autorest/azure/auth"
	"github.com/koltyakov/gosip"
	"github.com/koltyakov/gosip/auth/internal/authutil"
	"github.com/koltyakov/gosip/cpass"
	"github.com/patrickmn/go-cache"
)

var (
	storage = cache.New(5*time.Minute, 10*time.Minute)
)

// AuthCnfg - AAD Certificate Auth Flow
/* Config sample:
{
	"siteUrl": "https://contoso.sharepoint.com/sites/test",
	"tenantId": "e4d43069-8ecb-49c4-8178-5bec83c53e9d",
	"clientId": "628cc712-c9a4-48f0-a059-af64bdbb4be5",
	"certPath": "cert.pfx",
	"certPass": "password"
}
*/
// Azure AD endpoint is auto-detected from SiteURL:
//  - *.sharepoint.com  -> login.microsoftonline.com (Commercial)
//  - *.sharepoint.us   -> login.microsoftonline.us (GCC High)
//  - *.sharepoint.cn   -> login.chinacloudapi.cn (China)
//  - *.sharepoint.de   -> login.microsoftonline.de (Germany)
type AuthCnfg struct {
	SiteURL  string `json:"siteUrl"`  // SPSite or SPWeb URL, which is the context target for the API calls
	TenantID string `json:"tenantId"` // Azure Tenant ID
	ClientID string `json:"clientId"` // Azure Client ID
	CertPath string `json:"certPath"` // Azure certificate (.pfx) file location, relative to config location or absolute
	CertPass string `json:"certPass"` // Azure certificate export password

	authorizer  autorest.Authorizer
	initMu      authutil.InitLock
	privateFile string
	masterKey   string
}

// ReadConfig reads private config with auth options
func (c *AuthCnfg) ReadConfig(privateFile string) error {
	c.privateFile = privateFile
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
	var fields struct {
		CertPath *string `json:"certPath"`
	}
	if err := json.Unmarshal(byteValue, &fields); err != nil {
		return err
	}
	if err := json.Unmarshal(byteValue, c); err != nil {
		return err
	}
	if fields.CertPath != nil && c.CertPath != "" && c.privateFile != "" && !filepath.IsAbs(c.CertPath) {
		c.CertPath = filepath.Join(filepath.Dir(c.privateFile), c.CertPath)
	}
	c.authorizer = nil
	crypt := cpass.Cpass(c.masterKey)
	secret, err := crypt.Decode(c.CertPass)
	if err == nil {
		c.CertPass = secret
	}
	return nil
}

// WriteConfig writes private config with auth options
func (c *AuthCnfg) WriteConfig(privateFile string) error {
	crypt := cpass.Cpass(c.masterKey)
	secret, err := crypt.Encode(c.CertPass)
	if err != nil {
		return err
	}
	config := &AuthCnfg{
		SiteURL:  c.SiteURL,
		TenantID: c.TenantID,
		ClientID: c.ClientID,
		CertPath: c.CertPath,
		CertPass: secret,
	}
	file, _ := json.MarshalIndent(config, "", "  ")
	return os.WriteFile(privateFile, file, 0644)
}

// SetMasterkey defines custom masterkey
func (c *AuthCnfg) SetMasterkey(masterKey string) { c.masterKey = masterKey }

// GetAuth authenticates, receives access token
func (c *AuthCnfg) GetAuth() (string, int64, error) {
	authorizer, err := c.getAuthorizer()
	if err != nil {
		return "", 0, err
	}
	return c.getToken(authorizer)
}

// getAuthorizer lazily creates the authorizer, safe for concurrent use
func (c *AuthCnfg) getAuthorizer() (autorest.Authorizer, error) {
	mu := c.initMu.Mutex()
	mu.Lock()
	defer mu.Unlock()
	if c.authorizer != nil {
		return c.authorizer, nil
	}

	host, err := authutil.SiteHost(c.SiteURL)
	if err != nil {
		return nil, err
	}
	resource := fmt.Sprintf("https://%s", host)

	config := auth.NewClientCertificateConfig(c.CertPath, c.CertPass, c.ClientID, c.TenantID)
	config.Resource = resource

	// Auto-detect Azure AD endpoint from SharePoint URL
	config.AADEndpoint = getAADEndpoint(host)

	authorizer, err := config.Authorizer()
	if err != nil {
		return nil, err
	}
	c.authorizer = authorizer
	return authorizer, nil
}

// getAADEndpoint returns the Azure AD endpoint based on SharePoint domain
func getAADEndpoint(host string) string {
	switch {
	case strings.HasSuffix(host, ".sharepoint.us"):
		return azure.USGovernmentCloud.ActiveDirectoryEndpoint
	case strings.HasSuffix(host, ".sharepoint.cn"):
		return azure.ChinaCloud.ActiveDirectoryEndpoint
	case strings.HasSuffix(host, ".sharepoint.de"):
		return azure.GermanCloud.ActiveDirectoryEndpoint
	default:
		return azure.PublicCloud.ActiveDirectoryEndpoint
	}
}

// GetSiteURL gets SharePoint siteURL
func (c *AuthCnfg) GetSiteURL() string { return c.SiteURL }

// GetStrategy gets auth strategy name
func (c *AuthCnfg) GetStrategy() string { return "azurecert" }

// GoString provides a stable representation of the config for `%#v` formatting.
// gosip caches digests by `%#v` of auth configs; runtime state must not be part of it
// and secrets are represented by a hash only.
// Embedding strategies with additional identity fields must override GoString.
func (c *AuthCnfg) GoString() string {
	return fmt.Sprintf("&azurecert.AuthCnfg{SiteURL:%q, TenantID:%q, ClientID:%q, CertPath:%q, CertPassHash:%q}", c.SiteURL, c.TenantID, c.ClientID, c.CertPath, authutil.SecretHash(c.CertPass))
}

// SetAuth authenticates request
// noinspection GoUnusedParameter
func (c *AuthCnfg) SetAuth(req *http.Request, httpClient *gosip.SPClient) error {
	authToken, _, err := c.GetAuth()
	if err != nil {
		return err
	}
	// _, err := c.authorizer.WithAuthorization()(preparer{}).Prepare(req)
	req.Header.Set("Authorization", "Bearer "+authToken)
	return err
}

// Getting token with prepare for external usage scenarious
func (c *AuthCnfg) getToken(authorizer autorest.Authorizer) (string, int64, error) {
	// Get from cache
	parsedURL, err := url.Parse(c.SiteURL)
	if err != nil {
		return "", 0, err
	}
	cacheKey := fmt.Sprintf("%q@azurecert@%q@%q@%q@%q", parsedURL.Host, c.TenantID, c.ClientID, c.CertPath, authutil.SecretHash(c.CertPass))
	if accessToken, exp, found := storage.GetWithExpiration(cacheKey); found {
		return accessToken.(string), exp.Unix(), nil
	}

	// Get token
	req, err := http.NewRequest("GET", c.SiteURL, nil)
	if err != nil {
		return "", 0, err
	}
	req, err = authorizer.WithAuthorization()(preparer{}).Prepare(req)
	if err != nil {
		return "", 0, err
	}
	token := strings.Replace(req.Header.Get("Authorization"), "Bearer ", "", 1)
	tt := strings.Split(token, ".")
	if len(tt) != 3 {
		return "", 0, fmt.Errorf("incorrect jwt")
	}
	jsonBytes, err := base64.RawURLEncoding.DecodeString(tt[1])
	if err != nil {
		return "", 0, fmt.Errorf("can't decode jwt base64 string")
	}
	j := struct {
		Exp *int64 `json:"exp"`
	}{}
	_ = json.Unmarshal(jsonBytes, &j)

	ttl := authutil.JWTCacheTTL(j.Exp)
	if ttl > 0 {
		storage.Set(cacheKey, token, ttl)
	}

	return token, time.Now().Add(ttl).Unix(), nil
}

// Preparer implements autorest.Preparer interface
type preparer struct{}

// Prepare satisfies autorest.Preparer interface
func (p preparer) Prepare(req *http.Request) (*http.Request, error) { return req, nil }
