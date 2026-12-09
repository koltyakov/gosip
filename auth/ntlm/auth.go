/*
Package ntlm implements NTLM Auth (NTLM handshake)

This type of authentication uses HTTP NTLM handshake in order to obtain authentication header.

Amongst supported platform versions are:
  - On-Premise: 2019, 2016, and 2013
*/
package ntlm

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"

	"github.com/koltyakov/gosip"
	"github.com/koltyakov/gosip/cpass"
)

// AuthCnfg - NTLM auth config structure
/* On-Premises config sample:
{
  "siteUrl": "https://www.contoso.com/sites/test",
  "username": "contoso\\john.doe",
  "password": "this-is-not-a-real-password"
}
or
{
  "siteUrl": "https://www.contoso.com/sites/test",
	"username": "john.doe",
	"domain": "contoso",
  "password": "this-is-not-a-real-password"
}
*/
type AuthCnfg struct {
	SiteURL  string `json:"siteUrl"`  // SPSite or SPWeb URL, which is the context target for the API calls
	Domain   string `json:"domain"`   // AD domain name (optional)
	Username string `json:"username"` // AD user name
	Password string `json:"password"` // AD user password

	masterKey string
	transport *transport
	mux       sync.Mutex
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
	if err := json.Unmarshal(byteValue, &c); err != nil {
		return err
	}

	crypt := cpass.Cpass(c.masterKey)
	pass, err := crypt.Decode(c.Password)
	if err == nil {
		c.Password = pass
	}

	c.Username = qualifyUsername(c.Domain, c.Username)

	return nil
}

// qualifyUsername prefixes a bare username with the domain (DOMAIN\user).
// Usernames that are already qualified (DOMAIN\user or a UPN) are returned unchanged.
func qualifyUsername(domain, username string) string {
	if domain == "" || strings.Contains(username, "\\") || strings.Contains(username, "@") {
		return username
	}
	return domain + "\\" + username
}

// WriteConfig writes private config with auth options
func (c *AuthCnfg) WriteConfig(privateFile string) error {
	crypt := cpass.Cpass(c.masterKey)
	pass, err := crypt.Encode(c.Password)
	if err != nil {
		pass = c.Password
	}
	config := &AuthCnfg{
		SiteURL:  c.SiteURL,
		Username: c.Username,
		Domain:   c.Domain,
		Password: pass,
	}
	file, _ := json.MarshalIndent(config, "", "  ")
	return os.WriteFile(privateFile, file, 0644)
}

// SetMasterkey defines custom masterkey
func (c *AuthCnfg) SetMasterkey(masterKey string) { c.masterKey = masterKey }

// GetAuth authenticates, receives access token
func (c *AuthCnfg) GetAuth() (string, int64, error) { return "", 0, nil }

// GetSiteURL gets siteURL
func (c *AuthCnfg) GetSiteURL() string { return c.SiteURL }

// GetStrategy gets auth strategy name
func (c *AuthCnfg) GetStrategy() string { return "ntlm" }

// baseTransport resolves the transport NTLM negotiation runs over: the client's custom
// transport, or a copy of http.DefaultTransport (proxy, timeouts, TLS settings).
// The copy has its own connection pool: NTLM authenticates connections, which must
// not be reused by clients with other credentials sharing the default transport.
func baseTransport(custom http.RoundTripper) http.RoundTripper {
	if custom != nil {
		return custom
	}
	if def, ok := http.DefaultTransport.(*http.Transport); ok {
		return def.Clone()
	}
	return http.DefaultTransport
}

// GoString provides a stable representation of the config for `%#v` formatting.
// gosip caches digests by `%#v` of auth configs; runtime state (transport, mutex)
// must not be part of it, it's mutated by concurrent requests. Secrets are omitted.
// Embedding strategies with additional identity fields must override GoString.
func (c *AuthCnfg) GoString() string {
	return fmt.Sprintf("&ntlm.AuthCnfg{SiteURL:%q, Domain:%q, Username:%q}", c.SiteURL, c.Domain, c.Username)
}

// SetAuth authenticate request
func (c *AuthCnfg) SetAuth(req *http.Request, httpClient *gosip.SPClient) error {
	// NTLM + Negotiation
	// The client transport is wrapped once under the lock, which every request passes
	// before sending, so concurrent requests only read httpClient.Transport afterwards
	c.mux.Lock()
	if _, wrapped := httpClient.Transport.(*transport); !wrapped {
		c.transport = newTransport(baseTransport(httpClient.Transport))
		httpClient.Transport = c.transport
	}
	c.mux.Unlock()

	// The transport sends these credentials only through the NTLM/Negotiate handshake,
	// never as Basic auth (ntlmssp.Negotiator.AllowBasicAuth is left false)
	req.SetBasicAuth(qualifyUsername(c.Domain, c.Username), c.Password)
	return nil
}
