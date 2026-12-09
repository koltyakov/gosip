package spmock

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

/*
CSOM engine

`/_vti_bin/client.svc/ProcessQuery` receives an XML request with ObjectPaths
(StaticProperty, StaticMethod, Property, Method, Identity) and Actions
(ObjectPath, Query, ObjectIdentityQuery, SetProperty, Method, StaticMethod).

Object paths are evaluated lazily (only when an action refers to them) and
memoized, as SharePoint does. Navigation first looks into the CSOM registry
(`onCSOM`, CSOM only members, e.g. taxonomy or ContentTypes.Add with creation
information), then falls back to the REST navigation registry, so CSOM and
REST share the same object model and handlers.

The response is a JSON array: a header object followed by pairs of action Id
and action result. Void methods and property setters produce no results.
*/

const (
	csomSchemaVersion  = "15.0.0.0"
	csomLibraryVersion = "16.0.25409.12004"

	csomRequestContextTypeID = "{3747adcd-a3c3-41b9-bfab-4a64dd2f1e0a}"
	csomIdentityPrefix       = "740c6a0b-85e2-48a0-a494-e0f1759d4aa7"
)

/* Registries */

// csomArgs are method parameters: string, float64, bool, time.Time, nil,
// objects (resolved ObjectPathId references) or map[string]any (complex types)
type csomArgs []any

func (a csomArgs) get(i int) any {
	if i < len(a) {
		return a[i]
	}
	return nil
}

func (a csomArgs) str(i int) string {
	switch t := a.get(i).(type) {
	case nil:
		return ""
	case string:
		return t
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	case time.Time:
		return t.Format(time.RFC3339)
	}
	return fmt.Sprintf("%v", a.get(i))
}

func (a csomArgs) boolean(i int) bool {
	switch t := a.get(i).(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true")
	case float64:
		return t != 0
	}
	return false
}

func (a csomArgs) obj(i int) map[string]any {
	m, _ := a.get(i).(map[string]any)
	return m
}

type csomFunc func(cs *csomSession, cur any, args csomArgs) (any, error)

var (
	csomRegistry       = map[string]map[string]csomFunc{}
	csomSetterRegistry = map[string]map[string]func(cs *csomSession, cur any, name string, v any) error{}
	csomStaticRegistry = map[string]map[string]func(cs *csomSession, args csomArgs) (any, error){}
)

// onCSOM registers a CSOM member (property or method) of a node kind
func onCSOM[T any](kind, names string, fn func(cs *csomSession, v T, args csomArgs) (any, error)) {
	if csomRegistry[kind] == nil {
		csomRegistry[kind] = map[string]csomFunc{}
	}
	for name := range strings.SplitSeq(names, ",") {
		csomRegistry[kind][strings.ToLower(strings.TrimSpace(name))] = func(cs *csomSession, cur any, args csomArgs) (any, error) {
			return fn(cs, cur.(T), args)
		}
	}
}

// onCSOMSet registers a CSOM SetProperty handler
func onCSOMSet[T any](kind, names string, fn func(cs *csomSession, v T, name string, val any) error) {
	if csomSetterRegistry[kind] == nil {
		csomSetterRegistry[kind] = map[string]func(cs *csomSession, cur any, name string, v any) error{}
	}
	for name := range strings.SplitSeq(names, ",") {
		csomSetterRegistry[kind][strings.ToLower(strings.TrimSpace(name))] = func(cs *csomSession, cur any, name string, v any) error {
			return fn(cs, cur.(T), name, v)
		}
	}
}

// onCSOMStatic registers a static method (or property) of a client type
func onCSOMStatic(typeID, names string, fn func(cs *csomSession, args csomArgs) (any, error)) {
	typeID = strings.ToLower(typeID)
	if csomStaticRegistry[typeID] == nil {
		csomStaticRegistry[typeID] = map[string]func(cs *csomSession, args csomArgs) (any, error){}
	}
	for name := range strings.SplitSeq(names, ",") {
		csomStaticRegistry[typeID][strings.ToLower(strings.TrimSpace(name))] = fn
	}
}

