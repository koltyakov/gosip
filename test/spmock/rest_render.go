package spmock

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

/*
List RenderListData(viewXml) and RenderListDataAsStream(parameters).

Rows are rendered as in list views: all values are strings, dates come in
display format with a raw "<Field>." twin, people and lookups are arrays.
*/

const fullPermMask = "0x7fffffffffffffff"

type renderView struct {
	q        *camlQuery
	scope    string // "", "Recursive", "RecursiveAll", "FilesOnly"
	fields   []string
	orderBy  [][2]string // field, "desc"/"asc"
	rowLimit int
}

func parseRenderView(l *list, viewXML string) (*renderView, error) {
	q, err := parseCAML(viewXML)
	if err != nil {
		return nil, errBadRequest("Cannot complete this action. Please try again. " + err.Error())
	}
	rv := &renderView{q: q, rowLimit: q.rowLimit}
	if strings.TrimSpace(viewXML) != "" {
		root := &camlXMLNode{}
		if err := xml.Unmarshal([]byte(viewXML), root); err == nil && strings.EqualFold(root.XMLName.Local, "View") {
			rv.scope = root.attr("Scope")
			if vf := root.child("ViewFields"); vf != nil {
				for _, fr := range vf.Children {
					if name := fr.attr("Name"); name != "" {
						rv.fields = append(rv.fields, name)
					}
				}
			}
			if query := root.child("Query"); query != nil {
				if ob := query.child("OrderBy"); ob != nil {
					for _, fr := range ob.Children {
						dir := "asc"
						if strings.EqualFold(fr.attr("Ascending"), "FALSE") {
							dir = "desc"
						}
						rv.orderBy = append(rv.orderBy, [2]string{fr.attr("Name"), dir})
					}
				}
			}
		}
	}
	defView := l.views[0]
	for _, v := range l.views {
		if v.defaultView {
			defView = v
		}
	}
	if len(rv.fields) == 0 {
		rv.fields = defView.viewFields
	}
	if rv.rowLimit <= 0 {
		rv.rowLimit = defView.rowLimit
	}
	if rv.rowLimit <= 0 {
		rv.rowLimit = 30
	}
	return rv, nil
}

// itemParentFolder returns the server relative URL of an item's folder
func itemParentFolder(it *item) string {
	switch {
	case it.file != nil:
		return it.file.folder.serverRelativeURL()
	case it.folder != nil:
		return it.folder.parent.serverRelativeURL()
	}
	if dir, ok := it.values["FileDirRef"].(string); ok && dir != "" {
		return dir
	}
	return it.list.serverRelativeURL()
}

func displayDate(t time.Time) string { return t.UTC().Format("1/2/2006 3:04 PM") }

func renderUser(m *model, id int) []any {
	u := m.userByID(id)
	if u == nil {
		return []any{}
	}
	return []any{map[string]any{
		"id": strconv.Itoa(u.id), "title": u.title, "email": u.email, "sip": u.email,
		"picture": "", "jobTitle": "", "department": "",
	}}
}

