package spmock

import (
	"net/url"
	"sort"
	"strings"
	"time"
)

/*
User Profiles: sp.userprofiles.peoplemanager (SP.UserProfiles.PeopleManager)
and sp.userprofiles.profileloader (SP.UserProfiles.ProfileLoader).

Profiles exist for tenant (directory) users and site users with membership
claims. Edited property values are kept per account in model extension state.
*/

const mySiteHost = "https://contoso-my.sharepoint.com:443/"

type profile struct {
	accountName string // claims login, e.g. i:0#.f|membership|john.doe@contoso.onmicrosoft.com
	displayName string
	email       string
	created     time.Time
	values      map[string]string   // single valued properties set via API
	multi       map[string][]string // multi valued properties set via API
	hidden      map[string]bool     // hidden people suggestions
}

// profileProperty describes a user profile property definition
type profileProperty struct {
	name     string
	multi    bool
	editable bool
}

var profilePropertyDefs = []profileProperty{
	{name: "UserProfile_GUID"}, {name: "SID"}, {name: "ADGuid"}, {name: "AccountName"},
	{name: "FirstName"}, {name: "SPS-PhoneticFirstName", editable: true}, {name: "LastName"},
	{name: "SPS-PhoneticLastName", editable: true}, {name: "PreferredName"},
	{name: "SPS-PhoneticDisplayName", editable: true}, {name: "WorkPhone"}, {name: "Department"},
	{name: "Title"}, {name: "SPS-Department"}, {name: "Manager"},
	{name: "AboutMe", editable: true}, {name: "PersonalSpace"}, {name: "PictureURL", editable: true},
	{name: "UserName"}, {name: "QuickLinks"}, {name: "WebSite"}, {name: "PublicSiteRedirect"},
	{name: "SPS-JobTitle"}, {name: "SPS-DataSource"}, {name: "SPS-MemberOf", multi: true},
	{name: "SPS-Dotted-line"}, {name: "SPS-Peers"}, {name: "SPS-Responsibility", multi: true, editable: true},
	{name: "SPS-SipAddress"}, {name: "SPS-MySiteUpgrade"}, {name: "SPS-DontSuggestList", multi: true, editable: true},
	{name: "SPS-ProxyAddresses", multi: true}, {name: "SPS-HireDate", editable: true},
	{name: "SPS-DisplayOrder"}, {name: "SPS-ClaimID"}, {name: "SPS-ClaimProviderID"},
	{name: "SPS-ClaimProviderType"}, {name: "SPS-LastColleagueAdded"}, {name: "SPS-OWAUrl"},
	{name: "SPS-UserPrincipalName"}, {name: "SPS-O15FirstRunExperience"},
	{name: "SPS-PersonalSiteInstantiationState"}, {name: "SPS-DistinguishedName"},
	{name: "SPS-SourceObjectDN"}, {name: "SPS-LastKeywordAdded"}, {name: "SPS-ObjectExists"},
	{name: "SPS-PersonalSiteCapabilities"}, {name: "SPS-PersonalSiteFirstCreationTime"},
	{name: "SPS-PersonalSiteLastCreationTime"}, {name: "SPS-PersonalSiteNumberOfRetries"},
	{name: "SPS-PersonalSiteFirstCreationError"}, {name: "SPS-FeedIdentifier"}, {name: "WorkEmail"},
	{name: "CellPhone", editable: true}, {name: "Fax", editable: true}, {name: "HomePhone", editable: true},
	{name: "Office"}, {name: "SPS-Location", editable: true}, {name: "Assistant", editable: true},
	{name: "SPS-PastProjects", multi: true, editable: true}, {name: "SPS-Skills", multi: true, editable: true},
	{name: "SPS-School", multi: true, editable: true}, {name: "SPS-Birthday", editable: true},
	{name: "SPS-StatusNotes", editable: true}, {name: "SPS-Interests", multi: true, editable: true},
	{name: "SPS-HashTags", multi: true, editable: true}, {name: "SPS-EmailOptin", editable: true},
	{name: "SPS-PrivacyPeople"}, {name: "SPS-PrivacyActivity"}, {name: "SPS-PictureTimestamp"},
	{name: "SPS-PicturePlaceholderState"}, {name: "SPS-PictureExchangeSyncState"},
	{name: "SPS-MUILanguages", editable: true}, {name: "SPS-ContentLanguages", editable: true},
	{name: "SPS-TimeZone", editable: true}, {name: "SPS-RegionalSettings-FollowWeb", editable: true},
	{name: "SPS-Locale", editable: true}, {name: "SPS-CalendarType", editable: true},
	{name: "SPS-AltCalendarType", editable: true}, {name: "SPS-AdjustHijriDays", editable: true},
	{name: "SPS-ShowWeeks", editable: true}, {name: "SPS-WorkDays", editable: true},
	{name: "SPS-WorkDayStartHour", editable: true}, {name: "SPS-WorkDayEndHour", editable: true},
	{name: "SPS-Time24", editable: true}, {name: "SPS-FirstDayOfWeek", editable: true},
	{name: "SPS-FirstWeekOfYear", editable: true}, {name: "SPS-RegionalSettings-Initialized", editable: true},
	{name: "OfficeGraphEnabled", editable: true}, {name: "SPS-UserType"}, {name: "SPS-HideFromAddressLists"},
	{name: "SPS-RecipientTypeDetails"}, {name: "DelveFlags", editable: true}, {name: "msOnline-ObjectId"},
	{name: "SPS-PointPublishingUrl"}, {name: "SPS-TenantInstanceId"},
	{name: "SPS-SharePointHomeExperienceState", editable: true}, {name: "SPS-MultiGeoFlags"},
	{name: "PreferredDataLocation"},
}

