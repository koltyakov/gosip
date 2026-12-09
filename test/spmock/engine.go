package spmock

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

/*
REST engine

A request path after `/_api/` is split into segments, e.g.
`Web/Lists/GetByTitle('Docs')/Items(1)` and walked from the root node.
Every node has a kind; navigation handlers are registered per kind and
segment name (case-insensitive) by domain files in their init functions,
so domains don't edit a central switch.

Nodes are entities (SP objects), collections (*coll), scalar method
results (*value), binary streams (*binaryResult) or noContent.
*/

// entity is a SharePoint object serialized as an OData entry
type entity interface {
	kind() string
	typeName() string
	uri(c *ctx) string
	props(c *ctx) map[string]any
}

// nodeKind is implemented by any walkable node
type nodeKind interface{ kind() string }

type navFunc func(c *ctx, cur any, s segment) (any, error)

type navEntry struct {
	fn     navFunc
	method bool // the segment is a method call (vs a property navigation)
}

var (
	navRegistry    = map[string]map[string]navEntry{}
	updateRegistry = map[string]func(c *ctx, cur any, body map[string]any) (any, error){}
	deleteRegistry = map[string]func(c *ctx, cur any) error{}
)

func register(kind, names string, e navEntry) {
	if navRegistry[kind] == nil {
		navRegistry[kind] = map[string]navEntry{}
	}
	for name := range strings.SplitSeq(names, ",") {
		navRegistry[kind][strings.ToLower(strings.TrimSpace(name))] = e
	}
}

// onProp registers navigation to a property (entity, collection or value)
func onProp[T any](kind, names string, fn func(c *ctx, v T, s segment) (any, error)) {
	register(kind, names, navEntry{fn: func(c *ctx, cur any, s segment) (any, error) {
		res, err := fn(c, cur.(T), s)
		if err != nil {
			return nil, err
		}
		// Collection(key) indexer, e.g. Lists('id'), Items(1), Folders('name')
		if cl, ok := res.(*coll); ok && s.hasArgs {
			if cl.index == nil {
				return nil, errBadRequest(fmt.Sprintf("The collection %s doesn't support key lookup.", s.name))
			}
			return cl.index(c, s)
		}
		return res, nil
	}})
}

// onMethod registers a method segment, e.g. GetByTitle('x'), Recycle()
func onMethod[T any](kind, names string, fn func(c *ctx, v T, s segment) (any, error)) {
	register(kind, names, navEntry{method: true, fn: func(c *ctx, cur any, s segment) (any, error) {
		return fn(c, cur.(T), s)
	}})
}

// onUpdate registers MERGE handler for a node kind
func onUpdate[T any](kind string, fn func(c *ctx, v T, body map[string]any) (any, error)) {
	updateRegistry[kind] = func(c *ctx, cur any, body map[string]any) (any, error) { return fn(c, cur.(T), body) }
}

// onDelete registers DELETE handler for a node kind
func onDelete[T any](kind string, fn func(c *ctx, v T) error) {
	deleteRegistry[kind] = func(c *ctx, cur any) error { return fn(c, cur.(T)) }
}

/* Nodes */

type rootNode struct{}

func (rootNode) kind() string { return "root" }

// coll is a queryable collection of entities
type coll struct {
	k     string // collection kind, registry kind is "coll:<k>"
	typ   string // element type name
	curi  string // absolute collection URI
	items []entity
	owner any // owning object, e.g. *folder for Folders/Files
	index func(c *ctx, s segment) (any, error)
	add   func(c *ctx, body map[string]any) (any, error)
	// pageID enables $skiptoken paging (list items)
	pageID func(e entity) int
}

func (cl *coll) kind() string { return "coll:" + cl.k }

// value is a scalar or complex method result
type value struct {
	name string
	typ  string
	v    any
}

func (*value) kind() string { return "value" }

