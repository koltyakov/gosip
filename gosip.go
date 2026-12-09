/*
Package gosip is pure Go library for dealing with SharePoint unattended authentication and API consumption.

It supports a variety of different authentication strategies such as:
  - SAML based with user credentials
  - Add-in only permissions
  - Azure AD auth strategies (via extensions https://go.spflow.com/auth/custom-auth)
  - ADFS user credentials
  - NTLM/NTLM v2 windows auth
  - Auth to SharePoint behind a reverse proxy (TMG, WAP)
  - Form-based authentication (FBA)
  - Web login/On-Demand auth (via extension https://go.spflow.com/auth/custom-auth/on-demand)

Amongst supported platform versions are:
  - SharePoint Online (SPO)
  - On-Premise: 2019, 2016, and 2013
*/
package gosip

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const version = "1.0.0"

// Default header values (exported for internal reuse across packages)
const (
	// DefaultAccept is the generic JSON Accept used when callers didn't specify one
	DefaultAccept = "application/json"
	// DefaultAcceptVerbose is the SP2013-compatible verbose JSON Accept used by API helpers
	DefaultAcceptVerbose = "application/json;odata=verbose"
	// DefaultContentTypeVerbose is the verbose JSON Content-Type used by API helpers
	DefaultContentTypeVerbose = "application/json;odata=verbose;charset=utf-8"
)

// AuthCnfg is an abstract auth config interface,
// allows different authentications strategies' dependency injection
type AuthCnfg interface {
	// GetAuth Authentication initializer (token/cookie/header, expiration, error)
	// to support capability for exposing tokens for external tools
	// e.g. as of this sample project https://github.com/koltyakov/spvault
	GetAuth() (string, int64, error)

	// SetAuth Authentication middleware fabric
	// applies round tripper or enriches requests with authentication and metadata
	SetAuth(req *http.Request, client *SPClient) error

	ParseConfig(jsonConf []byte) error  // Parses credentials from a provided JSON byte array content
	ReadConfig(configPath string) error // Reads credentials from storage

	GetSiteURL() string  // SiteURL getter method
	GetStrategy() string // Strategy code getter

	// WriteConfig(configPath string) error // Writes credential to storage // considering remove the method from interface
}

// SPClient : SharePoint HTTP client struct
type SPClient struct {
	http.Client
	AuthCnfg   AuthCnfg // authentication configuration interface
	ConfigPath string   // private.json location path, optional when AuthCnfg is provided with creds explicitly

	RetryPolicies map[int]int   // allows redefining error state requests retry policies
	Hooks         *HookHandlers // hook handlers definition
}

// SPError represents a SharePoint HTTP error with status code and body
type SPError struct {
	StatusCode int
	Status     string
	Body       string
}

func (e *SPError) Error() string {
	// Preserve existing error message format
	return fmt.Sprintf("%s :: %s", e.Status, e.Body)
}

