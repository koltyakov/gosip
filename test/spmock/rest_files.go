package spmock

import (
	"net/url"
	"strconv"
	"strings"
	"time"
)

/* Web level folder and file lookups */

// decodePathArg normalizes path arguments of ...ByServerRelativeUrl/Path methods.
// SharePoint URL-decodes these arguments, clients may pass escaped values
// (e.g. "Shared%20Documents" or path-escaped names in EnsureFolderByPath).
// Values which are not valid escapes (e.g. a literal "%") are used as is.
func decodePathArg(p string, _ bool) string {
	{
		if u, err := url.PathUnescape(p); err == nil {
			return u
		}
	}
	return p
}

func init() {
	folderByURL := func(c *ctx, w *web, s segment, byPath bool) (any, error) {
		u := decodePathArg(s.str("decodedurl", 0), byPath)
		if f := c.m.folderByURL(w, u); f != nil {
			return f, nil
		}
		return nil, errNotFound("File Not Found.")
	}
	fileByURL := func(c *ctx, w *web, s segment, byPath bool) (any, error) {
		u := decodePathArg(s.str("decodedurl", 0), byPath)
		if f := c.m.fileByURL(w, u); f != nil {
			return f, nil
		}
		return nil, errNotFound("File Not Found.")
	}
	onMethod("web", "getfolderbyserverrelativeurl", func(c *ctx, w *web, s segment) (any, error) { return folderByURL(c, w, s, false) })
	onMethod("web", "getfolderbyserverrelativepath", func(c *ctx, w *web, s segment) (any, error) { return folderByURL(c, w, s, true) })
	onMethod("web", "getfilebyserverrelativeurl", func(c *ctx, w *web, s segment) (any, error) { return fileByURL(c, w, s, false) })
	onMethod("web", "getfilebyserverrelativepath", func(c *ctx, w *web, s segment) (any, error) { return fileByURL(c, w, s, true) })
	onMethod("web", "getfolderbyid", func(c *ctx, w *web, s segment) (any, error) {
		if f := c.m.folderByID(s.str("", 0)); f != nil {
			return f, nil
		}
		return nil, errNotFound("File Not Found.")
	})
	onMethod("web", "getfilebyid", func(c *ctx, w *web, s segment) (any, error) {
		if f := c.m.fileByID(s.str("", 0)); f != nil {
			return f, nil
		}
		return nil, errNotFound("File Not Found.")
	})
	onProp("web", "folders", func(c *ctx, w *web, _ segment) (any, error) { return foldersColl(c, w.rootFolder), nil })
}

/* Folder */

func (f *folder) kind() string     { return "folder" }
func (f *folder) typeName() string { return "SP.Folder" }
func (f *folder) uri(c *ctx) string {
	return f.web.apiBase(c) + "Web/GetFolderByServerRelativeUrl('" + strings.ReplaceAll(f.serverRelativeURL(), "'", "''") + "')"
}

func (f *folder) props(c *ctx) map[string]any {
	count := len(f.files)
	for _, x := range f.folders {
		if x.list == nil {
			count++
		}
	}
	return map[string]any{
		"Exists":            true,
		"IsWOPIEnabled":     false,
		"ItemCount":         count,
		"Name":              f.name,
		"ProgID":            nil,
		"ServerRelativeUrl": f.serverRelativeURL(),
		"ServerRelativePath": complexValue{typ: "SP.ResourcePath", props: map[string]any{
			"DecodedUrl": f.serverRelativeURL(),
		}},
		"TimeCreated":      f.created,
		"TimeLastModified": f.modified,
		"UniqueId":         f.id,
		"WelcomePage":      f.welcome,
	}
}

func (f *folder) systemProps() map[string]any {
	res := map[string]any{
		"vti_timecreated":              spDate(f.created),
		"vti_timelastmodified":         spDate(f.modified),
		"vti_folderitemcount":          len(f.files),
		"vti_foldersubfolderitemcount": len(f.folders),
		"vti_isexecutable":             "false",
		"vti_listname":                 "",
	}
	if l := f.ownerList(); l != nil {
		res["vti_listname"] = "{" + strings.ToUpper(l.id) + "}"
	}
	for k, v := range f.bag {
		res[k] = v
	}
	return res
}