// binary is a raw stream result, e.g. file $value
type binaryResult struct {
	data        []byte
	contentType string
}

func (*binaryResult) kind() string { return "binary" }

// noContent is a void method result
type noContent struct{}

func (noContent) kind() string { return "void" }

// rawJSON is a pre-rendered response body
type rawJSON struct {
	status int
	data   []byte
}

func (*rawJSON) kind() string { return "raw" }

/* Errors */

type spError struct {
	status int
	code   string
	msg    string
}

func (e *spError) Error() string { return e.msg }

func errNotFound(msg string) *spError {
	return &spError{status: http.StatusNotFound, code: "-2147024894, System.IO.FileNotFoundException", msg: msg}
}

func errArgument(msg string) *spError {
	return &spError{status: http.StatusNotFound, code: "-1, System.ArgumentException", msg: msg}
}

func errBadRequest(msg string) *spError {
	return &spError{status: http.StatusBadRequest, code: "-1, Microsoft.SharePoint.Client.InvalidClientQueryException", msg: msg}
}

func errServer(msg string) *spError {
	return &spError{status: http.StatusInternalServerError, code: "-2146232832, Microsoft.SharePoint.SPException", msg: msg}
}

func errForbidden(msg string) *spError {
	return &spError{status: http.StatusForbidden, code: "-2147024891, System.UnauthorizedAccessException", msg: msg}
}

func errConflict(msg string) *spError {
	return &spError{status: http.StatusBadRequest, code: "-2130575257, Microsoft.SharePoint.SPException", msg: msg}
}

/* Request context */

type odataMode int

const (
	modeVerbose odataMode = iota
	modeMinimal
	modeNoMetadata
)

type ctx struct {
	site      *Site
	m         *model
	r         *http.Request
	web       *web // web addressed by the request URL
	principal *Principal
	user      *user
	body      []byte
	method    string
	mode      odataMode
	query     url.Values
	apiBase   string // absolute "https://host/web/_api/"
}

func (c *ctx) jsonBody() map[string]any {
	res := map[string]any{}
	if len(c.body) == 0 {
		return res
	}
	_ = json.Unmarshal(c.body, &res)
	delete(res, "__metadata")
	return res
}

// apiURI returns an absolute API URI for a relative path, e.g. "Web/Lists"
func (c *ctx) apiURI(rel string) string { return c.apiBase + rel }

