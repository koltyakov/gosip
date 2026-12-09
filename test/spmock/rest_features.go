package spmock

import (
	"strings"
)

/* Features: Site/Features and Web/Features (SP.FeatureCollection) */

type featureDef struct {
	id    string
	name  string
	scope string // "Web" or "Site"
}

// featureCatalog lists feature definitions installed in the mock farm
var featureCatalog = []featureDef{
	// Web scoped
	{id: "87294c72-f260-42f3-a41b-981a2ffce37a", name: "MDSFeature", scope: "Web"},
	{id: "b6917cb1-93a0-4b97-a84d-7cf49975d4ec", name: "SitePages", scope: "Web"},
	{id: "00bfea71-4ea5-48d4-a4ad-7ea5c011abe5", name: "TeamCollab", scope: "Web"},
	{id: "00bfea71-d8fe-4fec-8dad-01c19a6e4053", name: "WikiPageHomePage", scope: "Web"},
	{id: "94c94ca6-b32f-4da9-a9e3-1f3d343d7ecb", name: "PublishingWeb", scope: "Web"},
	{id: "7201d6a4-a5d3-49a1-8c19-19c4bac6e668", name: "MetaDataNav", scope: "Web"},
	{id: "fa6a1bcc-fb4b-446b-8460-f4de5f7411d5", name: "FollowingContent", scope: "Web"},
	{id: "f41cc668-37e5-4743-b4a8-74d1db3fd8a4", name: "MobilityRedirect", scope: "Web"},
	{id: "15a572c6-e545-4d32-897a-bab6f5846e18", name: "SiteNotebook", scope: "Web"},
	// Site scoped
	{id: "da2e115b-07e4-49d9-bb2c-35e93bb9fca9", name: "InPlaceRecords", scope: "Site"},
	{id: "f6924d36-2fa8-4f0b-b16d-06b7250180fa", name: "PublishingSite", scope: "Site"},
	{id: "b21b090c-c796-4b0f-ac0f-7ef1659c20ae", name: "BaseSite", scope: "Site"},
	{id: "8581a8a7-cf16-4770-ac54-260265ddb0b2", name: "PremiumSite", scope: "Site"},
	{id: "7c637b23-06c4-472d-9a9a-7c175762c5c4", name: "ViewFormPagesLockDown", scope: "Site"},
	{id: "3bae86a2-776d-499d-9db8-fa4cdc7884f8", name: "DocId", scope: "Site"},
	{id: "8a4b8de2-6fd8-41e9-923c-c7c3c00f8295", name: "OpenInClient", scope: "Site"},
}

var defaultWebFeatures = []string{
	"b6917cb1-93a0-4b97-a84d-7cf49975d4ec", "00bfea71-4ea5-48d4-a4ad-7ea5c011abe5",
	"fa6a1bcc-fb4b-446b-8460-f4de5f7411d5", "f41cc668-37e5-4743-b4a8-74d1db3fd8a4",
	"15a572c6-e545-4d32-897a-bab6f5846e18",
}

var defaultSiteFeatures = []string{
	"b21b090c-c796-4b0f-ac0f-7ef1659c20ae", "7c637b23-06c4-472d-9a9a-7c175762c5c4",
}

func featureDefByID(id string) *featureDef {
	for i := range featureCatalog {
		if strings.EqualFold(featureCatalog[i].id, id) {
			return &featureCatalog[i]
		}
	}
	return nil
}

// featureScope is a feature activation container (site collection or web)
type featureScope struct {
	scope string
	uri   string
	ids   *[]string
}

func siteFeatures(c *ctx, m *model) *featureScope {
	if _, ok := m.ext["features:seeded"]; !ok {
		m.ext["features:seeded"] = true
		m.features = append(append([]string(nil), defaultSiteFeatures...), m.features...)
	}
	return &featureScope{scope: "Site", uri: m.uri(c), ids: &m.features}
}

func webFeatures(c *ctx, w *web) *featureScope {
	if _, ok := w.m.ext["features:seeded:"+w.id]; !ok {
		w.m.ext["features:seeded:"+w.id] = true
		w.features = append(append([]string(nil), defaultWebFeatures...), w.features...)
	}
	return &featureScope{scope: "Web", uri: w.uri(c), ids: &w.features}
}

