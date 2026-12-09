package spmock

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

// conformanceEndpoints are crawled to verify emitted entities against SPO metadata
var conformanceEndpoints = []string{
	"Web",
	"Web/CurrentUser",
	"Web/RootFolder",
	"Web/ParentWeb",
	"Web/Webs",
	"Web/Lists",
	"Web/Lists/GetByTitle('Conformance')",
	"Web/Lists/GetByTitle('Conformance')/Items",
	"Web/Lists/GetByTitle('Conformance')/Items(1)",
	"Web/Lists/GetByTitle('Conformance')/Items(1)/AttachmentFiles",
	"Web/Lists/GetByTitle('Conformance')/Fields",
	"Web/Lists/GetByTitle('Conformance')/Views",
	"Web/Lists/GetByTitle('Conformance')/DefaultView",
	"Web/Lists/GetByTitle('Conformance')/ContentTypes",
	"Web/Lists/GetByTitle('Conformance')/RootFolder",
	"Web/GetFolderByServerRelativeUrl('Shared Documents')/Folders",
	"Web/GetFolderByServerRelativeUrl('Shared Documents')/Files",
	"Web/GetFolderByServerRelativeUrl('Shared Documents/conformance')/ListItemAllFields",
	"Web/Fields",
	"Web/ContentTypes",
	"Web/ContentTypes('0x01')/FieldLinks",
	"Web/ContentTypes('0x01')/Fields",
	"Web/SiteUsers",
	"Web/SiteGroups",
	"Web/SiteGroups/GetById(6)/Users",
	"Web/AssociatedOwnerGroup",
	"Web/RoleDefinitions",
	"Web/RecycleBin",
	"Site",
	"Site/RootWeb",
	"Site/Owner",
	"Site/RecycleBin",
	"Web/Features",
	"Site/Features",
	"Web/UserCustomActions",
	"Site/UserCustomActions",
	"Web/EventReceivers",
	"Site/EventReceivers",
	"Web/Lists/GetByTitle('Site Pages')/Subscriptions",
	"SP.UserProfiles.PeopleManager/GetMyProperties",
	"SP.UserProfiles.ProfileLoader.GetProfileLoader/GetUserProfile",
}