func foldersColl(c *ctx, parent *folder) *coll {
	items := make([]entity, 0, len(parent.folders))
	for _, x := range parent.folders {
		items = append(items, x)
	}
	return &coll{
		k: "folders", typ: "SP.Folder", curi: parent.uri(c) + "/Folders", items: items, owner: parent,
		index: func(c *ctx, s segment) (any, error) {
			if x := parent.folderByName(s.str("", 0)); x != nil {
				return x, nil
			}
			return nil, errNotFound("File Not Found.")
		},
		add: func(c *ctx, body map[string]any) (any, error) {
			name, _ := body["ServerRelativeUrl"].(string)
			return c.m.addFolder(parent, lastPathPart(name), c.user)
		},
	}
}

func init() {
	onProp("folder", "folders", func(c *ctx, f *folder, _ segment) (any, error) { return foldersColl(c, f), nil })
	onMethod("coll:folders", "add", func(c *ctx, cl *coll, s segment) (any, error) {
		parent := cl.ownerFolder(c)
		name := s.str("url", 0)
		if name == "" {
			body := c.jsonBody()
			name, _ = body["ServerRelativeUrl"].(string)
		}
		name = decodePathArg(name, true)
		return c.m.addFolder(parent, lastPathPart(name), c.user)
	})
	onMethod("coll:folders", "addusingpath", func(c *ctx, cl *coll, s segment) (any, error) {
		return c.m.addFolder(cl.ownerFolder(c), lastPathPart(decodePathArg(s.str("decodedurl", 0), true)), c.user)
	})
	onProp("folder", "files", func(c *ctx, f *folder, _ segment) (any, error) { return filesColl(c, f), nil })
	onProp("folder", "parentfolder", func(c *ctx, f *folder, _ segment) (any, error) {
		if f.parent == nil {
			return nil, errNotFound("Parent folder doesn't exist")
		}
		return f.parent, nil
	})
	onProp("folder", "properties", func(c *ctx, f *folder, _ segment) (any, error) {
		return &propertyBag{owner: f, values: f.systemProps(), apiURI: f.uri(c) + "/Properties", typ: "SP.PropertyValues", set: func(k string, v any) { f.bag[k] = v }}, nil
	})
	onProp("folder", "listitemallfields", func(c *ctx, f *folder, _ segment) (any, error) {
		if f.item == nil {
			return nil, errArgument("The folder is not associated with a list item.")
		}
		return f.item, nil
	})
	onMethod("folder", "recycle", func(c *ctx, f *folder, _ segment) (any, error) {
		if f.item != nil {
			ri := c.m.recycleItem(c, f.item)
			return &value{name: "Recycle", typ: "Edm.Guid", v: ri.id}, nil
		}
		if f.list != nil {
			return nil, errForbidden("List root folders can't be recycled.")
		}
		parent := f.parent
		parent.removeFolder(f)
		ri := c.m.addRecycleItem(c, f.web, f.name, f.name, strings.TrimPrefix(parent.serverRelativeURL(), "/"), 5, 0, func() error {
			parent.folders = append(parent.folders, f)
			return nil
		})
		return &value{name: "Recycle", typ: "Edm.Guid", v: ri.id}, nil
	})
	onUpdate("folder", func(c *ctx, f *folder, body map[string]any) (any, error) {
		for k, v := range body {
			switch strings.ToLower(k) {
			case "welcomepage":
				f.welcome, _ = v.(string)
			case "name":
				// SharePoint ignores Name updates of folders via REST MERGE
			}
		}
		f.modified = time.Now().UTC()
		return nil, nil
	})
	onDelete("folder", func(c *ctx, f *folder) error {
		if f.parent == nil {
			return errForbidden("Root folder can't be deleted")
		}
		if f.item != nil {
			c.m.deleteItem(f.item)
			return nil
		}
		if f.list != nil {
			return errForbidden("List root folders can't be deleted.")
		}
		c.m.deleteFolderTree(f)
		f.parent.removeFolder(f)
		return nil
	})
}

// ownerFolder resolves the folder of a folders/files collection
func (cl *coll) ownerFolder(c *ctx) *folder {
	return cl.owner.(*folder)
}

/* Files */

func filesColl(c *ctx, parent *folder) *coll {
	items := make([]entity, 0, len(parent.files))
	for _, x := range parent.files {
		items = append(items, x)
	}
	return &coll{
		k: "files", typ: "SP.File", curi: parent.uri(c) + "/Files", items: items, owner: parent,
		index: func(c *ctx, s segment) (any, error) {
			if x := parent.fileByName(s.str("", 0)); x != nil {
				return x, nil
			}
			return nil, errNotFound("File Not Found.")
		},
	}
}