func init() {
	onCSOMStatic(csomRequestContextTypeID, "Current", func(cs *csomSession, _ csomArgs) (any, error) { return rootNode{}, nil })
}

/* Errors */

type csomError struct {
	typeName string
	msg      string
	code     int
}

func (e *csomError) Error() string { return e.msg }

func csomInvalidQuery(msg string) *csomError {
	return &csomError{typeName: "Microsoft.SharePoint.Client.InvalidClientQueryException", msg: msg, code: -1}
}

func csomNullReference() *csomError {
	return &csomError{typeName: "System.NullReferenceException", msg: "Object reference not set to an instance of an object.", code: -2147467261}
}

func csomFormatGUID() *csomError {
	return &csomError{typeName: "System.FormatException", msg: "Guid should contain 32 digits with 4 dashes (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx).", code: -2146233033}
}

// toCSOMError converts REST and CSOM errors to CSOM ErrorInfo values
func toCSOMError(err error) *csomError {
	var ce *csomError
	if errors.As(err, &ce) {
		return ce
	}
	var se *spError
	if errors.As(err, &se) {
		res := &csomError{msg: se.msg, code: -2146232832, typeName: "Microsoft.SharePoint.SPException"}
		if code, typ, ok := strings.Cut(se.code, ","); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(code)); err == nil {
				res.code = n
			}
			res.typeName = strings.TrimSpace(typ)
		}
		return res
	}
	return &csomError{typeName: "Microsoft.SharePoint.SPException", msg: err.Error(), code: -2146232832}
}

/* Request XML */

type xnode struct {
	XMLName xml.Name
	Attrs   []xml.Attr `xml:",any,attr"`
	Nodes   []*xnode   `xml:",any"`
	Text    string     `xml:",chardata"`
}

func (n *xnode) name() string { return n.XMLName.Local }

func (n *xnode) attr(name string) string {
	for _, a := range n.Attrs {
		if strings.EqualFold(a.Name.Local, name) {
			return a.Value
		}
	}
	return ""
}

func (n *xnode) hasAttr(name string) bool {
	for _, a := range n.Attrs {
		if strings.EqualFold(a.Name.Local, name) {
			return true
		}
	}
	return false
}

func (n *xnode) child(name string) *xnode {
	if n == nil {
		return nil
	}
	for _, c := range n.Nodes {
		if strings.EqualFold(c.name(), name) {
			return c
		}
	}
	return nil
}

func (n *xnode) children(name string) []*xnode {
	if n == nil {
		return nil
	}
	var res []*xnode
	for _, c := range n.Nodes {
		if strings.EqualFold(c.name(), name) {
			res = append(res, c)
		}
	}
	return res
}

/* Session */

type csomSession struct {
	c     *ctx
	paths map[string]*xnode
	cache map[string]any
	busy  map[string]bool
	out   []any
	corr  string
}

