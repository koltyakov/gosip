package spmock

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

/*
Form values validation API:
List/AddValidateUpdateItemUsingPath, List/AddValidateUpdateItem and ListItem/ValidateUpdateListItem.

Form values are strings formatted as in list forms. Each value is validated and
converted by its field type; invalid values are reported per field
(SP.ListItemFormUpdateValue with HasException) and nothing is saved.
*/

const errCodeInvalidValue = -2146232832

type formValue struct {
	name  string
	value string
}

// formResult is SP.ListItemFormUpdateValue
type formResult struct {
	name   string
	value  string
	errMsg string
	code   int
	itemID int
}

func (r formResult) complex() complexValue {
	return complexValue{typ: "SP.ListItemFormUpdateValue", props: map[string]any{
		"ErrorCode":    r.code,
		"ErrorMessage": nilIfEmpty(r.errMsg),
		"FieldName":    r.name,
		"FieldValue":   r.value,
		"HasException": r.errMsg != "",
		"ItemId":       r.itemID,
	}}
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func formResultsValue(method string, results []formResult) *value {
	res := make([]any, 0, len(results))
	for _, r := range results {
		res = append(res, r.complex())
	}
	return &value{name: method, typ: "Collection(SP.ListItemFormUpdateValue)", v: res}
}

func parseFormValues(body map[string]any) ([]formValue, error) {
	_, raw, ok := lookupProp(body, "formValues")
	if !ok {
		return nil, errBadRequest("The parameter formValues does not exist in method ValidateUpdateListItem.")
	}
	var res []formValue
	for _, m := range objectList(raw) {
		name := strParam(m, "FieldName")
		if name == "" {
			return nil, errBadRequest("FieldName is required for each form value.")
		}
		res = append(res, formValue{name: name, value: strParam(m, "FieldValue")})
	}
	return res, nil
}

// fieldChange is a validated form value to be applied to an item
type fieldChange struct {
	f     *field
	apply func(it *item)
}

var formDateLayouts = []string{
	"1/2/2006 3:04 PM", "1/2/2006 3:04:05 PM", "1/2/2006 15:04", "1/2/2006 15:04:05", "1/2/2006",
	time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02",
}

func parseFormDate(v string) (time.Time, bool) {
	for _, layout := range formDateLayouts {
		if t, err := time.Parse(layout, strings.TrimSpace(v)); err == nil {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}

// formUserLogins parses people picker values: JSON `[{"Key":"login"}]` or plain logins separated by ";#" / ";"
func formUserLogins(v string) []string {
	var keys []map[string]any
	if err := json.Unmarshal([]byte(v), &keys); err == nil {
		var res []string
		for _, k := range keys {
			if login := strParam(k, "Key"); login != "" {
				res = append(res, login)
			}
		}
		return res
	}
	var res []string
	for part := range strings.SplitSeq(strings.ReplaceAll(v, ";#", ";"), ";") {
		if p := strings.TrimSpace(part); p != "" {
			if _, err := strconv.Atoi(p); err == nil {
				continue // lookup ids in "id;#login" pairs
			}
			res = append(res, p)
		}
	}
	return res
}

// validateFormValue converts a form value by its field type
func (c *ctx) validateFormValue(l *list, fv formValue) (*fieldChange, string) {
	f := l.fieldByName(fv.name)
	if f == nil {
		return nil, "Column '" + fv.name + "' does not exist. It may have been deleted by another user."
	}
	key := f.entityPropertyName()
	v := fv.value
	set := func(val any) *fieldChange {
		return &fieldChange{f: f, apply: func(it *item) { it.values[key] = val }}
	}
	if strings.TrimSpace(v) == "" && !strings.EqualFold(f.internalName, "FileLeafRef") {
		if f.required {
			return nil, "You must specify a value for this required field."
		}
		switch f.typeAsString {
		case "User", "Lookup":
			return &fieldChange{f: f, apply: func(it *item) { it.values[key+"Id"] = nil }}, ""
		}
		return set(nil), ""
	}

	switch f.internalName {
	case "Created", "Modified":
		t, ok := parseFormDate(v)
		if !ok {
			return nil, "Invalid date/time value. A date/time field contains invalid data. Please check the value and try again."
		}
		created := f.internalName == "Created"
		return &fieldChange{f: f, apply: func(it *item) {
			if created {
				it.created = t
			} else {
				it.modified = t
			}
		}}, ""
	case "Author", "Editor":
		logins := formUserLogins(v)
		if len(logins) != 1 {
			return nil, "The user does not exist or is not unique."
		}
		u, err := c.m.ensureUser(logins[0])
		if err != nil {
			return nil, "The user does not exist or is not unique."
		}
		author := f.internalName == "Author"
		return &fieldChange{f: f, apply: func(it *item) {
			if author {
				it.authorID = u.id
			} else {
				it.editorID = u.id
			}
		}}, ""
	case "FileLeafRef", "ContentType", "ContentTypeId":
		return &fieldChange{f: f}, "" // handled by the caller
	case "Title":
		if len([]rune(v)) > 255 {
			return nil, "The value of this field exceeds the maximum allowed length of 255 characters."
		}
		return set(v), ""
	}
	if f.readOnly {
		return nil, "The field '" + f.internalName + "' is read-only and can't be updated."
	}

	switch f.typeAsString {
	case "Text":
		if len([]rune(v)) > 255 {
			return nil, "The value of this field exceeds the maximum allowed length of 255 characters."
		}
		return set(v), ""
	case "Number", "Currency", "Integer":
		n, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(v), ",", ""), 64)
		if err != nil {
			return nil, "Invalid number value. A number field contains invalid data. Please check the value and try again."
		}
		return set(n), ""
	case "DateTime":
		t, ok := parseFormDate(v)
		if !ok {
			return nil, "Invalid date/time value. A date/time field contains invalid data. Please check the value and try again."
		}
		return set(t), ""
	case "Boolean":
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes":
			return set(true), ""
		case "0", "false", "no":
			return set(false), ""
		}
		return nil, "Invalid Boolean value. A Boolean field contains invalid data. Please check the value and try again."
	case "User":
		var ids []any
		for _, login := range formUserLogins(v) {
			u, err := c.m.ensureUser(login)
			if err != nil {
				return nil, "The user does not exist or is not unique."
			}
			ids = append(ids, u.id)
		}
		if len(ids) == 0 {
			return nil, "The user does not exist or is not unique."
		}
		val := any(ids[0])
		if len(ids) > 1 || boolParam(f.extra, "AllowMultipleValues") {
			val = map[string]any{"results": ids}
		}
		return &fieldChange{f: f, apply: func(it *item) { it.values[key+"Id"] = val }}, ""
	case "Lookup":
		idPart, _, _ := strings.Cut(v, ";#")
		id, err := strconv.Atoi(strings.TrimSpace(idPart))
		if err != nil || id <= 0 {
			return nil, "Invalid lookup value. A lookup field contains invalid data. Please check the value and try again."
		}
		return &fieldChange{f: f, apply: func(it *item) { it.values[key+"Id"] = id }}, ""
	case "MultiChoice":
		var choices []string
		for part := range strings.SplitSeq(v, ";#") {
			if p := strings.TrimSpace(part); p != "" {
				choices = append(choices, p)
			}
		}
		return set(choices), ""
	case "URL":
		u, desc, _ := strings.Cut(v, ", ")
		if !strings.Contains(u, "://") && !strings.HasPrefix(u, "/") {
			return nil, "Invalid URL value. A URL field contains invalid data. Please check the value and try again."
		}
		if desc == "" {
			desc = u
		}
		return set(complexValue{typ: "SP.FieldUrlValue", props: map[string]any{"Url": u, "Description": desc}}), ""
	}
	return set(v), ""
}

