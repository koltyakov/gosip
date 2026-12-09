package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/koltyakov/gosip"
)

/* Fake SharePoint server for requests shape assertions */

type fakeAuth struct{ siteURL string }

func (a *fakeAuth) GetAuth() (string, int64, error)                  { return "", 0, nil }
func (a *fakeAuth) SetAuth(_ *http.Request, _ *gosip.SPClient) error { return nil }
func (a *fakeAuth) ParseConfig(_ []byte) error                       { return nil }
func (a *fakeAuth) ReadConfig(_ string) error                        { return nil }
func (a *fakeAuth) GetSiteURL() string                               { return a.siteURL }
func (a *fakeAuth) GetStrategy() string                              { return "fake" }

type fakeReq struct {
	Method     string
	Path       string
	RequestURI string
	Header     http.Header
	Body       []byte
}

type fakeSP struct {
	mu   sync.Mutex
	reqs []fakeReq
}

func (f *fakeSP) requests() []fakeReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]fakeReq{}, f.reqs...)
}

// newFakeSP starts a fake SharePoint server, the handler returns false for unhandled requests (404)
func newFakeSP(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, body []byte) bool) (*fakeSP, *gosip.SPClient) {
	t.Helper()
	f := &fakeSP{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		// Digest requests are served by default unless a test opts in with X-Fake header
		if strings.HasSuffix(strings.ToLower(r.URL.Path), "/_api/contextinfo") {
			if r.Header.Get("X-Fake") != "" && handler != nil && handler(w, r, body) {
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"d":{"GetContextWebInformation":{"FormDigestValue":"0x1,01 Jan 2030","FormDigestTimeoutSeconds":1800,"WebFullUrl":"http://fake","SupportedSchemaVersions":{"results":["14.0.0.0"]}}}}`))
			return
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, fakeReq{Method: r.Method, Path: r.URL.Path, RequestURI: r.RequestURI, Header: r.Header.Clone(), Body: body})
		f.mu.Unlock()
		if handler != nil && handler(w, r, body) {
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"-1, System.IO.FileNotFoundException","message":{"lang":"en-US","value":"Not found"}}}`))
	}))
	t.Cleanup(srv.Close)
	client := &gosip.SPClient{AuthCnfg: &fakeAuth{siteURL: srv.URL + "/sites/site"}}
	return f, client
}

func okJSON(w http.ResponseWriter, payload string) bool {
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(payload))
	return true
}

/* Pure helpers */

func TestRegressionEndpointParts(t *testing.T) {
	cases := []struct {
		endpoint string
		part     string
		prior    string
	}{
		// Site URL containing a part-like segment
		{"https://contoso.sharepoint.com/sites/itemsdb/_api/Web/Lists('id')/Items(1)", "/Items", "https://contoso.sharepoint.com/sites/itemsdb/_api/Web/Lists('id')"},
		{"https://contoso.sharepoint.com/sites/items/_api/Web/Lists('id')/Items", "/items", "https://contoso.sharepoint.com/sites/items/_api/Web/Lists('id')"},
		{"https://contoso.sharepoint.com/sites/webteam/_api/Web/Lists", "/_api", "https://contoso.sharepoint.com/sites/webteam"},
		// Part-like value inside of an OData literal
		{"https://contoso.sharepoint.com/sites/s/_api/Web/Lists/GetByTitle('My /Items list')/Items(2)", "/Items", "https://contoso.sharepoint.com/sites/s/_api/Web/Lists/GetByTitle('My /Items list')"},
		{"https://contoso.sharepoint.com/sites/s/_api/Web/Lists/GetByTitle('It''s /Items')/Items", "/Items", "https://contoso.sharepoint.com/sites/s/_api/Web/Lists/GetByTitle('It''s /Items')"},
		{"/_api/Web/GetByTitle%28%27İ%27%27s /Items/%27%29/Items%281%29", "/Items", "/_api/Web/GetByTitle%28%27İ%27%27s /Items/%27%29"},
		{"/_api/Web/GetFolderByServerRelativePath(decodedUrl='a/Properties/b')", "/Properties", "/_api/Web/GetFolderByServerRelativePath(decodedUrl='a/Properties/b')"},
		{"/_api/Web?$filter='/Items/foo'", "/Items", "/_api/Web?$filter='/Items/foo'"},
		{"/_api/Web#fragment/Items(1)", "/Items", "/_api/Web#fragment/Items(1)"},
		{"https://items/a", "/Items", "https://items/a"},
		{"https://h/sites/O'Brien/_api/Web", "/_api", "https://h/sites/O'Brien"},
		{"/GetByTitle%28%27a/_api/b%27%29", "/_api", "/GetByTitle%28%27a/_api/b%27%29"},
		{"/_api/'a/Items/b'", "/Items", "/_api/'a/Items/b'"},
		// Non-ASCII content which changes byte length when lowered
		{"https://contoso.sharepoint.com/sites/s/_api/Web/Lists/GetByTitle('İİİ Ünits')/Items(3)", "/Items", "https://contoso.sharepoint.com/sites/s/_api/Web/Lists/GetByTitle('İİİ Ünits')"},
		{"https://contoso.sharepoint.com/sites/İstanbul/_api/Web", "/_api", "https://contoso.sharepoint.com/sites/İstanbul"},
		// Not found
		{"https://contoso.sharepoint.com/sites/s/_api/Web/Lists('id')/IDK", "/Items", "https://contoso.sharepoint.com/sites/s/_api/Web/Lists('id')/IDK"},
		{"https://contoso.sharepoint.com/sites/s", "/_api", "https://contoso.sharepoint.com/sites/s"},
	}
	for _, c := range cases {
		if got := getPriorEndpoint(c.endpoint, c.part); got != c.prior {
			t.Errorf("getPriorEndpoint(%q, %q) = %q, expected %q", c.endpoint, c.part, got, c.prior)
		}
	}

	webteam := "https://contoso.sharepoint.com/sites/webteam/_api/Web/GetFolderByServerRelativeUrl('/sites/webteam/Web/Docs')/Properties"
	if got := getIncludeEndpoint(webteam, "/Web"); got != "https://contoso.sharepoint.com/sites/webteam/_api/Web" {
		t.Errorf("getIncludeEndpoint: unexpected %q", got)
	}
	nonASCII := "https://contoso.sharepoint.com/sites/s/_api/Web/Lists/GetByTitle('ǅǅǅ')/Items"
	if got := getIncludeEndpoint(nonASCII, "/Items"); got != nonASCII {
		t.Errorf("getIncludeEndpoint: unexpected %q", got)
	}
}

