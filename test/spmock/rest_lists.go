package spmock

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

/* Lists collection */

func listsColl(c *ctx, w *web) *coll {
	items := make([]entity, 0, len(w.lists))
	for _, l := range w.lists {
		items = append(items, l)
	}
	return &coll{
		k: "lists", typ: "SP.List", curi: w.uri(c) + "/Lists", items: items,
		index: func(c *ctx, s segment) (any, error) {
			id := s.str("", 0)
			for _, l := range w.lists {
				if strings.EqualFold(l.id, id) {
					return l, nil
				}
			}
			return nil, errArgument(fmt.Sprintf("List '%s' does not exist at site with URL '%s'.", id, w.url(c)))
		},
		add: func(c *ctx, body map[string]any) (any, error) {
			title, _ := body["Title"].(string)
			if strings.TrimSpace(title) == "" {
				return nil, errBadRequest("The list title is required.")
			}
			for _, l := range w.lists {
				if strings.EqualFold(l.title, title) {
					return nil, errServer("A list, survey, discussion board, or document library with the specified title already exists in this Web site.  Please choose another title.")
				}
			}
			template := 100
			if v, ok := toFloat(body["BaseTemplate"]); ok {
				template = int(v)
			}
			l := c.m.newList(w, title, template, "")
			for k, v := range body {
				switch strings.ToLower(k) {
				case "title", "basetemplate":
				case "description":
					l.description, _ = v.(string)
				case "hidden":
					l.hidden, _ = v.(bool)
				default:
					l.extra[k] = v
				}
			}
			c.m.logChange(1, "List", l, nil)
			return l, nil
		},
	}
}

func (w *web) listByTitle(title string) *list {
	for _, l := range w.lists {
		if strings.EqualFold(l.title, title) {
			return l
		}
	}
	return nil
}

func init() {
	onProp("web", "lists", func(c *ctx, w *web, _ segment) (any, error) { return listsColl(c, w), nil })
	onMethod("coll:lists", "getbytitle", func(c *ctx, cl *coll, s segment) (any, error) {
		w := c.web
		title := s.str("", 0)
		if l := w.listByTitle(title); l != nil {
			return l, nil
		}
		return nil, errArgument(fmt.Sprintf("List '%s' does not exist at site with URL '%s'.", title, w.url(c)))
	})
	onMethod("coll:lists", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) { return cl.index(c, s) })
	onMethod("coll:lists", "ensuresitepageslibrary,ensuresiteassetslibrary", func(c *ctx, cl *coll, s segment) (any, error) {
		if l := c.web.listByTitle("Site Pages"); l != nil {
			return l, nil
		}
		return c.m.newList(c.web, "Site Pages", 119, "SitePages"), nil
	})
	onMethod("web", "getlist", func(c *ctx, w *web, s segment) (any, error) {
		u := s.str("", 0)
		f := c.m.folderByURL(w, u)
		if f != nil && f.list != nil && f.item == nil {
			return f.list, nil
		}
		return nil, errNotFound("List does not exist.\n\nThe page you selected contains a list that does not exist.  It may have been deleted by another user.")
	})
	onProp("web", "siteuserinfolist", func(c *ctx, w *web, _ segment) (any, error) { return c.m.userInfoList(), nil })
	onProp("item", "contenttype", func(c *ctx, it *item, _ segment) (any, error) {
		if name, ok := it.ext["ctName"].(string); ok {
			return &contentType{owner: it.list, id: it.contentTypeID, name: name, extra: map[string]any{}}, nil
		}
		for _, ct := range it.list.contentTypes {
			if strings.HasPrefix(strings.ToUpper(it.contentTypeID), strings.ToUpper(ct.id)) || strings.HasPrefix(strings.ToUpper(ct.id), strings.ToUpper(it.contentTypeID[:min(len(it.contentTypeID), 6)])) {
				return ct, nil
			}
		}
		return it.list.contentTypes[0], nil
	})
}

