package spmock

import (
	"encoding/xml"
	"fmt"
	"html"
	"strconv"
	"strings"
)

/* Fields */

var fieldTypeKinds = map[string]int{
	"Integer": 1, "Text": 2, "Note": 3, "DateTime": 4, "Counter": 5, "Choice": 6, "Lookup": 7,
	"Boolean": 8, "Number": 9, "Currency": 10, "URL": 11, "Computed": 12, "Guid": 14,
	"MultiChoice": 15, "File": 18, "User": 20, "ContentTypeId": 25,
}

func fieldTypeName(kind int) string {
	for k, v := range fieldTypeKinds {
		if v == kind {
			return k
		}
	}
	return "Text"
}

func newField(owner any, internalName, title, typ, group string) *field {
	f := &field{
		owner:        owner,
		id:           newGUID(),
		title:        title,
		internalName: internalName,
		typeAsString: typ,
		typeKind:     fieldTypeKinds[typ],
		group:        group,
		canBeDeleted: true,
		extra:        map[string]any{},
	}
	f.schemaXML = fmt.Sprintf(`<Field ID="{%s}" Type="%s" Name="%s" StaticName="%s" DisplayName="%s" Group="%s" />`,
		f.id, typ, internalName, internalName, html.EscapeString(title), html.EscapeString(group))
	return f
}

func builtInField(owner any, internalName, title, typ string, readOnly, hidden bool) *field {
	f := newField(owner, internalName, title, typ, "_Hidden")
	f.readOnly, f.hidden, f.canBeDeleted, f.fromBaseType = readOnly, hidden, false, true
	return f
}

func defaultWebFields(w *web) []*field {
	fs := []*field{
		builtInField(w, "Title", "Title", "Text", false, false),
		builtInField(w, "ID", "ID", "Counter", true, false),
		builtInField(w, "ContentType", "Content Type", "Computed", true, false),
		builtInField(w, "Created", "Created", "DateTime", true, false),
		builtInField(w, "Modified", "Modified", "DateTime", true, false),
		builtInField(w, "Author", "Created By", "User", true, false),
		builtInField(w, "Editor", "Modified By", "User", true, false),
		newField(w, "Language", "Language", "Choice", "Core Document Columns"),
		newField(w, "Comments", "Comments", "Note", "Core Document Columns"),
		newField(w, "Category", "Category", "Text", "Core Contact and Calendar Columns"),
		newField(w, "StartDate", "Start Date", "DateTime", "Base Columns"),
	}
	for _, f := range fs[7:] {
		f.canBeDeleted = false
	}
	return fs
}

func defaultListFields(l *list) []*field {
	fs := []*field{
		builtInField(l, "Title", "Title", "Text", false, false),
		builtInField(l, "ID", "ID", "Counter", true, false),
		builtInField(l, "ContentTypeId", "Content Type ID", "ContentTypeId", true, true),
		builtInField(l, "ContentType", "Content Type", "Computed", true, false),
		builtInField(l, "Created", "Created", "DateTime", true, false),
		builtInField(l, "Modified", "Modified", "DateTime", true, false),
		builtInField(l, "Author", "Created By", "User", true, false),
		builtInField(l, "Editor", "Modified By", "User", true, false),
		builtInField(l, "Attachments", "Attachments", "Attachments", true, false),
		builtInField(l, "FileLeafRef", "Name", "File", false, true),
		builtInField(l, "FileRef", "URL Path", "Lookup", true, true),
		builtInField(l, "FSObjType", "Item Type", "Lookup", true, true),
		builtInField(l, "GUID", "GUID", "Guid", true, true),
		builtInField(l, "_UIVersionString", "Version", "Text", true, false),
		builtInField(l, "LinkTitle", "Title", "Computed", true, false),
	}
	return fs
}

func (f *field) entityPropertyName() string {
	if strings.HasPrefix(f.internalName, "_") {
		return "OData_" + f.internalName
	}
	return f.internalName
}

func (f *field) kind() string { return "field" }
func (f *field) typeName() string {
	switch f.typeAsString {
	case "Text":
		return "SP.FieldText"
	case "Note":
		return "SP.FieldMultiLineText"
	case "DateTime":
		return "SP.FieldDateTime"
	case "Number":
		return "SP.FieldNumber"
	case "Choice":
		return "SP.FieldChoice"
	case "Lookup":
		return "SP.FieldLookup"
	case "User":
		return "SP.FieldUser"
	case "Computed":
		return "SP.FieldComputed"
	case "Guid":
		return "SP.FieldGuid"
	}
	return "SP.Field"
}