func TestRegressionEscapeHelpers(t *testing.T) {
	t.Run("odataPathStr", func(t *testing.T) {
		cases := map[string]string{
			"Normal List":        "Normal List",
			"O'Brien":            "O''Brien",
			"O''Brien":           "O''Brien", // pre-escaped is kept
			"a#b?c":              "a%23b%3Fc",
			"100%":               "100%25",
			"50% off":            "50%25 off",
			"Shared%20Documents": "Shared%20Documents", // pre-encoded is kept
			"ünïcödé":            "ünïcödé",
		}
		for in, expected := range cases {
			if got := odataPathStr(in); got != expected {
				t.Errorf("odataPathStr(%q) = %q, expected %q", in, got, expected)
			}
		}
	})

	t.Run("odataPathStrEscaped", func(t *testing.T) {
		if got := odataPathStrEscaped("i:0#.f|membership|o'brien@contoso.com"); got != "i%3A0%23.f%7Cmembership%7Co%27%27brien%40contoso.com" {
			t.Errorf("unexpected %q", got)
		}
		if got := odataPathStrEscaped("John Doe+1"); got != "John%20Doe%2B1" {
			t.Errorf("unexpected %q", got)
		}
	})

	t.Run("csomStr", func(t *testing.T) {
		if got := csomStr("Plain value 123"); got != "Plain value 123" {
			t.Errorf("unexpected %q", got)
		}
		if got := csomStr("a&b<c>d\"e'f{{.ID}}\n\t\r"); got != "a&amp;b&lt;c&gt;d&quot;e&apos;f&#123;&#123;.ID&#125;&#125;&#10;&#9;&#13;" {
			t.Errorf("unexpected %q", got)
		}
		valid := "&amp;&lt;&gt;&quot;&apos;&#09;&#x1F642;"
		if got := csomStr(valid + " &copy; &#xD800; &#0; &#x; <"); got != valid+" &amp;copy; &amp;#xD800; &amp;#0; &amp;#x; &lt;" {
			t.Errorf("unexpected XML references: %q", got)
		}
	})

	t.Run("trimSuffixFold", func(t *testing.T) {
		if got := trimSuffixFold("https://x/_api/Web/Lists('a')/Items(1)/ParentList/Items", "/items"); got != "https://x/_api/Web/Lists('a')/Items(1)/ParentList" {
			t.Errorf("unexpected %q", got)
		}
		if got := trimSuffixFold("https://x/_api/Web/Lists/GetByTitle('Posts')", "/Items"); got != "https://x/_api/Web/Lists/GetByTitle('Posts')" {
			t.Errorf("unexpected %q", got)
		}
	})
}