// serveCSOM processes `/_vti_bin/client.svc/ProcessQuery` requests
func (site *Site) serveCSOM(w http.ResponseWriter, r *http.Request, principal *Principal) {
	body, _ := io.ReadAll(r.Body)

	site.mu.Lock()
	defer site.mu.Unlock()

	if r.Method != http.MethodPost {
		writeCSOMError(w, "Microsoft.SharePoint.Client.ClientServiceException", "The HTTP method '"+r.Method+"' cannot be used to access the 'ProcessQuery' endpoint.", -2147024809)
		return
	}
	if !site.srv.Directory.validDigest(r.Header.Get("X-RequestDigest")) && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		writeCSOMError(w, "Microsoft.SharePoint.SPException", "The security validation for this page is invalid and might be corrupted. Please use your web browser's Back button to try your operation again.", -2130575252)
		return
	}

	p := r.URL.Path
	webURL := strings.TrimSuffix(p[:strings.Index(strings.ToLower(p), "/_vti_bin/")], "/")
	c := &ctx{site: site, m: site.m, r: r, principal: principal, body: body, method: http.MethodPost, mode: modeVerbose, query: map[string][]string{}}
	c.web = site.m.webByURL(webURL)
	if c.web == nil {
		writeCSOMError(w, "System.IO.FileNotFoundException", "File Not Found.", -2147024894)
		return
	}
	c.apiBase = c.web.apiBase(c)
	c.user = site.m.ensurePrincipal(principal)

	req := &xnode{}
	if err := xml.Unmarshal(body, req); err != nil || !strings.EqualFold(req.name(), "Request") {
		writeCSOMError(w, "Microsoft.SharePoint.Client.InvalidClientQueryException", "The request XML is not valid.", -1)
		return
	}

	cs := &csomSession{c: c, paths: map[string]*xnode{}, cache: map[string]any{}, busy: map[string]bool{}, corr: newGUID()}
	for _, op := range req.child("ObjectPaths").Nodes {
		cs.paths[op.attr("Id")] = op
	}
	for _, a := range req.child("Actions").Nodes {
		if err := cs.action(a); err != nil {
			ce := toCSOMError(err)
			writeCSOMError(w, ce.typeName, ce.msg, ce.code)
			return
		}
	}

	res := append([]any{map[string]any{
		"SchemaVersion":      csomSchemaVersion,
		"LibraryVersion":     csomLibraryVersion,
		"ErrorInfo":          nil,
		"TraceCorrelationId": cs.corr,
	}}, cs.out...)
	data, err := json.Marshal(res)
	if err != nil {
		writeCSOMError(w, "Microsoft.SharePoint.SPException", err.Error(), -2146232832)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-SharePointHealthScore", "0")
	w.Header().Set("SPRequestGuid", cs.corr)
	_, _ = w.Write(data)
}

func writeCSOMError(w http.ResponseWriter, typeName, message string, code int) {
	corr := newGUID()
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode([]any{map[string]any{
		"SchemaVersion":      csomSchemaVersion,
		"LibraryVersion":     csomLibraryVersion,
		"ErrorInfo":          map[string]any{"ErrorMessage": message, "ErrorValue": nil, "TraceCorrelationId": corr, "ErrorCode": code, "ErrorTypeName": typeName},
		"TraceCorrelationId": corr,
	}})
}

func (cs *csomSession) emit(id string, v any) {
	n, err := strconv.Atoi(id)
	if err != nil {
		cs.out = append(cs.out, id, v)
		return
	}
	cs.out = append(cs.out, n, v)
}

/* Object paths */

// object evaluates an object path (memoized), nil result is a null object
func (cs *csomSession) object(id string) (any, error) {
	if v, ok := cs.cache[id]; ok {
		return v, nil
	}
	op, ok := cs.paths[id]
	if !ok {
		return nil, csomInvalidQuery(fmt.Sprintf("The object path '%s' is not valid.", id))
	}
	if cs.busy[id] {
		return nil, csomInvalidQuery(fmt.Sprintf("The object path '%s' has a circular reference.", id))
	}
	cs.busy[id] = true
	defer delete(cs.busy, id)

	var res any
	var err error
	switch op.name() {
	case "StaticProperty", "StaticMethod":
		res, err = cs.static(op)
	case "Property", "Method":
		parent, perr := cs.object(op.attr("ParentId"))
		if perr != nil {
			return nil, perr
		}
		if parent == nil {
			return nil, csomNullReference()
		}
		var args csomArgs
		if args, err = cs.params(op.child("Parameters")); err == nil {
			res, err = cs.nav(parent, op.attr("Name"), args, op.name() == "Method")
		}
	case "Identity":
		res, err = cs.resolveIdentity(op.attr("Name"))
	default:
		err = csomInvalidQuery("Object path type '" + op.name() + "' is not supported.")
	}
	if err != nil {
		return nil, err
	}
	if v, ok := res.(*value); ok && v.v == nil {
		res = nil
	}
	cs.cache[id] = res
	return res, nil
}

func (cs *csomSession) static(op *xnode) (any, error) {
	typeID := strings.ToLower(op.attr("TypeId"))
	name := op.attr("Name")
	fn := csomStaticRegistry[typeID][strings.ToLower(name)]
	if fn == nil {
		return nil, csomInvalidQuery(fmt.Sprintf("Cannot find the static member '%s' of type '%s'.", name, op.attr("TypeId")))
	}
	args, err := cs.params(op.child("Parameters"))
	if err != nil {
		return nil, err
	}
	return fn(cs, args)
}

