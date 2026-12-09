package spmock

import (
	"fmt"
	"strconv"
	"strings"
)

/*
Change log API: Site/Web/List GetChanges(query) and CurrentChangeToken.

Change tokens have the SharePoint format "1;<scope>;<scopeId>;<ticks>;<changeNumber>",
the change number (last part) orders the log.
*/

// changeTypeFlags maps SP.ChangeType values to SP.ChangeQuery flags
var changeTypeFlags = map[int]string{
	1: "Add", 2: "Update", 3: "DeleteObject", 4: "Rename", 5: "Move", 6: "Move", 7: "Restore",
	8: "RoleDefinitionAdd", 9: "RoleDefinitionDelete", 10: "RoleDefinitionUpdate",
	11: "RoleAssignmentAdd", 12: "RoleAssignmentDelete",
	13: "GroupMembershipAdd", 14: "GroupMembershipDelete",
	15: "SystemUpdate", 16: "Navigation",
}

// objectTypeFlags maps logged object types to SP.ChangeQuery object flags
var objectTypeFlags = map[string][]string{
	"Item":        {"Item"},
	"File":        {"Item", "File"},
	"Folder":      {"Item", "Folder"},
	"List":        {"List"},
	"Web":         {"Web"},
	"Site":        {"Site"},
	"Field":       {"Field"},
	"ContentType": {"ContentType"},
	"View":        {"View"},
	"Alert":       {"Alert"},
	"Group":       {"Group"},
	"User":        {"User"},
}

// parseChangeToken returns the change number of a change token
func parseChangeToken(token string) (int64, error) {
	parts := strings.Split(token, ";")
	if len(parts) < 5 || parts[0] != "1" {
		return 0, errArgument("The change token is invalid. Parameter name: changeToken")
	}
	n, err := strconv.ParseInt(parts[len(parts)-1], 10, 64)
	if err != nil || n < 0 {
		return 0, errArgument("The change token is invalid. Parameter name: changeToken")
	}
	return n, nil
}

func changeQueryToken(q map[string]any, name string) (int64, bool, error) {
	_, v, ok := lookupProp(q, name)
	if !ok || v == nil {
		return 0, false, nil
	}
	token := ""
	switch t := v.(type) {
	case string:
		token = t
	case map[string]any:
		token = strParam(t, "StringValue")
	}
	if token == "" {
		return 0, false, nil
	}
	n, err := parseChangeToken(token)
	return n, err == nil, err
}

// getChanges evaluates a change query in a scope (filter selects changes of the scope)
func getChanges(c *ctx, scopeURI string, filter func(ch *change) bool) (any, error) {
	q, ok := bodyParam(c.jsonBody(), "query")
	if !ok {
		return nil, errBadRequest("The parameter query does not exist in method GetChanges.")
	}
	start, hasStart, err := changeQueryToken(q, "ChangeTokenStart")
	if err != nil {
		return nil, err
	}
	end, hasEnd, err := changeQueryToken(q, "ChangeTokenEnd")
	if err != nil {
		return nil, err
	}
	if hasStart && start > c.m.changeSeq {
		return nil, errArgument("The change token refers to a time after the current time.")
	}

	var matched []*change
	for _, ch := range c.m.changes {
		if (hasStart && ch.seq <= start) || (hasEnd && ch.seq > end) {
			continue
		}
		if !filter(ch) || !boolParam(q, changeTypeFlags[ch.changeType]) {
			continue
		}
		objectMatch := false
		for _, flag := range objectTypeFlags[ch.objectType] {
			objectMatch = objectMatch || boolParam(q, flag)
		}
		if !objectMatch {
			continue
		}
		matched = append(matched, ch)
	}
	if boolParam(q, "LatestFirst") {
		for i, j := 0, len(matched)-1; i < j; i, j = i+1, j-1 {
			matched[i], matched[j] = matched[j], matched[i]
		}
	}
	if limit, ok := intParam(q, "FetchLimit"); ok && limit > 0 && len(matched) > limit {
		matched = matched[:limit]
	}

	items := make([]entity, 0, len(matched))
	for _, ch := range matched {
		items = append(items, changeEntity(c, ch))
	}
	return &coll{k: "changes", typ: "SP.Change", curi: scopeURI + "/GetChanges", items: items}, nil
}