func TestRegressionODataMods(t *testing.T) {
	t.Run("AddSkipOnNil", func(t *testing.T) {
		var mods *ODataMods
		res := mods.AddSkip("token")
		if res == nil || res.Get()["$skiptoken"] != "token" {
			t.Error("AddSkip on nil modifiers should return new modifiers")
		}
	})

	t.Run("toURLNilModifiers", func(t *testing.T) {
		if got := toURL("https://x/_api/Web", nil); got != "https://x/_api/Web" {
			t.Errorf("unexpected %q", got)
		}
	})

	t.Run("toURLUnparsable", func(t *testing.T) {
		mods := NewODataMods().AddSelect("Title")
		got := toURL("https://x/_api/Web/Lists/GetByTitle('a%zz')", mods)
		if !strings.Contains(got, "$select=Title") && !strings.Contains(got, "%24select=Title") {
			t.Errorf("modifiers are dropped: %q", got)
		}
	})
}

func TestRegressionResponseShapes(t *testing.T) {
	t.Run("SearchResultsEmpty", func(t *testing.T) {
		for _, payload := range []string{`null`, `{}`, `{"PrimaryQueryResult":{}}`, `{"PrimaryQueryResult":{"RelevantResults":{}}}`, `not json`} {
			resp := SearchResp(payload)
			if res := resp.Results(); len(res) != 0 {
				t.Errorf("unexpected results for %s", payload)
			}
		}
	})

	t.Run("PropsWithNull", func(t *testing.T) {
		resp := PropsResp(`{"a":null,"b":"x","c":1}`)
		data := resp.Data()
		if len(data) != 1 || data["b"] != "x" {
			t.Errorf("unexpected props %v", data)
		}
	})

	t.Run("GetPropsDoesNotModifyArgs", func(t *testing.T) {
		_, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			return okJSON(w, `{"d":{"vti_x005f_prop":"1"}}`)
		})
		props := NewProperties(client, client.AuthCnfg.GetSiteURL()+"/_api/Web/AllProperties", nil, "web")
		input := []string{"vti_prop"}
		if _, err := props.GetProps(input); err != nil {
			t.Fatal(err)
		}
		if input[0] != "vti_prop" {
			t.Errorf("caller's slice is modified: %v", input)
		}
	})
}

/* Requests shape */

