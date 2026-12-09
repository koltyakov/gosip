package api

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"

	"github.com/koltyakov/gosip"
)

// TrimMultiline trims multiline string converting to a single line friendly for payloads
func TrimMultiline(multi string) string {
	res := ""
	for line := range strings.SplitSeq(multi, "\n") {
		res += strings.Trim(line, "\t")
	}
	return res
}

// NormalizeODataItem parses OData resp taking care of OData mode
func NormalizeODataItem(payload []byte) []byte {
	v := &struct {
		D map[string]any `json:"d"`
	}{}
	if err := json.Unmarshal(payload, v); err != nil {
		return payload
	}
	if len(v.D) == 0 {
		return payload
	}
	v.D = normalizeMultiLookupsMap(v.D)
	res, _ := json.Marshal(v.D)
	return res
}

// NormalizeODataCollection parses OData resp taking care of OData mode
func NormalizeODataCollection(payload []byte) ([]byte, string) {
	bb, nextURL := normalizeODataCollection(payload)
	var mapRes []map[string]any
	for _, b := range bb {
		mapItem := map[string]any{}
		if err := json.Unmarshal(b, &mapItem); err == nil {
			mapRes = append(mapRes, normalizeMultiLookupsMap(mapItem))
		}
	}
	res, err := json.Marshal(mapRes)
	if err != nil {
		return payload, nextURL
	}
	return res, nextURL
}

// ExtractEntityURI extracts REST entity URI from payload
func ExtractEntityURI(payload []byte) string {
	payload = NormalizeODataItem(payload)
	r := &struct {
		Metadata *struct {
			ID string `json:"id"`
		} `json:"__metadata"`
		ID string `json:"odata.id"`
	}{}
	entityURI := ""
	if err := json.Unmarshal(payload, r); err == nil {
		entityURI = r.ID
	}
	if r.Metadata != nil && r.Metadata.ID != "" {
		entityURI = r.Metadata.ID
	}
	return entityURI
}

// EscapePathURI escapes URI path for GetFile and GetFolder methods
func EscapePathURI(s string) string {
	s = strings.ReplaceAll(s, "'", "''")
	s = strings.ReplaceAll(s, "%", "%25")
	s = strings.ReplaceAll(s, "#", "%23")
	return s
}

// getConfHeaders resolves headers from config overrides
// Returns a copy, callers may modify it without affecting the (possibly shared) config
func getConfHeaders(config *RequestConfig) map[string]string {
	headers := map[string]string{}
	if config != nil {
		for key, value := range config.Headers {
			headers[http.CanonicalHeaderKey(key)] = value
		}
	}
	return headers
}

// patchConfigHeaders patches config headers and returns a copy of config
func patchConfigHeaders(config *RequestConfig, headers map[string]string) *RequestConfig {
	conf := &RequestConfig{Headers: getConfHeaders(config)}
	if config != nil {
		conf.Context = config.Context
	}
	for key, value := range headers {
		conf.Headers[http.CanonicalHeaderKey(key)] = value
	}
	return conf
}

// readConfig returns a copy of config for internal read (metadata lookup) requests:
// verbose mode is forced, the context and custom headers are kept,
// method overrides, byte ranges and preconditions for the original resource are removed
func readConfig(config *RequestConfig) *RequestConfig {
	conf := patchConfigHeaders(config, map[string]string{
		"Accept":       HeadersPresets.Verbose.Headers["Accept"],
		"Content-Type": HeadersPresets.Verbose.Headers["Content-Type"],
	})
	for _, key := range []string{"X-Http-Method", "If-Match", "If-None-Match", "Range", "If-Range", "If-Modified-Since", "If-Unmodified-Since"} {
		delete(conf.Headers, key)
	}
	return conf
}

// getRelativeURL out of an absolute one
func getRelativeURL(absURL string) string {
	u, _ := url.Parse(absURL)
	return u.Path
}

// checkGetRelativeURL checks if URL is relative, prepends relative part if missed
func checkGetRelativeURL(relativeURI string, ctxURL string) string {
	absoluteURL := getPriorEndpoint(ctxURL, "/_api")
	relativeURL := getRelativeURL(absoluteURL)

	// Empty URI should end up with site relative URL
	if relativeURI == "" {
		return relativeURL
	}

	// A URI like "Lists/List" should be transformed to "/sites/site/Lists/List"
	if string([]rune(relativeURI)[0]) != "/" {
		relativeURI = fmt.Sprintf("%s/%s", relativeURL, relativeURI)
	}

	return relativeURI
}

// getPriorEndpoint gets endpoint before the provided part ignoring case
func getPriorEndpoint(endpoint string, part string) string {
	return endpoint[:findEndpointPart(endpoint, part)]
}

