package gosip

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/patrickmn/go-cache"
)

var storage = cache.New(5*time.Minute, 10*time.Minute)

type contextInfoResponse struct {
	D struct {
		GetContextWebInformation struct {
			FormDigestTimeoutSeconds int    `json:"FormDigestTimeoutSeconds"`
			FormDigestValue          string `json:"FormDigestValue"`
			LibraryVersion           string `json:"LibraryVersion"`
		} `json:"GetContextWebInformation"`
	} `json:"d"`
}

// GetDigest retrieves and caches SharePoint API X-RequestDigest value
func GetDigest(ctx context.Context, client *SPClient) (string, error) {
	siteURL := client.AuthCnfg.GetSiteURL()

	cacheKey := digestCacheKey(client)
	if digestValue, found := storage.Get(cacheKey); found {
		return digestValue.(string), nil
	}

	contextInfoURL := siteURL + "/_api/ContextInfo"
	req, err := http.NewRequest("POST", contextInfoURL, nil)
	if err != nil {
		return "", err
	}

	if ctx != nil {
		req = req.WithContext(ctx)
	}

	req.Header.Set("Accept", "application/json;odata=verbose")

	resp, err := client.Execute(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}

	results := &contextInfoResponse{}

	err = json.Unmarshal(data, &results)
	if err != nil {
		return "", err
	}

	if results.D.GetContextWebInformation.FormDigestValue == "" {
		return "", errors.New("received empty FormDigestValue")
	}

	digestMu.Lock()
	storage.Set(
		cacheKey,
		results.D.GetContextWebInformation.FormDigestValue,
		digestTTL(results.D.GetContextWebInformation.FormDigestTimeoutSeconds),
	)
	digestMu.Unlock()

	return results.D.GetContextWebInformation.FormDigestValue, nil
}

// digestMu serializes digest cache writes with invalidations
var digestMu sync.Mutex

// digestCacheKey is the cache key of a client's digest, digests are per site and auth context.
// Auth strategies provide a stable GoString() representation without runtime state and secrets.
func digestCacheKey(client *SPClient) string {
	return client.AuthCnfg.GetSiteURL() + "@digest@" + fmt.Sprintf("%#v", client.AuthCnfg)
}

// invalidateDigest drops a client's cached digest rejected by SharePoint,
// a newer digest cached by another request is kept
func invalidateDigest(client *SPClient, rejected string) {
	key := digestCacheKey(client)
	digestMu.Lock()
	defer digestMu.Unlock()
	if cached, found := storage.Get(key); found && cached == rejected {
		storage.Delete(key)
	}
}

// maxDigestTimeout caps digest timeout, protecting duration calculations from overflows
const maxDigestTimeout = 24 * 60 * 60

// digestTTL calculates digest cache lifetime from the digest timeout.
// The digest is renewed a minute before it expires, short-lived digests at half of their lifetime.
// The result is always positive: for the cache, zero means the default expiration
// and negative means no expiration at all.
func digestTTL(timeoutSeconds int) time.Duration {
	switch {
	case timeoutSeconds <= 0:
		return time.Minute // unknown timeout
	case timeoutSeconds > maxDigestTimeout:
		timeoutSeconds = maxDigestTimeout
	}
	timeout := time.Duration(timeoutSeconds) * time.Second
	if timeout > 2*time.Minute {
		return timeout - time.Minute
	}
	return timeout / 2
}

// digestRejectedCode is SPException code of "The security validation for this page is invalid..."
const digestRejectedCode = "-2130575251"

// odataMetadataNS is the namespace of OData XML errors
const odataMetadataNS = "http://schemas.microsoft.com/ado/2007/08/dataservices/metadata"

// xmlError is an OData XML error, only the code in the OData metadata namespace is taken
type xmlError struct {
	XMLName xml.Name
	Codes   []string `xml:"http://schemas.microsoft.com/ado/2007/08/dataservices/metadata code"`
}

// isDigestRejected checks if a response error is caused by an invalid or expired digest,
// by the error code of a SharePoint JSON or XML error response. Keys and elements are matched exactly.
func isDigestRejected(statusCode int, body string) bool {
	if statusCode != http.StatusForbidden {
		return false
	}
	var jsonErr map[string]json.RawMessage
	if err := json.Unmarshal([]byte(body), &jsonErr); err == nil {
		for _, key := range []string{"error", "odata.error"} {
			if raw, ok := jsonErr[key]; ok {
				var details map[string]json.RawMessage
				var code string
				if json.Unmarshal(raw, &details) != nil || json.Unmarshal(details["code"], &code) != nil {
					return false
				}
				return isDigestRejectedCode(code)
			}
		}
		return false
	}
	var xmlErr xmlError
	if err := xml.Unmarshal([]byte(body), &xmlErr); err == nil &&
		xmlErr.XMLName.Local == "error" && xmlErr.XMLName.Space == odataMetadataNS && len(xmlErr.Codes) == 1 {
		return isDigestRejectedCode(xmlErr.Codes[0])
	}
	return false
}

// isDigestRejectedCode checks an error code such as "-2130575251, Microsoft.SharePoint.SPException"
func isDigestRejectedCode(code string) bool {
	code = strings.TrimSpace(code)
	return code == digestRejectedCode || strings.HasPrefix(code, digestRejectedCode+",")
}
