// Package azureenv implements AAD Environment-Based Auth Flow
// See more:
//   - https://docs.microsoft.com/en-us/azure/developer/go/azure-sdk-authorization#use-environment-based-authentication
//   - https://docs.microsoft.com/en-us/sharepoint/dev/solution-guidance/security-apponly-azuread
//   - https://docs.microsoft.com/en-us/azure/active-directory/develop/howto-create-service-principal-portal
//
// Amongst supported platform versions are:
//   - SharePoint Online + Azure
//
// Azure Environment-Based supported strategies:
//   - Client credentials (might not work with SharePoint but require a Certificate-based auth)
//   - Certificate
//   - Username/Password
//   - Managed identity
package azureenv

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/Azure/go-autorest/autorest"
	"github.com/Azure/go-autorest/autorest/azure/auth"
	"github.com/koltyakov/gosip"
	"github.com/koltyakov/gosip/auth/internal/authutil"
	"github.com/koltyakov/gosip/cpass"
)

// AuthCnfg - AAD Environment-Based Auth Flow
// No creds settings in auth config are required, the configuration is happening through environment variables:
// https://docs.microsoft.com/en-us/azure/developer/go/azure-sdk-authorization#use-environment-based-authentication
/* Config sample:
{ "siteUrl": "https://contoso.sharepoint.com/sites/test" }
*/
type AuthCnfg struct {
	SiteURL string            `json:"siteUrl"` // SPSite or SPWeb URL, which is the context target for the API calls
	Env     map[string]string `json:"env"`     // AZURE_ environment variables

	authorizer  autorest.Authorizer
	privateFile string
	initMu      authutil.InitLock
	identity    string
	masterKey   string
}

// envMu serializes snapshots and temporary overrides of the process environment.
var envMu sync.Mutex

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
		Env map[string]string `json:"env"`
	}
	if err := json.Unmarshal(byteValue, &fields); err != nil {
		return err
	}
	if err := json.Unmarshal(byteValue, c); err != nil {
		return err
	}
	crypt := cpass.Cpass(c.masterKey)
	c.authorizer = nil
	c.identity = ""
	for key, val := range fields.Env {
		if (key == "AZURE_AUTH_LOCATION" || key == "AZURE_CERTIFICATE_PATH") && val != "" && c.privateFile != "" && !filepath.IsAbs(val) {
			c.Env[key] = filepath.Join(filepath.Dir(c.privateFile), val)
		}
		if isSecretVar(key) {
			secret, err := crypt.Decode(val)
			if err == nil {
				c.Env[key] = secret
			}
		}
	}
	return nil
}

// isSecretVar checks if environment variable contains a secret
func isSecretVar(key string) bool {
	k := strings.ToLower(key)
	return strings.Contains(k, "_password") || strings.Contains(k, "_secret")
}

// WriteConfig writes private config with auth options
func (c *AuthCnfg) WriteConfig(privateFile string) error {
	config := &AuthCnfg{SiteURL: c.SiteURL}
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

	authorizer, identity, err := c.newAuthorizer(resource)
	if err != nil {
		return nil, err
	}
	c.authorizer = authorizer
	c.identity = identity
	return authorizer, nil
}

// GetSiteURL gets SharePoint siteURL
func (c *AuthCnfg) GetSiteURL() string { return c.SiteURL }

// GetStrategy gets auth strategy name
func (c *AuthCnfg) GetStrategy() string { return "azureenv" }

// GoString provides a stable representation of the config for `%#v` formatting.
// gosip caches digests by `%#v` of auth configs; runtime state must not be part of it
// and secrets are represented by a hash only.
// Embedding strategies with additional identity fields must override GoString.
func (c *AuthCnfg) GoString() string {
	mu := c.initMu.Mutex()
	mu.Lock()
	defer mu.Unlock()
	identity := c.identity
	if identity == "" {
		envMu.Lock()
		identity = envIdentity(c.Env)
		envMu.Unlock()
	}
	return fmt.Sprintf("&azureenv.AuthCnfg{SiteURL:%q, EnvHash:%q}", c.SiteURL, identity)
}