// nav resolves a member of an object: CSOM registry, then REST registry
func (cs *csomSession) nav(cur any, name string, args csomArgs, isMethod bool) (any, error) {
	k := kindOf(cur)
	lname := strings.ToLower(name)
	if fn, ok := csomRegistry[k][lname]; ok {
		return fn(cs, cur, args)
	}
	if e, ok := navRegistry[k][lname]; ok {
		s := segment{name: name, lname: lname, hasArgs: isMethod && len(args) > 0}
		for _, a := range args {
			if t, ok := a.(time.Time); ok {
				a = t.Format(time.RFC3339)
			}
			s.args = append(s.args, arg{val: a})
		}
		return e.fn(cs.c, cur, s)
	}
	if isMethod {
		switch lname {
		case "update":
			if _, ok := updateRegistry[k]; ok || k == "propertybag" {
				return noContent{}, nil // changes are applied immediately
			}
		case "deleteobject":
			if fn, ok := deleteRegistry[k]; ok {
				if err := fn(cs.c, cur); err != nil {
					return nil, err
				}
				return noContent{}, nil
			}
		}
		return nil, csomInvalidQuery(fmt.Sprintf("Method '%s' does not exist on type '%s'.", name, csomTypeName(cur)))
	}
	// Scalar property
	if e, ok := cur.(entity); ok {
		if key, v, ok := lookupProp(e.props(cs.c), name); ok {
			return &value{name: key, v: v}, nil
		}
	}
	return nil, csomInvalidQuery(fmt.Sprintf("The property or field '%s' does not exist on type '%s'.", name, csomTypeName(cur)))
}

// params parses a Parameters node
func (cs *csomSession) params(n *xnode) (csomArgs, error) {
	var res csomArgs
	if n == nil {
		return res, nil
	}
	for _, p := range n.children("Parameter") {
		v, err := cs.paramValue(p)
		if err != nil {
			return nil, err
		}
		res = append(res, v)
	}
	return res, nil
}

// paramValue parses a Parameter or Property value node
func (cs *csomSession) paramValue(p *xnode) (any, error) {
	if p.hasAttr("ObjectPathId") {
		return cs.object(p.attr("ObjectPathId"))
	}
	if p.hasAttr("TypeId") {
		res := map[string]any{}
		for _, prop := range p.children("Property") {
			v, err := cs.paramValue(prop)
			if err != nil {
				return nil, err
			}
			res[prop.attr("Name")] = v
		}
		return res, nil
	}
	text := p.Text
	switch strings.ToLower(p.attr("Type")) {
	case "null":
		return nil, nil
	case "number", "int32", "int64", "double", "single", "enum", "byte", "int16", "uint32":
		f, err := strconv.ParseFloat(strings.TrimSpace(text), 64)
		if err != nil {
			return nil, csomInvalidQuery("Invalid number value '" + text + "'.")
		}
		return f, nil
	case "boolean":
		return strings.EqualFold(strings.TrimSpace(text), "true"), nil
	case "datetime":
		t, err := parseCSOMDate(strings.TrimSpace(text))
		if err != nil {
			return nil, csomInvalidQuery("Invalid DateTime value '" + text + "'.")
		}
		return t, nil
	case "array":
		var res []any
		for _, o := range p.children("Object") {
			v, err := cs.paramValue(o)
			if err != nil {
				return nil, err
			}
			res = append(res, v)
		}
		return res, nil
	}
	return text, nil
}

func parseCSOMDate(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid date %s", s)
}

/* Actions */