// changeEntity renders a change as SP.ChangeItem, SP.ChangeList, SP.ChangeWeb or SP.ChangeSite
func changeEntity(c *ctx, ch *change) entity {
	props := map[string]any{
		"ChangeToken":  complexValue{typ: "SP.ChangeToken", props: map[string]any{"StringValue": ch.token}},
		"ChangeType":   ch.changeType,
		"RelativeTime": fmt.Sprintf("1|0|%d", ch.time.Unix()),
		"SiteId":       c.m.id,
		"Time":         ch.time,
	}
	var l *list
	if ch.listID != "" {
		if w := c.m.webByID(ch.webID); w != nil {
			for _, x := range w.lists {
				if strings.EqualFold(x.id, ch.listID) {
					l = x
				}
			}
		}
	}
	typ := "SP.ChangeSite"
	switch ch.objectType {
	case "Item", "File", "Folder":
		typ = "SP.ChangeItem"
		editor, editorEmail, editorLogin := "", "", ""
		serverRelativeURL, title, template, fsType, hidden := "", "", 100, 0, false
		if ch.objectType == "Folder" {
			fsType = 1
		}
		if l != nil {
			title, template, hidden = l.title, l.baseTemplate, l.hidden
			if it := l.itemByID(ch.itemID); it != nil {
				if u := c.m.userByID(it.editorID); u != nil {
					editor, editorEmail, editorLogin = u.title, u.email, u.loginName
				}
				serverRelativeURL = it.fileRef()
				fsType = it.fileSystemObjectType()
			}
		}
		props["ActivityType"] = 0
		props["ContentTypeId"] = complexValue{typ: "SP.ContentTypeId", props: map[string]any{"StringValue": "0x01"}}
		props["Editor"] = editor
		props["EditorEmailHint"] = editorEmail
		props["EditorLoginName"] = editorLogin
		props["FileSystemObjectType"] = fsType
		props["FileType"] = strings.TrimPrefix(fileExtension(serverRelativeURL), ".")
		props["Hashtag"] = ""
		props["Hidden"] = hidden
		props["IsRecycleBinOperation"] = false
		props["ItemId"] = ch.itemID
		props["ListId"] = ch.listID
		props["ListTemplate"] = template
		props["ListTitle"] = title
		props["MoveWasForRecycle"] = false
		props["MoveWasForRestore"] = false
		props["ServerRelativeUrl"] = serverRelativeURL
		props["SharedByUser"] = nil
		props["SharedWithUsers"] = nil
		props["Title"] = title
		props["UniqueId"] = ch.uniqueID
		props["WebId"] = ch.webID
	case "List":
		typ = "SP.ChangeList"
		props["BaseTemplate"] = 100
		props["Editor"] = ""
		props["Hidden"] = false
		props["IsRecycleBinOperation"] = false
		props["ListId"] = ch.listID
		props["RootFolderUrl"] = ""
		props["Title"] = ""
		props["WebId"] = ch.webID
		if l != nil {
			props["BaseTemplate"], props["Hidden"], props["Title"] = l.baseTemplate, l.hidden, l.title
			props["RootFolderUrl"] = l.serverRelativeURL()
		}
	case "Web":
		typ = "SP.ChangeWeb"
		props["WebId"] = ch.webID
	}
	return &restObj{k: "change", typ: typ, u: c.apiURI(typ + strconv.FormatInt(ch.seq, 10)), p: props}
}

func fileExtension(p string) string {
	name := lastPathPart(p)
	if i := strings.LastIndex(name, "."); i > 0 {
		return name[i:]
	}
	return ""
}

func init() {
	onMethod("site", "getchanges", func(c *ctx, m *model, _ segment) (any, error) {
		return getChanges(c, m.uri(c), func(*change) bool { return true })
	})
	onMethod("web", "getchanges", func(c *ctx, w *web, _ segment) (any, error) {
		return getChanges(c, w.uri(c), func(ch *change) bool { return strings.EqualFold(ch.webID, w.id) })
	})
	onMethod("list", "getchanges", func(c *ctx, l *list, _ segment) (any, error) {
		return getChanges(c, l.uri(c), func(ch *change) bool { return strings.EqualFold(ch.listID, l.id) })
	})
}