// getIncludeEndpoint gets endpoint including the provided part ignoring case
func getIncludeEndpoint(endpoint string, part string) string {
	ind := findEndpointPart(endpoint, part)
	if ind == len(endpoint) {
		return endpoint
	}
	return endpoint[:ind] + part
}

// endpointPath keeps the original path bytes and any authority, dropping the query and fragment.
func endpointPath(endpoint string) string {
	if i := strings.IndexAny(endpoint, "?#"); i >= 0 {
		return endpoint[:i]
	}
	return endpoint
}

// findEndpointPart finds the byte offset of the endpoint's path part (e.g. "/_api", "/Items"), ignoring ASCII case.
// Returns len(endpoint) when the part is not found.
//
// Only whole path segments match, so "/items" doesn't match "/itemsdb".
// Parts other than "/_api" are searched for after the "/_api" segment
// (when present) and outside of OData string literals ('...'), so a site URL (e.g. "/sites/webteam")
// or a title (e.g. "GetByTitle('My /Items')") doesn't produce false matches.
// Offsets are computed on the original string (no length-changing lowering), so non-ASCII input is safe.
func findEndpointPart(endpoint string, part string) int {
	if part == "" {
		return len(endpoint)
	}
	path := endpointPath(endpoint)
	from := 0
	// Do not treat the authority (e.g. https://items/) as a path segment.
	authority := strings.TrimPrefix(path, "//")
	if scheme, rest, ok := strings.Cut(path, "://"); ok && !strings.Contains(scheme, "/") {
		authority = rest
	}
	if len(authority) < len(path) {
		i := strings.IndexByte(authority, '/')
		if i < 0 {
			return len(endpoint)
		}
		from = len(path) - len(authority) + i
	}
	apiInd := indexPathPart(path, "/_api", from)
	if strings.EqualFold(part, "/_api") {
		if apiInd == -1 {
			return len(endpoint)
		}
		return apiInd
	}
	if apiInd != -1 {
		from = apiInd + len("/_api")
	}
	if ind := indexPathPart(path, part, from); ind != -1 {
		return ind
	}
	return len(endpoint)
}

// odataDelimiter reads OData punctuation without decoding the rest of the URL
// or changing the offsets used to slice it.
func odataDelimiter(path string) (byte, int) {
	if len(path) >= 3 && path[0] == '%' && path[1] == '2' {
		switch path[2] {
		case '7':
			return '\'', 3
		case '8':
			return '(', 3
		case '9':
			return ')', 3
		}
	}
	return path[0], 1
}

// indexPathPart searches outside quoted literals. When locating the REST root,
// apostrophes in ordinary site paths (e.g. /sites/O'Brien) aren't OData syntax.
func indexPathPart(s string, part string, from int) int {
	lookingForRoot := part == "/_api"
	inLiteral := false
	depth := 0
	fallback := -1
	for i := from; i < len(s); {
		start := i
		ch, width := odataDelimiter(s[i:])
		i += width
		switch ch {
		case '(':
			if !inLiteral {
				depth++
			}
		case ')':
			if !inLiteral && depth > 0 {
				depth--
			}
		case '\'':
			if lookingForRoot && depth == 0 {
				continue
			}
			// Doubled quotes toggle twice without exposing any bytes between them.
			inLiteral = !inLiteral
			if !inLiteral {
				fallback = -1
			}
		}
		end := start + len(part)
		if ch != '/' || end > len(s) || !equalFoldASCII(s[start:end], part) {
			continue
		}
		if end < len(s) {
			next, _ := odataDelimiter(s[end:])
			if next != '/' && next != '(' && next != ')' {
				continue
			}
		}
		if !inLiteral {
			return start
		}
		if fallback == -1 {
			fallback = start
		}
	}
	return fallback // only applies to a final, unclosed literal
}

// equalFoldASCII compares strings of the same length folding ASCII letters only
func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}

// trimSuffixFold trims a suffix ignoring ASCII case
func trimSuffixFold(s string, suffix string) string {
	if len(s) >= len(suffix) && equalFoldASCII(s[len(s)-len(suffix):], suffix) {
		return s[:len(s)-len(suffix)]
	}
	return s
}

// getWebURL resolves an absolute web URL out of an entity endpoint, falls back to the client's site URL
func getWebURL(client *gosip.SPClient, endpoint string) string {
	if ind := findEndpointPart(endpoint, "/_api"); ind < len(endpoint) {
		return endpoint[:ind]
	}
	return client.AuthCnfg.GetSiteURL()
}