func (f *field) ownerURI(c *ctx) string {
	switch o := f.owner.(type) {
	case *list:
		return o.uri(c)
	case *web:
		return o.uri(c)
	}
	return c.web.uri(c)
}

func (f *field) uri(c *ctx) string { return f.ownerURI(c) + "/Fields(guid'" + f.id + "')" }

func (f *field) props(c *ctx) map[string]any {
	scope := ""
	switch o := f.owner.(type) {
	case *list:
		scope = o.serverRelativeURL()
	case *web:
		scope = o.serverRelativeURL
	}
	res := map[string]any{
		"AutoIndexed":          false,
		"CanBeDeleted":         f.canBeDeleted,
		"DefaultValue":         nil,
		"Description":          f.description,
		"EnforceUniqueValues":  false,
		"EntityPropertyName":   f.entityPropertyName(),
		"FieldTypeKind":        f.typeKind,
		"Filterable":           true,
		"FromBaseType":         f.fromBaseType,
		"Group":                f.group,
		"Hidden":               f.hidden,
		"Id":                   f.id,
		"Indexed":              false,
		"IndexStatus":          0,
		"InternalName":         f.internalName,
		"JSLink":               "clienttemplates.js",
		"ReadOnlyField":        f.readOnly,
		"Required":             f.required,
		"SchemaXml":            f.schemaXML,
		"Scope":                scope,
		"Sealed":               !f.canBeDeleted,
		"ShowInFiltersPane":    0,
		"Sortable":             true,
		"StaticName":           f.internalName,
		"Title":                f.title,
		"TypeAsString":         f.typeAsString,
		"TypeDisplayName":      f.typeAsString,
		"TypeShortDescription": f.typeAsString,
	}
	for k, v := range f.extra {
		res[k] = v
	}
	return res
}

type fieldOwner interface {
	getFields() []*field
	setFields([]*field)
}

func (w *web) getFields() []*field   { return w.fields }
func (w *web) setFields(f []*field)  { w.fields = f }
func (l *list) getFields() []*field  { return l.fields }
func (l *list) setFields(f []*field) { l.fields = f }

func findField(fields []*field, test func(f *field) bool) *field {
	for _, f := range fields {
		if test(f) {
			return f
		}
	}
	return nil
}

func fieldsColl(c *ctx, owner fieldOwner, ownerURI string) *coll {
	fields := owner.getFields()
	items := make([]entity, 0, len(fields))
	for _, f := range fields {
		items = append(items, f)
	}
	return &coll{
		k: "fields", typ: "SP.Field", curi: ownerURI + "/Fields", items: items, owner: owner,
		index: func(c *ctx, s segment) (any, error) {
			id := strings.Trim(s.str("", 0), "{}")
			if f := findField(owner.getFields(), func(f *field) bool { return strings.EqualFold(f.id, id) }); f != nil {
				return f, nil
			}
			return nil, errArgument("Invalid field name. {" + id + "}  " + ownerURI)
		},
		add: func(c *ctx, body map[string]any) (any, error) {
			title, _ := body["Title"].(string)
			if title == "" {
				return nil, errBadRequest("Field title is required")
			}
			kind := 2
			if v, ok := toFloat(body["FieldTypeKind"]); ok {
				kind = int(v)
			}
			return addField(owner, title, fieldInternalName(title), fieldTypeName(kind), body)
		},
	}
}

func fieldInternalName(title string) string {
	name := nonURLChars.ReplaceAllString(title, "")
	if name == "" {
		name = "Field"
	}
	if len(name) > 32 {
		name = name[:32]
	}
	return name
}

func addField(owner fieldOwner, title, internalName, typ string, body map[string]any) (*field, error) {
	name := internalName
	for i := 0; findField(owner.getFields(), func(f *field) bool { return strings.EqualFold(f.internalName, name) }) != nil; i++ {
		name = internalName + strconv.Itoa(i)
	}
	f := newField(owner, name, title, typ, "Custom Columns")
	for k, v := range body {
		switch strings.ToLower(k) {
		case "title", "fieldtypekind", "typeasstring", "internalname", "staticname":
		case "description":
			f.description, _ = v.(string)
		case "required":
			f.required, _ = v.(bool)
		case "hidden":
			f.hidden, _ = v.(bool)
		case "group":
			f.group, _ = v.(string)
		default:
			f.extra[k] = v
		}
	}
	owner.setFields(append(owner.getFields(), f))
	return f, nil
}