func init() {
	onMethod("coll:files", "add", func(c *ctx, cl *coll, s segment) (any, error) {
		name := s.str("url", -1)
		overwrite := s.boolean("overwrite", -1)
		if name == "" {
			return nil, errBadRequest("Parameter url is missing")
		}
		f, err := c.m.addFile(cl.ownerFolder(c), lastPathPart(name), c.body, overwrite)
		if err != nil {
			return nil, err
		}
		if f.item != nil {
			f.item.authorID, f.item.editorID = c.user.id, c.user.id
		}
		f.authorID = c.user.id
		return f, nil
	})
	onMethod("coll:files", "addusingpath", func(c *ctx, cl *coll, s segment) (any, error) {
		name := decodePathArg(s.str("decodedurl", 0), true)
		f, err := c.m.addFile(cl.ownerFolder(c), lastPathPart(name), c.body, s.boolean("overwrite", -1))
		if err != nil {
			return nil, err
		}
		f.authorID = c.user.id
		return f, nil
	})
	onMethod("coll:files", "getbyurl", func(c *ctx, cl *coll, s segment) (any, error) {
		if x := cl.ownerFolder(c).fileByName(lastPathPart(s.str("", 0))); x != nil {
			return x, nil
		}
		return nil, errNotFound("File Not Found.")
	})
}

func (f *file) kind() string     { return "file" }
func (f *file) typeName() string { return "SP.File" }
func (f *file) uri(c *ctx) string {
	return f.folder.web.apiBase(c) + "Web/GetFileByServerRelativeUrl('" + strings.ReplaceAll(f.serverRelativeURL(), "'", "''") + "')"
}
func (f *file) etag() string {
	return `"{` + strings.ToUpper(f.id) + `},` + strconv.Itoa(f.majorVersion*512+f.minorVersion) + `"`
}

func (f *file) uiVersion() int { return f.majorVersion*512 + f.minorVersion }

func (f *file) props(c *ctx) map[string]any {
	title := any(nil)
	if f.item != nil {
		title = f.item.values["Title"]
	}
	return map[string]any{
		"CheckInComment":       f.checkInComment,
		"CheckOutType":         f.checkOutType,
		"ContentTag":           "{" + strings.ToUpper(f.id) + "}," + strconv.Itoa(f.uiVersion()) + ",1",
		"CustomizedPageStatus": 0,
		"ETag":                 f.etag(),
		"Exists":               true,
		"IrmEnabled":           false,
		"Length":               strconv.Itoa(len(f.content)),
		"Level":                f.level,
		"LinkingUri":           nil,
		"LinkingUrl":           "",
		"MajorVersion":         f.majorVersion,
		"MinorVersion":         f.minorVersion,
		"Name":                 f.name,
		"ServerRelativeUrl":    f.serverRelativeURL(),
		"ServerRelativePath":   complexValue{typ: "SP.ResourcePath", props: map[string]any{"DecodedUrl": f.serverRelativeURL()}},
		"TimeCreated":          f.created,
		"TimeLastModified":     f.modified,
		"Title":                title,
		"UIVersion":            f.uiVersion(),
		"UIVersionLabel":       strconv.Itoa(f.majorVersion) + "." + strconv.Itoa(f.minorVersion),
		"UniqueId":             f.id,
	}
}

func (f *file) systemProps() map[string]any {
	res := map[string]any{
		"vti_timecreated":      spDate(f.created),
		"vti_timelastmodified": spDate(f.modified),
		"vti_filesize":         len(f.content),
		"vti_level":            f.level,
		"vti_title":            "",
		"vti_contenttag":       "{" + strings.ToUpper(f.id) + "}," + strconv.Itoa(f.uiVersion()) + ",1",
	}
	for k, v := range f.bag {
		res[k] = v
	}
	return res
}