func TestRegressionRequests(t *testing.T) {
	t.Run("GetByCAMLEndpoint", func(t *testing.T) {
		f, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			return okJSON(w, `{"d":{"results":[]}}`)
		})
		for _, suffix := range []string{"/Items", "/Items/"} {
			items := NewItems(client, client.AuthCnfg.GetSiteURL()+"/_api/Web/Lists/GetByTitle('A')/Items(1)/ParentList"+suffix, nil)
			if _, err := items.GetByCAML("<View />"); err != nil {
				t.Fatal(err)
			}
		}
		for _, req := range f.requests() {
			if !strings.HasSuffix(req.Path, "/Items(1)/ParentList/GetItems") {
				t.Errorf("unexpected request: %s", req.Path)
			}
		}
	})

	t.Run("ODataLiterals", func(t *testing.T) {
		f, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			return okJSON(w, `{"d":{}}`)
		})
		web := NewWeb(client, client.AuthCnfg.GetSiteURL()+"/_api/Web", nil)
		if _, err := web.Lists().GetByTitle("O'Brien #1?").Get(); err != nil {
			t.Fatal(err)
		}
		if _, err := web.Lists().GetByTitle("Plain List").Get(); err != nil {
			t.Fatal(err)
		}
		if _, err := web.SiteUsers().GetByLoginName("i:0#.f|membership|o'brien john").Get(); err != nil {
			t.Fatal(err)
		}
		reqs := f.requests()
		if len(reqs) != 3 {
			t.Fatalf("unexpected requests count %d", len(reqs))
		}
		if !strings.HasSuffix(reqs[0].Path, "/_api/Web/Lists/GetByTitle('O''Brien #1?')") || strings.Contains(reqs[0].RequestURI, "?") {
			t.Errorf("unexpected request URI: %s", reqs[0].RequestURI)
		}
		if !strings.HasSuffix(reqs[1].Path, "/_api/Web/Lists/GetByTitle('Plain List')") {
			t.Errorf("unexpected request URI: %s", reqs[1].RequestURI)
		}
		if !strings.HasSuffix(reqs[2].Path, "/SiteUsers('i:0#.f|membership|o''brien john')") {
			t.Errorf("unexpected request path: %s", reqs[2].Path)
		}
	})

	t.Run("UnPublish", func(t *testing.T) {
		f, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			return okJSON(w, `{"d":{}}`)
		})
		file := NewFile(client, client.AuthCnfg.GetSiteURL()+"/_api/Web/GetFileByServerRelativeUrl('/sites/site/a.txt')", nil)
		if _, err := file.UnPublish("it's done"); err != nil {
			t.Fatal(err)
		}
		reqs := f.requests()
		if len(reqs) != 1 || !strings.HasSuffix(reqs[0].Path, "/UnPublish(comment='it''s done')") {
			t.Errorf("unexpected request: %+v", reqs)
		}
	})

	t.Run("IfMatchIsKept", func(t *testing.T) {
		f, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			return okJSON(w, `{"d":{}}`)
		})
		conf := &RequestConfig{Headers: map[string]string{"If-Match": `"2"`}}
		item := NewItem(client, client.AuthCnfg.GetSiteURL()+"/_api/Web/Lists/GetByTitle('A')/Items(1)", conf)
		if _, err := item.Update([]byte(`{"__metadata":{"type":"SP.Data.AListItem"},"Title":"x"}`)); err != nil {
			t.Fatal(err)
		}
		if err := item.Delete(); err != nil {
			t.Fatal(err)
		}
		reqs := f.requests()
		if len(reqs) != 2 {
			t.Fatalf("unexpected requests count %d", len(reqs))
		}
		for _, r := range reqs {
			if v := r.Header.Values("If-Match"); len(v) != 1 || v[0] != `"2"` {
				t.Errorf("unexpected If-Match: %v", v)
			}
			if v := r.Header.Values("X-Http-Method"); len(v) != 1 {
				t.Errorf("unexpected X-HTTP-Method: %v", v)
			}
		}
	})

	t.Run("JSONBodies", func(t *testing.T) {
		f, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			return okJSON(w, `{"d":{"Id":1}}`)
		})
		web := NewWeb(client, client.AuthCnfg.GetSiteURL()+"/_api/Web", nil)
		if _, err := web.EnsureUser(`DOMAIN\user "quoted"`); err != nil {
			t.Fatal(err)
		}
		if err := web.Features().Add(`id"x`, true); err != nil {
			t.Fatal(err)
		}
		if err := web.Features().Remove(`id\x`, false); err != nil {
			t.Fatal(err)
		}
		reqs := f.requests()
		if len(reqs) != 3 {
			t.Fatalf("unexpected requests count %d", len(reqs))
		}
		var ensure map[string]string
		if err := json.Unmarshal(reqs[0].Body, &ensure); err != nil || ensure["logonName"] != `DOMAIN\user "quoted"` {
			t.Errorf("unexpected EnsureUser body: %s", reqs[0].Body)
		}
		var feat map[string]any
		if err := json.Unmarshal(reqs[1].Body, &feat); err != nil || feat["featureId"] != `id"x` || feat["force"] != true {
			t.Errorf("unexpected Features.Add body: %s", reqs[1].Body)
		}
		if err := json.Unmarshal(reqs[2].Body, &feat); err != nil || feat["featureId"] != `id\x` {
			t.Errorf("unexpected Features.Remove body: %s", reqs[2].Body)
		}
	})

	t.Run("LegacyJSONBodies", func(t *testing.T) {
		f, client := newFakeSP(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
			return okJSON(w, `{"d":{"Id":1}}`)
		})
		web := NewSP(client).Web()
		if _, err := web.EnsureUser(`DOMAIN\\user<&>`); err != nil {
			t.Fatal(err)
		}
		if err := web.Features().Add(`id\u0031`, false); err != nil {
			t.Fatal(err)
		}
		if err := web.Features().Remove(`id\"x`, true); err != nil {
			t.Fatal(err)
		}
		reqs := f.requests()
		want := []string{`{"logonName": "DOMAIN\\user<&>"}`, `{"featdefScope":0,"featureId":"id\u0031","force":false}`, `{"featureId":"id\"x","force":true}`}
		if len(reqs) != len(want) {
			t.Fatalf("got %d requests", len(reqs))
		}
		for i, req := range reqs {
			if string(req.Body) != want[i] {
				t.Errorf("body = %s, want %s", req.Body, want[i])
			}
		}
	})

	t.Run("ProcessQueryHeaders", func(t *testing.T) {
		f, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			return okJSON(w, `[{"SchemaVersion":"15.0.0.0","ErrorInfo":null}]`)
		})
		httpClient := NewHTTPClient(client)
		conf := patchConfigHeaders(HeadersPresets.Verbose, map[string]string{"X-Custom": "1"})
		if _, err := httpClient.ProcessQuery(client.AuthCnfg.GetSiteURL()+"/sub/_api/Web", bytes.NewBufferString("<Request />"), conf); err != nil {
			t.Fatal(err)
		}
		reqs := f.requests()
		if len(reqs) != 1 {
			t.Fatalf("unexpected requests count %d", len(reqs))
		}
		r := reqs[0]
		if r.Path != "/sites/site/sub/_vti_bin/client.svc/ProcessQuery" {
			t.Errorf("unexpected path %s", r.Path)
		}
		if r.Header.Get("X-Custom") != "1" {
			t.Error("custom header is not applied")
		}
		if r.Header.Get("Content-Type") != `text/xml;charset="UTF-8"` || r.Header.Get("Accept") != "*/*" {
			t.Errorf("CSOM headers are overridden: %v", r.Header)
		}
	})

	t.Run("ProcessQueryEmptyResponse", func(t *testing.T) {
		_, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			return okJSON(w, `[]`)
		})
		httpClient := NewHTTPClient(client)
		if _, err := httpClient.ProcessQuery(client.AuthCnfg.GetSiteURL(), bytes.NewBufferString("<Request />"), nil); err == nil {
			t.Error("error expected")
		}
		taxonomy := NewTaxonomy(client, client.AuthCnfg.GetSiteURL(), nil)
		if _, err := taxonomy.Stores().Default().Get(); err == nil {
			t.Error("error expected")
		}
	})

	t.Run("ProcessQueryNullHeader", func(t *testing.T) {
		_, client := newFakeSP(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
			return okJSON(w, `[null]`)
		})
		body, err := NewHTTPClient(client).ProcessQuery(client.AuthCnfg.GetSiteURL(), strings.NewReader("<Request />"), nil)
		if err == nil || string(body) != "[null]" {
			t.Errorf("expected [null] and a response error, got %s, %v", body, err)
		}
	})

	t.Run("ContentTypeCreateErrors", func(t *testing.T) {
		csomErr := `[{"SchemaVersion":"15.0.0.0","ErrorInfo":{"ErrorMessage":"boom","ErrorCode":-1,"ErrorTypeName":"X"}}]`
		_, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			return okJSON(w, csomErr)
		})
		cts := NewContentTypes(client, client.AuthCnfg.GetSiteURL()+"/_api/Web/ContentTypes", nil)
		if _, err := cts.Create(&ContentTypeCreationInfo{Name: "x", ParentContentTypeID: "0x01"}); err == nil || !strings.Contains(err.Error(), "boom") {
			t.Errorf("expected CSOM error, got %v", err)
		}

		_, client = newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			return okJSON(w, `[{"SchemaVersion":"15.0.0.0","ErrorInfo":null},4,{"IsNull":false}]`)
		})
		cts = NewContentTypes(client, client.AuthCnfg.GetSiteURL()+"/_api/Web/ContentTypes", nil)
		if _, err := cts.Create(&ContentTypeCreationInfo{Name: "x", ParentContentTypeID: "0x01"}); err == nil {
			t.Error("expected an error for unexpected response")
		}
		fls := NewFieldLinks(client, client.AuthCnfg.GetSiteURL()+"/_api/Web/ContentTypes('0x01')/FieldLinks", nil)
		fls.contentTypeID = "0x01"
		if _, err := fls.Add("Title"); err == nil {
			t.Error("expected an error for unexpected response")
		}
	})

	t.Run("CSOMTargetsAuthSite", func(t *testing.T) {
		f, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			if r.Method == http.MethodGet {
				if strings.HasSuffix(r.URL.Path, "/Items(1)") {
					return okJSON(w, `{"d":{"Id":1}}`)
				}
				return okJSON(w, `{"d":{"StringId":"0x01","Id":"id","UniqueId":"id"}}`)
			}
			return okJSON(w, `[{"ErrorInfo":null},4,{"_ObjectIdentity_":"x:contenttype:0x0100AB","field":"x:fl:123"}]`)
		})
		root := NewSite(client, client.AuthCnfg.GetSiteURL()+"/sub/_api/Site", nil).RootWeb()
		cts := root.ContentTypes()
		if _, err := cts.Create(&ContentTypeCreationInfo{Name: `A & B <{{.ID}}>`, Group: "G", ParentContentTypeID: "0x01"}); err != nil {
			t.Fatal(err)
		}
		reqs := f.requests()
		if len(reqs) != 1 || reqs[0].Path != "/sites/site/_vti_bin/client.svc/ProcessQuery" {
			t.Fatalf("unexpected request: %+v", reqs)
		}
		if !strings.Contains(string(reqs[0].Body), `<Property Name="Name" Type="String">A &amp; B &lt;&#123;&#123;.ID&#125;&#125;&gt;</Property>`) {
			t.Errorf("value is not escaped: %s", reqs[0].Body)
		}
		links := cts.GetByID("0x01").FieldLinks()
		if _, err := links.Add("Title"); err != nil {
			t.Fatal(err)
		}
		records := root.Lists().GetByTitle("Records").Items().GetByID(1).Records()
		if err := records.Declare(); err != nil {
			t.Fatal(err)
		}
		if err := records.Undeclare(); err != nil {
			t.Fatal(err)
		}
		for _, props := range []*Properties{root.AllProps(), root.RootFolder().Props(), root.GetFile("a.txt").Props()} {
			if err := props.Set("key", "value"); err != nil {
				t.Fatal(err)
			}
		}
		writes := 0
		for _, req := range f.requests() {
			if req.Method == http.MethodPost {
				writes++
				if req.Path != "/sites/site/_vti_bin/client.svc/ProcessQuery" {
					t.Errorf("CSOM write sent to %s", req.Path)
				}
			}
		}
		if writes != 7 {
			t.Errorf("got %d CSOM writes, want 7", writes)
		}
	})

	t.Run("EntityTypeFailureIsNotCached", func(t *testing.T) {
		var mu sync.Mutex
		fail := true
		_, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			if r.Method == http.MethodGet {
				mu.Lock()
				defer mu.Unlock()
				if fail {
					return false // 404
				}
				return okJSON(w, `{"d":{"ListItemEntityTypeFullName":"SP.Data.TestListItem"}}`)
			}
			return okJSON(w, `{"d":{"Id":1}}`)
		})
		listEndpoint := client.AuthCnfg.GetSiteURL() + "/_api/Web/Lists/GetByTitle('EntityTypeCache')"
		items := NewItems(client, listEndpoint+"/Items", nil)
		if _, err := items.Add([]byte(`{"Title":"x"}`)); err == nil {
			t.Error("entity type lookup error is not propagated")
		}
		if _, found := storage.Get(strings.ToLower(listEndpoint + "@entitytype")); found {
			t.Error("failed lookup is cached")
		}
		mu.Lock()
		fail = false
		mu.Unlock()
		if _, err := items.Add([]byte(`{"Title":"x"}`)); err != nil {
			t.Error(err)
		}
		if v, found := storage.Get(strings.ToLower(listEndpoint + "@entitytype")); !found || v != "SP.Data.TestListItem" {
			t.Errorf("successful lookup is not cached: %v", v)
		}
		storage.Delete(strings.ToLower(listEndpoint + "@entitytype"))
	})

	t.Run("MetadataReadHeaders", func(t *testing.T) {
		f, client := newFakeSP(t, func(w http.ResponseWriter, _ *http.Request, _ []byte) bool {
			return okJSON(w, `{"d":{"__metadata":{"uri":"http://example.test/_api/Web/Lists('id')/Items(1)"}}}`)
		})
		headers := map[string]string{
			"range": "bytes=0-5", "If-Range": `"v1"`, "IF-MODIFIED-SINCE": "date",
			"if-unmodified-since": "date", "If-Match": `"v2"`, "if-none-match": "*",
			"X-Http-Method": "MERGE", "accept": "application/xml", "X-Custom": "keep",
		}
		file := NewSP(client).Web().GetFile("a.txt").Conf(&RequestConfig{Headers: headers})
		if _, err := file.GetItem(); err != nil {
			t.Fatal(err)
		}
		reqs := f.requests()
		if len(reqs) != 1 {
			t.Fatalf("got %d metadata requests", len(reqs))
		}
		for _, key := range []string{"Range", "If-Range", "If-Modified-Since", "If-Unmodified-Since", "If-Match", "If-None-Match", "X-Http-Method"} {
			if reqs[0].Header.Get(key) != "" {
				t.Errorf("metadata request inherited %s", key)
			}
		}
		if reqs[0].Header.Get("Accept") != HeadersPresets.Verbose.Headers["Accept"] || reqs[0].Header.Get("X-Custom") != "keep" {
			t.Errorf("metadata headers: %v", reqs[0].Header)
		}
		if headers["range"] != "bytes=0-5" || headers["accept"] != "application/xml" {
			t.Errorf("mutated caller headers: %v", headers)
		}
	})

	t.Run("HeaderOverrideIsCaseInsensitive", func(t *testing.T) {
		base := &RequestConfig{Headers: map[string]string{"AcCePt": "application/xml"}}
		conf := patchConfigHeaders(base, map[string]string{"accept": "application/json"})
		if len(conf.Headers) != 1 || conf.Headers["Accept"] != "application/json" || base.Headers["AcCePt"] != "application/xml" {
			t.Errorf("base=%v, merged=%v", base.Headers, conf.Headers)
		}
	})

	t.Run("EnsureFolderEncoding", func(t *testing.T) {
		const parent = "/sites/site/_api/Web/GetFolderByServerRelativePath(decodedUrl='/sites/site/Shared Documents')"
		for _, input := range []string{"Shared Documents/O'Brien #1?", "/sites/site/Shared%20Documents/O%27Brien%20%231%3F"} {
			f, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
				switch r.URL.Path {
				case parent, parent + "/Folders/Add('O''Brien #1?')":
					return okJSON(w, `{"d":{}}`)
				}
				return false
			})
			if _, err := NewSP(client).Web().EnsureFolderByPath(input); err != nil {
				t.Fatalf("ensure %q: %v", input, err)
			}
			reqs := f.requests()
			if len(reqs) != 3 || reqs[0].Path != strings.TrimSuffix(parent, "')")+"/O''Brien #1?')" {
				t.Fatalf("unexpected lookup for %q: %+v", input, reqs)
			}
			for _, req := range reqs {
				if strings.Contains(req.RequestURI, "%25") || strings.Contains(req.RequestURI, "?") {
					t.Errorf("unexpected wire URI: %s", req.RequestURI)
				}
			}
		}
	})

	t.Run("ContextInfoNometadata", func(t *testing.T) {
		_, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			if strings.HasSuffix(strings.ToLower(r.URL.Path), "/_api/contextinfo") {
				if got := r.Header.Get("Accept"); got != HeadersPresets.Verbose.Headers["Accept"] {
					t.Errorf("ContextInfo Accept = %q", got)
				}
				// Non-verbose shape, as a server ignoring forced Accept would respond
				return okJSON(w, `{"FormDigestValue":"0x2","FormDigestTimeoutSeconds":1800,"WebFullUrl":"http://fake/sites/site","SupportedSchemaVersions":["14.0.0.0","15.0.0.0"]}`)
			}
			return false
		})
		for _, conf := range []*RequestConfig{
			HeadersPresets.Nometadata,
			HeadersPresets.Minimalmetadata,
			patchConfigHeaders(HeadersPresets.Nometadata, map[string]string{"X-Fake": "1"}),
			{Headers: map[string]string{"accept": "application/xml", "X-Fake": "1"}},
		} {
			info, err := NewWeb(client, client.AuthCnfg.GetSiteURL()+"/_api/Web", conf).ContextInfo()
			if err != nil {
				t.Fatal(err)
			}
			if info == nil || info.FormDigestValue == "" || len(info.SupportedSchemaVersions) == 0 {
				t.Errorf("context info is not populated: %+v", info)
			}
		}
	})
}

