package spmock

import (
	"strings"
	"time"
)

/* Root endpoints */

func init() {
	onProp("root", "web", func(c *ctx, _ rootNode, _ segment) (any, error) { return c.web, nil })
	onProp("root", "site", func(c *ctx, _ rootNode, _ segment) (any, error) { return c.m, nil })
	onMethod("root", "contextinfo", func(c *ctx, _ rootNode, _ segment) (any, error) {
		return &value{name: "GetContextWebInformation", typ: "SP.ContextWebInformation", v: complexValue{
			typ: "SP.ContextWebInformation",
			props: map[string]any{
				"FormDigestTimeoutSeconds": 1800,
				"FormDigestValue":          c.site.srv.Directory.issueDigest(),
				"LibraryVersion":           "16.0.25409.12004",
				"SiteFullUrl":              c.site.URL(),
				"SupportedSchemaVersions":  []string{"14.0.0.0", "15.0.0.0"},
				"WebFullUrl":               "https://" + c.site.Host + c.web.serverRelativeURL,
			},
		}}, nil
	})
	onProp("root", "$metadata", func(_ *ctx, _ rootNode, _ segment) (any, error) {
		return &binaryResult{contentType: "application/xml;charset=utf-8", data: spoMetadata()}, nil
	})
}

/* Web */

func (w *web) kind() string     { return "web" }
func (w *web) typeName() string { return "SP.Web" }
func (w *web) apiBase(c *ctx) string {
	return "https://" + c.site.Host + w.serverRelativeURL + "/_api/"
}
func (w *web) uri(c *ctx) string { return w.apiBase(c) + "Web" }
func (w *web) url(c *ctx) string { return "https://" + c.site.Host + w.serverRelativeURL }

func (w *web) props(c *ctx) map[string]any {
	lastModified := w.created
	for _, l := range w.lists {
		if l.modified.After(lastModified) {
			lastModified = l.modified
		}
	}
	return map[string]any{
		"Id":                            w.id,
		"Title":                         w.title,
		"Description":                   w.description,
		"Created":                       w.created,
		"Language":                      w.language,
		"LastItemModifiedDate":          lastModified,
		"LastItemUserModifiedDate":      lastModified,
		"ServerRelativeUrl":             w.serverRelativeURL,
		"Url":                           w.url(c),
		"WebTemplate":                   w.webTemplate,
		"Configuration":                 0,
		"UIVersion":                     15,
		"RecycleBinEnabled":             true,
		"QuickLaunchEnabled":            true,
		"EnableMinimalDownload":         false,
		"MasterUrl":                     w.serverRelativeURL + "/_catalogs/masterpage/seattle.master",
		"CustomMasterUrl":               w.serverRelativeURL + "/_catalogs/masterpage/seattle.master",
		"WelcomePage":                   w.rootFolder.welcome,
		"IsMultilingual":                false,
		"NoCrawl":                       false,
		"SiteLogoUrl":                   nil,
		"UIVersionConfigurationEnabled": false,
		"CurrentChangeToken":            complexValue{typ: "SP.ChangeToken", props: map[string]any{"StringValue": w.m.currentChangeToken()}},
		"ResourcePath":                  complexValue{typ: "SP.ResourcePath", props: map[string]any{"DecodedUrl": w.url(c)}},
	}
}

func init() {
	onUpdate("web", func(c *ctx, w *web, body map[string]any) (any, error) {
		for k, v := range body {
			switch strings.ToLower(k) {
			case "title":
				w.title, _ = v.(string)
			case "description":
				w.description, _ = v.(string)
			}
		}
		return nil, nil
	})
	onDelete("web", func(c *ctx, w *web) error {
		if w.parent == nil {
			return errForbidden("Root web can't be deleted with this method.")
		}
		if len(w.webs) > 0 {
			return errServer("Error deleting Web site \"" + w.serverRelativeURL + "\". You can't delete a site that has subsites.")
		}
		for i, x := range w.parent.webs {
			if x == w {
				w.parent.webs = append(w.parent.webs[:i], w.parent.webs[i+1:]...)
				break
			}
		}
		delete(w.m.webs, strings.ToLower(w.serverRelativeURL))
		return nil
	})

	onProp("web", "parentweb", func(c *ctx, w *web, _ segment) (any, error) {
		if w.parent == nil {
			return w, nil
		}
		return w.parent, nil
	})
	onProp("web", "rootfolder", func(c *ctx, w *web, _ segment) (any, error) { return w.rootFolder, nil })

	onProp("web", "webs", func(c *ctx, w *web, _ segment) (any, error) { return websColl(c, w), nil })
	onMethod("coll:webs", "add", func(c *ctx, cl *coll, _ segment) (any, error) {
		parent := c.m.webByURL(strings.TrimSuffix(strings.TrimPrefix(cl.curi, "https://"+c.site.Host), "/_api/Web/Webs"))
		if parent == nil {
			parent = c.web
		}
		body := c.jsonBody()
		params, _ := body["parameters"].(map[string]any)
		if params == nil {
			params = body
		}
		title, _ := params["Title"].(string)
		u, _ := params["Url"].(string)
		template, _ := params["WebTemplate"].(string)
		if u == "" || strings.ContainsAny(u, "/\\?#") {
			return nil, errBadRequest("Invalid web URL")
		}
		srURL := parent.serverRelativeURL + "/" + u
		if c.m.webByURL(srURL) != nil {
			return nil, errServer("The Web site address \"" + srURL + "\" is already in use.")
		}
		w := c.m.newWeb(parent, srURL, title, template)
		if d, ok := params["Description"].(string); ok {
			w.description = d
		}
		return w, nil
	})

	onProp("web", "allproperties", func(c *ctx, w *web, _ segment) (any, error) {
		return &propertyBag{owner: w, values: stringMapToAny(w.bag), apiURI: w.uri(c) + "/AllProperties", typ: "SP.PropertyValues", readOnly: false, set: func(k string, v any) { w.bag[k] = anyToString(v) }}, nil
	})
}