func init() {
	onDelete("file", func(c *ctx, f *file) error {
		if f.item != nil {
			c.m.deleteItem(f.item)
			return nil
		}
		f.folder.removeFile(f)
		return nil
	})
	onMethod("file", "recycle", func(c *ctx, f *file, _ segment) (any, error) {
		if f.item != nil {
			ri := c.m.recycleItem(c, f.item)
			return &value{name: "Recycle", typ: "Edm.Guid", v: ri.id}, nil
		}
		parent := f.folder
		parent.removeFile(f)
		ri := c.m.addRecycleItem(c, parent.web, f.name, f.name, strings.TrimPrefix(parent.serverRelativeURL(), "/"), 1, len(f.content), func() error {
			parent.files = append(parent.files, f)
			return nil
		})
		return &value{name: "Recycle", typ: "Edm.Guid", v: ri.id}, nil
	})
	onProp("file", "$value", func(c *ctx, f *file, _ segment) (any, error) {
		if c.method == "PUT" {
			if f.checkOutType == 0 && f.checkedOutBy != c.user.id {
				return nil, errForbidden("The file " + f.serverRelativeURL() + " is checked out for editing by another user.")
			}
			f.content = append([]byte(nil), c.body...)
			f.modified = time.Now().UTC()
			f.minorVersion++
			if f.item != nil {
				f.item.version++
				f.item.modified = f.modified
				c.m.logChange(2, "File", f.item.list, f.item)
			}
			return noContent{}, nil
		}
		return &binaryResult{data: f.content}, nil
	})
	onMethod("file", "openbinarystream", func(c *ctx, f *file, _ segment) (any, error) { return &binaryResult{data: f.content}, nil })
	onProp("file", "listitemallfields", func(c *ctx, f *file, _ segment) (any, error) {
		if f.item == nil {
			return nil, errArgument("The file is not associated with a list item.")
		}
		return f.item, nil
	})
	onProp("file", "properties", func(c *ctx, f *file, _ segment) (any, error) {
		return &propertyBag{owner: f, values: f.systemProps(), apiURI: f.uri(c) + "/Properties", typ: "SP.PropertyValues", set: func(k string, v any) { f.bag[k] = v }}, nil
	})
	onMethod("file", "checkout", func(c *ctx, f *file, _ segment) (any, error) {
		if f.checkOutType == 0 {
			return nil, errConflict("The file \"" + f.serverRelativeURL() + "\" is checked out for editing by " + c.user.title + ".")
		}
		f.checkOutType = 0
		f.checkedOutBy = c.user.id
		return noContent{}, nil
	})
	onMethod("file", "undocheckout", func(c *ctx, f *file, _ segment) (any, error) {
		if f.checkOutType != 0 {
			return nil, errConflict("The file \"" + f.serverRelativeURL() + "\" is not checked out.")
		}
		f.checkOutType = 2
		f.checkedOutBy = 0
		return noContent{}, nil
	})
	onMethod("file", "checkin", func(c *ctx, f *file, s segment) (any, error) {
		if f.checkOutType != 0 {
			return nil, errConflict("The file \"" + f.serverRelativeURL() + "\" is not checked out.")
		}
		f.checkOutType = 2
		f.checkedOutBy = 0
		f.checkInComment = s.str("comment", 0)
		switch s.num("checkintype", 1) {
		case 0: // minor
			f.minorVersion++
			f.level = 2
		case 1: // major
			f.majorVersion++
			f.minorVersion = 0
			f.level = 1
		}
		return noContent{}, nil
	})
	onMethod("file", "publish", func(c *ctx, f *file, s segment) (any, error) {
		l := f.folder.ownerList()
		if l == nil || !l.boolProp("EnableMinorVersions") {
			return nil, errBadRequest("Cannot publish a file in a library without minor versioning enabled.")
		}
		if f.level == 1 {
			// Publishing an already published major version is a no-op
			return noContent{}, nil
		}
		f.majorVersion++
		f.minorVersion = 0
		f.level = 1
		f.checkInComment = s.str("comment", 0)
		return noContent{}, nil
	})
	onMethod("file", "unpublish", func(c *ctx, f *file, s segment) (any, error) {
		if f.level != 1 {
			return nil, errConflict("The file \"" + f.serverRelativeURL() + "\" is not published.")
		}
		f.level = 2
		f.minorVersion = 1
		f.majorVersion--
		return noContent{}, nil
	})
	onMethod("file", "moveto,movetousingpath", func(c *ctx, f *file, s segment) (any, error) {
		target := decodePathArg(s.str("newurl", 0), s.lname == "movetousingpath")
		overwrite := s.num("flags", 1)&1 == 1 || s.boolean("overwrite", -1)
		if _, err := c.m.copyFile(c, f, target, overwrite); err != nil {
			return nil, err
		}
		if f.item != nil {
			c.m.deleteItem(f.item)
		} else {
			f.folder.removeFile(f)
		}
		return noContent{}, nil
	})
	onMethod("file", "copyto,copytousingpath", func(c *ctx, f *file, s segment) (any, error) {
		target := decodePathArg(s.str("strnewurl", 0), s.lname == "copytousingpath")
		if _, err := c.m.copyFile(c, f, target, s.boolean("boverwrite", 1)); err != nil {
			return nil, err
		}
		return noContent{}, nil
	})
}