func init() {
	onProp("web", "fields,availablefields", func(c *ctx, w *web, _ segment) (any, error) { return fieldsColl(c, w, w.uri(c)), nil })
	onProp("list", "fields", func(c *ctx, l *list, _ segment) (any, error) { return fieldsColl(c, l, l.uri(c)), nil })
	onMethod("coll:fields", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) { return cl.index(c, s) })
	onMethod("coll:fields", "getbytitle", func(c *ctx, cl *coll, s segment) (any, error) {
		title := s.str("", 0)
		if f := findField(cl.owner.(fieldOwner).getFields(), func(f *field) bool { return strings.EqualFold(f.title, title) }); f != nil {
			return f, nil
		}
		return nil, errArgument("Invalid field name. " + title)
	})
	onMethod("coll:fields", "getbyinternalnameortitle", func(c *ctx, cl *coll, s segment) (any, error) {
		name := s.str("", 0)
		fields := cl.owner.(fieldOwner).getFields()
		if f := findField(fields, func(f *field) bool { return strings.EqualFold(f.internalName, name) }); f != nil {
			return f, nil
		}
		if f := findField(fields, func(f *field) bool { return strings.EqualFold(f.title, name) }); f != nil {
			return f, nil
		}
		return nil, errArgument("Column '" + name + "' does not exist. It may have been deleted by another user.")
	})
	onMethod("coll:fields", "createfieldasxml", func(c *ctx, cl *coll, s segment) (any, error) {
		body := c.jsonBody()
		params, _ := body["parameters"].(map[string]any)
		schema, _ := params["SchemaXml"].(string)
		def := &struct {
			Type        string `xml:"Type,attr"`
			Name        string `xml:"Name,attr"`
			StaticName  string `xml:"StaticName,attr"`
			DisplayName string `xml:"DisplayName,attr"`
			Title       string `xml:"Title,attr"`
			Group       string `xml:"Group,attr"`
		}{}
		if err := xml.Unmarshal([]byte(schema), def); err != nil {
			return nil, errBadRequest("Invalid field schema XML: " + err.Error())
		}
		title := def.DisplayName
		if title == "" {
			title = def.Title
		}
		name := def.Name
		if name == "" {
			name = def.StaticName
		}
		if name == "" {
			name = fieldInternalName(title)
		}
		if def.Type == "" {
			def.Type = "Text"
		}
		f, err := addField(cl.owner.(fieldOwner), title, name, def.Type, map[string]any{"Group": def.Group})
		if err != nil {
			return nil, err
		}
		f.schemaXML = schema
		return f, nil
	})
	onUpdate("field", func(c *ctx, f *field, body map[string]any) (any, error) {
		for k, v := range body {
			switch strings.ToLower(k) {
			case "title":
				f.title, _ = v.(string)
			case "description":
				f.description, _ = v.(string)
			case "hidden":
				f.hidden, _ = v.(bool)
			case "required":
				f.required, _ = v.(bool)
			case "group":
				f.group, _ = v.(string)
			default:
				f.extra[k] = v
			}
		}
		return nil, nil
	})
	onDelete("field", func(c *ctx, f *field) error {
		if !f.canBeDeleted {
			return errServer("You cannot delete a hidden column.")
		}
		owner := f.owner.(fieldOwner)
		fields := owner.getFields()
		for i, x := range fields {
			if x == f {
				owner.setFields(append(fields[:i:i], fields[i+1:]...))
				break
			}
		}
		return nil
	})
}

/* Views */

func (v *view) kind() string      { return "view" }
func (v *view) typeName() string  { return "SP.View" }
func (v *view) uri(c *ctx) string { return v.list.uri(c) + "/Views(guid'" + v.id + "')" }

func (v *view) serverRelativeURL() string {
	page := strings.ReplaceAll(v.title, " ", "")
	if v.list.isLibrary() {
		return v.list.serverRelativeURL() + "/Forms/" + page + ".aspx"
	}
	return v.list.serverRelativeURL() + "/" + page + ".aspx"
}