func websColl(c *ctx, w *web) *coll {
	items := make([]entity, 0, len(w.webs))
	for _, x := range w.webs {
		items = append(items, x)
	}
	return &coll{k: "webs", typ: "SP.Web", curi: w.uri(c) + "/Webs", items: items}
}

/* Site collection */

func (m *model) kind() string     { return "site" }
func (m *model) typeName() string { return "SP.Site" }
func (m *model) uri(c *ctx) string {
	return "https://" + c.site.Host + m.rootWeb.serverRelativeURL + "/_api/Site"
}

func (m *model) props(c *ctx) map[string]any {
	siteURL := c.site.URL()
	return map[string]any{
		"Id":                            m.id,
		"Url":                           siteURL,
		"ServerRelativeUrl":             m.rootWeb.serverRelativeURL,
		"PrimaryUri":                    "https://" + c.site.Host + "/",
		"ReadOnly":                      false,
		"CompatibilityLevel":            15,
		"AllowDesigner":                 true,
		"ShareByEmailEnabled":           true,
		"ShareByLinkEnabled":            true,
		"UIVersionConfigurationEnabled": false,
		"MaxItemsPerThrottledOperation": 5000,
		"CurrentChangeToken":            complexValue{typ: "SP.ChangeToken", props: map[string]any{"StringValue": m.currentChangeToken()}},
		"ResourcePath":                  complexValue{typ: "SP.ResourcePath", props: map[string]any{"DecodedUrl": siteURL}},
		"UpgradeReminderDate":           time.Date(1899, 12, 30, 0, 0, 0, 0, time.UTC),
	}
}

func init() {
	onProp("site", "rootweb", func(c *ctx, m *model, _ segment) (any, error) { return m.rootWeb, nil })
	onMethod("site", "openwebbyid", func(c *ctx, m *model, s segment) (any, error) {
		w := m.webByID(s.str("", 0))
		if w == nil {
			return nil, errNotFound("Web with ID " + s.str("", 0) + " is not found.")
		}
		return w, nil
	})
	onProp("site", "owner", func(c *ctx, m *model, _ segment) (any, error) {
		for _, u := range m.users {
			if u.isSiteAdmin && !u.hidden {
				return u, nil
			}
		}
		return m.users[0], nil
	})
}

/* Property bags (Web AllProperties, Folder/File Properties) */

type propertyBag struct {
	owner    any
	values   map[string]any
	apiURI   string
	typ      string
	readOnly bool
	set      func(key string, v any)
}

func (p *propertyBag) kind() string      { return "propertybag" }
func (p *propertyBag) typeName() string  { return p.typ }
func (p *propertyBag) uri(_ *ctx) string { return p.apiURI }
func (p *propertyBag) props(_ *ctx) map[string]any {
	res := map[string]any{}
	for k, v := range p.values {
		res[encodePropName(k)] = v
	}
	return res
}

// encodePropName escapes property bag keys as SharePoint does in OData (_x005f_ for "_", etc.)
func encodePropName(k string) string {
	var b strings.Builder
	for _, r := range k {
		switch r {
		case '_':
			b.WriteString("_x005f_")
		case ' ':
			b.WriteString("_x0020_")
		case '.':
			b.WriteString("_x002e_")
		case '-':
			b.WriteString("_x002d_")
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func stringMapToAny(m map[string]string) map[string]any {
	res := make(map[string]any, len(m))
	for k, v := range m {
		res[k] = v
	}
	return res
}

func anyToString(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case nil:
		return ""
	}
	return strings.TrimSpace(strings.Trim(jsonString(v), `"`))
}
