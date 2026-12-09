package spmock

import (
	"regexp"
	"strings"
	"time"
)

/*
Managed metadata (SP.Taxonomy) emulation for CSOM

The term store is stateful and lives in the model extension state. It is
seeded with the default SharePoint Online groups (People, Search
Dictionaries, System, the site collection group) and term sets.
*/

const (
	csomTaxonomySessionTypeID = "{981cbc68-9edc-4f8d-872f-71146fcbb84f}"
	taxIdentityPrefix         = "fec14c62-7c3b-481b-851b-c80d7802b224"
	taxOperationException     = "Microsoft.SharePoint.Taxonomy.TermStoreOperationException"
)

type taxSession struct{ store *termStore }

type termStore struct {
	m               *model
	id              string
	name            string
	defaultLanguage int
	workingLanguage int
	groups          []*termGroup
}

type termGroup struct {
	store          *termStore
	id             string
	name           string
	description    string
	created        time.Time
	modified       time.Time
	isSystem       bool
	siteCollection bool
	sets           []*termSet
}

type termSet struct {
	group           *termGroup
	id              string
	name            string
	description     string
	contact         string
	owner           string
	open            bool
	customSortOrder string
	created         time.Time
	modified        time.Time
	customProps     map[string]string
	terms           []*term
}

type term struct {
	set             *termSet
	parent          *term
	id              string
	name            string
	description     string
	owner           string
	deprecated      bool
	available       bool
	customSortOrder string
	created         time.Time
	modified        time.Time
	customProps     map[string]string
	localProps      map[string]string
	terms           []*term
}

/* Bootstrap */

// taxonomy returns the site collection default term store (created on demand)
func (m *model) taxonomy() *termStore {
	if ts, ok := m.ext["taxonomy"].(*termStore); ok {
		return ts
	}
	ts := &termStore{m: m, id: newGUID(), defaultLanguage: 1033, workingLanguage: 1033}
	ts.name = "Taxonomy_" + strings.ReplaceAll(newGUID(), "-", "")[:22] + "=="
	owner := "i:0#.w|nt service\\spsearch"

	seed := func(g *termGroup, setName string, terms ...string) *termSet {
		s := g.addSet(setName, newGUID(), owner)
		for _, t := range terms {
			s.addTerm(nil, t, newGUID(), owner)
		}
		return s
	}

	people := ts.addGroup("People", newGUID())
	people.description = "Default group for term sets related to people"
	seed(people, "Department", "Human Resources", "Finance", "Information Technology", "Marketing", "Sales")
	seed(people, "Job Title", "Manager", "Engineer", "Analyst")
	seed(people, "Location", "Seattle", "London", "Tokyo")

	dict := ts.addGroup("Search Dictionaries", newGUID())
	seed(dict, "Company Exclusions")
	seed(dict, "Company Inclusions")
	seed(dict, "Query Spelling Exclusions")
	seed(dict, "Query Spelling Inclusions")

	system := ts.addGroup("System", newGUID())
	system.isSystem = true
	system.description = "These term sets are used by the system itself."
	seed(system, "Hashtags")
	seed(system, "Keywords").open = true
	seed(system, "Orphaned Terms")

	scg := ts.addGroup("Site Collection - "+strings.ReplaceAll(strings.TrimPrefix(m.site.URL(), "https://"), "/", "-"), newGUID())
	scg.siteCollection = true

	m.ext["taxonomy"] = ts
	return ts
}

func (ts *termStore) addGroup(name, id string) *termGroup {
	now := time.Now().UTC()
	g := &termGroup{store: ts, id: strings.ToLower(id), name: name, created: now, modified: now}
	ts.groups = append(ts.groups, g)
	return g
}

func (g *termGroup) addSet(name, id, owner string) *termSet {
	now := time.Now().UTC()
	s := &termSet{group: g, id: strings.ToLower(id), name: name, owner: owner, created: now, modified: now, customProps: map[string]string{}}
	g.sets = append(g.sets, s)
	g.modified = now
	return s
}