// serveREST processes `/_api/` requests
func (site *Site) serveREST(w http.ResponseWriter, r *http.Request, principal *Principal) {
	body, _ := io.ReadAll(r.Body)

	method := r.Method
	if override := r.Header.Get("X-HTTP-Method"); override != "" && method == http.MethodPost {
		method = strings.ToUpper(override)
	}

	c := &ctx{
		site:      site,
		m:         site.m,
		r:         r,
		principal: principal,
		body:      body,
		method:    method,
		mode:      acceptMode(r.Header.Get("Accept")),
		query:     r.URL.Query(),
	}

	// Split web URL and API path
	p := r.URL.Path
	idx := strings.Index(strings.ToLower(p), "/_api/")
	webURL, apiPath := strings.TrimSuffix(p[:idx], "/"), p[idx+len("/_api/"):]

	site.mu.Lock()
	defer site.mu.Unlock()

	c.web = site.m.webByURL(webURL)
	if c.web == nil {
		c.writeError(w, errNotFound("404 FILE NOT FOUND"))
		return
	}
	c.apiBase = "https://" + site.Host + c.web.serverRelativeURL + "/_api/"
	c.user = site.m.ensurePrincipal(principal)

	// Digest validation for state changing requests
	if r.Method == http.MethodPost && !strings.EqualFold(strings.Trim(apiPath, "/"), "contextinfo") {
		if !site.srv.Directory.validDigest(r.Header.Get("X-RequestDigest")) && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			c.writeError(w, &spError{status: http.StatusForbidden, code: "-2130575252, Microsoft.SharePoint.SPException",
				msg: "The security validation for this page is invalid and might be corrupted. Please use your web browser's Back button to try your operation again."})
			return
		}
	}

	segs, err := splitSegments(apiPath)
	if err != nil {
		c.writeError(w, errBadRequest(err.Error()))
		return
	}

	var cur any = rootNode{}
	lastMethod := false
	for _, s := range segs {
		next, isMethod, err := c.step(cur, s)
		if err != nil {
			c.writeError(w, err)
			return
		}
		cur, lastMethod = next, isMethod
	}

	switch method {
	case http.MethodGet:
	case http.MethodPost:
		if cl, ok := cur.(*coll); ok && !lastMethod {
			if cl.add == nil {
				c.writeError(w, errBadRequest("The collection doesn't support adding new entries."))
				return
			}
			res, err := cl.add(c, c.jsonBody())
			if err != nil {
				c.writeError(w, err)
				return
			}
			cur = res
			w.WriteHeader(http.StatusCreated)
			c.write(w, cur, true)
			return
		}
	case "MERGE", http.MethodPatch:
		fn := updateRegistry[kindOf(cur)]
		if fn == nil {
			c.writeError(w, errBadRequest("The resource doesn't support updates."))
			return
		}
		res, err := fn(c, cur, c.jsonBody())
		if err != nil {
			c.writeError(w, err)
			return
		}
		if res == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		cur = res
	case http.MethodDelete:
		fn := deleteRegistry[kindOf(cur)]
		if fn == nil {
			c.writeError(w, errBadRequest("The resource doesn't support deletion."))
			return
		}
		if err := fn(c, cur); err != nil {
			c.writeError(w, err)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	case http.MethodPut:
		// PUT is handled by the method segment itself (e.g. file $value)
	default:
		c.writeError(w, errBadRequest("Unsupported HTTP method "+method))
		return
	}

	c.write(w, cur, false)
}

func kindOf(v any) string {
	if k, ok := v.(nodeKind); ok {
		return k.kind()
	}
	return ""
}

// step resolves a segment against the current node
func (c *ctx) step(cur any, s segment) (any, bool, error) {
	k := kindOf(cur)
	if entries, ok := navRegistry[k]; ok {
		if e, ok := entries[s.lname]; ok {
			res, err := e.fn(c, cur, c.resolveAliases(s))
			return res, e.method, err
		}
	}
	// Scalar property access, e.g. Web/Title
	if e, ok := cur.(entity); ok && !s.hasArgs {
		if key, v, ok := lookupProp(e.props(c), s.name); ok {
			return &value{name: key, v: v}, false, nil
		}
	}
	return nil, false, errBadRequest(fmt.Sprintf("Cannot find resource for the request %s.", s.name))
}

func acceptMode(accept string) odataMode {
	a := strings.ToLower(accept)
	switch {
	case strings.Contains(a, "odata=verbose"):
		return modeVerbose
	case strings.Contains(a, "odata=nometadata"):
		return modeNoMetadata
	default:
		return modeMinimal
	}
}

func lookupProp(props map[string]any, name string) (string, any, bool) {
	if v, ok := props[name]; ok {
		return name, v, true
	}
	for k, v := range props {
		if strings.EqualFold(k, name) {
			return k, v, true
		}
	}
	return "", nil, false
}

/* Response rendering */