func (v *view) listViewXML() string {
	if x, ok := v.extra["ListViewXml"].(string); ok && x != "" {
		return x
	}
	var fields strings.Builder
	for _, f := range v.viewFields {
		fields.WriteString(`<FieldRef Name="` + f + `" />`)
	}
	return fmt.Sprintf(`<View Name="{%s}" DefaultView="%s" MobileView="TRUE" Type="HTML" DisplayName="%s" Url="%s" Level="1" BaseViewID="1" ContentTypeID="0x" ImageUrl="/_layouts/15/images/generic.png?rev=47">`+
		`<Query>%s</Query><ViewFields>%s</ViewFields><RowLimit Paged="TRUE">%d</RowLimit><JSLink>clienttemplates.js</JSLink><XslLink Default="TRUE">main.xsl</XslLink><Toolbar Type="Standard"/></View>`,
		strings.ToUpper(v.id), strings.ToUpper(strconv.FormatBool(v.defaultView)), html.EscapeString(v.title), v.serverRelativeURL(),
		v.viewQuery, fields.String(), v.rowLimit)
}

func (v *view) props(c *ctx) map[string]any {
	res := map[string]any{
		"BaseViewId":                "1",
		"DefaultView":               v.defaultView,
		"DefaultViewForContentType": false,
		"EditorModified":            false,
		"Hidden":                    v.hidden,
		"HtmlSchemaXml":             v.listViewXML(),
		"Id":                        v.id,
		"ImageUrl":                  "/_layouts/15/images/generic.png?rev=47",
		"IncludeRootFolder":         false,
		"JSLink":                    "clienttemplates.js",
		"ListViewXml":               v.listViewXML(),
		"MobileDefaultView":         v.defaultView,
		"MobileView":                true,
		"OrderedView":               false,
		"Paged":                     true,
		"PersonalView":              v.personal,
		"ReadOnlyView":              false,
		"RequiresClientIntegration": false,
		"RowLimit":                  v.rowLimit,
		"Scope":                     0,
		"ServerRelativeUrl":         v.serverRelativeURL(),
		"TabularView":               true,
		"Threaded":                  false,
		"Title":                     v.title,
		"ViewQuery":                 v.viewQuery,
		"ViewType":                  "HTML",
		"ViewData":                  nil,
	}
	for k, val := range v.extra {
		if k != "ListViewXml" {
			res[k] = val
		}
	}
	return res
}

func viewsColl(c *ctx, l *list) *coll {
	items := make([]entity, 0, len(l.views))
	for _, v := range l.views {
		items = append(items, v)
	}
	return &coll{
		k: "views", typ: "SP.View", curi: l.uri(c) + "/Views", items: items, owner: l,
		index: func(c *ctx, s segment) (any, error) {
			id := s.str("", 0)
			for _, v := range l.views {
				if strings.EqualFold(v.id, id) {
					return v, nil
				}
			}
			return nil, errArgument("The specified view is invalid.")
		},
		add: func(c *ctx, body map[string]any) (any, error) {
			title, _ := body["Title"].(string)
			if title == "" {
				return nil, errBadRequest("View title is required")
			}
			v := &view{list: l, id: newGUID(), title: title, rowLimit: 30, viewFields: []string{"LinkTitle"}, extra: map[string]any{}}
			for k, val := range body {
				switch strings.ToLower(k) {
				case "title":
				case "personalview":
					v.personal, _ = val.(bool)
				case "rowlimit":
					if n, ok := toFloat(val); ok {
						v.rowLimit = int(n)
					}
				case "viewquery":
					v.viewQuery, _ = val.(string)
				case "setasdefaultview", "defaultview":
					if b, _ := val.(bool); b {
						for _, x := range l.views {
							x.defaultView = false
						}
						v.defaultView = true
					}
				default:
					v.extra[k] = val
				}
			}
			l.views = append(l.views, v)
			return v, nil
		},
	}
}