func (c *ctx) renderRow(it *item, fields []string) map[string]any {
	ref := it.fileRef()
	if r, ok := it.values["FileRef"].(string); ok && r != "" {
		ref = r
	}
	leaf := it.leafName()
	if v, ok := it.values["FileLeafRef"].(string); ok && v != "" && it.file == nil && it.folder == nil {
		leaf = v
	}
	name, suffix := leaf, ""
	if i := strings.LastIndex(leaf, "."); i > 0 {
		name, suffix = leaf[:i], leaf[i+1:]
	}
	fileType := ""
	if it.file != nil {
		fileType = suffix
	}
	ctName := "Item"
	for _, ct := range it.list.contentTypes {
		if strings.EqualFold(ct.id, it.contentTypeID) {
			ctName = ct.name
		}
	}
	switch {
	case it.folder != nil:
		ctName = "Folder"
	case it.file != nil && ctName == "Item":
		ctName = "Document"
	}
	itemChildren, folderChildren := 0, 0
	if it.folder != nil {
		itemChildren, folderChildren = len(it.folder.files), len(it.folder.folders)
	}
	title := ""
	if t, ok := it.values["Title"].(string); ok {
		title = t
	}
	row := map[string]any{
		"ID":                         strconv.Itoa(it.id),
		"PermMask":                   fullPermMask,
		"FSObjType":                  strconv.Itoa(it.fileSystemObjectType()),
		"HTML_x0020_File_x0020_Type": "",
		"UniqueId":                   "{" + strings.ToUpper(it.guid) + "}",
		"ProgId":                     "",
		"NoExecute":                  "1",
		"ContentTypeId":              it.contentTypeID,
		"FileRef":                    ref,
		"FileRef.urlencode":          url.QueryEscape(ref),
		"FileRef.urlencodeasurl":     (&url.URL{Path: ref}).EscapedPath(),
		"FileRef.urlencoding":        (&url.URL{Path: ref}).EscapedPath(),
		"FileRef.scriptencodeasurl":  strings.ReplaceAll(ref, "/", "\\u002f"),
		"FileLeafRef":                leaf,
		"FileLeafRef.Name":           name,
		"FileLeafRef.Suffix":         suffix,
		"FileDirRef":                 itemParentFolder(it),
		"File_x0020_Type":            fileType,
		"File_x0020_Type.mapapp":     "",
		"HTML_x0020_File_x0020_Type.File_x0020_Type.mapcon": "",
		"HTML_x0020_File_x0020_Type.File_x0020_Type.mapico": "icgen.gif",
		"ContentType":        ctName,
		"Title":              title,
		"Created_x0020_Date": strconv.Itoa(it.id) + ";#" + it.created.UTC().Format("2006-01-02 15:04:05"),
		"Created":            displayDate(it.created),
		"Created.":           spDate(it.created),
		"Modified":           displayDate(it.modified),
		"Modified.":          spDate(it.modified),
		"Author":             renderUser(c.m, it.authorID),
		"Editor":             renderUser(c.m, it.editorID),
		"_UIVersionString":   strconv.Itoa(it.version) + ".0",
		"owshiddenversion":   strconv.Itoa(it.version),
		"ItemChildCount":     strconv.Itoa(itemChildren),
		"FolderChildCount":   strconv.Itoa(folderChildren),
		"Attachments":        boolFlag(len(it.attachments) > 0),
		"_CommentFlags":      "",
		"_CommentCount":      "",
		"SMTotalSize":        "",
	}
	if it.file != nil {
		row["File_x0020_Size"] = strconv.Itoa(len(it.file.content))
		row["FileSizeDisplay"] = strconv.Itoa(len(it.file.content))
		row["CheckoutUser"] = ""
		if it.file.checkOutType == 0 {
			row["CheckoutUser"] = renderUser(c.m, it.file.checkedOutBy)
		}
	}
	for _, name := range fields {
		switch name {
		case "LinkTitle", "LinkTitleNoMenu":
			row[name] = title
			continue
		case "LinkFilename", "LinkFilenameNoMenu":
			row[name] = leaf
			continue
		case "DocIcon":
			row[name] = fileType
			continue
		}
		if _, exists := row[name]; exists {
			continue
		}
		f := it.list.fieldByName(name)
		if f == nil {
			continue
		}
		c.renderFieldValue(row, it, f)
	}
	return row
}

func boolFlag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// renderFieldValue adds a custom field value in list view format
func (c *ctx) renderFieldValue(row map[string]any, it *item, f *field) {
	name := f.internalName
	key := f.entityPropertyName()
	switch f.typeAsString {
	case "User":
		var users []any
		switch v := it.values[key+"Id"].(type) {
		case float64:
			users = renderUser(c.m, int(v))
		case int:
			users = renderUser(c.m, v)
		case map[string]any:
			for _, id := range stringList(v) {
				n, _ := strconv.Atoi(id)
				users = append(users, renderUser(c.m, n)...)
			}
		}
		if users == nil {
			row[name] = ""
		} else {
			row[name] = users
		}
		return
	case "Lookup":
		switch v := it.values[key+"Id"].(type) {
		case float64, int:
			id := fmt.Sprint(v)
			row[name] = []any{map[string]any{"lookupId": id, "lookupValue": id, "isSecretFieldValue": false}}
		default:
			row[name] = ""
		}
		return
	}
	v, ok := it.values[key]
	if !ok || v == nil {
		row[name] = ""
		return
	}
	switch t := v.(type) {
	case time.Time:
		row[name], row[name+"."] = displayDate(t), spDate(t)
	case bool:
		row[name], row[name+".value"] = map[bool]string{true: "Yes", false: "No"}[t], boolFlag(t)
	case float64:
		row[name], row[name+"."] = strconv.FormatFloat(t, 'f', -1, 64), strconv.FormatFloat(t, 'f', -1, 64)
	case []string:
		row[name] = t
	case complexValue:
		row[name], row[name+".desc"] = anyToString(t.props["Url"]), anyToString(t.props["Description"])
	case string:
		if f.typeAsString == "DateTime" {
			if d, err := time.Parse(time.RFC3339, t); err == nil {
				row[name], row[name+"."] = displayDate(d), spDate(d)
				return
			}
		}
		row[name] = t
	default:
		row[name] = anyToString(t)
	}
}