func (m *model) copyFile(c *ctx, f *file, target string, overwrite bool) (*file, error) {
	idx := strings.LastIndex(strings.TrimSuffix(target, "/"), "/")
	dir, name := "", target
	if idx >= 0 {
		dir, name = target[:idx], target[idx+1:]
	}
	parent := f.folder
	if dir != "" {
		parent = m.folderByURL(c.web, dir)
	}
	if parent == nil {
		return nil, errNotFound("File Not Found.")
	}
	return m.addFile(parent, name, f.content, overwrite)
}

/* Attachments */

func (a *attachment) kind() string     { return "attachment" }
func (a *attachment) typeName() string { return "SP.Attachment" }
func (a *attachment) uri(c *ctx) string {
	return a.item.uri(c) + "/AttachmentFiles('" + strings.ReplaceAll(a.name, "'", "''") + "')"
}
func (a *attachment) serverRelativeURL() string {
	return a.item.list.serverRelativeURL() + "/Attachments/" + strconv.Itoa(a.item.id) + "/" + a.name
}
func (a *attachment) props(c *ctx) map[string]any {
	return map[string]any{
		"FileName":           a.name,
		"FileNameAsPath":     complexValue{typ: "SP.ResourcePath", props: map[string]any{"DecodedUrl": a.name}},
		"ServerRelativeUrl":  a.serverRelativeURL(),
		"ServerRelativePath": complexValue{typ: "SP.ResourcePath", props: map[string]any{"DecodedUrl": a.serverRelativeURL()}},
	}
}

func (it *item) attachmentByName(name string) *attachment {
	for _, a := range it.attachments {
		if strings.EqualFold(a.name, name) {
			return a
		}
	}
	return nil
}

func (it *item) removeAttachment(a *attachment) {
	for i, x := range it.attachments {
		if x == a {
			it.attachments = append(it.attachments[:i], it.attachments[i+1:]...)
			return
		}
	}
}

func init() {
	onProp("item", "attachmentfiles", func(c *ctx, it *item, _ segment) (any, error) {
		items := make([]entity, 0, len(it.attachments))
		for _, a := range it.attachments {
			items = append(items, a)
		}
		return &coll{
			k: "attachments", typ: "SP.Attachment", curi: it.uri(c) + "/AttachmentFiles", items: items, owner: it,
			index: func(c *ctx, s segment) (any, error) {
				if a := it.attachmentByName(s.str("", 0)); a != nil {
					return a, nil
				}
				return nil, errNotFound("File Not Found.")
			},
		}, nil
	})
	onMethod("coll:attachments", "add", func(c *ctx, cl *coll, s segment) (any, error) {
		it := cl.owner.(*item)
		if it.list.isLibrary() {
			return nil, errBadRequest("Attachments are not supported in document libraries.")
		}
		name := s.str("filename", 0)
		if name == "" {
			return nil, errBadRequest("FileName is required")
		}
		if it.attachmentByName(name) != nil {
			return nil, errConflict("A file with the name " + name + " already exists.")
		}
		a := &attachment{item: it, name: name, content: append([]byte(nil), c.body...)}
		it.attachments = append(it.attachments, a)
		it.version++
		return a, nil
	})
	onDelete("attachment", func(c *ctx, a *attachment) error {
		a.item.removeAttachment(a)
		return nil
	})
	onMethod("attachment", "recycleobject", func(c *ctx, a *attachment, _ segment) (any, error) {
		it := a.item
		it.removeAttachment(a)
		c.m.addRecycleItem(c, it.list.web, a.name, a.name, strings.TrimPrefix(it.list.serverRelativeURL()+"/Attachments/"+strconv.Itoa(it.id), "/"), 7, len(a.content), func() error {
			it.attachments = append(it.attachments, a)
			return nil
		})
		return noContent{}, nil
	})
	onProp("attachment", "$value", func(c *ctx, a *attachment, _ segment) (any, error) {
		if c.method == "PUT" {
			a.content = append([]byte(nil), c.body...)
			return noContent{}, nil
		}
		return &binaryResult{data: a.content}, nil
	})
}