// userInfoList returns the hidden User Information List synchronized with site principals
func (m *model) userInfoList() *list {
	root := m.rootWeb
	l := root.listByTitle("User Information List")
	if l == nil {
		l = m.newList(root, "User Information List", 112, "_catalogs/users")
		l.hidden = true
		l.fields = append(l.fields,
			builtInField(l, "Name", "Account", "Text", true, false),
			builtInField(l, "EMail", "Work e-mail", "Text", false, false),
		)
	}
	l.items = nil
	for _, u := range m.users {
		it := l.newItem(map[string]any{"Title": u.title, "Name": u.loginName, "EMail": u.email}, nil)
		it.id, it.contentTypeID = u.id, "0x010A00"+strings.ToUpper(strings.ReplaceAll(l.id, "-", ""))
		it.ext["ctName"] = "Person"
	}
	for _, g := range m.groups {
		it := l.newItem(map[string]any{"Title": g.title, "Name": g.title}, nil)
		it.id, it.contentTypeID = g.id, "0x010B00"+strings.ToUpper(strings.ReplaceAll(l.id, "-", ""))
		it.ext["ctName"] = "SharePointGroup"
	}
	return l
}

/* List entity */

func (l *list) kind() string     { return "list" }
func (l *list) typeName() string { return "SP.List" }
func (l *list) uri(c *ctx) string {
	return l.web.apiBase(c) + "Web/Lists(guid'" + l.id + "')"
}
func (l *list) etag() string { return `"` + strconv.Itoa(len(l.items)+1) + `"` }

func (l *list) props(c *ctx) map[string]any {
	lastDeleted := l.created
	res := map[string]any{
		"Id":                               l.id,
		"Title":                            l.title,
		"Description":                      l.description,
		"BaseTemplate":                     l.baseTemplate,
		"BaseType":                         l.baseType(),
		"Created":                          l.created,
		"EntityTypeName":                   l.entityTypeName,
		"ListItemEntityTypeFullName":       l.itemEntityType(),
		"ItemCount":                        len(l.items),
		"Hidden":                           l.hidden,
		"AllowContentTypes":                true,
		"ContentTypesEnabled":              false,
		"EnableAttachments":                !l.isLibrary(),
		"EnableFolderCreation":             l.isLibrary(),
		"EnableMinorVersions":              false,
		"EnableModeration":                 false,
		"EnableVersioning":                 l.isLibrary(),
		"ForceCheckout":                    false,
		"DraftVersionVisibility":           0,
		"LastItemModifiedDate":             l.modified,
		"LastItemUserModifiedDate":         l.modified,
		"LastItemDeletedDate":              lastDeleted,
		"ParentWebUrl":                     l.web.serverRelativeURL,
		"ParentWebPath":                    complexValue{typ: "SP.ResourcePath", props: map[string]any{"DecodedUrl": l.web.serverRelativeURL}},
		"ImageUrl":                         "/_layouts/15/images/itgen.png?rev=47",
		"ImagePath":                        complexValue{typ: "SP.ResourcePath", props: map[string]any{"DecodedUrl": "/_layouts/15/images/itgen.png?rev=47"}},
		"MajorVersionLimit":                500,
		"MajorWithMinorVersionsLimit":      0,
		"ServerTemplateCanCreateFolders":   true,
		"TemplateFeatureId":                "00bfea71-de22-43b2-a848-c05709900100",
		"DefaultContentApprovalWorkflowId": "00000000-0000-0000-0000-000000000000",
		"Direction":                        "none",
		"CurrentChangeToken":               complexValue{typ: "SP.ChangeToken", props: map[string]any{"StringValue": l.web.m.currentChangeToken()}},
	}
	if l.isLibrary() {
		res["DocumentTemplateUrl"] = l.serverRelativeURL() + "/Forms/template.dotx"
	}
	for k, v := range l.extra {
		if key, _, ok := lookupProp(res, k); ok {
			res[key] = v
		} else {
			res[k] = v
		}
	}
	return res
}