func (cs *csomSession) action(a *xnode) error {
	id := a.attr("Id")
	switch a.name() {
	case "ObjectPath":
		obj, err := cs.object(a.attr("ObjectPathId"))
		if err != nil {
			return err
		}
		cs.emit(id, map[string]any{"IsNull": obj == nil})
	case "ObjectIdentityQuery":
		obj, err := cs.object(a.attr("ObjectPathId"))
		if err != nil {
			return err
		}
		if obj == nil {
			cs.emit(id, nil)
			return nil
		}
		res := map[string]any{"_ObjectType_": csomTypeName(obj)}
		if ident := cs.identity(obj); ident != "" {
			res["_ObjectIdentity_"] = ident
		}
		cs.emit(id, res)
	case "Query":
		obj, err := cs.object(a.attr("ObjectPathId"))
		if err != nil {
			return err
		}
		if obj == nil {
			cs.emit(id, nil)
			return nil
		}
		res, err := cs.query(obj, a.child("Query"), a.child("ChildItemQuery"))
		if err != nil {
			return err
		}
		cs.emit(id, res)
	case "SetProperty":
		obj, err := cs.object(a.attr("ObjectPathId"))
		if err != nil {
			return err
		}
		if obj == nil {
			return csomNullReference()
		}
		var v any
		if p := a.child("Parameter"); p != nil {
			if v, err = cs.paramValue(p); err != nil {
				return err
			}
		}
		return cs.setProperty(obj, a.attr("Name"), v)
	case "Method":
		obj, err := cs.object(a.attr("ObjectPathId"))
		if err != nil {
			return err
		}
		if obj == nil {
			return csomNullReference()
		}
		args, err := cs.params(a.child("Parameters"))
		if err != nil {
			return err
		}
		res, err := cs.nav(obj, a.attr("Name"), args, true)
		if err != nil {
			return err
		}
		return cs.emitResult(id, res)
	case "StaticMethod":
		res, err := cs.static(a)
		if err != nil {
			return err
		}
		return cs.emitResult(id, res)
	default:
		return csomInvalidQuery("Action '" + a.name() + "' is not supported.")
	}
	return nil
}

// emitResult writes a method result, void results produce no output
func (cs *csomSession) emitResult(id string, res any) error {
	switch v := res.(type) {
	case noContent:
		return nil
	case *value:
		cs.emit(id, cs.scalar(v.v))
		return nil
	case nil:
		cs.emit(id, nil)
		return nil
	case *binaryResult:
		cs.emit(id, string(v.data))
		return nil
	}
	out, err := cs.query(res, &xnode{Attrs: []xml.Attr{{Name: xml.Name{Local: "SelectAllProperties"}, Value: "true"}}}, nil)
	if err != nil {
		return err
	}
	cs.emit(id, out)
	return nil
}

func (cs *csomSession) setProperty(obj any, name string, v any) error {
	k := kindOf(obj)
	if fn, ok := csomSetterRegistry[k][strings.ToLower(name)]; ok {
		return fn(cs, obj, name, v)
	}
	if fn, ok := updateRegistry[k]; ok {
		if _, isEntity := v.(entity); isEntity {
			return csomInvalidQuery(fmt.Sprintf("The property '%s' of type '%s' can't be set to an object.", name, csomTypeName(obj)))
		}
		if t, ok := v.(time.Time); ok {
			v = spDate(t)
		}
		_, err := fn(cs.c, obj, map[string]any{name: v})
		return err
	}
	return csomInvalidQuery(fmt.Sprintf("The property '%s' of type '%s' can't be set.", name, csomTypeName(obj)))
}

/* Query results */

// query renders an object honoring Query and ChildItemQuery specs
func (cs *csomSession) query(obj any, q, childQ *xnode) (any, error) {
	switch v := obj.(type) {
	case *value:
		return cs.scalar(v.v), nil
	case *coll:
		res := map[string]any{"_ObjectType_": csomTypeName(v)}
		if childQ != nil {
			items := make([]any, 0, len(v.items))
			for _, e := range v.items {
				item, err := cs.render(e, childQ)
				if err != nil {
					return nil, err
				}
				items = append(items, item)
			}
			res["_Child_Items_"] = items
		}
		return res, nil
	case entity:
		return cs.render(v, q)
	}
	return nil, csomInvalidQuery(fmt.Sprintf("The object of type '%T' can't be queried.", obj))
}

