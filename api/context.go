package api

import (
	"encoding/json"
	"fmt"

	"github.com/koltyakov/gosip"
)

// Context represents SharePoint Content Info API object struct
// Always use NewContext constructor instead of &Context{}
type Context struct {
	client   *gosip.SPClient
	config   *RequestConfig
	endpoint string
}

// ContextInfo - context info response payload structure
type ContextInfo struct {
	FormDigestTimeoutSeconds int      `json:"FormDigestTimeoutSeconds"`
	FormDigestValue          string   `json:"FormDigestValue"`
	LibraryVersion           string   `json:"LibraryVersion"` // "16.0.19520.12058",
	SiteFullURL              string   `json:"SiteFullUrl"`
	SupportedSchemaVersions  []string `json:"SupportedSchemaVersions"`
	WebFullURL               string   `json:"WebFullUrl"`
}

// NewContext - Context struct constructor function
func NewContext(client *gosip.SPClient, endpoint string, config *RequestConfig) *Context {
	return &Context{
		client:   client,
		endpoint: endpoint,
		config:   config,
	}
}

// Get gets context info data object
func (context *Context) Get() (*ContextInfo, error) {
	endpoint := fmt.Sprintf("%s/_api/ContextInfo", getPriorEndpoint(context.endpoint, "/_api"))
	// Verbose mode is forced (on a copy of the config) as the response shape differs between OData modes
	conf := patchConfigHeaders(context.config, map[string]string{"Accept": HeadersPresets.Verbose.Headers["Accept"]})
	resp, err := NewHTTPClient(context.client).Post(endpoint, nil, conf)
	if err != nil {
		return nil, err
	}
	data := NormalizeODataItem(resp)
	ci0 := &struct {
		GetContextWebInformation map[string]any `json:"GetContextWebInformation"`
	}{}
	if err := json.Unmarshal(data, &ci0); err != nil {
		return nil, err
	}
	if ci0.GetContextWebInformation != nil {
		ci0.GetContextWebInformation = normalizeMultiLookupsMap(ci0.GetContextWebInformation)
		if data, err = json.Marshal(ci0.GetContextWebInformation); err != nil {
			return nil, err
		}
	}
	// Minimalmetadata/nometadata responses are not wrapped with GetContextWebInformation
	data = normalizeMultiLookups(data)
	contextInfo := &ContextInfo{}
	if err := json.Unmarshal(data, &contextInfo); err != nil {
		return nil, err
	}
	if contextInfo.FormDigestValue == "" {
		return nil, fmt.Errorf("unable to parse context info response: %s", truncateBytes(resp, 256))
	}
	return contextInfo, nil
}

// truncateBytes returns a string representation of a byte array truncated to the max length
func truncateBytes(data []byte, maxLen int) string {
	if len(data) > maxLen {
		return string(data[:maxLen]) + "..."
	}
	return string(data)
}