func profilePropertyDef(name string) *profileProperty {
	for i := range profilePropertyDefs {
		if strings.EqualFold(profilePropertyDefs[i].name, name) {
			return &profilePropertyDefs[i]
		}
	}
	return nil
}

func (m *model) profiles() map[string]*profile {
	res, ok := m.ext["profiles"].(map[string]*profile)
	if !ok {
		res = map[string]*profile{}
		m.ext["profiles"] = res
	}
	return res
}

// profileFor resolves a user profile by a claims login, UPN or email
func (c *ctx) profileFor(account string) *profile {
	account = strings.TrimSpace(account)
	if account == "" {
		return nil
	}
	upn := account
	if i := strings.LastIndex(upn, "|"); i >= 0 {
		upn = upn[i+1:]
	}
	key := strings.ToLower(upn)
	if p, ok := c.m.profiles()[key]; ok {
		return p
	}
	var p *profile
	if ua, ok := c.site.srv.Directory.lookupUser(upn); ok && isUserClaim(ua.LoginName) {
		p = &profile{accountName: ua.LoginName, displayName: ua.Title, email: ua.Email}
	} else {
		for _, u := range c.m.users {
			if u.principalType != 1 || !isUserClaim(u.loginName) {
				continue
			}
			if strings.EqualFold(u.loginName, account) || strings.EqualFold(u.email, upn) {
				p = &profile{accountName: u.loginName, displayName: u.title, email: u.email}
				break
			}
		}
	}
	if p == nil {
		return nil
	}
	p.created = c.m.created
	p.values, p.multi, p.hidden = map[string]string{}, map[string][]string{}, map[string]bool{}
	c.m.profiles()[key] = p
	return p
}

// isUserClaim reports whether a login is a user account claim with a profile:
// cloud (i:0#.f|membership|upn) or Windows (i:0#.w|domain\user)
func isUserClaim(login string) bool {
	return strings.Contains(login, "|membership|") || strings.HasPrefix(strings.ToLower(login), "i:0#.w|")
}

// currentProfile returns the profile of the request user
func (c *ctx) currentProfile() (*profile, error) {
	if p := c.profileFor(c.user.loginName); p != nil {
		return p, nil
	}
	return nil, errServer("User Profile Error 1000: User Not Found: Could not load profile data from the database.")
}

func (p *profile) upn() string {
	return p.accountName[strings.LastIndex(p.accountName, "|")+1:]
}

func (p *profile) personalURL() string {
	return "https://contoso-my.sharepoint.com/personal/" + nonURLChars.ReplaceAllString(strings.ReplaceAll(strings.ReplaceAll(p.upn(), ".", "_"), "@", "_"), "_") + "/"
}

func (p *profile) publicURL() string {
	return mySiteHost + "Person.aspx?accountname=" + url.QueryEscape(p.accountName)
}

func (p *profile) names() (first, last string) {
	parts := strings.Fields(p.displayName)
	if len(parts) == 0 {
		return "", ""
	}
	return parts[0], strings.Join(parts[1:], " ")
}