// Execute : SharePoint HTTP client
// is a wrapper for standard http.Client' `Do` method, injects authorization tokens, etc.
func (c *SPClient) Execute(req *http.Request) (*http.Response, error) {
	// Prepare a safe body replay strategy before attempts begin
	if err := prepareRequestBody(req); err != nil {
		c.onError(req, time.Now(), 0, err)
		return nil, err
	}
	rebuild := req.GetBody // the body is rebuilt for every attempt

	managedDigest := "" // X-RequestDigest injected by the client
	digestRenewed := false

	for {
		reqTime := time.Now()

		// Apply authentication flow
		if res, err := c.applyAuth(req); err != nil {
			closeRequestBody(req)
			c.onError(req, reqTime, 0, err)
			return res, err
		}

		// Setup request default headers
		injectedDigest, err := c.applyHeaders(req)
		if err != nil {
			// An error might occur only when calling for the digest
			res := &http.Response{
				Status:     "400 Bad Request",
				StatusCode: 400,
				Request:    req,
			}
			closeRequestBody(req)
			c.onError(req, reqTime, 0, err)
			return res, err
		}
		if injectedDigest != "" {
			managedDigest = injectedDigest
		}

		c.onRequest(req, reqTime, 0, nil)
		reqTime = time.Now() // update request time to exclude auth-related timings

		// Prepare body for this attempt, it decides whether the request can be replayed
		body, err := setAttemptBody(req, rebuild)
		if err != nil {
			c.onError(req, reqTime, 0, err)
			return nil, err
		}

		// Sending actual request to SharePoint API/resource.
		// Every attempt is sent as a copy of the request: a transport might still use a request
		// after its response is closed, the request is changed for the next attempt meanwhile.
		resp, err := c.Do(wireRequest(req))

		// Hooks don't get the body sent, it might still be read by the transport;
		// a fresh body is set for a retry. A stream stays on the request.
		if body.replayable() && req.Body != nil && req.Body != http.NoBody {
			req.Body = http.NoBody
		}

		// retry prepares the next attempt, a fresh body is set after OnRetry
		retry := func(statusCode int) (bool, error) {
			c.onRetry(req, reqTime, statusCode, nil)
			e := body.next(req)
			return e == nil, e
		}

		if err != nil {
			// Retry only for NTLM, a response comes with an error when a redirect is rejected by CheckRedirect
			if c.AuthCnfg.GetStrategy() == "ntlm" && body.replayable() && c.shouldRetry(req, resp, 5) {
				statusCode := 400
				if resp != nil {
					statusCode = resp.StatusCode
				}
				if ok, e := retry(statusCode); ok {
					continue
				} else if e != nil {
					return resp, e
				}
			}
			c.onError(req, reqTime, 0, err)
			return resp, err
		}

		// A managed digest rejected by SharePoint (e.g. expired) is dropped from the cache, the request
		// is repeated with a renewed digest once. This goes before retry policies: the rejected digest
		// would be rejected again.
		if c.isManagedDigestRejected(req, resp, managedDigest) {
			invalidateDigest(c, managedDigest)
			req.Header.Del("X-RequestDigest") // a further attempt gets a renewed digest
			if !digestRenewed && body.replayable() && req.Header.Get("X-Gosip-NoRetry") != "true" && req.Context().Err() == nil {
				digestRenewed = true
				_ = resp.Body.Close()
				n, _ := strconv.Atoi(req.Header.Get("X-Gosip-Retry"))
				req.Header.Set("X-Gosip-Retry", strconv.Itoa(n+1))
				if ok, e := retry(resp.StatusCode); ok {
					continue
				} else if e != nil {
					return resp, e
				}
			}
		}

		// Wait and retry after a delay for error state responses, due to retry policies.
		// A streamed body can't be replayed, such a request isn't retried.
		if retries := c.getRetryPolicy(resp.StatusCode); retries > 0 && body.replayable() {
			// Register retry in OnError hook for throttling
			if resp.StatusCode == 429 {
				noRetry := req.Header.Get("X-Gosip-NoRetry")
				retry, _ := strconv.Atoi(req.Header.Get("X-Gosip-Retry"))
				if retry < retries && noRetry != "true" {
					c.onError(req, reqTime, resp.StatusCode, nil)
				}
			}

			// When it should, shouldRetry not only checks but waits before a retry
			if c.shouldRetry(req, resp, retries) {
				// A managed digest might be the cause of a retried 403, the retry gets a renewed one
				if resp.StatusCode == http.StatusForbidden && sentManagedDigest(req, resp, managedDigest) {
					invalidateDigest(c, managedDigest)
					req.Header.Del("X-RequestDigest")
				}
				if ok, e := retry(resp.StatusCode); ok {
					continue
				} else if e != nil {
					return resp, e
				}
			}
		}

		// Return meaningful error message
		var outErr error
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			details := readResponseBody(resp)
			bodyText := string(details)
			// Unescape unicode-escaped error messages for non Latin languages
			if unescaped, e := strconv.Unquote("\"" + strings.ReplaceAll(bodyText, "\"", "\\\"") + "\""); e == nil {
				bodyText = unescaped
			}
			outErr = &SPError{StatusCode: resp.StatusCode, Status: resp.Status, Body: bodyText}
			c.onError(req, reqTime, resp.StatusCode, outErr)
		}

		c.onResponse(req, reqTime, resp.StatusCode, outErr)
		return resp, outErr
	}
}