// SetAuth authenticates request
// noinspection GoUnusedParameter
func (c *AuthCnfg) SetAuth(req *http.Request, httpClient *gosip.SPClient) error {
	authorizer, err := c.getAuthorizer()
	if err != nil {
		return err
	}
	if _, _, err := c.getToken(authorizer); err != nil {
		return err
	}
	_, err = authorizer.WithAuthorization()(preparer{}).Prepare(req)
	return err
}

// envIdentity fingerprints the effective environment without exposing arbitrary Env values.
// Call with envMu held, outside a different config's temporary overrides.
func envIdentity(overrides map[string]string) string {
	values := map[string]string{}
	for _, key := range []string{auth.TenantID, auth.AuxiliaryTenantIDs, auth.ClientID, auth.ClientSecret,
		auth.CertificatePath, auth.CertificatePassword, auth.Username, auth.Password, auth.EnvironmentName,
		"AZURE_ENVIRONMENT_FILEPATH", "MSI_ENDPOINT", "MSI_SECRET"} {
		values[key] = os.Getenv(key)
	}
	for key, val := range overrides {
		if runtime.GOOS == "windows" {
			key = strings.ToUpper(key)
		}
		values[key] = val
	}
	raw, _ := json.Marshal(values)
	return authutil.SecretHash(string(raw))
}

func (c *AuthCnfg) newAuthorizer(resource string) (autorest.Authorizer, string, error) {
	var settings auth.EnvironmentSettings
	var identity string
	var msi autorest.Authorizer
	err := withEnv(c.Env, func() error {
		identity = envIdentity(c.Env)
		var err error
		settings, err = auth.GetSettingsFromEnvironment()
		if err != nil {
			return err
		}
		settings.Values[auth.Resource] = resource
		// Ordinary factories only need the snapshot. ADAL's MSI factory also reads the process environment.
		if _, err := settings.GetClientCredentials(); err == nil {
			return nil
		}
		if _, err := settings.GetClientCertificate(); err == nil {
			return nil
		}
		if _, err := settings.GetUsernamePassword(); err == nil {
			return nil
		}
		// GetAuthorizer probes the IMDS endpoint before constructing an MSI
		// token. Construct it directly and let the first request fetch it,
		// after we've restored the process environment.
		token, err := settings.GetMSI().ServicePrincipalToken()
		if err != nil {
			return err
		}
		if secret := os.Getenv("MSI_SECRET"); os.Getenv("MSI_ENDPOINT") != "" && secret != "" {
			// ADAL reads MSI_SECRET again at refresh. Attach the config's secret to that request only.
			sender := autorest.CreateSender()
			token.SetSender(autorest.SenderFunc(func(req *http.Request) (*http.Response, error) {
				req.Header.Set("secret", secret)
				return sender.Do(req)
			}))
		}
		msi = autorest.NewBearerAuthorizer(token)
		return nil
	})
	if err != nil || msi != nil {
		return msi, identity, err
	}
	a, err := settings.GetAuthorizer()
	return a, identity, err
}

func withEnv(vars map[string]string, fn func() error) error {
	envMu.Lock()
	defer envMu.Unlock()
	for key, val := range vars {
		old, present := os.LookupEnv(key)
		if err := os.Setenv(key, val); err != nil {
			return err
		}
		defer func() {
			if present {
				_ = os.Setenv(key, old)
			} else {
				_ = os.Unsetenv(key)
			}
		}()
	}
	return fn()
}

// Getting token with prepare for external usage scenarious
func (c *AuthCnfg) getToken(authorizer autorest.Authorizer) (string, int64, error) {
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
		Exp int64 `json:"exp"`
	}{}
	_ = json.Unmarshal(jsonBytes, &j)
	return token, j.Exp, nil
}

// Preparer implements autorest.Preparer interface
type preparer struct{}

// Prepare satisfies autorest.Preparer interface
func (p preparer) Prepare(req *http.Request) (*http.Request, error) { return req, nil }