func init() {
	onUpdate("list", func(c *ctx, l *list, body map[string]any) (any, error) {
		for k, v := range body {
			switch strings.ToLower(k) {
			case "title":
				title, _ := v.(string)
				if other := l.web.listByTitle(title); other != nil && other != l {
					return nil, errServer("A list, survey, discussion board, or document library with the specified title already exists in this Web site.  Please choose another title.")
				}
				l.title = title
			case "description":
				l.description, _ = v.(string)
			case "hidden":
				l.hidden, _ = v.(bool)
			default:
				l.extra[k] = v
			}
		}
		c.m.logChange(2, "List", l, nil)
		return nil, nil
	})
	onDelete("list", func(c *ctx, l *list) error {
		c.m.deleteList(l)
		return nil
	})
	onMethod("list", "recycle", func(c *ctx, l *list, _ segment) (any, error) {
		c.m.deleteList(l)
		w := l.web
		ri := c.m.addRecycleItem(c, w, l.title, l.rootFolder.name, w.serverRelativeURL, 4, 0, func() error {
			w.lists = append(w.lists, l)
			l.rootFolder.parent.folders = append(l.rootFolder.parent.folders, l.rootFolder)
			return nil
		})
		return &value{name: "Recycle", typ: "Edm.Guid", v: ri.id}, nil
	})
	onProp("list", "parentweb", func(c *ctx, l *list, _ segment) (any, error) { return l.web, nil })
	onProp("list", "rootfolder", func(c *ctx, l *list, _ segment) (any, error) { return l.rootFolder, nil })
	onProp("list", "items", func(c *ctx, l *list, _ segment) (any, error) { return itemsColl(c, l), nil })
	onMethod("list", "getitembyid", func(c *ctx, l *list, s segment) (any, error) { return itemsColl(c, l).index(c, s) })
	onMethod("list", "getitems", func(c *ctx, l *list, s segment) (any, error) {
		body := c.jsonBody()
		q, _ := body["query"].(map[string]any)
		viewXML, _ := q["ViewXml"].(string)
		matched, err := camlFilter(c, l, viewXML)
		if err != nil {
			return nil, err
		}
		return &coll{k: "items", typ: l.itemEntityType(), curi: l.uri(c) + "/GetItems", items: matched}, nil
	})
	onMethod("list", "reservelistitemid", func(c *ctx, l *list, _ segment) (any, error) {
		id := l.nextID
		l.nextID++
		return &value{name: "ReserveListItemId", typ: "Edm.Int32", v: id}, nil
	})
}

// deleteList removes a list with its folder from the web
func (m *model) deleteList(l *list) {
	w := l.web
	for i, x := range w.lists {
		if x == l {
			w.lists = append(w.lists[:i], w.lists[i+1:]...)
			break
		}
	}
	if l.rootFolder.parent != nil {
		l.rootFolder.parent.removeFolder(l.rootFolder)
	}
	m.logChange(3, "List", l, nil)
}

/* Items */

func itemsColl(c *ctx, l *list) *coll {
	items := make([]entity, 0, len(l.items))
	for _, it := range l.items {
		items = append(items, it)
	}
	return &coll{
		k: "items", typ: l.itemEntityType(), curi: l.uri(c) + "/Items", items: items,
		pageID: func(e entity) int { return e.(*item).id },
		index: func(c *ctx, s segment) (any, error) {
			id := s.num("", 0)
			if it := l.itemByID(id); it != nil {
				return it, nil
			}
			return nil, errArgument("Item does not exist. It may have been deleted by another user.")
		},
		add: func(c *ctx, body map[string]any) (any, error) {
			if err := l.validateValues(body); err != nil {
				return nil, err
			}
			if l.isLibrary() {
				return nil, errBadRequest("To add an item to a document library, use SPFileCollection.Add()")
			}
			it := l.newItem(nil, c.user)
			it.setValues(body)
			c.m.logChange(1, "Item", l, it)
			return it, nil
		},
	}
}

func (l *list) fieldByName(name string) *field {
	for _, f := range l.fields {
		if strings.EqualFold(f.internalName, name) || strings.EqualFold(f.entityPropertyName(), name) {
			return f
		}
	}
	return nil
}

