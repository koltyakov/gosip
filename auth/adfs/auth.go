/*
Package adfs implements ADFS Auth (user credentials authentication)

Amongst supported platform versions are:
  - SharePoint Online (SPO)
  - On-Premise: 2019, 2016, and 2013
*/
package adfs

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/koltyakov/gosip"
	"github.com/koltyakov/gosip/auth/internal/authutil"
	"github.com/koltyakov/gosip/cpass"
)

// AuthCnfg - ADFS auth config structure
/* On-Premises config sample:
{
  "siteUrl": "https://www.contoso.com/sites/test",
  "username": "john.doe@contoso.com",
  "password": "this-is-not-a-real-password",
  "relyingParty": "urn:sharepoint:www",
  "adfsUrl": "https://login.contoso.com",
  "adfsCookie": "FedAuth"
}
*/
/* On-Premises behind WAP config sample:
{
  "siteUrl": "https://www.contoso.com/sites/test",
  "username": "john.doe@contoso.com",
  "password": "this-is-not-a-real-password",
  "relyingParty": "urn:AppProxy:com",
  "adfsUrl": "https://login.contoso.com",
  "adfsCookie": "EdgeAccessCookie"
}
*/
/* SharePoint Online config sample:
{
  "siteUrl": "https://www.contoso.com/sites/test",
  "username": "john.doe@contoso.com",
  "password": "this-is-not-a-real-password"
}
*/
type AuthCnfg struct {
	SiteURL      string `json:"siteUrl"` // SPSite or SPWeb URL, which is the context target for the API calls
	Domain       string `json:"domain"`
	Username     string `json:"username"`
	Password     string `json:"password"`
	RelyingParty string `json:"relyingParty"`
	AdfsURL      string `json:"adfsUrl"`
	AdfsCookie   string `json:"adfsCookie"`

	masterKey     string
	client        authutil.BoundClient
	defaultCookie bool // ParseConfig supplies FedAuth when no cookie name is specified
}

// ReadConfig reads private config with auth options
func (c *AuthCnfg) ReadConfig(privateFile string) error {
	jsonFile, err := os.Open(privateFile)
	if err != nil {
		return err
	}
	defer func() { _ = jsonFile.Close() }()

	byteValue, _ := io.ReadAll(jsonFile)
	return c.ParseConfig(byteValue)
}

// ParseConfig parses credentials from a provided JSON byte array content
func (c *AuthCnfg) ParseConfig(byteValue []byte) error {
	var config struct {
		*AuthCnfg
		Cookie *string `json:"adfsCookie"`
	}
	config.AuthCnfg = c
	if err := json.Unmarshal(byteValue, &config); err != nil {
		return err
	}
	if config.Cookie != nil {
		c.AdfsCookie = *config.Cookie
		c.defaultCookie = false
	}
	crypt := cpass.Cpass(c.masterKey)
	pass, err := crypt.Decode(c.Password)
	if err == nil {
		c.Password = pass
	}

	if c.Domain != "" && !strings.Contains(c.Username, "\\") && !strings.Contains(c.Username, "@") {
		c.Username = c.Domain + "\\" + c.Username
	}

	if c.AdfsCookie == "" {
		c.AdfsCookie = "FedAuth"
		c.defaultCookie = true
	}

	return nil
}

// WriteConfig writes private config with auth options
func (c *AuthCnfg) WriteConfig(privateFile string) error {
	crypt := cpass.Cpass(c.masterKey)
	pass, err := crypt.Encode(c.Password)
	if err != nil {
		pass = c.Password
	}
	config := &AuthCnfg{
		SiteURL:      c.SiteURL,
		Username:     c.Username,
		Domain:       c.Domain,
		Password:     pass,
		RelyingParty: c.RelyingParty,
		AdfsURL:      c.AdfsURL,
		AdfsCookie:   c.configuredCookie(),
	}
	file, _ := json.MarshalIndent(config, "", "  ")
	return os.WriteFile(privateFile, file, 0644)
}

// SetMasterkey defines custom masterkey
func (c *AuthCnfg) SetMasterkey(masterKey string) { c.masterKey = masterKey }

// GetAuth authenticates, receives access token
func (c *AuthCnfg) GetAuth() (string, int64, error) { return GetAuth(c) }

// GetSiteURL gets siteURL
func (c *AuthCnfg) GetSiteURL() string { return c.SiteURL }

// GetStrategy gets auth strategy name
func (c *AuthCnfg) GetStrategy() string { return "adfs" }

// GoString provides a stable representation of the config for `%#v` formatting.
// gosip caches digests by `%#v` of auth configs; runtime state must not be part of it
// and secrets are represented by a hash only.
// Embedding strategies with additional identity fields must override GoString.
func (c *AuthCnfg) GoString() string {
	return fmt.Sprintf("&adfs.AuthCnfg{SiteURL:%q, Domain:%q, Username:%q, RelyingParty:%q, AdfsURL:%q, AdfsCookie:%q, PasswordHash:%q}", c.SiteURL, c.Domain, c.Username, c.RelyingParty, c.AdfsURL, c.configuredCookie(), authutil.SecretHash(c.Password))
}

func (c *AuthCnfg) configuredCookie() string {
	if c.defaultCookie && c.AdfsCookie == "FedAuth" {
		return ""
	}
	return c.AdfsCookie
}

// SetAuth authenticate request
// noinspection GoUnusedParameter
func (c *AuthCnfg) SetAuth(req *http.Request, httpClient *gosip.SPClient) error {
	client := c.client.Get(httpClient)
	authCookie, _, err := getAuth(req.Context(), c, client)
	if err != nil {
		return err
	}
	req.Header.Set("Cookie", authCookie)
	return nil
}