/* Chunked upload */

type failingReader struct {
	data []byte
	err  error
}

func (r *failingReader) Read(p []byte) (int, error) {
	n := copy(p, r.data)
	r.data = r.data[n:]
	if len(r.data) == 0 {
		return n, r.err
	}
	return n, nil
}

func TestRegressionAddChunked(t *testing.T) {
	newServer := func(t *testing.T) (*fakeSP, *Files) {
		f, client := newFakeSP(t, func(w http.ResponseWriter, r *http.Request, _ []byte) bool {
			p := r.URL.Path
			switch {
			case strings.Contains(p, "/Add("):
				return okJSON(w, `{"d":{"ServerRelativeUrl":"/sites/site/sub/Docs/a.txt"}}`)
			case strings.Contains(p, "/StartUpload("), strings.Contains(p, "/ContinueUpload("):
				return okJSON(w, `{"d":{"StartUpload":"5","ContinueUpload":"10"}}`)
			case strings.Contains(p, "/CancelUpload("), strings.Contains(p, "/FinishUpload("):
				return okJSON(w, `{"d":{}}`)
			}
			return false
		})
		files := NewFiles(client, client.AuthCnfg.GetSiteURL()+"/sub/_api/Web/GetFolderByServerRelativeUrl('/sites/site/sub/Docs')/Files", nil)
		return f, files
	}

	t.Run("ReadError", func(t *testing.T) {
		f, files := newServer(t)
		readErr := errors.New("disk failure")
		stream := &failingReader{data: []byte("0123456789"), err: readErr}
		_, err := files.AddChunked("a.txt", stream, &AddChunkedOptions{ChunkSize: 5})
		if !errors.Is(err, readErr) {
			t.Fatalf("read error is not returned: %v", err)
		}
		canceled := false
		for _, r := range f.requests() {
			if strings.Contains(r.Path, "/FinishUpload(") {
				t.Error("truncated upload is finished")
			}
			if strings.Contains(r.Path, "/CancelUpload(") {
				canceled = true
				// The file is resolved in the files collection's web
				if !strings.HasPrefix(r.Path, "/sites/site/sub/_api/") {
					t.Errorf("file is resolved in a wrong web: %s", r.Path)
				}
			}
		}
		if !canceled {
			t.Error("upload session is not canceled")
		}
	})

	t.Run("EmptyStream", func(t *testing.T) {
		for _, proceed := range []bool{false, true} {
			f, files := newServer(t)
			calls := 0
			options := &AddChunkedOptions{Overwrite: true, Progress: func(data *FileUploadProgressData) bool {
				calls++
				if data.Stage != "finishing" || data.FileOffset != 0 || len(f.requests()) != 0 {
					t.Errorf("unexpected finishing callback: %+v", data)
				}
				return proceed
			}}
			_, err := files.AddChunked("a.txt", strings.NewReader(""), options)
			reqs := f.requests()
			if calls != 1 || options.ChunkSize != 0 {
				t.Errorf("%d callbacks, chunk size %d", calls, options.ChunkSize)
			}
			if !proceed {
				if err == nil || !strings.Contains(err.Error(), "canceled") || len(reqs) != 0 {
					t.Errorf("empty upload cancellation: %v, requests %+v", err, reqs)
				}
			} else if err != nil || len(reqs) != 1 || !strings.Contains(reqs[0].Path, "/Add(") || len(reqs[0].Body) != 0 {
				t.Errorf("empty upload: %v, requests %+v", err, reqs)
			}
		}
	})

	t.Run("TruncatedHTTPBody", func(t *testing.T) {
		for _, input := range []string{"ab", "abcdef"} {
			f, files := newServer(t)
			resp, err := http.ReadResponse(bufio.NewReader(strings.NewReader("HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\n"+input)), nil)
			if err != nil {
				t.Fatal(err)
			}
			_, err = files.AddChunked("a.txt", resp.Body, &AddChunkedOptions{ChunkSize: 4})
			_ = resp.Body.Close()
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("truncated %q: %v", input, err)
			}
			reqs := f.requests()
			if len(input) < 4 {
				if len(reqs) != 0 {
					t.Errorf("unexpected write: %+v", reqs)
				}
			} else if len(reqs) != 3 || !strings.Contains(reqs[2].Path, "/CancelUpload(") {
				t.Errorf("unexpected upload requests: %+v", reqs)
			}
		}
	})

	t.Run("FinalBytesWithError", func(t *testing.T) {
		for _, input := range []string{"ab", "abcd", "abcdef", "abcdefgh"} {
			f, files := newServer(t)
			stream := &failingReader{data: []byte(input), err: fmt.Errorf("end: %w", io.EOF)}
			if _, err := files.AddChunked("a.txt", stream, &AddChunkedOptions{ChunkSize: 4}); err != nil {
				t.Fatal(err)
			}
			var uploaded strings.Builder
			for _, req := range f.requests() {
				uploaded.Write(req.Body)
			}
			if uploaded.String() != input {
				t.Errorf("uploaded %q, want %q", uploaded.String(), input)
			}
		}
		f, files := newServer(t)
		stream := &failingReader{data: []byte("abcd"), err: fmt.Errorf("truncated: %w", io.ErrUnexpectedEOF)}
		if _, err := files.AddChunked("a.txt", stream, &AddChunkedOptions{ChunkSize: 4}); !errors.Is(err, io.ErrUnexpectedEOF) || len(f.requests()) != 0 {
			t.Errorf("full chunk plus truncation: %v, requests %+v", err, f.requests())
		}
	})

	t.Run("OptionsNotModified", func(t *testing.T) {
		_, files := newServer(t)
		options := &AddChunkedOptions{}
		if _, err := files.AddChunked("a.txt", strings.NewReader("abc"), options); err != nil {
			t.Fatal(err)
		}
		if options.ChunkSize != 0 || options.Progress != nil {
			t.Error("caller's options are modified")
		}
	})
}