// validateValues checks item payload properties against list fields
func (l *list) validateValues(body map[string]any) error {
	for k := range body {
		name := k
		if strings.HasSuffix(name, "Id") && l.fieldByName(strings.TrimSuffix(name, "Id")) != nil {
			continue
		}
		if strings.HasSuffix(name, "StringId") && l.fieldByName(strings.TrimSuffix(name, "StringId")) != nil {
			continue
		}
		if l.fieldByName(name) == nil {
			return errBadRequest(fmt.Sprintf("The property '%s' does not exist on type '%s'. Make sure to only use property names that are defined by the type.", k, l.itemEntityType()))
		}
	}
	return nil
}

func (it *item) setValues(body map[string]any) {
	for k, v := range body {
		f := it.list.fieldByName(k)
		if f != nil && f.readOnly {
			continue
		}
		key := k
		if f != nil {
			key = f.entityPropertyName()
		}
		it.values[key] = v
	}
}

func (it *item) kind() string { return "item" }
func (it *item) typeName() string {
	switch {
	case it.folder != nil && it.list.isLibrary():
		return "SP.Data." + it.list.entityTypeName + "Item"
	default:
		return it.list.itemEntityType()
	}
}
func (it *item) uri(c *ctx) string { return it.list.uri(c) + "/Items(" + strconv.Itoa(it.id) + ")" }
func (it *item) etag() string      { return `"` + strconv.Itoa(it.version) + `"` }

func (it *item) fileSystemObjectType() int {
	if it.folder != nil {
		return 1
	}
	return 0
}

func (it *item) leafName() string {
	switch {
	case it.file != nil:
		return it.file.name
	case it.folder != nil:
		return it.folder.name
	}
	return strconv.Itoa(it.id) + "_.000"
}

func (it *item) props(c *ctx) map[string]any {
	res := map[string]any{
		"Id":                       it.id,
		"ID":                       it.id,
		"GUID":                     it.guid,
		"ContentTypeId":            it.contentTypeID,
		"Attachments":              len(it.attachments) > 0,
		"AuthorId":                 it.authorID,
		"EditorId":                 it.editorID,
		"Created":                  it.created,
		"Modified":                 it.modified,
		"FileSystemObjectType":     it.fileSystemObjectType(),
		"ServerRedirectedEmbedUri": nil,
		"ServerRedirectedEmbedUrl": "",
		"OData__UIVersionString":   strconv.Itoa(it.version) + ".0",
		"FileLeafRef":              it.leafName(),
		"FileRef":                  it.fileRef(),
	}
	if it.list.isLibrary() {
		res["CheckoutUserId"] = nil
	}
	for k, v := range it.values {
		res[k] = v
	}
	return res
}

func (it *item) fileRef() string {
	switch {
	case it.file != nil:
		return it.file.serverRelativeURL()
	case it.folder != nil:
		return it.folder.serverRelativeURL()
	}
	return it.list.serverRelativeURL() + "/" + strconv.Itoa(it.id) + "_.000"
}

func init() {
	onUpdate("item", func(c *ctx, it *item, body map[string]any) (any, error) {
		if err := it.list.validateValues(body); err != nil {
			return nil, err
		}
		for k, v := range body {
			if strings.EqualFold(k, "FileLeafRef") {
				name, _ := v.(string)
				if err := it.rename(name); err != nil {
					return nil, err
				}
				continue
			}
			it.setValues(map[string]any{k: v})
		}
		it.modified = time.Now().UTC()
		it.editorID = c.user.id
		it.version++
		c.m.logChange(2, "Item", it.list, it)
		return nil, nil
	})
	onDelete("item", func(c *ctx, it *item) error {
		c.m.deleteItem(it)
		return nil
	})
	onMethod("item", "recycle", func(c *ctx, it *item, _ segment) (any, error) {
		ri := c.m.recycleItem(c, it)
		return &value{name: "Recycle", typ: "Edm.Guid", v: ri.id}, nil
	})
	onProp("item", "parentlist", func(c *ctx, it *item, _ segment) (any, error) { return it.list, nil })
	onProp("item", "file", func(c *ctx, it *item, _ segment) (any, error) {
		if it.file == nil {
			return nil, errNotFound("File Not Found.")
		}
		return it.file, nil
	})
	onProp("item", "folder", func(c *ctx, it *item, _ segment) (any, error) {
		if it.folder == nil {
			return nil, errNotFound("Folder Not Found.")
		}
		return it.folder, nil
	})
	onProp("item", "fieldvaluesastext,fieldvaluesforedit", func(c *ctx, it *item, _ segment) (any, error) {
		props := map[string]any{}
		for k, v := range it.props(c) {
			props[k] = fmt.Sprint(v)
		}
		return &value{name: "FieldValuesAsText", typ: "SP.FieldStringValues", v: complexValue{typ: "SP.FieldStringValues", props: props}}, nil
	})
}