// value returns a profile property value as rendered in UserProfileProperties
func (p *profile) value(name string) string {
	def := profilePropertyDef(name)
	if def == nil {
		return ""
	}
	if def.multi {
		if v, ok := p.multi[def.name]; ok {
			return strings.Join(v, "|")
		}
	} else if v, ok := p.values[def.name]; ok {
		return v
	}
	first, last := p.names()
	switch def.name {
	case "UserProfile_GUID":
		return guidFrom(p.accountName)
	case "ADGuid":
		return "System.Byte[]"
	case "SID":
		return "i:0h.f|membership|10032000" + strings.ReplaceAll(guidFrom(p.upn()), "-", "")[:8] + "@live.com"
	case "AccountName":
		return p.accountName
	case "SPS-ClaimID":
		return p.upn()
	case "FirstName":
		return first
	case "LastName":
		return last
	case "PreferredName":
		return p.displayName
	case "UserName", "WorkEmail", "SPS-UserPrincipalName", "SPS-SipAddress":
		return p.upn()
	case "PersonalSpace":
		return strings.TrimPrefix(p.personalURL(), "https://contoso-my.sharepoint.com")
	case "SPS-ClaimProviderID":
		return "membership"
	case "SPS-ClaimProviderType":
		return "Forms"
	case "SPS-DataSource":
		return "OfficeAAD"
	case "SPS-O15FirstRunExperience":
		return "15"
	case "SPS-PersonalSiteInstantiationState":
		return "2"
	case "SPS-PersonalSiteCapabilities":
		return "36"
	case "SPS-PersonalSiteNumberOfRetries":
		return "1"
	case "SPS-PersonalSiteFirstCreationTime", "SPS-PersonalSiteLastCreationTime":
		return p.created.Format("1/2/2006 3:04:05 PM")
	case "SPS-ObjectExists":
		return "Yes"
	case "SPS-UserType":
		return "0"
	case "SPS-HideFromAddressLists":
		return "False"
	case "SPS-RegionalSettings-Initialized", "SPS-RegionalSettings-FollowWeb", "SPS-PrivacyPeople", "OfficeGraphEnabled":
		return "True"
	case "SPS-PrivacyActivity":
		return "4095"
	case "SPS-EmailOptin":
		return "0"
	case "SPS-RecipientTypeDetails":
		return "2147483648"
	case "SPS-TenantInstanceId":
		return TenantID
	case "msOnline-ObjectId":
		return guidFrom("oid:" + p.accountName)
	case "SPS-ProxyAddresses":
		return "SMTP:" + p.upn()
	case "SPS-FeedIdentifier":
		return p.personalURL() + ";" + guidFrom("feed:"+p.accountName)
	case "SPS-MultiGeoFlags":
		return "0"
	}
	return ""
}

// guidFrom derives a stable GUID-like string from a seed
func guidFrom(seed string) string {
	h := uint64(14695981039346656037)
	var b [16]byte
	for i := range b {
		for _, ch := range []byte(seed) {
			h ^= uint64(ch) + uint64(i)
			h *= 1099511628211
		}
		b[i] = byte(h >> 32)
	}
	const hexDigits = "0123456789abcdef"
	var sb strings.Builder
	for i, x := range b {
		if i == 4 || i == 6 || i == 8 || i == 10 {
			sb.WriteByte('-')
		}
		sb.WriteByte(hexDigits[x>>4])
		sb.WriteByte(hexDigits[x&0xf])
	}
	return sb.String()
}

// personProperties renders SP.UserProfiles.PersonProperties
func (c *ctx) personProperties(p *profile) entity {
	props := make([]any, 0, len(profilePropertyDefs))
	for _, def := range profilePropertyDefs {
		props = append(props, kv(def.name, p.value(def.name), "Edm.String"))
	}
	title := p.value("Title")
	picture := any(nil)
	if v := p.value("PictureURL"); v != "" {
		picture = v
	}
	return &restObj{
		k: "personproperties", typ: "SP.UserProfiles.PersonProperties",
		u: c.apiURI("SP.UserProfiles.PersonProperties" + strings.ReplaceAll(guidFrom(p.accountName), "-", "")),
		p: map[string]any{
			"AccountName":           p.accountName,
			"DirectReports":         []string{},
			"DisplayName":           p.displayName,
			"Email":                 p.email,
			"ExtendedManagers":      []string{},
			"ExtendedReports":       []string{p.accountName},
			"IsFollowed":            false,
			"LatestPost":            nil,
			"Peers":                 []string{},
			"PersonalSiteHostUrl":   mySiteHost,
			"PersonalUrl":           p.personalURL(),
			"PictureUrl":            picture,
			"Title":                 title,
			"UserProfileProperties": props,
			"UserUrl":               p.publicURL(),
		},
	}
}