func (fs *featureScope) active(id string) bool {
	for _, x := range *fs.ids {
		if strings.EqualFold(x, id) {
			return true
		}
	}
	return false
}

func (fs *featureScope) entity(id string) *restObj {
	name := ""
	if def := featureDefByID(id); def != nil {
		name = def.name
	}
	return &restObj{k: "feature", typ: "SP.Feature", u: fs.uri + "/Features(guid'" + id + "')", p: map[string]any{
		"DefinitionId": id,
		"DisplayName":  name,
	}}
}

func (fs *featureScope) coll() *coll {
	items := make([]entity, 0, len(*fs.ids))
	for _, id := range *fs.ids {
		items = append(items, fs.entity(id))
	}
	return &coll{k: "features", typ: "SP.Feature", curi: fs.uri + "/Features", items: items, owner: fs,
		index: func(c *ctx, s segment) (any, error) { return fs.getByID(s.str("", 0)), nil },
	}
}

// getByID returns an activated feature or a null feature object as SharePoint does
func (fs *featureScope) getByID(id string) *restObj {
	id = strings.ToLower(strings.Trim(id, "{}"))
	if fs.active(id) {
		return fs.entity(id)
	}
	return &restObj{k: "feature", typ: "SP.Feature", u: fs.uri + "/Features(guid'" + id + "')", p: map[string]any{
		"DefinitionId": "00000000-0000-0000-0000-000000000000",
		"DisplayName":  nil,
	}}
}

// featureArgs reads featureId/force from URL arguments or the JSON payload
func featureArgs(c *ctx, s segment) (string, bool) {
	id, force := s.str("featureid", 0), s.boolean("force", 1)
	if id == "" {
		body := c.jsonBody()
		id, force = strParam(body, "featureId"), boolParam(body, "force")
	}
	return strings.ToLower(strings.Trim(id, "{}")), force
}

func init() {
	onProp("site", "features", func(c *ctx, m *model, _ segment) (any, error) { return siteFeatures(c, m).coll(), nil })
	onProp("web", "features", func(c *ctx, w *web, _ segment) (any, error) { return webFeatures(c, w).coll(), nil })

	onMethod("coll:features", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) {
		return cl.owner.(*featureScope).getByID(s.str("", 0)), nil
	})
	onMethod("coll:features", "add", func(c *ctx, cl *coll, s segment) (any, error) {
		fs := cl.owner.(*featureScope)
		id, force := featureArgs(c, s)
		if !isGUID(id) {
			return nil, errBadRequest("Guid should contain 32 digits with 4 dashes (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx).")
		}
		def := featureDefByID(id)
		if def == nil {
			return nil, errServer("Feature with Id '" + id + "' is not installed in this farm, and cannot be added to this scope.")
		}
		if def.scope != fs.scope {
			return nil, errServer("The feature with ID '" + id + "' is scoped to '" + def.scope + "' and cannot be activated at the '" + fs.scope + "' scope.")
		}
		if fs.active(id) {
			if !force {
				return nil, errServer("Feature '" + def.name + "' (ID: " + id + ") is already activated at scope '" + strings.TrimSuffix(fs.uri, "/_api/"+fs.scope) + "'.")
			}
			return fs.entity(id), nil
		}
		*fs.ids = append(*fs.ids, id)
		return fs.entity(id), nil
	})
	onMethod("coll:features", "remove", func(c *ctx, cl *coll, s segment) (any, error) {
		fs := cl.owner.(*featureScope)
		id, _ := featureArgs(c, s)
		if !isGUID(id) {
			return nil, errBadRequest("Guid should contain 32 digits with 4 dashes (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx).")
		}
		for i, x := range *fs.ids {
			if strings.EqualFold(x, id) {
				*fs.ids = append((*fs.ids)[:i], (*fs.ids)[i+1:]...)
				return voidResult(c, "Remove"), nil
			}
		}
		return nil, errServer("Feature with Id '" + id + "' is not activated at this scope.")
	})
}