// getWebEndpoint resolves an entity's web REST endpoint (.../_api/Web)
func getWebEndpoint(client *gosip.SPClient, endpoint string) string {
	return getWebURL(client, endpoint) + "/_api/Web"
}

// getSiteEndpoint resolves an entity's site REST endpoint (.../_api/Site)
func getSiteEndpoint(client *gosip.SPClient, endpoint string) string {
	return getWebURL(client, endpoint) + "/_api/Site"
}

// odataQuote doubles single quotes for an OData string literal ('...').
// Values which already contain doubled quotes are considered pre-escaped and are kept as is.
// Two adjacent quotes in a raw title are indistinguishable from a pre-escaped apostrophe.
func odataQuote(s string) string {
	if strings.Contains(s, "''") {
		return s
	}
	return strings.ReplaceAll(s, "'", "''")
}

// escapeURLBreakers percent-escapes characters which can't appear as is in a URL path: '#', '?' and '%'.
// A '%' which starts a valid escape sequence (e.g. "%20") is kept as is, as values can be URL-encoded
// by callers (e.g. "Shared%20Documents"), only a '%' which would produce a malformed URL is escaped.
func escapeURLBreakers(s string) string {
	if !strings.ContainsAny(s, "%#?") {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '#':
			sb.WriteString("%23")
		case c == '?':
			sb.WriteString("%3F")
		case c == '%' && (i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2])):
			sb.WriteString("%25")
		default:
			sb.WriteByte(c)
		}
	}
	return sb.String()
}

// isHex checks if a byte is a hexadecimal digit
func isHex(c byte) bool {
	return '0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F'
}

// odataPathStr escapes a value for an OData string literal placed in a URL path, e.g. GetByTitle('%s')
func odataPathStr(s string) string {
	return escapeURLBreakers(odataQuote(s))
}

// odataPathStrEscaped escapes a value for an OData string literal placed in a URL path fully URL-encoding the value
// (spaces are encoded as %20, not as '+' as url.QueryEscape does, which is a literal plus in a path)
func odataPathStrEscaped(s string) string {
	return strings.ReplaceAll(url.QueryEscape(odataQuote(s)), "+", "%20")
}

// csomXMLReplacer escapes CSOM XML values
var csomXMLReplacer = strings.NewReplacer(
	"<", "&lt;",
	">", "&gt;",
	`"`, "&quot;",
	"'", "&apos;",
	"{", "&#123;", // CSOM packages are Go templates, braces must not be interpreted
	"}", "&#125;",
	"\n", "&#10;", // CSOM packages are single-lined, line breaks and tabs must survive
	"\r", "&#13;",
	"\t", "&#9;",
)

var xmlReference = regexp.MustCompile(`&(?:amp;|lt;|gt;|quot;|apos;|#[0-9]+;|#x[0-9a-fA-F]+;)?`)

func escapeXMLAmpersand(ref string) string {
	if ref == "&" {
		return "&amp;"
	}
	if ref[1] == '#' {
		digits := ref[2 : len(ref)-1]
		base := 10
		if strings.HasPrefix(digits, "x") {
			base, digits = 16, digits[1:]
		}
		n, err := strconv.ParseUint(digits, base, 32)
		// XML 1.0 Char production, including the three allowed control characters.
		validChar := n == 9 || n == 10 || n == 13 || n >= 0x20 && n <= 0xd7ff ||
			n >= 0xe000 && n <= 0xfffd || n >= 0x10000 && n <= 0x10ffff
		if err != nil || !validChar {
			return "&amp;" + ref[1:]
		}
	}
	return ref
}

// csomStr escapes a user provided value for CSOM XML (text nodes and attribute values)
func csomStr(s string) string {
	if strings.Contains(s, "&") {
		s = xmlReference.ReplaceAllStringFunc(s, escapeXMLAmpersand)
	}
	return csomXMLReplacer.Replace(s)
}

// jsonStringLiteral preserves valid caller-supplied escapes, as accepted by the legacy request bodies.
func jsonStringLiteral(s string) string {
	quoted := `"` + s + `"`
	var decoded string
	if json.Unmarshal([]byte(quoted), &decoded) == nil {
		return quoted
	}
	raw, _ := json.Marshal(s) // a string can always be marshaled
	return string(raw)
}

// getIncludeEndpoints gets endpoint including the provided parts as array of values ignoring case
func getIncludeEndpoints(endpoint string, parts []string) string {
	result := endpoint
	for _, part := range parts {
		res := getIncludeEndpoint(endpoint, part)
		if len(res) < len(endpoint) {
			result = res
		}
	}
	return result
}