// TestMetadataConformance checks that every entity and complex value the mock
// returns uses property names and Edm types defined by SharePoint Online metadata
func TestMetadataConformance(t *testing.T) {
	srv := New()
	defer srv.Close()

	site := srv.Site(SPOHost)
	m := site.m
	w := m.rootWeb
	author := m.ensurePrincipal(&Principal{LoginName: "i:0#.f|membership|" + SPOUser, Title: "John Doe", Email: SPOUser})

	l := m.newList(w, "Conformance", 100, "")
	m.logChange(1, "List", l, nil)
	it := l.newItem(map[string]any{"Title": "Item"}, author)
	m.logChange(1, "Item", l, it)
	it.attachments = append(it.attachments, &attachment{item: it, name: "a.txt", content: []byte("a")})
	docs := w.listByTitle("Documents")
	if _, err := m.addFolder(docs.rootFolder, "conformance", author); err != nil {
		t.Fatal(err)
	}
	if _, err := m.addFile(docs.rootFolder, "conformance.txt", []byte("conformance"), true); err != nil {
		t.Fatal(err)
	}
	m.addRecycleItem(nil, w, "Deleted", "1_.000", "sites/test/Lists/Conformance", 3, 0, func() error { return nil })
	m.groups[0].users = append(m.groups[0].users, author.id)
	w.customActions = append(w.customActions, &customAction{id: newGUID(), scope: 3, props: map[string]any{
		"Location": "ScriptLink", "Sequence": 100, "ScriptBlock": "console.log(1)",
	}})

	var problems []string
	checked := map[string]int{}
	for _, p := range conformanceEndpoints {
		for _, mode := range []string{"verbose", "nometadata"} {
			req := httptest.NewRequest(http.MethodGet, site.URL()+"/_api/"+strings.ReplaceAll(p, " ", "%20"), nil)
			req.Header.Set("Accept", "application/json;odata="+mode)
			rec := httptest.NewRecorder()
			site.serveREST(rec, req, &Principal{LoginName: author.loginName})
			if rec.Code != http.StatusOK {
				problems = append(problems, fmt.Sprintf("GET %s (%s): status %d: %s", p, mode, rec.Code, rec.Body.String()))
				continue
			}
			if mode != "verbose" {
				continue // metadata types are only present in verbose mode
			}
			var payload any
			if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
				problems = append(problems, fmt.Sprintf("GET %s: invalid JSON: %s", p, err))
				continue
			}
			problems = append(problems, checkVerbosePayload(p, payload, checked)...)
		}
	}

	// Method results available via POST only
	posts := map[string]string{
		"Web/GetChanges":  `{"query":{"__metadata":{"type":"SP.ChangeQuery"},"Web":true,"List":true,"Item":true,"Add":true,"Update":true}}`,
		"Site/GetChanges": `{"query":{"__metadata":{"type":"SP.ChangeQuery"},"Site":true,"Item":true,"Add":true}}`,
		"Web/Lists/GetByTitle('Conformance')/GetChanges": `{"query":{"__metadata":{"type":"SP.ChangeQuery"},"List":true,"Item":true,"Add":true}}`,
		"search/postquery": `{"request":{"__metadata":{"type":"Microsoft.Office.Server.Search.REST.SearchRequest"},"Querytext":"*","RowLimit":10}}`,
	}
	for p, body := range posts {
		req := httptest.NewRequest(http.MethodPost, site.URL()+"/_api/"+strings.ReplaceAll(p, " ", "%20"), strings.NewReader(body))
		req.Header.Set("Accept", "application/json;odata=verbose")
		req.Header.Set("Content-Type", "application/json;odata=verbose")
		req.Header.Set("X-RequestDigest", srv.Directory.issueDigest())
		rec := httptest.NewRecorder()
		site.serveREST(rec, req, &Principal{LoginName: author.loginName})
		if rec.Code != http.StatusOK {
			problems = append(problems, fmt.Sprintf("POST %s: status %d: %s", p, rec.Code, rec.Body.String()))
			continue
		}
		var payload any
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			problems = append(problems, fmt.Sprintf("POST %s: invalid JSON: %s", p, err))
			continue
		}
		problems = append(problems, checkVerbosePayload(p, payload, checked)...)
	}

	sort.Strings(problems)
	for _, p := range dedupe(problems) {
		t.Error(p)
	}

	// Guard against a crawl that silently validates nothing
	for _, typ := range []string{"SP.Web", "SP.Site", "SP.List", "SP.Folder", "SP.File", "SP.Field", "SP.View",
		"SP.ContentType", "SP.FieldLink", "SP.User", "SP.Group", "SP.RoleDefinition", "SP.RecycleBinItem", "SP.Attachment",
		"SP.ChangeToken", "SP.ResourcePath", "SP.BasePermissions", "SP.Feature", "SP.UserCustomAction",
		"SP.EventReceiverDefinition", "SP.UserProfiles.PersonProperties", "SP.ChangeItem", "SP.ChangeList",
		"Microsoft.Office.Server.Search.REST.SearchResult"} {
		if checked[typ] == 0 {
			t.Errorf("no %s objects were validated", typ)
		}
	}
}

func dedupe(s []string) []string {
	var res []string
	for i, v := range s {
		if i == 0 || s[i-1] != v {
			res = append(res, v)
		}
	}
	return res
}

// checkVerbosePayload walks a verbose OData payload validating typed objects
func checkVerbosePayload(endpoint string, v any, checked map[string]int) []string {
	var problems []string
	var walk func(v any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if meta, ok := t["__metadata"].(map[string]any); ok {
				typeName, _ := meta["type"].(string)
				checked[typeName]++
				problems = append(problems, checkTypedObject(endpoint, typeName, t)...)
			}
			for k, child := range t {
				if k != "__metadata" {
					walk(child)
				}
			}
		case []any:
			for _, child := range t {
				walk(child)
			}
		}
	}
	walk(v)
	return problems
}