// formUpdate holds a validated form payload
type formUpdate struct {
	results   []formResult
	changes   []*fieldChange
	ctName    string
	ctID      string
	leafName  string
	hasLeaf   bool
	hasErrors bool
}

func (c *ctx) validateForm(l *list, values []formValue) *formUpdate {
	u := &formUpdate{}
	for _, fv := range values {
		r := formResult{name: fv.name, value: fv.value}
		ch, errMsg := c.validateFormValue(l, fv)
		if errMsg != "" {
			r.errMsg, r.code = errMsg, errCodeInvalidValue
			u.hasErrors = true
		} else {
			switch ch.f.internalName {
			case "FileLeafRef":
				u.leafName, u.hasLeaf = strings.TrimSpace(fv.value), true
			case "ContentType":
				u.ctName = fv.value
			case "ContentTypeId":
				u.ctID = fv.value
			default:
				u.changes = append(u.changes, ch)
			}
		}
		u.results = append(u.results, r)
	}
	return u
}

// contentTypeFor resolves the content type requested by ContentType/ContentTypeId form values
func (u *formUpdate) contentTypeFor(l *list) (*contentType, string) {
	if u.ctName == "" && u.ctID == "" {
		return nil, ""
	}
	for _, ct := range l.contentTypes {
		if (u.ctName != "" && strings.EqualFold(ct.name, u.ctName)) ||
			(u.ctName == "" && u.ctID != "" && strings.HasPrefix(strings.ToUpper(ct.id), strings.ToUpper(u.ctID))) {
			return ct, ""
		}
	}
	name := u.ctName
	if name == "" {
		name = u.ctID
	}
	return nil, "Content type '" + name + "' not found in list '" + l.title + "'."
}