func (c *ctx) writeError(w http.ResponseWriter, err error) {
	e, ok := err.(*spError)
	if !ok {
		e = errServer(err.Error())
	}
	msg := map[string]any{"lang": "en-US", "value": e.msg}
	var payload any
	if c.mode == modeVerbose {
		payload = map[string]any{"error": map[string]any{"code": e.code, "message": msg}}
	} else {
		payload = map[string]any{"odata.error": map[string]any{"code": e.code, "message": msg}}
	}
	w.Header().Set("Content-Type", c.contentType())
	w.WriteHeader(e.status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (c *ctx) contentType() string {
	switch c.mode {
	case modeVerbose:
		return "application/json;odata=verbose;charset=utf-8"
	case modeNoMetadata:
		return "application/json;odata=nometadata;streaming=true;charset=utf-8"
	default:
		return "application/json;odata=minimalmetadata;streaming=true;charset=utf-8"
	}
}

func (c *ctx) write(w http.ResponseWriter, node any, headerWritten bool) {
	switch v := node.(type) {
	case noContent:
		if !headerWritten {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	case *binaryResult:
		ct := v.contentType
		if ct == "" {
			ct = "application/octet-stream"
		}
		w.Header().Set("Content-Type", ct)
		if !headerWritten {
			w.WriteHeader(http.StatusOK)
		}
		_, _ = w.Write(v.data)
		return
	case *rawJSON:
		w.Header().Set("Content-Type", c.contentType())
		status := v.status
		if status == 0 {
			status = http.StatusOK
		}
		if !headerWritten {
			w.WriteHeader(status)
		}
		_, _ = w.Write(v.data)
		return
	}

	payload, err := c.render(node)
	if err != nil {
		c.writeError(w, err)
		return
	}
	w.Header().Set("Content-Type", c.contentType())
	if !headerWritten {
		w.WriteHeader(http.StatusOK)
	}
	_ = json.NewEncoder(w).Encode(payload)
}

// render converts a node to an OData payload honoring query options
func (c *ctx) render(node any) (any, error) {
	sel := parseSelect(c.query.Get("$select"))
	exp := parseExpand(c.query.Get("$expand"))

	switch v := node.(type) {
	case *coll:
		items, next, err := c.queryCollection(v)
		if err != nil {
			return nil, err
		}
		results := make([]any, 0, len(items))
		for _, e := range items {
			results = append(results, c.entityJSON(e, sel, exp))
		}
		switch c.mode {
		case modeVerbose:
			d := map[string]any{"results": results}
			if next != "" {
				d["__next"] = next
			}
			return map[string]any{"d": d}, nil
		default:
			res := map[string]any{"value": results}
			if c.mode == modeMinimal {
				res["odata.metadata"] = c.apiURI("$metadata#Collection(" + v.typ + ")")
			}
			if next != "" {
				res["odata.nextLink"] = next
			}
			return res, nil
		}
	case entity:
		e := c.entityJSON(v, sel, exp)
		if c.mode == modeVerbose {
			return map[string]any{"d": e}, nil
		}
		if c.mode == modeMinimal {
			e["odata.metadata"] = c.apiURI("$metadata#" + v.typeName() + "/@Element")
		}
		return e, nil
	case *value:
		val := c.valueJSON(v.v)
		if c.mode == modeVerbose {
			return map[string]any{"d": map[string]any{v.name: val}}, nil
		}
		res := map[string]any{"value": val}
		if m, ok := val.(map[string]any); ok {
			res = m
		}
		if c.mode == modeMinimal {
			typ := v.typ
			if typ == "" {
				typ = "Edm.String"
			}
			res["odata.metadata"] = c.apiURI("$metadata#" + typ)
		}
		return res, nil
	}
	return nil, errServer(fmt.Sprintf("unsupported node %T", node))
}

// valueJSON renders nested values (entities, slices, complex values)
func (c *ctx) valueJSON(v any) any {
	switch t := v.(type) {
	case entity:
		return c.entityJSON(t, nil, nil)
	case []entity:
		res := make([]any, 0, len(t))
		for _, e := range t {
			res = append(res, c.entityJSON(e, nil, nil))
		}
		if c.mode == modeVerbose {
			return map[string]any{"results": res}
		}
		return res
	case complexValue:
		return c.complexJSON(t)
	case map[string]any:
		res := map[string]any{}
		for k, val := range t {
			res[k] = c.valueJSON(val)
		}
		return res
	case []string:
		if c.mode == modeVerbose {
			return map[string]any{"__metadata": map[string]any{"type": "Collection(Edm.String)"}, "results": t}
		}
		return t
	case []any:
		res := make([]any, 0, len(t))
		for _, item := range t {
			res = append(res, c.valueJSON(item))
		}
		if c.mode == modeVerbose {
			return map[string]any{"results": res}
		}
		return res
	case time.Time:
		return spDate(t)
	}
	return v
}

// complexValue is a typed complex property, e.g. SP.ResourcePath
type complexValue struct {
	typ   string
	props map[string]any
}

func (c *ctx) complexJSON(cv complexValue) map[string]any {
	res := map[string]any{}
	for k, v := range cv.props {
		res[k] = c.valueJSON(v)
	}
	switch c.mode {
	case modeVerbose:
		res["__metadata"] = map[string]any{"type": cv.typ}
	case modeMinimal:
		res["odata.type"] = cv.typ
	}
	return res
}

func (c *ctx) entityJSON(e entity, sel *selectTree, exp *selectTree) map[string]any {
	props := e.props(c)
	res := map[string]any{}

	for k, v := range props {
		if sel != nil && !sel.includes(k) {
			continue
		}
		res[k] = c.valueJSON(v)
	}

	// Expanded navigation properties
	if exp != nil {
		for name, sub := range exp.children {
			s := segment{name: name, lname: strings.ToLower(name)}
			nav, _, err := c.step(e, s)
			if err != nil {
				continue
			}
			var subSel *selectTree
			if sel != nil {
				subSel = sel.child(name)
			}
			switch n := nav.(type) {
			case *coll:
				items := make([]any, 0, len(n.items))
				for _, item := range n.items {
					items = append(items, c.entityJSON(item, subSel, sub))
				}
				if c.mode == modeVerbose {
					res[name] = map[string]any{"results": items}
				} else {
					res[name] = items
				}
			case entity:
				res[name] = c.entityJSON(n, subSel, sub)
			case *value:
				res[name] = c.valueJSON(n.v)
			}
		}
	}

	uri := e.uri(c)
	switch c.mode {
	case modeVerbose:
		meta := map[string]any{"id": uri, "uri": uri, "type": e.typeName()}
		if et, ok := e.(interface{ etag() string }); ok {
			meta["etag"] = et.etag()
		}
		res["__metadata"] = meta
	case modeMinimal:
		res["odata.type"] = e.typeName()
		res["odata.id"] = uri
		res["odata.editLink"] = strings.TrimPrefix(uri, c.apiBase)
		if et, ok := e.(interface{ etag() string }); ok {
			res["odata.etag"] = et.etag()
		}
	}
	return res
}

func spDate(t time.Time) string {
	if t.IsZero() {
		return "0001-01-01T00:00:00Z"
	}
	return t.UTC().Format("2006-01-02T15:04:05Z")
}

/* Segments */

type segment struct {
	name    string
	lname   string
	hasArgs bool
	rawArgs string
	args    []arg
}

type arg struct {
	key string // lowercased, empty for positional
	val any
}

// str returns a string argument by name or position
func (s segment) str(key string, pos int) string {
	v := s.get(key, pos)
	if v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	}
	return fmt.Sprintf("%v", v)
}

func (s segment) num(key string, pos int) int {
	switch t := s.get(key, pos).(type) {
	case float64:
		return int(t)
	case string:
		n, _ := strconv.Atoi(t)
		return n
	}
	return 0
}

func (s segment) boolean(key string, pos int) bool {
	switch t := s.get(key, pos).(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true")
	case float64:
		return t != 0
	}
	return false
}

func (s segment) get(key string, pos int) any {
	if key != "" {
		for _, a := range s.args {
			if a.key == strings.ToLower(key) {
				return a.val
			}
		}
	}
	if pos >= 0 {
		i := 0
		for _, a := range s.args {
			if a.key == "" {
				if i == pos {
					return a.val
				}
				i++
			}
		}
		// fall back to any argument at the position
		if pos < len(s.args) && key == "" {
			return s.args[pos].val
		}
	}
	return nil
}

// splitSegments splits API path respecting quotes and parentheses
func splitSegments(p string) ([]segment, error) {
	var parts []string
	depth, inQuote, start := 0, false, 0
	for i := 0; i < len(p); i++ {
		ch := p[i]
		switch {
		case ch == '\'':
			if inQuote && i+1 < len(p) && p[i+1] == '\'' {
				i++
				continue
			}
			inQuote = !inQuote
		case inQuote:
		case ch == '(':
			depth++
		case ch == ')':
			depth--
		case ch == '/' && depth == 0:
			parts = append(parts, p[start:i])
			start = i + 1
		}
	}
	parts = append(parts, p[start:])

	var segs []segment
	for _, part := range parts {
		if part == "" {
			continue
		}
		s, err := parseSegment(part)
		if err != nil {
			return nil, err
		}
		segs = append(segs, s)
	}
	return segs, nil
}

func parseSegment(part string) (segment, error) {
	open := strings.IndexByte(part, '(')
	if open < 0 {
		return segment{name: part, lname: strings.ToLower(part)}, nil
	}
	if !strings.HasSuffix(part, ")") {
		return segment{}, fmt.Errorf("malformed segment %s", part)
	}
	s := segment{name: part[:open], hasArgs: true, rawArgs: part[open+1 : len(part)-1]}
	s.lname = strings.ToLower(s.name)
	for _, raw := range splitTopLevel(s.rawArgs, ',') {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		a := arg{}
		if eq := topLevelIndex(raw, '='); eq > 0 {
			a.key = strings.ToLower(strings.TrimSpace(raw[:eq]))
			raw = strings.TrimSpace(raw[eq+1:])
		}
		a.val = parseLiteral(raw)
		s.args = append(s.args, a)
	}
	return s, nil
}

// resolveAliases replaces @alias argument values with query parameter literals
func (c *ctx) resolveAliases(s segment) segment {
	for i, a := range s.args {
		if str, ok := a.val.(string); ok && strings.HasPrefix(str, "@") {
			if q := c.query.Get(str); q != "" {
				s.args[i].val = parseLiteral(q)
			}
		}
	}
	return s
}

func splitTopLevel(s string, sep byte) []string {
	var res []string
	depth, inQuote, start := 0, false, 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		switch {
		case ch == '\'':
			if inQuote && i+1 < len(s) && s[i+1] == '\'' {
				i++
				continue
			}
			inQuote = !inQuote
		case inQuote:
		case ch == '(':
			depth++
		case ch == ')':
			depth--
		case ch == sep && depth == 0:
			res = append(res, s[start:i])
			start = i + 1
		}
	}
	return append(res, s[start:])
}

func topLevelIndex(s string, ch byte) int {
	inQuote := false
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '\'':
			inQuote = !inQuote
		case !inQuote && s[i] == ch:
			return i
		}
	}
	return -1
}

func parseLiteral(raw string) any {
	raw = strings.TrimSpace(raw)
	lower := strings.ToLower(raw)
	switch {
	case strings.HasPrefix(lower, "guid'") && strings.HasSuffix(raw, "'"):
		return raw[5 : len(raw)-1]
	case strings.HasPrefix(raw, "'") && strings.HasSuffix(raw, "'") && len(raw) >= 2:
		return strings.ReplaceAll(raw[1:len(raw)-1], "''", "'")
	case lower == "true":
		return true
	case lower == "false":
		return false
	case lower == "null":
		return nil
	}
	if n, err := strconv.ParseFloat(raw, 64); err == nil {
		return n
	}
	return raw
}
