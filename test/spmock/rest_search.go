package spmock

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

/*
Search REST API: Search/PostQuery (SearchRequest payload) and Search/query (URL parameters).

The index is built on the fly from the mock content: the site, webs, visible
lists, list items, folders and documents. KQL support covers free text terms,
`*`, property restrictions (prop:value, prop=value, prop<>value, prefix `*`),
AND/OR/NOT and `-term` exclusions.
*/

const defaultSearchSourceID = "8413cd39-2156-4e00-b54d-11efd9abdb89"

// searchDoc is an indexed object with managed property values
type searchDoc struct {
	text  string // full text of document content
	props map[string]string
	types map[string]string // managed property Edm types, defaults to Edm.String
	rank  float64
}

func (d *searchDoc) get(name string) (string, bool) {
	if v, ok := d.props[name]; ok {
		return v, true
	}
	for k, v := range d.props {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return "", false
}

func searchDate(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.0000000Z") }

func (m *model) searchDocID(key string) string {
	ids, ok := m.ext["searchDocIds"].(map[string]int)
	if !ok {
		ids = map[string]int{}
		m.ext["searchDocIds"] = ids
	}
	id, ok := ids[key]
	if !ok {
		id = 17592186044416 + len(ids)*7 + 1 // realistic magnitude of SPO DocIds
		ids[key] = id
	}
	return strconv.Itoa(id)
}

func listContentClass(l *list) string {
	switch l.baseTemplate {
	case 101:
		return "DocumentLibrary"
	case 119:
		return "WebPageLibrary"
	case 104:
		return "Announcements"
	case 106:
		return "Events"
	case 107:
		return "Tasks"
	}
	return "GenericList"
}

func userTitle(m *model, id int) string {
	if u := m.userByID(id); u != nil {
		return u.title
	}
	return "System Account"
}

// searchIndex collects searchable documents of the site collection
func (c *ctx) searchIndex() []*searchDoc {
	host := "https://" + c.site.Host
	m := c.m
	var docs []*searchDoc
	add := func(key string, p map[string]string, types map[string]string) *searchDoc {
		p["DocId"] = m.searchDocID(key)
		p["WorkId"] = p["DocId"]
		p["SiteId"] = m.id
		p["SiteName"] = c.site.URL()
		p["SPSiteUrl"] = c.site.URL()
		p["OriginalPath"] = p["Path"]
		p["UrlZone"] = "0"
		p["Culture"] = "en-US"
		p["PartitionId"] = TenantID
		p["IsExternalContent"] = "false"
		p["GeoLocationSource"] = "EUR"
		p["RenderTemplateId"] = "~sitecollection/_catalogs/masterpage/Display Templates/Search/Item_Default.js"
		p["ResultTypeId"] = "0"
		p["piSearchResultId"] = strings.ReplaceAll(newGUID(), "-", "")
		t := map[string]string{
			"DocId": "Edm.Int64", "WorkId": "Edm.Int64", "Size": "Edm.Int64", "Rank": "Edm.Double",
			"Write": "Edm.DateTime", "LastModifiedTime": "Edm.DateTime", "Created": "Edm.DateTime",
			"IsDocument": "Edm.Boolean", "IsContainer": "Edm.Boolean", "IsExternalContent": "Edm.Boolean",
			"UrlZone": "Edm.Int32", "ResultTypeId": "Edm.Int32", "PartitionId": "Edm.Guid",
			"ViewsLifeTime": "Edm.Int64", "ViewsRecent": "Edm.Int64",
		}
		for k, v := range types {
			t[k] = v
		}
		d := &searchDoc{props: p, types: t}
		docs = append(docs, d)
		return d
	}

	webs := make([]*web, 0, len(m.webs))
	for _, w := range m.webs {
		webs = append(webs, w)
	}
	sort.Slice(webs, func(i, j int) bool { return webs[i].serverRelativeURL < webs[j].serverRelativeURL })

	for _, w := range webs {
		webURL := host + w.serverRelativeURL
		base := func() map[string]string {
			return map[string]string{"WebId": w.id, "SPWebUrl": webURL, "WebTemplate": w.webTemplate}
		}
		if w.parent == nil {
			p := base()
			p["Title"], p["Path"], p["contentclass"] = w.title, webURL, "STS_Site"
			p["Description"], p["SiteDescription"] = w.description, w.description
			p["Write"], p["LastModifiedTime"], p["Created"] = searchDate(w.created), searchDate(w.created), searchDate(m.created)
			p["Author"], p["IsDocument"], p["IsContainer"], p["Size"] = "System Account", "false", "true", "0"
			p["ViewsLifeTime"], p["ViewsRecent"] = "0", "0"
			add("site:"+m.id, p, nil)
		}
		p := base()
		p["Title"], p["Path"], p["contentclass"] = w.title, webURL, "STS_Web"
		p["Description"], p["SiteDescription"] = w.description, w.description
		p["Write"], p["LastModifiedTime"], p["Created"] = searchDate(w.created), searchDate(w.created), searchDate(w.created)
		p["Author"], p["IsDocument"], p["IsContainer"], p["Size"] = "System Account", "false", "true", "0"
		p["UniqueId"] = "{" + w.id + "}"
		p["ParentLink"] = webURL
		add("web:"+w.id, p, nil)

		for _, l := range w.lists {
			if l.hidden {
				continue
			}
			class := listContentClass(l)
			listURL := host + l.serverRelativeURL()
			viewURL := listURL + "/AllItems.aspx"
			if l.isLibrary() {
				viewURL = listURL + "/Forms/AllItems.aspx"
			}
			p := base()
			p["Title"], p["Path"], p["contentclass"] = l.title, viewURL, "STS_List_"+class
			p["Description"] = l.description
			p["ListId"], p["ListUrl"] = l.id, listURL
			p["Write"], p["LastModifiedTime"], p["Created"] = searchDate(l.modified), searchDate(l.modified), searchDate(l.created)
			p["Author"], p["IsDocument"], p["IsContainer"], p["Size"] = "System Account", "false", "true", "0"
			p["UniqueId"] = "{" + l.id + "}"
			p["ParentLink"] = webURL
			add("list:"+l.id, p, nil)

			for _, it := range l.items {
				p := base()
				title, _ := it.values["Title"].(string)
				path := listURL + "/DispForm.aspx?ID=" + strconv.Itoa(it.id)
				class := "STS_ListItem_" + class
				isDoc, isContainer, size, ext := "false", "false", "0", ""
				switch {
				case it.file != nil:
					path = host + it.file.serverRelativeURL()
					isDoc, size = "true", strconv.Itoa(len(it.file.content))
					ext = strings.TrimPrefix(strings.ToLower(fileExtension(it.file.name)), ".")
					if title == "" {
						title = strings.TrimSuffix(it.file.name, fileExtension(it.file.name))
					}
				case it.folder != nil:
					path = host + it.folder.serverRelativeURL()
					isContainer = "true"
					if title == "" {
						title = it.folder.name
					}
				}
				p["Title"], p["Path"], p["contentclass"] = title, path, class
				p["ListId"], p["ListItemID"], p["ListUrl"] = l.id, strconv.Itoa(it.id), listURL
				p["UniqueId"] = "{" + it.guid + "}"
				p["ContentTypeId"] = it.contentTypeID
				p["Write"], p["LastModifiedTime"], p["Created"] = searchDate(it.modified), searchDate(it.modified), searchDate(it.created)
				p["Author"], p["EditorOWSUSER"] = userTitle(m, it.authorID), userTitle(m, it.editorID)
				p["IsDocument"], p["IsContainer"], p["Size"] = isDoc, isContainer, size
				p["FileExtension"], p["FileType"], p["SecondaryFileExtension"] = ext, ext, ext
				p["FileName"] = lastPathPart(path)
				p["ParentLink"] = viewURL
				p["ViewsLifeTime"], p["ViewsRecent"] = "0", "0"
				if it.file != nil && ext != "" {
					p["ServerRedirectedURL"] = webURL + "/_layouts/15/Doc.aspx?sourcedoc=%7B" + strings.ToUpper(it.file.id) + "%7D&file=" + it.file.name + "&action=default&mobileredirect=true"
				}
				d := add("item:"+it.guid, p, nil)
				if it.file != nil && isTextContent(it.file.content) {
					d.text = string(it.file.content[:min(len(it.file.content), 64*1024)])
				}
			}
		}
	}
	return docs
}

/* KQL */

type kqlTerm struct {
	negate bool
	prop   string // empty for free text
	op     string // ":", "=", "<>", ">", "<", ">=", "<="
	value  string
	all    bool // "*"
}

func tokenizeKQL(q string) []string {
	var toks []string
	var cur strings.Builder
	inQuote := false
	for _, r := range q {
		switch {
		case r == '"':
			inQuote = !inQuote
			cur.WriteRune(r)
		case !inQuote && (r == ' ' || r == '\t' || r == '\n' || r == '(' || r == ')'):
			if cur.Len() > 0 {
				toks = append(toks, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		toks = append(toks, cur.String())
	}
	return toks
}

// parseKQL returns OR groups of ANDed terms
func parseKQL(q string) [][]kqlTerm {
	var groups [][]kqlTerm
	var group []kqlTerm
	negateNext := false
	for _, tok := range tokenizeKQL(q) {
		switch strings.ToUpper(tok) {
		case "OR":
			groups = append(groups, group)
			group = nil
			continue
		case "AND":
			continue
		case "NOT":
			negateNext = true
			continue
		}
		t := kqlTerm{negate: negateNext}
		negateNext = false
		if strings.HasPrefix(tok, "-") && len(tok) > 1 {
			t.negate, tok = true, tok[1:]
		} else if strings.HasPrefix(tok, "+") && len(tok) > 1 {
			tok = tok[1:]
		}
		for _, op := range []string{"<>", ">=", "<=", ":", "=", ">", "<"} {
			if i := strings.Index(tok, op); i > 0 && !strings.Contains(tok[:i], `"`) {
				t.prop, t.op, tok = tok[:i], op, tok[i+len(op):]
				break
			}
		}
		t.value = strings.Trim(tok, `"`)
		t.all = t.prop == "" && t.value == "*"
		group = append(group, t)
	}
	return append(groups, group)
}

func matchText(text, value string) bool {
	text, value = strings.ToLower(text), strings.ToLower(value)
	if prefix, ok := strings.CutSuffix(value, "*"); ok {
		for _, word := range strings.FieldsFunc(text, func(r rune) bool {
			return r == ' ' || r == '/' || r == '.' || r == '-' || r == '_' || r == '?' || r == '='
		}) {
			if strings.HasPrefix(word, prefix) {
				return true
			}
		}
		return strings.HasPrefix(text, prefix)
	}
	return strings.Contains(text, value)
}

func (t kqlTerm) match(d *searchDoc) bool {
	res := false
	switch {
	case t.all:
		res = true
	case t.prop == "":
		for _, name := range []string{"Title", "Path", "Description", "FileName", "Author"} {
			if v, ok := d.get(name); ok && matchText(v, t.value) {
				res = true
				break
			}
		}
		res = res || (d.text != "" && matchText(d.text, t.value))
	default:
		v, ok := d.get(t.prop)
		if ok {
			switch t.op {
			case ":":
				if strings.EqualFold(t.prop, "Path") || strings.HasSuffix(strings.ToLower(t.prop), "url") {
					res = strings.HasPrefix(strings.ToLower(v), strings.ToLower(strings.TrimSuffix(t.value, "*")))
				} else {
					res = strings.EqualFold(v, t.value) || matchText(v, t.value)
				}
			case "=":
				res = strings.EqualFold(v, t.value)
			case "<>":
				res = !strings.EqualFold(v, t.value)
			default:
				cmp := compareSearchValues(v, t.value)
				switch t.op {
				case ">":
					res = cmp > 0
				case "<":
					res = cmp < 0
				case ">=":
					res = cmp >= 0
				case "<=":
					res = cmp <= 0
				}
			}
		}
	}
	return res != t.negate
}

func compareSearchValues(a, b string) int {
	if fa, err := strconv.ParseFloat(a, 64); err == nil {
		if fb, err := strconv.ParseFloat(b, 64); err == nil {
			switch {
			case fa < fb:
				return -1
			case fa > fb:
				return 1
			}
			return 0
		}
	}
	return strings.Compare(strings.ToLower(a), strings.ToLower(b))
}

func matchKQL(groups [][]kqlTerm, d *searchDoc) bool {
	for _, g := range groups {
		if len(g) == 0 {
			continue
		}
		ok := true
		for _, t := range g {
			if !t.match(d) {
				ok = false
				break
			}
		}
		if ok {
			return true
		}
	}
	return false
}

// refinementFilterMatch supports `Prop:equals("v")`, `Prop:"v"` and `Prop:"ǂǂ<hex>"` filters
func refinementFilterMatch(filter string, d *searchDoc) bool {
	i := strings.Index(filter, ":")
	if i <= 0 {
		return true
	}
	prop, val := filter[:i], filter[i+1:]
	if inner, ok := strings.CutPrefix(val, "equals("); ok {
		val = strings.TrimSuffix(inner, ")")
	}
	val = strings.Trim(val, `"`)
	if h, ok := strings.CutPrefix(val, "ǂǂ"); ok {
		if b, err := hex.DecodeString(h); err == nil {
			val = string(b)
		}
	}
	v, _ := d.get(prop)
	return strings.EqualFold(v, val)
}

/* Request handling */

type searchRequest struct {
	queryText     string
	queryTemplate string
	startRow      int
	rowLimit      int
	selectProps   []string
	sortList      [][2]string // property, direction ("0" ascending, "1" descending)
	refiners      []string
	refFilters    []string
	sourceID      string
	trimDupes     bool
}

var defaultSearchProperties = []string{
	"Rank", "DocId", "WorkId", "Title", "Author", "Size", "Path", "Description", "Write",
	"LastModifiedTime", "CollapsingStatus", "HitHighlightedSummary", "HitHighlightedProperties",
	"contentclass", "PictureThumbnailURL", "ServerRedirectedURL", "ServerRedirectedEmbedURL",
	"ServerRedirectedPreviewURL", "FileExtension", "ContentTypeId", "ParentLink", "ViewsLifeTime",
	"ViewsRecent", "SectionNames", "SectionIndexes", "SiteLogo", "SiteDescription", "importance",
	"SiteName", "IsDocument", "FileType", "IsContainer", "WebTemplate", "SecondaryFileExtension",
	"docaclmeta", "OriginalPath", "EditorOWSUSER", "DisplayAuthor", "ResultTypeIdList",
	"PartitionId", "UrlZone", "AAMEnabledManagedProperties", "ResultTypeId", "RenderTemplateId",
}

var alwaysSearchProperties = []string{"PartitionId", "UrlZone", "Culture", "ResultTypeId", "RenderTemplateId", "piSearchResultId"}

func (c *ctx) executeSearch(req *searchRequest, method string) (any, error) {
	started := time.Now()
	query := req.queryText
	if req.queryTemplate != "" {
		query = strings.NewReplacer("{searchTerms}", req.queryText, "{searchterms}", req.queryText, "{SearchTerms}", req.queryText).Replace(req.queryTemplate)
	}
	if strings.TrimSpace(query) == "" {
		return nil, &spError{status: 500, code: "-1, Microsoft.Office.Server.Search.Query.InvalidQueryException",
			msg: "Your query is malformed. Please rephrase your query."}
	}
	if req.sourceID != "" && !strings.EqualFold(strings.Trim(req.sourceID, "{}"), defaultSearchSourceID) {
		if !isGUID(strings.Trim(req.sourceID, "{}")) {
			return nil, errBadRequest("The SourceId parameter is not a valid GUID.")
		}
	}
	if req.rowLimit <= 0 {
		req.rowLimit = 10
	}
	if req.rowLimit > 500 {
		req.rowLimit = 500
	}

	groups := parseKQL(query)
	var matched []*searchDoc
	for _, d := range c.searchIndex() {
		if !matchKQL(groups, d) {
			continue
		}
		ok := true
		for _, f := range req.refFilters {
			ok = ok && refinementFilterMatch(f, d)
		}
		if !ok {
			continue
		}
		// Relevance: title hits rank higher
		d.rank = 10
		for _, g := range groups {
			for _, t := range g {
				if t.prop == "" && !t.all && !t.negate && matchText(d.props["Title"], t.value) {
					d.rank += 6.5
				}
			}
		}
		matched = append(matched, d)
	}
	for i, d := range matched {
		d.rank -= float64(i) * 0.0001 // stable decreasing ranks
	}
	sort.SliceStable(matched, func(i, j int) bool {
		for _, s := range req.sortList {
			if strings.EqualFold(s[0], "Rank") {
				if matched[i].rank == matched[j].rank {
					continue
				}
				if s[1] == "0" {
					return matched[i].rank < matched[j].rank
				}
				return matched[i].rank > matched[j].rank
			}
			a, _ := matched[i].get(s[0])
			b, _ := matched[j].get(s[0])
			cmp := compareSearchValues(a, b)
			if cmp == 0 {
				continue
			}
			if s[1] == "1" {
				return cmp > 0
			}
			return cmp < 0
		}
		return matched[i].rank > matched[j].rank
	})

	total := len(matched)
	page := matched
	if req.startRow >= len(page) {
		page = nil
	} else {
		page = page[req.startRow:]
	}
	if len(page) > req.rowLimit {
		page = page[:req.rowLimit]
	}

	selectProps := defaultSearchProperties
	if len(req.selectProps) > 0 {
		selectProps = append(append([]string{"Rank", "DocId"}, req.selectProps...), alwaysSearchProperties...)
	}
	rows := make([]any, 0, len(page))
	for _, d := range page {
		cells := make([]any, 0, len(selectProps))
		seen := map[string]bool{}
		for _, name := range selectProps {
			if seen[strings.ToLower(name)] {
				continue
			}
			seen[strings.ToLower(name)] = true
			if strings.EqualFold(name, "Rank") {
				cells = append(cells, kv("Rank", strconv.FormatFloat(d.rank, 'f', -1, 64), "Edm.Double"))
				continue
			}
			v, ok := d.get(name)
			if !ok || v == "" {
				cells = append(cells, kv(name, "\x00", "Null"))
				continue
			}
			typ := d.types[name]
			if typ == "" {
				typ = "Edm.String"
			}
			cells = append(cells, kv(name, v, typ))
		}
		rows = append(rows, complexValue{typ: "SP.SimpleDataRow", props: map[string]any{"Cells": cells}})
	}

	queryID := newGUID()
	elapsed := int(time.Since(started).Milliseconds()) + 12
	relevant := complexValue{typ: "Microsoft.Office.Server.Search.REST.RelevantResults", props: map[string]any{
		"GroupTemplateId": nil,
		"ItemTemplateId":  nil,
		"Properties": kvList(
			[3]string{"GenerationId", "9223372036854775806", "Edm.Int64"},
			[3]string{"indexSystem", "", "Edm.String"},
			[3]string{"ExecutionTimeMs", strconv.Itoa(elapsed), "Edm.Int32"},
			[3]string{"QueryModification", query + " -ContentClass=urn:content-class:SPSPeople", "Edm.String"},
			[3]string{"RenderTemplateId", "~sitecollection/_catalogs/masterpage/Display Templates/Search/Group_Default.js", "Edm.String"},
			[3]string{"StartRecord", strconv.Itoa(req.startRow), "Edm.Int32"},
			[3]string{"IsLastBlockInSubstrate", "true", "Edm.Boolean"},
			[3]string{"IsFirstBlockInSubstrate", "true", "Edm.Boolean"},
			[3]string{"IsFirstPinnedResultBlock", "false", "Edm.Boolean"},
			[3]string{"IsLastPinnedResultBlock", "false", "Edm.Boolean"},
			[3]string{"IsFirstRankedResultBlock", "true", "Edm.Boolean"},
			[3]string{"IsLastRankedResultBlock", "true", "Edm.Boolean"},
		),
		"ResultTitle":                  nil,
		"ResultTitleUrl":               nil,
		"RowCount":                     len(rows),
		"Table":                        complexValue{typ: "SP.SimpleDataTable", props: map[string]any{"Rows": rows}},
		"TotalRows":                    total,
		"TotalRowsIncludingDuplicates": total,
	}}
	var refinement any
	if len(req.refiners) > 0 {
		refiners := make([]any, 0, len(req.refiners))
		for _, name := range req.refiners {
			counts := map[string]int{}
			for _, d := range matched {
				if v, ok := d.get(name); ok && v != "" {
					counts[v]++
				}
			}
			keys := make([]string, 0, len(counts))
			for k := range counts {
				keys = append(keys, k)
			}
			sort.Slice(keys, func(i, j int) bool {
				if counts[keys[i]] != counts[keys[j]] {
					return counts[keys[i]] > counts[keys[j]]
				}
				return keys[i] < keys[j]
			})
			entries := make([]any, 0, len(keys))
			for _, k := range keys {
				entries = append(entries, complexValue{typ: "Microsoft.Office.Server.Search.REST.RefinerEntry", props: map[string]any{
					"RefinementCount": strconv.Itoa(counts[k]),
					"RefinementName":  k,
					"RefinementToken": `"ǂǂ` + hex.EncodeToString([]byte(k)) + `"`,
					"RefinementValue": k,
				}})
			}
			refiners = append(refiners, complexValue{typ: "Microsoft.Office.Server.Search.REST.Refiner", props: map[string]any{
				"Entries": entries, "Name": name,
			}})
		}
		refinement = complexValue{typ: "Microsoft.Office.Server.Search.REST.RefinementResults", props: map[string]any{
			"GroupTemplateId": nil, "ItemTemplateId": nil, "Properties": []any{}, "Refiners": refiners,
			"ResultTitle": nil, "ResultTitleUrl": nil,
		}}
	}

	result := complexValue{typ: "Microsoft.Office.Server.Search.REST.SearchResult", props: map[string]any{
		"ElapsedTime": elapsed,
		"PrimaryQueryResult": complexValue{typ: "Microsoft.Office.Server.Search.REST.QueryResult", props: map[string]any{
			"CustomResults":      []any{},
			"QueryId":            queryID,
			"QueryRuleId":        "00000000-0000-0000-0000-000000000000",
			"RefinementResults":  refinement,
			"RelevantResults":    relevant,
			"SpecialTermResults": nil,
		}},
		"Properties": kvList(
			[3]string{"RowLimit", strconv.Itoa(req.rowLimit), "Edm.Int32"},
			[3]string{"SourceId", defaultSearchSourceID, "Edm.Guid"},
			[3]string{"CorrelationId", newGUID(), "Edm.Guid"},
			[3]string{"WasGroupRestricted", "false", "Edm.Boolean"},
			[3]string{"IsPartial", "false", "Edm.Boolean"},
			[3]string{"InnerQueryErrors", "\x00", "Null"},
			[3]string{"Constellation", "a9g6E", "Edm.String"},
			[3]string{"SerializedQuery", fmt.Sprintf(`<Query Culture="en-US" EnableStemming="True" EnablePhonetic="False" EnableNicknames="False" IgnoreAllNoiseQuery="True" SummaryLength="180" MaxSnippetLength="180" DesiredSnippetLength="90" KeywordInclusion="0" QueryText="%s" QueryTemplate="" TrimDuplicates="%t" Site="%s" Web="%s" KeywordType="True" HiddenConstraints="" />`, query, req.trimDupes, c.m.id, c.web.id), "Edm.String"},
		),
		"SecondaryQueryResults": []any{},
		"SpellingSuggestion":    "",
		"TriggeredRules":        []any{},
	}}
	return &value{name: method, typ: "Microsoft.Office.Server.Search.REST.SearchResult", v: result}, nil
}

func isGUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if r != '-' {
				return false
			}
			continue
		}
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

func init() {
	onProp("root", "search", func(c *ctx, _ rootNode, _ segment) (any, error) {
		return &restObj{k: "search", typ: "Microsoft.Office.Server.Search.REST.SearchService", u: c.apiURI("search"), p: map[string]any{}}, nil
	})

	onMethod("search", "postquery", func(c *ctx, _ *restObj, _ segment) (any, error) {
		r, ok := bodyParam(c.jsonBody(), "request")
		if !ok {
			return nil, errBadRequest("The parameter request does not exist in method PostQuery.")
		}
		req := &searchRequest{
			queryText:     strParam(r, "Querytext"),
			queryTemplate: strParam(r, "QueryTemplate"),
			sourceID:      strParam(r, "SourceId"),
			trimDupes:     true,
		}
		if _, v, ok := lookupProp(r, "TrimDuplicates"); ok {
			req.trimDupes, _ = v.(bool)
		}
		req.startRow, _ = intParam(r, "StartRow")
		req.rowLimit, _ = intParam(r, "RowLimit")
		_, sel, _ := lookupProp(r, "SelectProperties")
		req.selectProps = stringList(sel)
		_, rf, _ := lookupProp(r, "RefinementFilters")
		req.refFilters = stringList(rf)
		if refiners := strParam(r, "Refiners"); refiners != "" {
			req.refiners = strings.Split(refiners, ",")
		}
		_, sl, _ := lookupProp(r, "SortList")
		for _, s := range objectList(sl) {
			req.sortList = append(req.sortList, [2]string{strParam(s, "Property"), strParam(s, "Direction")})
		}
		return c.executeSearch(req, "postquery")
	})

	onMethod("search", "query", func(c *ctx, _ *restObj, _ segment) (any, error) {
		param := func(name string) string {
			for k, v := range c.query {
				if strings.EqualFold(k, name) && len(v) > 0 {
					return strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(v[0], "'"), "'"), "''", "'")
				}
			}
			return ""
		}
		req := &searchRequest{
			queryText:     param("querytext"),
			queryTemplate: param("querytemplate"),
			sourceID:      param("sourceid"),
			trimDupes:     !strings.EqualFold(param("trimduplicates"), "false"),
		}
		req.startRow, _ = strconv.Atoi(param("startrow"))
		req.rowLimit, _ = strconv.Atoi(param("rowlimit"))
		if v := param("selectproperties"); v != "" {
			req.selectProps = strings.Split(v, ",")
		}
		if v := param("refiners"); v != "" {
			req.refiners = strings.Split(v, ",")
		}
		if v := param("refinementfilters"); v != "" {
			req.refFilters = []string{v}
		}
		if v := param("sortlist"); v != "" {
			for part := range strings.SplitSeq(v, ",") {
				prop, dir, _ := strings.Cut(part, ":")
				d := "0"
				if strings.EqualFold(dir, "descending") {
					d = "1"
				}
				req.sortList = append(req.sortList, [2]string{prop, d})
			}
		}
		return c.executeSearch(req, "query")
	})
}

// isTextContent reports whether file content is plain text (indexed for full text search)
func isTextContent(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	return utf8.Valid(b[:min(len(b), 64*1024)]) && !bytes.ContainsRune(b[:min(len(b), 1024)], 0)
}