// userProfile renders SP.UserProfiles.UserProfile
func (c *ctx) userProfile(p *profile) entity {
	created := p.created
	return &restObj{
		k: "userprofile", typ: "SP.UserProfiles.UserProfile",
		u: c.apiURI("SP.UserProfiles.UserProfile" + strings.ReplaceAll(guidFrom(p.accountName), "-", "")),
		p: map[string]any{
			"AccountName":                     p.accountName,
			"DisplayName":                     p.displayName,
			"FollowPersonalSiteUrl":           p.personalURL(),
			"IsDefaultDocumentLibraryBlocked": false,
			"IsPeopleListPublic":              false,
			"IsPrivacySettingOn":              false,
			"IsSelf":                          strings.EqualFold(p.accountName, c.user.loginName),
			"JobTitle":                        p.value("Title"),
			"MySiteFirstRunExperience":        0,
			"MySiteHostUrl":                   mySiteHost,
			"O15FirstRunExperience":           15,
			"PersonalSiteCapabilities":        36,
			"PersonalSiteFirstCreationError":  nil,
			"PersonalSiteFirstCreationTime":   created,
			"PersonalSiteInstantiationState":  2,
			"PersonalSiteLastCreationTime":    created,
			"PersonalSiteNumberOfRetries":     1,
			"PictureImportEnabled":            false,
			"PictureUrl":                      nil,
			"PublicUrl":                       p.publicURL(),
			"SipAddress":                      p.upn(),
			"UrlToCreatePersonalSite":         "https://contoso-my.sharepoint.com/_layouts/15/MySite.aspx?MySiteRedirect=AllDocuments",
		},
	}
}

// profileToUpdate resolves a profile and a property definition for Set* methods
func (c *ctx) profileToUpdate(body map[string]any, multi bool) (*profile, *profileProperty, error) {
	account, name := strParam(body, "accountName"), strParam(body, "propertyName")
	if account == "" || name == "" {
		return nil, nil, errBadRequest("The parameters accountName and propertyName are required.")
	}
	p := c.profileFor(account)
	if p == nil {
		return nil, nil, errServer("User Profile Error 1000: User Not Found: Could not load profile data from the database.")
	}
	if !strings.EqualFold(p.accountName, c.user.loginName) && !c.user.isSiteAdmin {
		return nil, nil, errForbidden("Access denied. You do not have permission to perform this action or access this resource.")
	}
	def := profilePropertyDef(name)
	switch {
	case def == nil:
		return nil, nil, errServer("Property Not Found: The property " + name + " does not exist.")
	case !def.editable:
		return nil, nil, errServer("Property Not Editable: This property can not be modified.")
	case def.multi != multi && multi:
		return nil, nil, errServer("Property Not Multivalued: The property " + def.name + " is not a multivalued property.")
	case def.multi != multi:
		return nil, nil, errServer("Property Multivalued: The property " + def.name + " is a multivalued property.")
	}
	return p, def, nil
}