func (u *formUpdate) setError(field, msg string) {
	for i := range u.results {
		if strings.EqualFold(u.results[i].name, field) {
			u.results[i].errMsg, u.results[i].code = msg, errCodeInvalidValue
			u.hasErrors = true
			return
		}
	}
	u.results = append(u.results, formResult{name: field, errMsg: msg, code: errCodeInvalidValue})
	u.hasErrors = true
}

func (u *formUpdate) finalize(method string, itemID int) *value {
	for i := range u.results {
		u.results[i].itemID = itemID
	}
	return formResultsValue(method, u.results)
}

// folderPathArg resolves the target folder of AddValidateUpdateItem* calls
func (c *ctx) folderPathArg(l *list, body map[string]any) (*folder, error) {
	info, ok := bodyParam(body, "listItemCreateInfo")
	if !ok {
		return l.rootFolder, nil
	}
	path := strParam(info, "FolderUrl")
	if fp, ok := bodyParam(info, "FolderPath"); ok {
		path = strParam(fp, "DecodedUrl")
	}
	if path == "" {
		return l.rootFolder, nil
	}
	f := c.m.folderByURL(l.web, path)
	if f == nil || f.ownerList() != l {
		return nil, errNotFound("The folder '" + path + "' does not exist in the list '" + l.title + "'.")
	}
	return f, nil
}