// rename changes a file or folder item leaf name
func (it *item) rename(name string) error {
	if name == "" {
		return errBadRequest("Invalid file name")
	}
	switch {
	case it.folder != nil:
		if other := it.folder.parent.folderByName(name); other != nil && other != it.folder {
			return errConflict("A file or folder with the name " + name + " already exists.")
		}
		it.folder.name = name
	case it.file != nil:
		if other := it.file.folder.fileByName(name); other != nil && other != it.file {
			return errConflict("A file or folder with the name " + name + " already exists.")
		}
		it.file.name = name
	default:
		it.values["FileLeafRef"] = name
	}
	return nil
}

// deleteItem removes an item with its file or folder
func (m *model) deleteItem(it *item) {
	l := it.list
	switch {
	case it.file != nil:
		it.file.folder.removeFile(it.file)
	case it.folder != nil:
		m.deleteFolderTree(it.folder)
		it.folder.parent.removeFolder(it.folder)
	}
	l.removeItem(it)
	m.logChange(3, "Item", l, it)
}

// deleteFolderTree removes list items of nested folders and files
func (m *model) deleteFolderTree(f *folder) {
	for _, x := range f.files {
		if x.item != nil {
			x.item.list.removeItem(x.item)
		}
	}
	for _, x := range f.folders {
		m.deleteFolderTree(x)
		if x.item != nil {
			x.item.list.removeItem(x.item)
		}
	}
}

// recycleItem moves an item (with file/folder) to the recycle bin
func (m *model) recycleItem(c *ctx, it *item) *recycleItem {
	l := it.list
	parentFolder := l.rootFolder
	itemType := 3
	size := 0
	switch {
	case it.file != nil:
		parentFolder = it.file.folder
		itemType = 1
		size = len(it.file.content)
	case it.folder != nil:
		parentFolder = it.folder.parent
		itemType = 5
	}
	title, _ := it.values["Title"].(string)
	if title == "" {
		title = it.leafName()
	}
	f, fo := it.file, it.folder
	m.deleteItem(it)
	return m.addRecycleItem(c, l.web, title, it.leafName(), strings.TrimPrefix(parentFolder.serverRelativeURL(), "/"), itemType, size, func() error {
		switch {
		case f != nil:
			f.folder.files = append(f.folder.files, f)
		case fo != nil:
			fo.parent.folders = append(fo.parent.folders, fo)
		}
		l.items = append(l.items, it)
		m.logChange(1, "Item", l, it)
		return nil
	})
}

/* CAML queries (minimal Where support for list GetItems) */

func camlFilter(c *ctx, l *list, viewXML string) ([]entity, error) {
	q, err := parseCAML(viewXML)
	if err != nil {
		return nil, errBadRequest("Cannot complete this action. Please try again. " + err.Error())
	}
	var res []entity
	for _, it := range l.items {
		if q.where == nil || q.where.match(it.props(c)) {
			res = append(res, it)
		}
	}
	if q.rowLimit > 0 && len(res) > q.rowLimit {
		res = res[:q.rowLimit]
	}
	return res, nil
}

func jsonString(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