// isManagedDigestRejected checks if SharePoint rejected the X-RequestDigest injected by the client.
// The response must be the response to the request itself: a write isn't repeated for a failure
// of a request it was redirected to, nor when the origin of the response is unknown.
// The response body is read and kept for the caller.
func (c *SPClient) isManagedDigestRejected(req *http.Request, resp *http.Response, managedDigest string) bool {
	if resp.StatusCode != http.StatusForbidden || !sentManagedDigest(req, resp, managedDigest) {
		return false
	}
	// With a retry policy for 403 the response is handled by the policy, it isn't read
	if c.getRetryPolicy(http.StatusForbidden) > 0 {
		return false
	}
	if resp.Body == nil {
		return false
	}
	details, _ := io.ReadAll(resp.Body)
	// The content is kept for the caller, closing releases the original body (e.g. before a retry)
	resp.Body = &readBody{Reader: bytes.NewReader(details), original: resp.Body}
	return isDigestRejected(resp.StatusCode, string(details))
}

// sentManagedDigest checks if a response is the response to the request itself, sent with the
// X-RequestDigest injected by the client: not a response to a request it was redirected to,
// nor a response of an unknown origin
func sentManagedDigest(req *http.Request, resp *http.Response, managedDigest string) bool {
	if managedDigest == "" || req.Header.Get("X-RequestDigest") != managedDigest {
		return false
	}
	r := resp.Request
	return r != nil && r.URL != nil && r.Response == nil &&
		r.Method == req.Method && r.URL.String() == req.URL.String() &&
		r.Header.Get("X-RequestDigest") == managedDigest
}

// readBody is a response body which is read already
type readBody struct {
	*bytes.Reader
	original io.Closer
}

func (b *readBody) Close() error { return b.original.Close() }

// readResponseBody reads a response body, the body is replaced with the content read
func readResponseBody(resp *http.Response) []byte {
	if resp.Body == nil {
		return nil
	}
	details, _ := io.ReadAll(resp.Body)
	resp.Body = io.NopCloser(bytes.NewReader(details))
	return details
}

// applyAuth applies authentication flow
func (c *SPClient) applyAuth(req *http.Request) (*http.Response, error) {
	if c.AuthCnfg == nil {
		res := &http.Response{
			Status:     "400 Bad Request",
			StatusCode: 400,
			Request:    req,
		}
		return res, fmt.Errorf("client initialization error, no AuthCnfg is provided")
	}

	// Read stored credentials and config
	if c.ConfigPath != "" && c.AuthCnfg.GetSiteURL() == "" {
		_ = c.AuthCnfg.ReadConfig(c.ConfigPath)
	}

	// Can't resolve context siteURL
	if c.AuthCnfg.GetSiteURL() == "" {
		res := &http.Response{
			Status:     "400 Bad Request",
			StatusCode: 400,
			Request:    req,
		}
		return res, fmt.Errorf("client initialization error, no siteUrl is provided")
	}

	// Wrap SharePoint authentication
	err := c.AuthCnfg.SetAuth(req, c)
	if err != nil {
		res := &http.Response{
			Status:     "401 Unauthorized",
			StatusCode: 401,
			Request:    req,
		}
		return res, err
	}

	return nil, nil
}

// applyHeaders patches request readers for SP API defaults,
// returns the X-RequestDigest value when it's injected by the client
func (c *SPClient) applyHeaders(req *http.Request) (string, error) {
	// Inject X-RequestDigest header when needed
	digestIsRequired := (req.Method == "POST" || req.Method == "PATCH" || req.Method == "MERGE") &&
		!strings.Contains(strings.ToLower(req.URL.Path), "/_api/contextinfo") &&
		req.Header.Get("X-RequestDigest") == ""

	injectedDigest := ""
	if digestIsRequired {
		digest, err := GetDigest(req.Context(), c)
		if err != nil {
			return "", err
		}
		req.Header.Set("X-RequestDigest", digest)
		injectedDigest = digest
	}

	// Default SP REST API headers
	if req.Header.Get("Accept") == "" {
		req.Header.Set("Accept", DefaultAccept)
	}
	if req.Header.Get("Content-Type") == "" {
		req.Header.Set("Content-Type", DefaultContentTypeVerbose)
	}

	// Vendor/client header
	if req.Header.Get("X-ClientService-ClientTag") == "" {
		req.Header.Set("X-ClientService-ClientTag", fmt.Sprintf("Gosip:@%s", version))
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", fmt.Sprintf("NONISV|Go|Gosip/@%s", version))
	}

	return injectedDigest, nil
}