func (c *ctx) addValidate(l *list, method string) (any, error) {
	body := c.jsonBody()
	values, err := parseFormValues(body)
	if err != nil {
		return nil, err
	}
	parent, err := c.folderPathArg(l, body)
	if err != nil {
		return nil, err
	}
	u := c.validateForm(l, values)
	ct, ctErr := u.contentTypeFor(l)
	if ctErr != "" {
		field := "ContentType"
		if u.ctName == "" {
			field = "ContentTypeId"
		}
		u.setError(field, ctErr)
	}
	isFolder := ct != nil && strings.HasPrefix(strings.ToUpper(ct.id), "0X0120")
	if !u.hasErrors && isFolder {
		name := u.leafName
		if name == "" {
			for _, fv := range values {
				if strings.EqualFold(fv.name, "Title") {
					name = strings.TrimSpace(fv.value)
				}
			}
		}
		switch {
		case name == "":
			u.setError("FileLeafRef", "The folder name can't be empty.")
		case strings.ContainsAny(name, "\"*:<>?/\\|#%"):
			u.setError("FileLeafRef", "The file or folder name contains invalid characters.")
		case parent.folderByName(name) != nil || parent.fileByName(name) != nil:
			u.setError("FileLeafRef", "A file or folder with the name "+parent.serverRelativeURL()+"/"+name+" already exists.")
		}
		u.leafName = name
	}
	if !u.hasErrors && !isFolder && l.isLibrary() {
		return nil, errBadRequest("To add an item to a document library, use SPFileCollection.Add()")
	}
	if u.hasErrors {
		return u.finalize(method, 0), nil
	}

	var it *item
	if isFolder {
		f, err := c.m.addFolder(parent, u.leafName, c.user)
		if err != nil {
			return nil, err
		}
		it = f.item
		it.contentTypeID = ct.id
	} else {
		it = l.newItem(nil, c.user)
		if ct != nil {
			it.contentTypeID = ct.id
		}
		if parent != l.rootFolder {
			it.values["FileDirRef"] = parent.serverRelativeURL()
			it.values["FileRef"] = parent.serverRelativeURL() + "/" + strconv.Itoa(it.id) + "_.000"
		}
		if u.hasLeaf && u.leafName != "" {
			it.values["FileLeafRef"] = u.leafName
		}
	}
	for _, ch := range u.changes {
		ch.apply(it)
	}
	if !isFolder {
		c.m.logChange(1, "Item", l, it)
	}
	u.results = append(u.results, formResult{name: "Id", value: strconv.Itoa(it.id)})
	return u.finalize(method, it.id), nil
}

func init() {
	onMethod("list", "addvalidateupdateitemusingpath", func(c *ctx, l *list, _ segment) (any, error) {
		return c.addValidate(l, "AddValidateUpdateItemUsingPath")
	})
	onMethod("list", "addvalidateupdateitem", func(c *ctx, l *list, _ segment) (any, error) {
		return c.addValidate(l, "AddValidateUpdateItem")
	})
	onMethod("item", "validateupdatelistitem", func(c *ctx, it *item, _ segment) (any, error) {
		const method = "ValidateUpdateListItem"
		body := c.jsonBody()
		values, err := parseFormValues(body)
		if err != nil {
			return nil, err
		}
		l := it.list
		u := c.validateForm(l, values)
		ct, ctErr := u.contentTypeFor(l)
		if ctErr != "" {
			u.setError("ContentType", ctErr)
		}
		if !u.hasErrors && u.hasLeaf && u.leafName != it.leafName() {
			if err := it.rename(u.leafName); err != nil {
				u.setError("FileLeafRef", err.Error())
			}
		}
		if u.hasErrors {
			return u.finalize(method, it.id), nil
		}
		if ct != nil {
			it.contentTypeID = ct.id
		}
		modifiedSet := false
		for _, ch := range u.changes {
			ch.apply(it)
			modifiedSet = modifiedSet || ch.f.internalName == "Modified"
		}
		if !modifiedSet {
			it.modified = time.Now().UTC()
		}
		edited := false
		for _, ch := range u.changes {
			edited = edited || ch.f.internalName == "Editor"
		}
		if !edited {
			it.editorID = c.user.id
		}
		if !boolParam(body, "bNewDocumentUpdate") {
			it.version++
		}
		if it.file != nil && it.file.checkOutType == 0 && it.file.checkedOutBy == c.user.id {
			if comment := strParam(body, "checkInComment"); comment != "" {
				it.file.checkOutType, it.file.checkedOutBy, it.file.checkInComment = 2, 0, comment
				it.file.minorVersion++
			}
		}
		c.m.logChange(2, "Item", l, it)
		return u.finalize(method, it.id), nil
	})
}