func init() {
	onProp("list", "views", func(c *ctx, l *list, _ segment) (any, error) { return viewsColl(c, l), nil })
	onProp("list", "defaultview", func(c *ctx, l *list, _ segment) (any, error) {
		for _, v := range l.views {
			if v.defaultView {
				return v, nil
			}
		}
		return nil, errNotFound("Default view is not found")
	})
	onMethod("list", "getview", func(c *ctx, l *list, s segment) (any, error) { return viewsColl(c, l).index(c, s) })
	onMethod("coll:views", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) { return cl.index(c, s) })
	onMethod("coll:views", "getbytitle", func(c *ctx, cl *coll, s segment) (any, error) {
		title := s.str("", 0)
		for _, v := range cl.owner.(*list).views {
			if strings.EqualFold(v.title, title) {
				return v, nil
			}
		}
		return nil, errArgument("The specified view is invalid.")
	})
	onUpdate("view", func(c *ctx, v *view, body map[string]any) (any, error) {
		for k, val := range body {
			switch strings.ToLower(k) {
			case "title":
				v.title, _ = val.(string)
			case "personalview":
				v.personal, _ = val.(bool)
			case "hidden":
				v.hidden, _ = val.(bool)
			case "rowlimit":
				if n, ok := toFloat(val); ok {
					v.rowLimit = int(n)
				}
			case "viewquery":
				v.viewQuery, _ = val.(string)
			default:
				v.extra[k] = val
			}
		}
		return nil, nil
	})
	onDelete("view", func(c *ctx, v *view) error {
		if v.defaultView {
			return errServer("You cannot delete the default view for a list.")
		}
		l := v.list
		for i, x := range l.views {
			if x == v {
				l.views = append(l.views[:i], l.views[i+1:]...)
				break
			}
		}
		return nil
	})
	onMethod("view", "setviewxml", func(c *ctx, v *view, _ segment) (any, error) {
		body := c.jsonBody()
		x, _ := body["viewXml"].(string)
		if x == "" {
			return nil, errBadRequest("viewXml parameter is required")
		}
		if _, err := parseCAML(x); err != nil {
			return nil, errBadRequest("Invalid view XML: " + err.Error())
		}
		v.extra["ListViewXml"] = x
		return noContent{}, nil
	})
	onProp("view", "viewfields", func(c *ctx, v *view, _ segment) (any, error) {
		return &value{name: "ViewFields", typ: "SP.ViewFieldCollection", v: complexValue{typ: "SP.ViewFieldCollection", props: map[string]any{
			"SchemaXml": "", "Items": append([]string(nil), v.viewFields...),
		}}}, nil
	})
}

/* Content types */

func defaultContentTypes(w *web) []*contentType {
	defs := []struct{ id, name, group string }{
		{"0x01", "Item", "List Content Types"},
		{"0x0101", "Document", "Document Content Types"},
		{"0x0120", "Folder", "Folder Content Types"},
		{"0x0102", "Event", "List Content Types"},
		{"0x0104", "Announcement", "List Content Types"},
		{"0x0105", "Link", "List Content Types"},
		{"0x0106", "Contact", "List Content Types"},
		{"0x0108", "Task", "List Content Types"},
	}
	var res []*contentType
	for _, d := range defs {
		ct := &contentType{owner: w, id: d.id, name: d.name, group: d.group, sealed: d.id == "0x0120", extra: map[string]any{}}
		ct.addFieldLink(findField(w.fields, func(f *field) bool { return f.internalName == "ContentType" }))
		ct.addFieldLink(findField(w.fields, func(f *field) bool { return f.internalName == "Title" }))
		res = append(res, ct)
	}
	return res
}

func defaultListContentTypes(l *list) []*contentType {
	base, name := "0x01", "Item"
	if l.isLibrary() {
		base, name = "0x0101", "Document"
	}
	ct := &contentType{owner: l, id: base + "00" + strings.ToUpper(strings.ReplaceAll(newGUID(), "-", "")), name: name, group: "List Content Types", extra: map[string]any{}}
	ct.addFieldLink(findField(l.fields, func(f *field) bool { return f.internalName == "ContentType" }))
	ct.addFieldLink(findField(l.fields, func(f *field) bool { return f.internalName == "Title" }))
	folderCT := &contentType{owner: l, id: "0x012000" + strings.ToUpper(strings.ReplaceAll(newGUID(), "-", "")), name: "Folder", group: "Folder Content Types", sealed: true, extra: map[string]any{}}
	return []*contentType{ct, folderCT}
}