func checkTypedObject(endpoint, typeName string, obj map[string]any) []string {
	var problems []string
	if strings.HasPrefix(typeName, "Collection(") {
		return nil
	}
	// List item types are list specific (SP.Data.*), the base type is SP.ListItem
	dynamic := strings.HasPrefix(typeName, "SP.Data.")
	checkType := typeName
	if dynamic {
		checkType = "SP.ListItem"
	}
	// Property bags have dynamic keys by design
	if typeName == "SP.PropertyValues" || typeName == "SP.FieldStringValues" {
		return nil
	}
	if !edmTypeKnown(checkType) {
		return []string{fmt.Sprintf("%s: type %s is not defined in SPO metadata", endpoint, typeName)}
	}
	for key, val := range obj {
		if key == "__metadata" || key == "__deferred" {
			continue
		}
		edm, isNav, ok := lookupEdmProperty(checkType, key)
		if !ok {
			if !dynamic {
				problems = append(problems, fmt.Sprintf("%s: %s.%s is not defined in SPO metadata", endpoint, typeName, key))
			}
			continue
		}
		if isNav {
			continue
		}
		if err := checkEdmValue(edm, val); err != nil {
			problems = append(problems, fmt.Sprintf("%s: %s.%s (%s): %s", endpoint, typeName, key, edm, err))
		}
	}
	return problems
}

var (
	guidRe  = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	int64Re = regexp.MustCompile(`^-?[0-9]+$`)
)

// checkEdmValue validates an OData v3 verbose JSON value against an Edm type
func checkEdmValue(edm string, v any) error {
	if v == nil {
		return nil // nullable
	}
	switch {
	case strings.HasPrefix(edm, "Collection("):
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("collection must be an object with results in verbose mode, got %T", v)
		}
		if _, ok := m["results"].([]any); !ok {
			return fmt.Errorf("collection results are missing")
		}
		return nil
	case !strings.HasPrefix(edm, "Edm."):
		m, ok := v.(map[string]any)
		if !ok {
			return fmt.Errorf("complex value must be an object, got %T", v)
		}
		meta, _ := m["__metadata"].(map[string]any)
		if typ, _ := meta["type"].(string); typ != edm {
			return fmt.Errorf("complex value type is %q", typ)
		}
		return nil
	}

	switch edm {
	case "Edm.String":
		if _, ok := v.(string); !ok {
			return fmt.Errorf("expected string, got %T", v)
		}
	case "Edm.Boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Errorf("expected boolean, got %T", v)
		}
	case "Edm.Int16", "Edm.Int32", "Edm.Byte", "Edm.SByte":
		f, ok := v.(float64)
		if !ok || f != float64(int64(f)) {
			return fmt.Errorf("expected integer number, got %v", v)
		}
	case "Edm.Int64", "Edm.Decimal":
		s, ok := v.(string)
		if !ok || !int64Re.MatchString(s) {
			return fmt.Errorf("expected integer serialized as string, got %#v", v)
		}
	case "Edm.Double", "Edm.Single":
		if _, ok := v.(float64); !ok {
			return fmt.Errorf("expected number, got %T", v)
		}
	case "Edm.Guid":
		s, ok := v.(string)
		if !ok || !guidRe.MatchString(s) {
			return fmt.Errorf("expected GUID, got %#v", v)
		}
	case "Edm.DateTime":
		s, ok := v.(string)
		if !ok {
			return fmt.Errorf("expected date string, got %T", v)
		}
		if _, err := time.Parse(time.RFC3339, s); err != nil {
			return fmt.Errorf("expected ISO date, got %q", s)
		}
	}
	return nil
}