// render renders an entity with a query spec (SelectAllProperties + Properties)
func (cs *csomSession) render(e entity, q *xnode) (map[string]any, error) {
	res := map[string]any{"_ObjectType_": csomTypeName(e)}
	if ident := cs.identity(e); ident != "" {
		res["_ObjectIdentity_"] = ident
	}
	props := e.props(cs.c)
	if q == nil || strings.EqualFold(q.attr("SelectAllProperties"), "true") {
		for k, v := range props {
			res[k] = cs.scalar(v)
		}
	}
	if q == nil {
		return res, nil
	}
	for _, p := range q.child("Properties").children("Property") {
		name := p.attr("Name")
		k := kindOf(e)
		_, isCSOMNav := csomRegistry[k][strings.ToLower(name)]
		_, isRESTNav := navRegistry[k][strings.ToLower(name)]
		if !isCSOMNav && !isRESTNav || strings.EqualFold(p.attr("ScalarProperty"), "true") {
			key, v, ok := lookupProp(props, name)
			if !ok {
				return nil, csomInvalidQuery(fmt.Sprintf("The property or field '%s' does not exist on type '%s'.", name, csomTypeName(e)))
			}
			res[key] = cs.scalar(v)
			continue
		}
		nav, err := cs.nav(e, name, nil, false)
		if err != nil {
			return nil, err
		}
		if nav == nil {
			res[name] = nil
			continue
		}
		sub, childQ := p.child("Query"), p.child("ChildItemQuery")
		if strings.EqualFold(p.attr("SelectAll"), "true") {
			all := &xnode{Attrs: []xml.Attr{{Name: xml.Name{Local: "SelectAllProperties"}, Value: "true"}}}
			if sub == nil {
				sub = all
			}
			if childQ == nil {
				childQ = all
			}
		}
		if _, ok := nav.(*coll); ok && childQ == nil {
			childQ = &xnode{}
		}
		v, err := cs.query(nav, sub, childQ)
		if err != nil {
			return nil, err
		}
		res[name] = v
	}
	return res, nil
}

// csomGUID is rendered as "/Guid(...)/" in CSOM responses
type csomGUID string

// scalar converts a property value to the CSOM JSON representation
func (cs *csomSession) scalar(v any) any {
	switch t := v.(type) {
	case csomGUID:
		return "/Guid(" + string(t) + ")/"
	case time.Time:
		if t.IsZero() {
			return "/Date(1,0,1,0,0,0,0)/"
		}
		t = t.UTC()
		return fmt.Sprintf("/Date(%d,%d,%d,%d,%d,%d,%d)/", t.Year(), int(t.Month())-1, t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond()/1e6)
	case complexValue:
		res := map[string]any{"_ObjectType_": t.typ}
		for k, val := range t.props {
			res[k] = cs.scalar(val)
		}
		return res
	case map[string]any:
		res := make(map[string]any, len(t))
		for k, val := range t {
			res[k] = cs.scalar(val)
		}
		return res
	case []any:
		res := make([]any, 0, len(t))
		for _, val := range t {
			res = append(res, cs.scalar(val))
		}
		return res
	case entity:
		out, _ := cs.render(t, nil)
		return out
	}
	return v
}

// csomTypeName returns the client object type name
func csomTypeName(obj any) string {
	switch v := obj.(type) {
	case *coll:
		if strings.HasPrefix(v.typ, "SP.Data.") {
			return "SP.ListItemCollection"
		}
		return v.typ + "Collection"
	case rootNode:
		return "SP.RequestContext"
	case entity:
		t := v.typeName()
		if strings.HasPrefix(t, "SP.Data.") {
			return "SP.ListItem"
		}
		return t
	}
	return fmt.Sprintf("%T", obj)
}

/* Object identities */

func (m *model) csomIdentity() string { return csomIdentityPrefix + ":site:" + m.id }
func (w *web) csomIdentity() string   { return w.m.csomIdentity() + ":web:" + w.id }

// identity builds `_ObjectIdentity_` of an object
func (cs *csomSession) identity(obj any) string {
	id := csomObjectIdentity(obj)
	if id == "" {
		return ""
	}
	return cs.corr + "|" + id
}