func (ct *contentType) addFieldLink(f *field) *fieldLink {
	if f == nil {
		return nil
	}
	fl := &fieldLink{ct: ct, id: f.id, name: f.internalName, field: f}
	ct.fieldLinks = append(ct.fieldLinks, fl)
	return fl
}

func (ct *contentType) kind() string     { return "contenttype" }
func (ct *contentType) typeName() string { return "SP.ContentType" }
func (ct *contentType) ownerURI(c *ctx) string {
	switch o := ct.owner.(type) {
	case *list:
		return o.uri(c)
	case *web:
		return o.uri(c)
	}
	return c.web.uri(c)
}
func (ct *contentType) uri(c *ctx) string { return ct.ownerURI(c) + "/ContentTypes('" + ct.id + "')" }

func (ct *contentType) schemaXML() string {
	var fields strings.Builder
	for _, fl := range ct.fieldLinks {
		fields.WriteString(fl.field.schemaXML)
	}
	return fmt.Sprintf(`<ContentType ID="%s" Name="%s" Group="%s" Version="0"><Fields>%s</Fields></ContentType>`,
		ct.id, html.EscapeString(ct.name), html.EscapeString(ct.group), fields.String())
}

func (ct *contentType) props(c *ctx) map[string]any {
	scope := ""
	switch o := ct.owner.(type) {
	case *list:
		scope = o.serverRelativeURL()
	case *web:
		scope = o.serverRelativeURL
	}
	res := map[string]any{
		"Id":          complexValue{typ: "SP.ContentTypeId", props: map[string]any{"StringValue": ct.id}},
		"StringId":    ct.id,
		"Name":        ct.name,
		"Description": ct.description,
		"Group":       ct.group,
		"Hidden":      ct.hidden,
		"ReadOnly":    ct.readOnly,
		"Sealed":      ct.sealed,
		"SchemaXml":   ct.schemaXML(),
		"Scope":       scope,
		"JSLink":      "",
		"EditFormUrl": "",
		"NewFormUrl":  "",
	}
	for k, v := range ct.extra {
		res[k] = v
	}
	return res
}

type ctOwner interface {
	getCTs() []*contentType
	setCTs([]*contentType)
}

func (w *web) getCTs() []*contentType   { return w.contentTypes }
func (w *web) setCTs(v []*contentType)  { w.contentTypes = v }
func (l *list) getCTs() []*contentType  { return l.contentTypes }
func (l *list) setCTs(v []*contentType) { l.contentTypes = v }

func findCT(cts []*contentType, id string) *contentType {
	for _, ct := range cts {
		if strings.EqualFold(ct.id, id) {
			return ct
		}
	}
	return nil
}

// availableContentTypes returns content types of a web and its parents
func (w *web) availableContentTypes() []*contentType {
	var res []*contentType
	for cur := w; cur != nil; cur = cur.parent {
		res = append(res, cur.contentTypes...)
	}
	return res
}

func ctColl(c *ctx, owner ctOwner, cts []*contentType, curi string) *coll {
	items := make([]entity, 0, len(cts))
	for _, ct := range cts {
		items = append(items, ct)
	}
	return &coll{
		k: "contenttypes", typ: "SP.ContentType", curi: curi, items: items, owner: owner,
		index: func(c *ctx, s segment) (any, error) {
			if ct := findCT(cts, s.str("", 0)); ct != nil {
				return ct, nil
			}
			return nil, errArgument("Content type '" + s.str("", 0) + "' does not exist")
		},
		add: func(c *ctx, body map[string]any) (any, error) {
			name, _ := body["Name"].(string)
			if name == "" {
				return nil, errBadRequest("Content type name is required")
			}
			for _, x := range owner.getCTs() {
				if strings.EqualFold(x.name, name) {
					return nil, errServer("A duplicate content type \"" + name + "\" was found.")
				}
			}
			// The REST API ignores provided IDs and inherits from Item
			ct := &contentType{owner: owner, id: "0x0100" + strings.ToUpper(strings.ReplaceAll(newGUID(), "-", "")), name: name, extra: map[string]any{}}
			ct.group, _ = body["Group"].(string)
			ct.description, _ = body["Description"].(string)
			if parent := findCT(owner.getCTs(), "0x01"); parent != nil {
				for _, fl := range parent.fieldLinks {
					ct.addFieldLink(fl.field)
				}
			}
			owner.setCTs(append(owner.getCTs(), ct))
			return ct, nil
		},
	}
}