func init() {
	peopleManager := func(c *ctx) *restObj {
		return &restObj{k: "peoplemanager", typ: "SP.UserProfiles.PeopleManager", u: c.apiURI("SP.UserProfiles.PeopleManager"), p: map[string]any{
			"EditProfileLink":      "https://contoso-my.sharepoint.com:443/_layouts/15/EditProfile.aspx?UserSettingsProvider=dfb95e82-8132-404b-b693-25418fdac9b6",
			"IsMyPeopleListPublic": false,
		}}
	}
	onProp("root", "sp.userprofiles.peoplemanager", func(c *ctx, _ rootNode, _ segment) (any, error) { return peopleManager(c), nil })

	onMethod("peoplemanager", "getmyproperties", func(c *ctx, _ *restObj, _ segment) (any, error) {
		p, err := c.currentProfile()
		if err != nil {
			return nil, err
		}
		return c.personProperties(p), nil
	})
	onMethod("peoplemanager", "getpropertiesfor", func(c *ctx, _ *restObj, s segment) (any, error) {
		p := c.profileFor(s.str("accountname", 0))
		if p == nil {
			return voidResult(c, "GetPropertiesFor"), nil
		}
		return c.personProperties(p), nil
	})
	onMethod("peoplemanager", "getuserprofilepropertyfor", func(c *ctx, _ *restObj, s segment) (any, error) {
		p := c.profileFor(s.str("accountname", 0))
		if p == nil {
			return nil, errServer("User Profile Error 1000: User Not Found: Could not load profile data from the database.")
		}
		return &value{name: "GetUserProfilePropertyFor", typ: "Edm.String", v: p.value(s.str("propertyname", 1))}, nil
	})
	onMethod("peoplemanager", "getuserprofilepropertiesfor", func(c *ctx, _ *restObj, s segment) (any, error) {
		q, _ := bodyParam(c.jsonBody(), "propertiesForUser")
		p := c.profileFor(strParam(q, "accountName"))
		if p == nil {
			return nil, errServer("User Profile Error 1000: User Not Found: Could not load profile data from the database.")
		}
		var res []string
		for _, name := range stringList(q["propertyNames"]) {
			res = append(res, p.value(name))
		}
		return &value{name: "GetUserProfilePropertiesFor", typ: "Collection(Edm.String)", v: res}, nil
	})
	onMethod("peoplemanager", "setsinglevalueprofileproperty", func(c *ctx, _ *restObj, _ segment) (any, error) {
		body := c.jsonBody()
		p, def, err := c.profileToUpdate(body, false)
		if err != nil {
			return nil, err
		}
		p.values[def.name] = strParam(body, "propertyValue")
		return voidResult(c, "SetSingleValueProfileProperty"), nil
	})
	onMethod("peoplemanager", "setmultivaluedprofileproperty", func(c *ctx, _ *restObj, _ segment) (any, error) {
		body := c.jsonBody()
		p, def, err := c.profileToUpdate(body, true)
		if err != nil {
			return nil, err
		}
		_, raw, _ := lookupProp(body, "propertyValues")
		p.multi[def.name] = stringList(raw)
		return voidResult(c, "SetMultiValuedProfileProperty"), nil
	})
	onMethod("peoplemanager", "hidesuggestion", func(c *ctx, _ *restObj, s segment) (any, error) {
		me, err := c.currentProfile()
		if err != nil {
			return nil, err
		}
		target := c.profileFor(s.str("accountname", 0))
		if target == nil {
			return nil, errServer("User Profile Error 1000: User Not Found: Could not load profile data from the database.")
		}
		me.hidden[strings.ToLower(target.accountName)] = true
		hidden := make([]string, 0, len(me.hidden))
		for k := range me.hidden {
			hidden = append(hidden, k)
		}
		sort.Strings(hidden)
		me.multi["SPS-DontSuggestList"] = hidden
		return voidResult(c, "HideSuggestion"), nil
	})
	onMethod("peoplemanager", "amifollowing,amifollowedby", func(c *ctx, _ *restObj, s segment) (any, error) {
		if c.profileFor(s.str("accountname", 0)) == nil {
			return nil, errServer("User Profile Error 1000: User Not Found: Could not load profile data from the database.")
		}
		return &value{name: s.name, typ: "Edm.Boolean", v: false}, nil
	})

	// Profile loader
	profileLoader := func(c *ctx) *restObj {
		return &restObj{k: "profileloader", typ: "SP.UserProfiles.ProfileLoader", u: c.apiURI("SP.UserProfiles.ProfileLoader"), p: map[string]any{}}
	}
	onProp("root", "sp.userprofiles.profileloader.getprofileloader", func(c *ctx, _ rootNode, _ segment) (any, error) {
		return profileLoader(c), nil
	})
	onMethod("profileloader", "getuserprofile", func(c *ctx, _ *restObj, _ segment) (any, error) {
		p, err := c.currentProfile()
		if err != nil {
			return nil, err
		}
		return c.userProfile(p), nil
	})
	onProp("root", "sp.userprofiles.profileloader.getowneruserprofile", func(c *ctx, _ rootNode, _ segment) (any, error) {
		for _, u := range c.m.users {
			if u.isSiteAdmin && !u.hidden {
				if p := c.profileFor(u.loginName); p != nil {
					return c.userProfile(p), nil
				}
			}
		}
		p, err := c.currentProfile()
		if err != nil {
			return nil, err
		}
		return c.userProfile(p), nil
	})
}