func csomObjectIdentity(obj any) string {
	switch v := obj.(type) {
	case *model:
		return v.csomIdentity()
	case *web:
		return v.csomIdentity()
	case *list:
		return v.web.csomIdentity() + ":list:" + v.id
	case *item:
		return v.list.web.csomIdentity() + ":list:" + v.list.id + ":item:" + strconv.Itoa(v.id) + ",1"
	case *folder:
		return v.web.csomIdentity() + ":folder:" + v.id
	case *file:
		return v.folder.web.csomIdentity() + ":file:" + v.id
	case *field:
		if o := csomObjectIdentity(v.owner); o != "" {
			return o + ":field:" + v.id
		}
	case *contentType:
		if o := csomObjectIdentity(v.owner); o != "" {
			return o + ":contenttype:" + v.id
		}
	case *fieldLink:
		return csomObjectIdentity(v.ct) + ":fl:" + v.id
	case *group:
		return v.m.csomIdentity() + ":g:" + strconv.Itoa(v.id)
	case *user:
		return v.m.csomIdentity() + ":u:" + strconv.Itoa(v.id)
	case interface{ csomIdentity() string }:
		return v.csomIdentity()
	}
	return ""
}

// resolveIdentity resolves an Identity object path name
func (cs *csomSession) resolveIdentity(name string) (any, error) {
	ident := name
	if i := strings.LastIndex(ident, "|"); i >= 0 {
		ident = ident[i+1:]
	}
	notFound := &csomError{typeName: "Microsoft.SharePoint.Client.ResourceNotFoundException", msg: "The object specified does not exist: " + name, code: -2146232832}
	parts := strings.Split(ident, ":")
	if len(parts) < 3 || !strings.EqualFold(parts[0], csomIdentityPrefix) || len(parts)%2 != 1 {
		if r, ok := resolveExtIdentity(cs, ident); ok {
			return r, nil
		}
		return nil, csomInvalidQuery("The object identity '" + name + "' is not valid.")
	}
	m := cs.c.m
	var cur any
	for i := 1; i+1 < len(parts); i += 2 {
		key, val := strings.ToLower(parts[i]), parts[i+1]
		var next any
		switch key {
		case "site":
			if strings.EqualFold(val, m.id) {
				next = m
			}
		case "web":
			if w := m.webByID(val); w != nil {
				next = w
			}
		case "list":
			if w, ok := cur.(*web); ok {
				for _, l := range w.lists {
					if strings.EqualFold(l.id, val) {
						next = l
					}
				}
			}
		case "item":
			if l, ok := cur.(*list); ok {
				n, _ := strconv.Atoi(strings.Split(val, ",")[0])
				if it := l.itemByID(n); it != nil {
					next = it
				}
			}
		case "folder":
			if f := m.folderByID(val); f != nil {
				next = f
			}
		case "file":
			if f := m.fileByID(val); f != nil {
				next = f
			}
		case "field":
			if o, ok := cur.(fieldOwner); ok {
				if f := findField(o.getFields(), func(f *field) bool { return strings.EqualFold(f.id, val) }); f != nil {
					next = f
				}
			}
		case "contenttype":
			if o, ok := cur.(ctOwner); ok {
				if ct := findCT(o.getCTs(), val); ct != nil {
					next = ct
				}
			}
		case "fl":
			if ct, ok := cur.(*contentType); ok {
				for _, fl := range ct.fieldLinks {
					if strings.EqualFold(fl.id, val) {
						next = fl
					}
				}
			}
		case "g":
			n, _ := strconv.Atoi(val)
			if g := m.groupByID(n); g != nil {
				next = g
			}
		case "u":
			n, _ := strconv.Atoi(val)
			if u := m.userByID(n); u != nil {
				next = u
			}
		default:
			return nil, csomInvalidQuery("The object identity '" + name + "' is not valid.")
		}
		if next == nil {
			return nil, notFound
		}
		cur = next
	}
	return cur, nil
}

// csomIdentityResolvers resolve identities of extension objects (e.g. taxonomy)
var csomIdentityResolvers []func(cs *csomSession, ident string) (any, bool)

func resolveExtIdentity(cs *csomSession, ident string) (any, bool) {
	for _, fn := range csomIdentityResolvers {
		if r, ok := fn(cs, ident); ok {
			return r, true
		}
	}
	return nil, false
}