func init() {
	onProp("web", "contenttypes", func(c *ctx, w *web, _ segment) (any, error) {
		return ctColl(c, w, w.contentTypes, w.uri(c)+"/ContentTypes"), nil
	})
	onProp("web", "availablecontenttypes", func(c *ctx, w *web, _ segment) (any, error) {
		return ctColl(c, w, w.availableContentTypes(), w.uri(c)+"/AvailableContentTypes"), nil
	})
	onProp("list", "contenttypes", func(c *ctx, l *list, _ segment) (any, error) {
		return ctColl(c, l, l.contentTypes, l.uri(c)+"/ContentTypes"), nil
	})
	onMethod("coll:contenttypes", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) { return cl.index(c, s) })
	onUpdate("contenttype", func(c *ctx, ct *contentType, body map[string]any) (any, error) {
		for k, v := range body {
			switch strings.ToLower(k) {
			case "name":
				ct.name, _ = v.(string)
			case "description":
				ct.description, _ = v.(string)
			case "group":
				ct.group, _ = v.(string)
			case "hidden":
				ct.hidden, _ = v.(bool)
			default:
				ct.extra[k] = v
			}
		}
		return nil, nil
	})
	onDelete("contenttype", func(c *ctx, ct *contentType) error {
		if ct.sealed || len(ct.id) <= 6 {
			return errServer("The content type is part of an application feature and can't be deleted.")
		}
		owner := ct.owner.(ctOwner)
		cts := owner.getCTs()
		for i, x := range cts {
			if x == ct {
				owner.setCTs(append(cts[:i:i], cts[i+1:]...))
				break
			}
		}
		return nil
	})
	onProp("contenttype", "fields", func(c *ctx, ct *contentType, _ segment) (any, error) {
		items := make([]entity, 0, len(ct.fieldLinks))
		for _, fl := range ct.fieldLinks {
			items = append(items, fl.field)
		}
		return &coll{k: "ctfields", typ: "SP.Field", curi: ct.uri(c) + "/Fields", items: items, owner: ct,
			index: func(c *ctx, s segment) (any, error) {
				for _, fl := range ct.fieldLinks {
					if strings.EqualFold(fl.field.id, strings.Trim(s.str("", 0), "{}")) {
						return fl.field, nil
					}
				}
				return nil, errArgument("Invalid field name.")
			}}, nil
	})
	onProp("contenttype", "fieldlinks", func(c *ctx, ct *contentType, _ segment) (any, error) {
		items := make([]entity, 0, len(ct.fieldLinks))
		for _, fl := range ct.fieldLinks {
			items = append(items, fl)
		}
		return &coll{k: "fieldlinks", typ: "SP.FieldLink", curi: ct.uri(c) + "/FieldLinks", items: items, owner: ct,
			index: func(c *ctx, s segment) (any, error) {
				id := strings.Trim(s.str("", 0), "{}")
				for _, fl := range ct.fieldLinks {
					if strings.EqualFold(fl.id, id) {
						return fl, nil
					}
				}
				return nil, errArgument("Field link '" + id + "' does not exist")
			}}, nil
	})
	onMethod("coll:fieldlinks", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) { return cl.index(c, s) })
	onDelete("fieldlink", func(c *ctx, fl *fieldLink) error {
		ct := fl.ct
		for i, x := range ct.fieldLinks {
			if x == fl {
				ct.fieldLinks = append(ct.fieldLinks[:i], ct.fieldLinks[i+1:]...)
				return nil
			}
		}
		return nil
	})
}

func (fl *fieldLink) kind() string      { return "fieldlink" }
func (fl *fieldLink) typeName() string  { return "SP.FieldLink" }
func (fl *fieldLink) uri(c *ctx) string { return fl.ct.uri(c) + "/FieldLinks(guid'" + fl.id + "')" }
func (fl *fieldLink) props(c *ctx) map[string]any {
	return map[string]any{
		"Id":                fl.id,
		"Name":              fl.name,
		"FieldInternalName": fl.name,
		"Hidden":            fl.field.hidden,
		"Required":          fl.field.required,
		"ReadOnly":          fl.field.readOnly,
		"DisplayName":       fl.field.title,
		"ShowInDisplayForm": true,
	}
}
