package spmock

import (
	"encoding/json"
	"strconv"
	"strings"
)

/* Shared helpers of extension domains (changes, profiles, search, ...) */

// restObj is a generic entity with precomputed properties
type restObj struct {
	k   string // registry kind
	typ string // OData entity type name
	u   string // absolute entity URI
	p   map[string]any
}

func (o *restObj) kind() string                { return o.k }
func (o *restObj) typeName() string            { return o.typ }
func (o *restObj) uri(_ *ctx) string           { return o.u }
func (o *restObj) props(_ *ctx) map[string]any { return o.p }

// voidResult renders a void service operation response as SharePoint does:
// verbose `{"d":{"<Method>":null}}`, JSON light `{"odata.null":true}`
func voidResult(c *ctx, method string) *rawJSON {
	if c.mode == modeVerbose {
		b, _ := json.Marshal(map[string]any{"d": map[string]any{method: nil}})
		return &rawJSON{data: b}
	}
	return &rawJSON{data: []byte(`{"odata.null":true}`)}
}

// stringList reads Collection(Edm.String) payload values in any OData flavor:
// a JSON array or a verbose `{"results":[...]}` object
func stringList(v any) []string {
	if m, ok := v.(map[string]any); ok {
		v = m["results"]
	}
	arr, ok := v.([]any)
	if !ok {
		if s, ok := v.(string); ok && s != "" {
			return []string{s}
		}
		return nil
	}
	res := make([]string, 0, len(arr))
	for _, x := range arr {
		res = append(res, anyToString(x))
	}
	return res
}

// objectList reads a collection of complex values in any OData flavor
func objectList(v any) []map[string]any {
	if m, ok := v.(map[string]any); ok {
		v = m["results"]
	}
	arr, _ := v.([]any)
	res := make([]map[string]any, 0, len(arr))
	for _, x := range arr {
		if m, ok := x.(map[string]any); ok {
			delete(m, "__metadata")
			res = append(res, m)
		}
	}
	return res
}

// bodyParam returns a named parameter object of a service operation payload,
// e.g. {"query": {...}}, matching the name case-insensitively
func bodyParam(body map[string]any, name string) (map[string]any, bool) {
	_, v, ok := lookupProp(body, name)
	if !ok {
		return nil, false
	}
	m, ok := v.(map[string]any)
	if ok {
		delete(m, "__metadata")
	}
	return m, ok
}

func boolParam(m map[string]any, name string) bool {
	_, v, ok := lookupProp(m, name)
	if !ok {
		return false
	}
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true")
	case float64:
		return t != 0
	}
	return false
}

func strParam(m map[string]any, name string) string {
	_, v, ok := lookupProp(m, name)
	if !ok || v == nil {
		return ""
	}
	return anyToString(v)
}

func intParam(m map[string]any, name string) (int, bool) {
	_, v, ok := lookupProp(m, name)
	if !ok || v == nil {
		return 0, false
	}
	switch t := v.(type) {
	case float64:
		return int(t), true
	case string:
		n, err := strconv.Atoi(t)
		return n, err == nil
	}
	return 0, false
}

// kvList renders Collection(SP.KeyValue)
func kvList(pairs ...[3]string) []any {
	res := make([]any, 0, len(pairs))
	for _, p := range pairs {
		res = append(res, kv(p[0], p[1], p[2]))
	}
	return res
}

func kv(key, val, valueType string) complexValue {
	var v any = val
	if val == "\x00" {
		v = nil
	}
	return complexValue{typ: "SP.KeyValue", props: map[string]any{"Key": key, "Value": v, "ValueType": valueType}}
}

// isTenantEmail reports whether an email belongs to the mock tenant
func isTenantEmail(email string) bool {
	e := strings.ToLower(email)
	return strings.HasSuffix(e, "@contoso.onmicrosoft.com") || strings.HasSuffix(e, "@contoso.com")
}