// renderListData evaluates a view and renders list data
func (c *ctx) renderListData(l *list, viewXML, folderURL, paging string) (map[string]any, error) {
	rv, err := parseRenderView(l, viewXML)
	if err != nil {
		return nil, err
	}
	folder := l.serverRelativeURL()
	if folderURL != "" {
		f := c.m.folderByURL(l.web, folderURL)
		if f == nil || f.ownerList() != l {
			return nil, errNotFound("File Not Found.")
		}
		folder = f.serverRelativeURL()
	}
	var items []*item
	for _, it := range l.items {
		parent := itemParentFolder(it)
		switch strings.ToLower(rv.scope) {
		case "recursive", "filesonly":
			if it.folder != nil || !strings.HasPrefix(strings.ToLower(parent+"/"), strings.ToLower(folder+"/")) {
				continue
			}
			if strings.EqualFold(rv.scope, "FilesOnly") && !strings.EqualFold(parent, folder) {
				continue
			}
		case "recursiveall":
			if !strings.HasPrefix(strings.ToLower(parent+"/"), strings.ToLower(folder+"/")) {
				continue
			}
		default:
			if !strings.EqualFold(parent, folder) {
				continue
			}
		}
		if rv.q.where != nil && !rv.q.where.match(it.props(c)) {
			continue
		}
		items = append(items, it)
	}
	if len(rv.orderBy) > 0 {
		sort.SliceStable(items, func(i, j int) bool {
			pi, pj := items[i].props(c), items[j].props(c)
			for _, ob := range rv.orderBy {
				_, a, _ := lookupProp(pi, ob[0])
				_, b, _ := lookupProp(pj, ob[0])
				if cmp := compareValues(a, b); cmp != 0 {
					return (cmp < 0) == (ob[1] == "asc")
				}
			}
			return false
		})
	}
	firstRow := 1
	if paging != "" {
		vals, _ := url.ParseQuery(strings.TrimPrefix(paging, "?"))
		if after, err := strconv.Atoi(vals.Get("p_ID")); err == nil {
			for i, it := range items {
				if it.id == after {
					items = items[i+1:]
					break
				}
			}
		}
		if n, err := strconv.Atoi(vals.Get("PageFirstRow")); err == nil && n > 0 {
			firstRow = n
		}
	}
	res := map[string]any{
		"FirstRow":               firstRow,
		"FolderPermissions":      fullPermMask,
		"RowLimit":               rv.rowLimit,
		"FilterLink":             "?",
		"ForceNoHierarchy":       "1",
		"HierarchyHasIndention":  "",
		"CurrentFolderSpItemUrl": "",
	}
	if len(items) > rv.rowLimit {
		page := items[:rv.rowLimit]
		res["NextHref"] = fmt.Sprintf("?Paged=TRUE&p_ID=%d&PageFirstRow=%d&View=%s", page[len(page)-1].id, firstRow+rv.rowLimit, url.QueryEscape("{"+strings.ToUpper(l.views[0].id)+"}"))
		items = page
	}
	if firstRow > 1 {
		res["PrevHref"] = fmt.Sprintf("?Paged=TRUE&PagedPrev=TRUE&p_ID=%d&PageFirstRow=%d", items[0].id, max(1, firstRow-rv.rowLimit))
	}
	rows := make([]any, 0, len(items))
	for _, it := range items {
		rows = append(rows, c.renderRow(it, rv.fields))
	}
	res["Row"] = rows
	res["LastRow"] = firstRow + len(rows) - 1
	return res, nil
}

func init() {
	onMethod("list", "renderlistdata", func(c *ctx, l *list, s segment) (any, error) {
		viewXML := s.str("viewxml", 0)
		if viewXML == "" {
			if body := c.jsonBody(); len(body) > 0 {
				viewXML = strParam(body, "viewXml")
			}
		}
		data, err := c.renderListData(l, viewXML, "", "")
		if err != nil {
			return nil, err
		}
		b, _ := json.Marshal(data)
		return &value{name: "RenderListData", typ: "Edm.String", v: string(b)}, nil
	})
	onMethod("list", "renderlistdataasstream", func(c *ctx, l *list, s segment) (any, error) {
		params, _ := bodyParam(c.jsonBody(), "parameters")
		data, err := c.renderListData(l, strParam(params, "ViewXml"), strParam(params, "FolderServerRelativeUrl"), strParam(params, "Paging"))
		if err != nil {
			return nil, err
		}
		data["listUrlDir"] = l.serverRelativeURL()
		b, _ := json.Marshal(data)
		return &rawJSON{data: b}, nil
	})
}