// containsMetadataType checks is byte array payload contains SP OData __metadata prop
func containsMetadataType(payload []byte) bool {
	return strings.Contains(string(payload), `"__metadata"`)
}

// patchMetadataType patches SP OData __metadata
func patchMetadataType(payload []byte, oDataType string) []byte {
	if containsMetadataType(payload) {
		return payload
	}
	metadata := map[string]any{}
	if err := json.Unmarshal(payload, &metadata); err != nil {
		return payload
	}
	metadata["__metadata"] = map[string]string{"type": oDataType}
	newPayload, err := json.Marshal(metadata)
	if err != nil {
		return payload
	}
	return newPayload
}

// patchMetadataTypeCB patches SP OData __metadata with callback results
func patchMetadataTypeCB(payload []byte, resolver func() string) []byte {
	if containsMetadataType(payload) {
		return payload
	}
	return patchMetadataType(payload, resolver())
}

// normalizeODataCollection parses OData resp taking care of OData mode
func normalizeODataCollection(payload []byte) ([][]byte, string) {
	r := &struct {
		// Verbose OData structure
		D struct {
			Results []map[string]any `json:"results"`
			NextURL string           `json:"__next"`
		} `json:"d"`
		// Minimalmatadata/Nometadata OData structure
		Results []map[string]any `json:"value"`
		NextURL string           `json:"odata.nextLink"`
	}{}
	mapRes := make([]map[string]any, 0)
	nextURL := ""
	if err := json.Unmarshal(payload, r); err == nil {
		mapRes = r.Results
		nextURL = r.NextURL
	}
	if r.Results == nil {
		mapRes = r.D.Results
		nextURL = r.D.NextURL
	}
	if r.D.Results == nil && r.Results == nil {
		if err := json.Unmarshal(payload, &mapRes); err != nil {
			return [][]byte{payload}, ""
		}
	}
	var res [][]byte
	for _, mapItem := range mapRes {
		r, _ := json.Marshal(mapItem)
		res = append(res, r)
	}
	return res, nextURL
}

// getODataCollectionNextPageURL parses OData resp taking care of OData mode
func getODataCollectionNextPageURL(payload []byte) string {
	r := &struct {
		// Verbose OData structure
		D struct {
			NextURL string `json:"__next"`
		} `json:"d"`
		// Minimalmatadata/Nometadata OData structure
		NextURL string `json:"odata.nextLink"`
	}{}
	if err := json.Unmarshal(payload, r); err != nil {
		return ""
	}
	if r.NextURL != "" {
		return r.NextURL
	}
	if r.D.NextURL != "" {
		return r.D.NextURL
	}
	return ""
}

// normalizeMultiLookups normalizes verbose results for multi-lookup
func normalizeMultiLookups(payload []byte) []byte {
	item := map[string]any{}
	if err := json.Unmarshal(payload, &item); err != nil {
		return payload
	}
	item = normalizeMultiLookupsMap(item)
	normalized, err := json.Marshal(item)
	if err != nil {
		return payload
	}
	return normalized
}

// normalizeMultiLookupsMap normalizes verbose results for multi-lookup
func normalizeMultiLookupsMap(item map[string]any) map[string]any {
	for key, val := range item {
		if val != nil && reflect.TypeOf(val).Kind().String() == "map" {
			results := val.(map[string]any)["results"]
			if results != nil {
				item[key] = results
			}
			// Recursive props normalization
			if item[key] != nil && reflect.TypeOf(item[key]).Kind().String() == "map" {
				item[key] = normalizeMultiLookupsMap(item[key].(map[string]any))
			}
			if item[key] != nil && reflect.TypeOf(item[key]).Kind().String() == "slice" {
				for i, s := range item[key].([]any) {
					if s != nil && reflect.TypeOf(s).Kind().String() == "map" {
						item[key].([]any)[i] = normalizeMultiLookupsMap(s.(map[string]any))
					}
				}
			}
		}
	}
	return item
}

// fixDateInResponse fixes incorrect date responses for a provided fields
func fixDatesInResponse(data []byte, dateFields []string) []byte {
	metadata := map[string]any{}
	if err := json.Unmarshal(data, &metadata); err != nil {
		return data
	}
	for _, k := range dateFields {
		val := metadata[k]
		if val != nil && reflect.TypeOf(val).String() == "string" {
			if len(fmt.Sprintf("%s", val)) == len("2019-12-03T12:19:45") {
				metadata[k] = fmt.Sprintf("%sZ", val)
			}
		}
	}
	res, _ := json.Marshal(metadata)
	return res
}

// For the use with defer to prevent static code
func shut(closer io.Closer) {
	if closer != nil {
		_ = closer.Close()
		// logs might be added here
	}
}