func (s *termSet) addTerm(parent *term, name, id, owner string) *term {
	now := time.Now().UTC()
	t := &term{set: s, parent: parent, id: strings.ToLower(id), name: name, owner: owner, available: true, created: now, modified: now,
		customProps: map[string]string{}, localProps: map[string]string{}}
	if parent != nil {
		parent.terms = append(parent.terms, t)
		parent.modified = now
	} else {
		s.terms = append(s.terms, t)
	}
	s.modified = now
	return t
}

/* Lookups */

var guidPattern = regexp.MustCompile(`^[{(]?[0-9a-fA-F]{8}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{4}-?[0-9a-fA-F]{12}[})]?$`)

// parseGUIDArg validates a Guid parameter as .NET Guid parser does
func parseGUIDArg(s string) (string, error) {
	s = strings.TrimSpace(s)
	if !guidPattern.MatchString(s) {
		return "", csomFormatGUID()
	}
	h := strings.ToLower(strings.NewReplacer("{", "", "}", "", "(", "", ")", "", "-", "").Replace(s))
	if len(h) != 32 {
		return "", csomFormatGUID()
	}
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

func taxError(msg string) *csomError {
	return &csomError{typeName: taxOperationException, msg: msg, code: -2146233088}
}

func (ts *termStore) group(id string) *termGroup {
	for _, g := range ts.groups {
		if g.id == id {
			return g
		}
	}
	return nil
}

func (ts *termStore) allSets() []*termSet {
	var res []*termSet
	for _, g := range ts.groups {
		res = append(res, g.sets...)
	}
	return res
}

func (ts *termStore) termSet(id string) *termSet {
	for _, s := range ts.allSets() {
		if s.id == id {
			return s
		}
	}
	return nil
}

func (ts *termStore) term(id string) *term {
	for _, s := range ts.allSets() {
		if t := s.term(id); t != nil {
			return t
		}
	}
	return nil
}

// idInUse checks whether any taxonomy object uses an ID
func (ts *termStore) idInUse(id string) bool {
	return ts.id == id || ts.group(id) != nil || ts.termSet(id) != nil || ts.term(id) != nil
}

func (s *termSet) allTerms() []*term {
	var res []*term
	var walk func(ts []*term)
	walk = func(ts []*term) {
		for _, t := range ts {
			res = append(res, t)
			walk(t.terms)
		}
	}
	walk(s.terms)
	return res
}

func (s *termSet) term(id string) *term {
	for _, t := range s.allTerms() {
		if t.id == id {
			return t
		}
	}
	return nil
}

func (t *term) path() string {
	if t.parent == nil {
		return t.name
	}
	return t.parent.path() + ";" + t.name
}

func (t *term) isDescendantOf(other *term) bool {
	for p := t.parent; p != nil; p = p.parent {
		if p == other {
			return true
		}
	}
	return false
}

func (t *term) setTermSet(s *termSet) {
	t.set = s
	for _, c := range t.terms {
		c.setTermSet(s)
	}
}

// siblings returns the collection a term belongs to
func (t *term) siblings() *[]*term {
	if t.parent != nil {
		return &t.parent.terms
	}
	return &t.set.terms
}

func removeTerm(list *[]*term, t *term) {
	for i, x := range *list {
		if x == t {
			*list = append((*list)[:i:i], (*list)[i+1:]...)
			return
		}
	}
}

/* Labels */

var invalidLabelChars = regexp.MustCompile("[;\"<>|\t]")

// normalizeLabel validates and normalizes a term label like the term store does
func normalizeLabel(name string) (string, error) {
	name = strings.Join(strings.Fields(name), " ")
	if name == "" {
		return "", &csomError{typeName: "System.ArgumentNullException", msg: "Value cannot be null.\r\nParameter name: name", code: -2147467261}
	}
	if len(name) > 255 {
		return "", &csomError{typeName: "System.ArgumentException", msg: "The label exceeds the maximum length of 255 characters.", code: -2147024809}
	}
	if invalidLabelChars.MatchString(name) {
		return "", &csomError{typeName: "System.ArgumentException", msg: "The label contains invalid characters: ;\"<>|\\t", code: -2147024809}
	}
	return strings.ReplaceAll(name, "&", "＆"), nil
}

func labelExists(list []*term, name string, except *term) bool {
	for _, x := range list {
		if x != except && strings.EqualFold(x.name, name) {
			return true
		}
	}
	return false
}

/* Entities */

func taxColl(k, typ string, owner any, items []entity) *coll {
	return &coll{k: k, typ: typ, owner: owner, items: items}
}

func (s *taxSession) kind() string     { return "tax:session" }
func (s *taxSession) typeName() string { return "SP.Taxonomy.TaxonomySession" }
func (s *taxSession) uri(*ctx) string  { return "" }
func (s *taxSession) props(*ctx) map[string]any {
	return map[string]any{"OffLineTermStoreNames": []string{}}
}
func (s *taxSession) csomIdentity() string         { return taxIdentityPrefix + ":ss:" }
func (ts *termStore) kind() string                 { return "tax:store" }
func (ts *termStore) typeName() string             { return "SP.Taxonomy.TermStore" }
func (ts *termStore) uri(*ctx) string              { return "" }
func (ts *termStore) csomIdentity() string         { return taxIdentityPrefix + ":st:" + ts.id }
func (g *termGroup) kind() string                  { return "tax:group" }
func (g *termGroup) typeName() string              { return "SP.Taxonomy.TermGroup" }
func (g *termGroup) uri(*ctx) string               { return "" }
func (g *termGroup) csomIdentity() string          { return g.store.csomIdentity() + ":gr:" + g.id }
func (s *termSet) kind() string                    { return "tax:set" }
func (s *termSet) typeName() string                { return "SP.Taxonomy.TermSet" }
func (s *termSet) uri(*ctx) string                 { return "" }
func (s *termSet) csomIdentity() string            { return s.group.store.csomIdentity() + ":se:" + s.id }
func (t *term) kind() string                       { return "tax:term" }
func (t *term) typeName() string                   { return "SP.Taxonomy.Term" }
func (t *term) uri(*ctx) string                    { return "" }
func (t *term) csomIdentity() string               { return t.set.group.store.csomIdentity() + ":te:" + t.id }
func copyProps(m map[string]string) map[string]any { return stringMapToAny(m) }

func (ts *termStore) props(*ctx) map[string]any {
	return map[string]any{
		"ContentTypePublishingHub": "",
		"DefaultLanguage":          ts.defaultLanguage,
		"Id":                       csomGUID(ts.id),
		"IsOnline":                 true,
		"Languages":                []int{ts.defaultLanguage},
		"Name":                     ts.name,
		"WorkingLanguage":          ts.workingLanguage,
	}
}

func (g *termGroup) props(*ctx) map[string]any {
	return map[string]any{
		"CreatedDate":           g.created,
		"Description":           g.description,
		"Id":                    csomGUID(g.id),
		"IsSiteCollectionGroup": g.siteCollection,
		"IsSystemGroup":         g.isSystem,
		"LastModifiedDate":      g.modified,
		"Name":                  g.name,
	}
}

func (s *termSet) props(*ctx) map[string]any {
	var sortOrder any
	if s.customSortOrder != "" {
		sortOrder = s.customSortOrder
	}
	return map[string]any{
		"Contact":               s.contact,
		"CreatedDate":           s.created,
		"CustomProperties":      copyProps(s.customProps),
		"CustomSortOrder":       sortOrder,
		"Description":           s.description,
		"Id":                    csomGUID(s.id),
		"IsAvailableForTagging": true,
		"IsOpenForTermCreation": s.open,
		"LastModifiedDate":      s.modified,
		"Name":                  s.name,
		"Names":                 map[string]any{"1033": s.name},
		"Owner":                 s.owner,
		"Stakeholders":          []string{},
	}
}

func (t *term) props(*ctx) map[string]any {
	var sortOrder any
	if t.customSortOrder != "" {
		sortOrder = t.customSortOrder
	}
	return map[string]any{
		"CreatedDate":           t.created,
		"CustomProperties":      copyProps(t.customProps),
		"CustomSortOrder":       sortOrder,
		"Description":           t.description,
		"Id":                    csomGUID(t.id),
		"IsAvailableForTagging": t.available,
		"IsDeprecated":          t.deprecated,
		"IsKeyword":             false,
		"IsPinned":              false,
		"IsPinnedRoot":          false,
		"IsReused":              false,
		"IsRoot":                t.parent == nil,
		"IsSourceTerm":          true,
		"LastModifiedDate":      t.modified,
		"LocalCustomProperties": copyProps(t.localProps),
		"Name":                  t.name,
		"Owner":                 t.owner,
		"PathOfTerm":            t.path(),
		"TermsCount":            len(t.terms),
	}
}

func groupsEntities(gs []*termGroup) []entity {
	res := make([]entity, 0, len(gs))
	for _, g := range gs {
		res = append(res, g)
	}
	return res
}

func setsEntities(ss []*termSet) []entity {
	res := make([]entity, 0, len(ss))
	for _, s := range ss {
		res = append(res, s)
	}
	return res
}

func termsEntities(ts []*term) []entity {
	res := make([]entity, 0, len(ts))
	for _, t := range ts {
		res = append(res, t)
	}
	return res
}

/* CSOM members */

// guidArg parses a GUID method parameter
func guidArg(args csomArgs, i int) (string, error) { return parseGUIDArg(args.str(i)) }

// nilIfMissing converts typed nil pointers to untyped nil (null client objects)
func nilIfMissing[T any](v *T) any {
	if v == nil {
		return nil
	}
	return v
}

func init() {
	onCSOMStatic(csomTaxonomySessionTypeID, "GetTaxonomySession", func(cs *csomSession, _ csomArgs) (any, error) {
		return &taxSession{store: cs.c.m.taxonomy()}, nil
	})
	csomIdentityResolvers = append(csomIdentityResolvers, resolveTaxonomyIdentity)

	/* Session */
	onCSOM("tax:session", "TermStores", func(cs *csomSession, s *taxSession, _ csomArgs) (any, error) {
		return taxColl("tax:stores", "SP.Taxonomy.TermStore", s, []entity{s.store}), nil
	})
	onCSOM("tax:session", "GetDefaultSiteCollectionTermStore,GetDefaultKeywordsTermStore", func(cs *csomSession, s *taxSession, _ csomArgs) (any, error) {
		return s.store, nil
	})
	onCSOM("tax:session", "GetTerm", func(cs *csomSession, s *taxSession, args csomArgs) (any, error) {
		id, err := guidArg(args, 0)
		if err != nil {
			return nil, err
		}
		return nilIfMissing(s.store.term(id)), nil
	})
	onCSOM("tax:session", "UpdateCache", func(cs *csomSession, s *taxSession, _ csomArgs) (any, error) { return noContent{}, nil })
	onCSOM("coll:tax:stores", "GetById", func(cs *csomSession, cl *coll, args csomArgs) (any, error) {
		id, err := guidArg(args, 0)
		if err != nil {
			return nil, err
		}
		for _, e := range cl.items {
			if e.(*termStore).id == id {
				return e, nil
			}
		}
		return nil, nil
	})
	onCSOM("coll:tax:stores", "GetByName", func(cs *csomSession, cl *coll, args csomArgs) (any, error) {
		for _, e := range cl.items {
			if strings.EqualFold(e.(*termStore).name, args.str(0)) {
				return e, nil
			}
		}
		return nil, nil
	})

	/* Term store */
	onCSOM("tax:store", "Groups", func(cs *csomSession, ts *termStore, _ csomArgs) (any, error) {
		return taxColl("tax:groups", "SP.Taxonomy.TermGroup", ts, groupsEntities(ts.groups)), nil
	})
	onCSOM("tax:store", "SystemGroup", func(cs *csomSession, ts *termStore, _ csomArgs) (any, error) {
		for _, g := range ts.groups {
			if g.isSystem {
				return g, nil
			}
		}
		return nil, nil
	})
	for prop, name := range map[string]string{"KeywordsTermSet": "Keywords", "HashTagsTermSet": "Hashtags", "OrphanedTermsTermSet": "Orphaned Terms"} {
		onCSOM("tax:store", prop, func(cs *csomSession, ts *termStore, _ csomArgs) (any, error) {
			for _, g := range ts.groups {
				if !g.isSystem {
					continue
				}
				for _, s := range g.sets {
					if s.name == name {
						return s, nil
					}
				}
			}
			return nil, nil
		})
	}
	onCSOM("tax:store", "GetGroup", func(cs *csomSession, ts *termStore, args csomArgs) (any, error) {
		id, err := guidArg(args, 0)
		if err != nil {
			return nil, err
		}
		return nilIfMissing(ts.group(id)), nil
	})
	onCSOM("tax:store", "GetTermSet", func(cs *csomSession, ts *termStore, args csomArgs) (any, error) {
		id, err := guidArg(args, 0)
		if err != nil {
			return nil, err
		}
		return nilIfMissing(ts.termSet(id)), nil
	})
	onCSOM("tax:store", "GetTerm", func(cs *csomSession, ts *termStore, args csomArgs) (any, error) {
		id, err := guidArg(args, 0)
		if err != nil {
			return nil, err
		}
		return nilIfMissing(ts.term(id)), nil
	})
	onCSOM("tax:store", "GetTermSetsByName", func(cs *csomSession, ts *termStore, args csomArgs) (any, error) {
		name := args.str(0)
		var res []*termSet
		for _, s := range ts.allSets() {
			if strings.EqualFold(s.name, name) {
				res = append(res, s)
			}
		}
		return taxColl("tax:sets", "SP.Taxonomy.TermSet", ts, setsEntities(res)), nil
	})
	onCSOM("tax:store", "GetSiteCollectionGroup", func(cs *csomSession, ts *termStore, _ csomArgs) (any, error) {
		for _, g := range ts.groups {
			if g.siteCollection {
				return g, nil
			}
		}
		return nil, nil
	})
	onCSOM("tax:store", "CreateGroup", func(cs *csomSession, ts *termStore, args csomArgs) (any, error) {
		name := strings.TrimSpace(args.str(0))
		if name == "" {
			return nil, &csomError{typeName: "System.ArgumentNullException", msg: "Value cannot be null.\r\nParameter name: name", code: -2147467261}
		}
		id, err := guidArg(args, 1)
		if err != nil {
			return nil, err
		}
		for _, g := range ts.groups {
			if strings.EqualFold(g.name, name) {
				return nil, taxError("A group named \"" + name + "\" already exists.")
			}
		}
		if ts.idInUse(id) {
			return nil, taxError("The ID " + id + " is already in use.")
		}
		return ts.addGroup(name, id), nil
	})
	onCSOM("tax:store", "UpdateCache,CommitAll,RollbackAll,UpdateUsedTermsOnSite", func(cs *csomSession, ts *termStore, _ csomArgs) (any, error) {
		return noContent{}, nil
	})
	onCSOMSet("tax:store", "WorkingLanguage", func(cs *csomSession, ts *termStore, _ string, v any) error {
		if n, ok := toFloat(v); ok {
			ts.workingLanguage = int(n)
		}
		return nil
	})

	/* Groups */
	onCSOM("coll:tax:groups", "GetById", func(cs *csomSession, cl *coll, args csomArgs) (any, error) {
		id, err := guidArg(args, 0)
		if err != nil {
			return nil, err
		}
		for _, e := range cl.items {
			if e.(*termGroup).id == id {
				return e, nil
			}
		}
		return nil, nil
	})
	onCSOM("coll:tax:groups", "GetByName", func(cs *csomSession, cl *coll, args csomArgs) (any, error) {
		for _, e := range cl.items {
			if strings.EqualFold(e.(*termGroup).name, args.str(0)) {
				return e, nil
			}
		}
		return nil, nil
	})
	onCSOM("tax:group", "TermSets", func(cs *csomSession, g *termGroup, _ csomArgs) (any, error) {
		return taxColl("tax:sets", "SP.Taxonomy.TermSet", g, setsEntities(g.sets)), nil
	})
	onCSOM("tax:group", "TermStore", func(cs *csomSession, g *termGroup, _ csomArgs) (any, error) { return g.store, nil })
	onCSOM("tax:group", "GetTermSet", func(cs *csomSession, g *termGroup, args csomArgs) (any, error) {
		id, err := guidArg(args, 0)
		if err != nil {
			return nil, err
		}
		for _, s := range g.sets {
			if s.id == id {
				return s, nil
			}
		}
		return nil, nil
	})
	onCSOM("tax:group", "CreateTermSet", func(cs *csomSession, g *termGroup, args csomArgs) (any, error) {
		name, err := normalizeLabel(args.str(0))
		if err != nil {
			return nil, err
		}
		id, err := guidArg(args, 1)
		if err != nil {
			return nil, err
		}
		if g.isSystem {
			return nil, taxError("Term sets can't be created in the system group.")
		}
		for _, s := range g.sets {
			if strings.EqualFold(s.name, name) {
				return nil, taxError("A term set named \"" + name + "\" already exists in the group \"" + g.name + "\".")
			}
		}
		if g.store.idInUse(id) {
			return nil, taxError("The ID " + id + " is already in use.")
		}
		return g.addSet(name, id, cs.c.user.loginName), nil
	})
	onCSOM("tax:group", "DeleteObject", func(cs *csomSession, g *termGroup, _ csomArgs) (any, error) {
		if g.isSystem || g.siteCollection {
			return nil, taxError("The group \"" + g.name + "\" can't be deleted.")
		}
		if len(g.sets) > 0 {
			return nil, taxError("The group \"" + g.name + "\" can't be deleted because it contains term sets. Delete the term sets first.")
		}
		ts := g.store
		for i, x := range ts.groups {
			if x == g {
				ts.groups = append(ts.groups[:i:i], ts.groups[i+1:]...)
				break
			}
		}
		return noContent{}, nil
	})
	onCSOMSet("tax:group", "Name,Description", func(cs *csomSession, g *termGroup, name string, v any) error {
		s := anyToString(v)
		if strings.EqualFold(name, "Name") {
			if strings.TrimSpace(s) == "" {
				return taxError("The group name can't be empty.")
			}
			g.name = s
		} else {
			g.description = s
		}
		g.modified = time.Now().UTC()
		return nil
	})

	/* Term sets */
	onCSOM("coll:tax:sets", "GetById", func(cs *csomSession, cl *coll, args csomArgs) (any, error) {
		id, err := guidArg(args, 0)
		if err != nil {
			return nil, err
		}
		for _, e := range cl.items {
			if e.(*termSet).id == id {
				return e, nil
			}
		}
		return nil, nil
	})
	onCSOM("coll:tax:sets", "GetByName", func(cs *csomSession, cl *coll, args csomArgs) (any, error) {
		for _, e := range cl.items {
			if strings.EqualFold(e.(*termSet).name, args.str(0)) {
				return e, nil
			}
		}
		return nil, nil
	})
	onCSOM("tax:set", "Terms", func(cs *csomSession, s *termSet, _ csomArgs) (any, error) {
		return taxColl("tax:terms", "SP.Taxonomy.Term", s, termsEntities(s.terms)), nil
	})
	onCSOM("tax:set", "GetAllTerms", func(cs *csomSession, s *termSet, _ csomArgs) (any, error) {
		return taxColl("tax:terms", "SP.Taxonomy.Term", s, termsEntities(s.allTerms())), nil
	})
	onCSOM("tax:set", "Group", func(cs *csomSession, s *termSet, _ csomArgs) (any, error) { return s.group, nil })
	onCSOM("tax:set", "TermStore", func(cs *csomSession, s *termSet, _ csomArgs) (any, error) { return s.group.store, nil })
	onCSOM("tax:set", "GetTerm", func(cs *csomSession, s *termSet, args csomArgs) (any, error) {
		id, err := guidArg(args, 0)
		if err != nil {
			return nil, err
		}
		return nilIfMissing(s.term(id)), nil
	})
	onCSOM("tax:set", "DeleteObject", func(cs *csomSession, s *termSet, _ csomArgs) (any, error) {
		g := s.group
		for i, x := range g.sets {
			if x == s {
				g.sets = append(g.sets[:i:i], g.sets[i+1:]...)
				break
			}
		}
		g.modified = time.Now().UTC()
		return noContent{}, nil
	})
	onCSOMSet("tax:set", "Name,Description,Contact,Owner,IsOpenForTermCreation,CustomSortOrder", func(cs *csomSession, s *termSet, name string, v any) error {
		str := anyToString(v)
		switch strings.ToLower(name) {
		case "name":
			label, err := normalizeLabel(str)
			if err != nil {
				return err
			}
			s.name = label
		case "description":
			s.description = str
		case "contact":
			s.contact = str
		case "owner":
			s.owner = str
		case "isopenfortermcreation":
			s.open = strings.EqualFold(str, "true")
		case "customsortorder":
			s.customSortOrder = str
		}
		s.modified = time.Now().UTC()
		return nil
	})

	/* Terms */
	createTerm := func(cs *csomSession, s *termSet, parent *term, args csomArgs) (any, error) {
		name, err := normalizeLabel(args.str(0))
		if err != nil {
			return nil, err
		}
		id, err := guidArg(args, 2)
		if err != nil {
			return nil, err
		}
		siblings := s.terms
		if parent != nil {
			siblings = parent.terms
		}
		if labelExists(siblings, name, nil) {
			return nil, taxError("There is already a term with the same default label and parent term.")
		}
		if s.group.store.idInUse(id) {
			return nil, taxError("Failed to create the term, a term with the ID " + id + " already exists.")
		}
		return s.addTerm(parent, name, id, cs.c.user.loginName), nil
	}
	onCSOM("tax:set", "CreateTerm", func(cs *csomSession, s *termSet, args csomArgs) (any, error) {
		return createTerm(cs, s, nil, args)
	})
	onCSOM("tax:term", "CreateTerm", func(cs *csomSession, t *term, args csomArgs) (any, error) {
		return createTerm(cs, t.set, t, args)
	})
	onCSOM("coll:tax:terms", "GetById", func(cs *csomSession, cl *coll, args csomArgs) (any, error) {
		id, err := guidArg(args, 0)
		if err != nil {
			return nil, err
		}
		for _, e := range cl.items {
			if e.(*term).id == id {
				return e, nil
			}
		}
		return nil, nil
	})
	onCSOM("coll:tax:terms", "GetByName", func(cs *csomSession, cl *coll, args csomArgs) (any, error) {
		for _, e := range cl.items {
			if strings.EqualFold(e.(*term).name, args.str(0)) {
				return e, nil
			}
		}
		return nil, nil
	})
	onCSOM("tax:term", "Terms", func(cs *csomSession, t *term, _ csomArgs) (any, error) {
		return taxColl("tax:terms", "SP.Taxonomy.Term", t, termsEntities(t.terms)), nil
	})
	onCSOM("tax:term", "Parent", func(cs *csomSession, t *term, _ csomArgs) (any, error) { return nilIfMissing(t.parent), nil })
	onCSOM("tax:term", "TermSet,SourceTerm", func(cs *csomSession, t *term, args csomArgs) (any, error) { return t.set, nil })
	onCSOM("tax:term", "TermStore", func(cs *csomSession, t *term, _ csomArgs) (any, error) { return t.set.group.store, nil })
	onCSOM("tax:term", "DeleteObject", func(cs *csomSession, t *term, _ csomArgs) (any, error) {
		removeTerm(t.siblings(), t)
		t.set.modified = time.Now().UTC()
		return noContent{}, nil
	})
	onCSOM("tax:term", "Deprecate", func(cs *csomSession, t *term, args csomArgs) (any, error) {
		t.deprecated = args.boolean(0)
		t.available = !t.deprecated
		t.modified = time.Now().UTC()
		return noContent{}, nil
	})
	onCSOM("tax:term", "Move", func(cs *csomSession, t *term, args csomArgs) (any, error) {
		var targetSet *termSet
		var parent *term
		switch dst := args.get(0).(type) {
		case *termSet:
			targetSet = dst
		case *term:
			if dst == t || dst.isDescendantOf(t) {
				return nil, taxError("A term can't be moved to itself or to one of its descendants.")
			}
			targetSet, parent = dst.set, dst
		default:
			return nil, &csomError{typeName: "System.ArgumentNullException", msg: "Value cannot be null.\r\nParameter name: newContainer", code: -2147467261}
		}
		siblings := targetSet.terms
		if parent != nil {
			siblings = parent.terms
		}
		if labelExists(siblings, t.name, t) {
			return nil, taxError("There is already a term with the same default label and parent term.")
		}
		removeTerm(t.siblings(), t)
		t.parent = parent
		t.setTermSet(targetSet)
		if parent != nil {
			parent.terms = append(parent.terms, t)
		} else {
			targetSet.terms = append(targetSet.terms, t)
		}
		now := time.Now().UTC()
		t.modified, targetSet.modified = now, now
		return noContent{}, nil
	})
	onCSOM("tax:term", "SetCustomProperty,SetLocalCustomProperty", func(cs *csomSession, t *term, args csomArgs) (any, error) {
		t.customProps[args.str(0)] = args.str(1)
		return noContent{}, nil
	})
	onCSOM("tax:term", "DeleteCustomProperty,DeleteLocalCustomProperty", func(cs *csomSession, t *term, args csomArgs) (any, error) {
		delete(t.customProps, args.str(0))
		return noContent{}, nil
	})
	onCSOM("tax:term", "DeleteAllCustomProperties", func(cs *csomSession, t *term, _ csomArgs) (any, error) {
		t.customProps = map[string]string{}
		return noContent{}, nil
	})
	onCSOM("tax:set", "SetCustomProperty", func(cs *csomSession, s *termSet, args csomArgs) (any, error) {
		s.customProps[args.str(0)] = args.str(1)
		return noContent{}, nil
	})
	onCSOM("tax:set", "DeleteCustomProperty", func(cs *csomSession, s *termSet, args csomArgs) (any, error) {
		delete(s.customProps, args.str(0))
		return noContent{}, nil
	})
	onCSOMSet("tax:term", "Name,Description,Owner,IsAvailableForTagging,CustomSortOrder", func(cs *csomSession, t *term, name string, v any) error {
		str := anyToString(v)
		switch strings.ToLower(name) {
		case "name":
			label, err := normalizeLabel(str)
			if err != nil {
				return err
			}
			siblings := *t.siblings()
			if labelExists(siblings, label, t) {
				return taxError("There is already a term with the same default label and parent term.")
			}
			t.name = label
		case "description":
			t.description = str
		case "owner":
			t.owner = str
		case "isavailablefortagging":
			t.available = strings.EqualFold(str, "true")
		case "customsortorder":
			t.customSortOrder = str
		}
		t.modified = time.Now().UTC()
		return nil
	})
}

// resolveTaxonomyIdentity resolves taxonomy object identities
func resolveTaxonomyIdentity(cs *csomSession, ident string) (any, bool) {
	if !strings.HasPrefix(strings.ToLower(ident), taxIdentityPrefix+":") {
		return nil, false
	}
	ts := cs.c.m.taxonomy()
	parts := strings.Split(ident, ":")
	key, val := parts[len(parts)-2], strings.ToLower(parts[len(parts)-1])
	var res any
	switch key {
	case "ss":
		return &taxSession{store: ts}, true
	case "st":
		if ts.id == val {
			res = ts
		}
	case "gr":
		res = nilIfMissing(ts.group(val))
	case "se":
		res = nilIfMissing(ts.termSet(val))
	case "te":
		res = nilIfMissing(ts.term(val))
	}
	if res == nil {
		return nil, false
	}
	return res, true
}
