package spmock

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

/* Users */

func (u *user) kind() string     { return "user" }
func (u *user) typeName() string { return "SP.User" }
func (u *user) uri(c *ctx) string {
	return u.m.rootWeb.apiBase(c) + "Web/GetUserById(" + strconv.Itoa(u.id) + ")"
}

func (u *user) props(c *ctx) map[string]any {
	upn := any(nil)
	if u.email != "" {
		upn = u.email
	}
	return map[string]any{
		"Id":                             u.id,
		"IsHiddenInUI":                   u.hidden,
		"LoginName":                      u.loginName,
		"Title":                          u.title,
		"PrincipalType":                  u.principalType,
		"Email":                          u.email,
		"Expiration":                     "",
		"IsEmailAuthenticationGuestUser": false,
		"IsShareByEmailGuestUser":        false,
		"IsSiteAdmin":                    u.isSiteAdmin,
		"UserPrincipalName":              upn,
		"UserId": complexValue{typ: "SP.UserIdInfo", props: map[string]any{
			"NameId":       fmt.Sprintf("100320%010x", u.id),
			"NameIdIssuer": "urn:federation:microsoftonline",
		}},
	}
}

func (m *model) siteUsers() []entity {
	var res []entity
	for _, u := range m.users {
		res = append(res, u)
	}
	return res
}

func usersColl(c *ctx, w *web) *coll {
	return &coll{
		k: "siteusers", typ: "SP.User", curi: w.uri(c) + "/SiteUsers", items: c.m.siteUsers(),
		index: func(c *ctx, s segment) (any, error) {
			if u := c.m.userByLogin(s.str("", 0)); u != nil {
				return u, nil
			}
			return nil, errNotFound("User cannot be found.")
		},
		add: func(c *ctx, body map[string]any) (any, error) {
			login, _ := body["LoginName"].(string)
			return c.m.ensureUser(login)
		},
	}
}

// ensureUser resolves a login name or email to a site user, adding it from the directory
func (m *model) ensureUser(login string) (*user, error) {
	if u := m.userByLogin(login); u != nil {
		return u, nil
	}
	for _, u := range m.users {
		if u.email != "" && strings.EqualFold(u.email, login) {
			return u, nil
		}
	}
	name := login
	if i := strings.LastIndex(name, "|"); i >= 0 {
		name = name[i+1:]
	}
	if acc, ok := m.site.srv.Directory.lookupUser(name); ok {
		if u := m.userByLogin(acc.LoginName); u != nil {
			return u, nil
		}
		return m.addUser(acc.LoginName, acc.Title, acc.Email), nil
	}
	return nil, errServer("The specified user " + login + " could not be found.")
}

func init() {
	onProp("web", "siteusers", func(c *ctx, w *web, _ segment) (any, error) { return usersColl(c, w), nil })
	onProp("web", "currentuser", func(c *ctx, w *web, _ segment) (any, error) { return c.user, nil })
	onMethod("web", "getuserbyid", func(c *ctx, w *web, s segment) (any, error) {
		if u := c.m.userByID(s.num("", 0)); u != nil {
			return u, nil
		}
		return nil, errArgument("User cannot be found.")
	})
	onMethod("web", "ensureuser", func(c *ctx, w *web, s segment) (any, error) {
		login := s.str("logonname", 0)
		if login == "" {
			body := c.jsonBody()
			login, _ = body["logonName"].(string)
		}
		return c.m.ensureUser(login)
	})
	onMethod("coll:siteusers", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) {
		if u := c.m.userByID(s.num("", 0)); u != nil {
			return u, nil
		}
		return nil, errNotFound("User cannot be found.")
	})
	onMethod("coll:siteusers", "getbyemail", func(c *ctx, cl *coll, s segment) (any, error) {
		email := s.str("", 0)
		for _, u := range c.m.users {
			if u.email != "" && strings.EqualFold(u.email, email) {
				return u, nil
			}
		}
		return nil, errNotFound("User cannot be found.")
	})
	onMethod("coll:siteusers", "getbyloginname", func(c *ctx, cl *coll, s segment) (any, error) { return cl.index(c, s) })
	onMethod("coll:siteusers", "removebyid", func(c *ctx, cl *coll, s segment) (any, error) {
		c.m.removeUser(s.num("", 0))
		return noContent{}, nil
	})
	onMethod("coll:siteusers", "removebyloginname", func(c *ctx, cl *coll, s segment) (any, error) {
		if u := c.m.userByLogin(s.str("", 0)); u != nil {
			c.m.removeUser(u.id)
		}
		return noContent{}, nil
	})
	onProp("user", "groups", func(c *ctx, u *user, _ segment) (any, error) {
		var items []entity
		for _, g := range c.m.groups {
			for _, id := range g.users {
				if id == u.id {
					items = append(items, g)
				}
			}
		}
		return &coll{k: "groups", typ: "SP.Group", curi: u.uri(c) + "/Groups", items: items}, nil
	})
}

func (m *model) removeUser(id int) {
	for i, u := range m.users {
		if u.id == id {
			m.users = append(m.users[:i], m.users[i+1:]...)
			break
		}
	}
	for _, g := range m.groups {
		g.removeMember(id)
	}
}

/* Groups */

func (g *group) kind() string     { return "group" }
func (g *group) typeName() string { return "SP.Group" }
func (g *group) uri(c *ctx) string {
	return g.m.rootWeb.apiBase(c) + "Web/SiteGroups/GetById(" + strconv.Itoa(g.id) + ")"
}

func (g *group) ownerTitle() string {
	if og := g.m.groupByID(g.ownerID); og != nil {
		return og.title
	}
	if u := g.m.userByID(g.ownerID); u != nil {
		return u.title
	}
	return ""
}

func (g *group) props(c *ctx) map[string]any {
	res := map[string]any{
		"Id":                             g.id,
		"IsHiddenInUI":                   false,
		"LoginName":                      g.title,
		"Title":                          g.title,
		"PrincipalType":                  8,
		"AllowMembersEditMembership":     false,
		"AllowRequestToJoinLeave":        false,
		"AutoAcceptRequestToJoinLeave":   false,
		"Description":                    g.description,
		"OnlyAllowMembersViewMembership": false,
		"OwnerTitle":                     g.ownerTitle(),
		"RequestToJoinLeaveEmailSetting": nil,
	}
	for k, v := range g.extra {
		res[k] = v
	}
	return res
}

func (g *group) removeMember(id int) bool {
	for i, x := range g.users {
		if x == id {
			g.users = append(g.users[:i], g.users[i+1:]...)
			return true
		}
	}
	return false
}

func (m *model) groupByName(name string) *group {
	for _, g := range m.groups {
		if strings.EqualFold(g.title, name) {
			return g
		}
	}
	return nil
}

func (m *model) removeGroup(g *group) {
	for i, x := range m.groups {
		if x == g {
			m.groups = append(m.groups[:i], m.groups[i+1:]...)
			return
		}
	}
}

func groupsColl(c *ctx, w *web) *coll {
	var items []entity
	for _, g := range c.m.groups {
		items = append(items, g)
	}
	return &coll{
		k: "sitegroups", typ: "SP.Group", curi: w.uri(c) + "/SiteGroups", items: items,
		index: func(c *ctx, s segment) (any, error) {
			if g := c.m.groupByID(s.num("", 0)); g != nil {
				return g, nil
			}
			return nil, errArgument("Group cannot be found.")
		},
		add: func(c *ctx, body map[string]any) (any, error) {
			title, _ := body["Title"].(string)
			if strings.TrimSpace(title) == "" {
				return nil, errBadRequest("Group name is required")
			}
			if c.m.groupByName(title) != nil || c.m.userByLogin(title) != nil {
				return nil, errServer("The specified name is already in use.\n\nPlease try again with a new name.")
			}
			g := c.m.newGroup(title, "")
			g.ownerID = c.user.id
			for k, v := range body {
				switch strings.ToLower(k) {
				case "title":
				case "description":
					g.description, _ = v.(string)
				default:
					g.extra[k] = v
				}
			}
			return g, nil
		},
	}
}

func init() {
	onProp("web", "sitegroups", func(c *ctx, w *web, _ segment) (any, error) { return groupsColl(c, w), nil })
	onMethod("coll:sitegroups", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) { return cl.index(c, s) })
	onMethod("coll:sitegroups", "getbyname", func(c *ctx, cl *coll, s segment) (any, error) {
		if g := c.m.groupByName(s.str("", 0)); g != nil {
			return g, nil
		}
		return nil, errArgument("Group cannot be found.")
	})
	onMethod("coll:sitegroups", "removebyid", func(c *ctx, cl *coll, s segment) (any, error) {
		g := c.m.groupByID(s.num("", 0))
		if g == nil {
			return nil, errArgument("Group cannot be found.")
		}
		c.m.removeGroup(g)
		return noContent{}, nil
	})
	onMethod("coll:sitegroups", "removebyloginname", func(c *ctx, cl *coll, s segment) (any, error) {
		g := c.m.groupByName(s.str("", 0))
		if g == nil {
			return nil, errArgument("Group cannot be found.")
		}
		c.m.removeGroup(g)
		return noContent{}, nil
	})
	onUpdate("group", func(c *ctx, g *group, body map[string]any) (any, error) {
		for k, v := range body {
			switch strings.ToLower(k) {
			case "title":
				g.title, _ = v.(string)
			case "description":
				g.description, _ = v.(string)
			default:
				g.extra[k] = v
			}
		}
		return nil, nil
	})
	onProp("group", "owner", func(c *ctx, g *group, _ segment) (any, error) {
		if og := c.m.groupByID(g.ownerID); og != nil {
			return og, nil
		}
		if u := c.m.userByID(g.ownerID); u != nil {
			return u, nil
		}
		return nil, errNotFound("Owner cannot be found.")
	})
	onMethod("group", "setuserasowner", func(c *ctx, g *group, s segment) (any, error) {
		u := c.m.userByID(s.num("", 0))
		if u == nil {
			return nil, errArgument("User cannot be found.")
		}
		g.ownerID = u.id
		return noContent{}, nil
	})
	onProp("group", "users", func(c *ctx, g *group, _ segment) (any, error) {
		var items []entity
		for _, id := range g.users {
			if u := c.m.userByID(id); u != nil {
				items = append(items, u)
			}
		}
		return &coll{
			k: "groupusers", typ: "SP.User", curi: g.uri(c) + "/Users", items: items, owner: g,
			index: func(c *ctx, s segment) (any, error) {
				if u := c.m.userByLogin(s.str("", 0)); u != nil && g.hasMember(u.id) {
					return u, nil
				}
				return nil, errNotFound("User cannot be found.")
			},
			add: func(c *ctx, body map[string]any) (any, error) {
				login, _ := body["LoginName"].(string)
				u, err := c.m.ensureUser(login)
				if err != nil {
					return nil, err
				}
				if !g.hasMember(u.id) {
					g.users = append(g.users, u.id)
				}
				return u, nil
			},
		}, nil
	})
	onMethod("coll:groupusers", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) {
		g := cl.owner.(*group)
		if id := s.num("", 0); g.hasMember(id) {
			return c.m.userByID(id), nil
		}
		return nil, errNotFound("User cannot be found.")
	})
	onMethod("coll:groupusers", "removebyid", func(c *ctx, cl *coll, s segment) (any, error) {
		if !cl.owner.(*group).removeMember(s.num("", 0)) {
			return nil, errArgument("User cannot be found.")
		}
		return noContent{}, nil
	})
	onMethod("coll:groupusers", "removebyloginname", func(c *ctx, cl *coll, s segment) (any, error) {
		u := c.m.userByLogin(s.str("", 0))
		if u == nil || !cl.owner.(*group).removeMember(u.id) {
			return nil, errArgument("User cannot be found.")
		}
		return noContent{}, nil
	})

	assoc := func(pick func(w *web) *group) func(c *ctx, w *web, _ segment) (any, error) {
		return func(c *ctx, w *web, _ segment) (any, error) {
			if g := pick(w); g != nil {
				return g, nil
			}
			return nil, errNotFound("Associated group is not set.")
		}
	}
	onProp("web", "associatedownergroup", assoc(func(w *web) *group { return w.ownersGroup }))
	onProp("web", "associatedmembergroup", assoc(func(w *web) *group { return w.membersGroup }))
	onProp("web", "associatedvisitorgroup", assoc(func(w *web) *group { return w.visitorsGroup }))
}

func (g *group) hasMember(id int) bool {
	for _, x := range g.users {
		if x == id {
			return true
		}
	}
	return false
}

/* Role definitions */

func (rd *roleDef) kind() string     { return "roledef" }
func (rd *roleDef) typeName() string { return "SP.RoleDefinition" }
func (rd *roleDef) uri(c *ctx) string {
	return c.m.rootWeb.apiBase(c) + "Web/RoleDefinitions(" + strconv.Itoa(rd.id) + ")"
}
func (rd *roleDef) props(c *ctx) map[string]any {
	return map[string]any{
		"BasePermissions": complexValue{typ: "SP.BasePermissions", props: map[string]any{
			"High": strconv.FormatUint(uint64(rd.high), 10),
			"Low":  strconv.FormatUint(uint64(rd.low), 10),
		}},
		"Description":  rd.description,
		"Hidden":       rd.hidden,
		"Id":           rd.id,
		"Name":         rd.name,
		"Order":        rd.order,
		"RoleTypeKind": rd.roleTypeKind,
	}
}

func (m *model) roleDefByID(id int) *roleDef {
	for _, rd := range m.roleDefs {
		if rd.id == id {
			return rd
		}
	}
	return nil
}

func init() {
	onProp("web", "roledefinitions", func(c *ctx, w *web, _ segment) (any, error) {
		var items []entity
		for _, rd := range c.m.roleDefs {
			items = append(items, rd)
		}
		return &coll{k: "roledefs", typ: "SP.RoleDefinition", curi: w.uri(c) + "/RoleDefinitions", items: items,
			index: func(c *ctx, s segment) (any, error) {
				if rd := c.m.roleDefByID(s.num("", 0)); rd != nil {
					return rd, nil
				}
				return nil, errArgument("Role definition cannot be found.")
			}}, nil
	})
	onMethod("coll:roledefs", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) { return cl.index(c, s) })
	onMethod("coll:roledefs", "getbyname", func(c *ctx, cl *coll, s segment) (any, error) {
		for _, rd := range c.m.roleDefs {
			if strings.EqualFold(rd.name, s.str("", 0)) {
				return rd, nil
			}
		}
		return nil, errArgument("Role definition cannot be found.")
	})
	onMethod("coll:roledefs", "getbytype", func(c *ctx, cl *coll, s segment) (any, error) {
		for _, rd := range c.m.roleDefs {
			if rd.roleTypeKind == s.num("", 0) {
				return rd, nil
			}
		}
		return nil, errArgument("Role definition cannot be found.")
	})

	// Securable objects: web, list, item
	for _, kind := range []string{"web", "list", "item"} {
		onMethod(kind, "hasuniqueroleassignments", func(c *ctx, v any, _ segment) (any, error) {
			return &value{name: "HasUniqueRoleAssignments", typ: "Edm.Boolean", v: securableRoles(v).unique}, nil
		})
		onMethod(kind, "breakroleinheritance", func(c *ctx, v any, s segment) (any, error) {
			ra := securableRoles(v)
			if ra.unique {
				return noContent{}, nil
			}
			ra.unique = true
			if s.boolean("copyroleassignments", 0) {
				for k, defs := range securableParentRoles(c, v).assignments {
					ra.assignments[k] = append([]int(nil), defs...)
				}
			}
			return noContent{}, nil
		})
		onMethod(kind, "resetroleinheritance", func(c *ctx, v any, _ segment) (any, error) {
			ra := securableRoles(v)
			ra.unique = false
			ra.assignments = map[int][]int{}
			return noContent{}, nil
		})
		onProp(kind, "roleassignments", func(c *ctx, v any, _ segment) (any, error) {
			return &coll{k: "roleassignments", typ: "SP.RoleAssignment", curi: "", owner: v}, nil
		})
	}
	onMethod("coll:roleassignments", "addroleassignment", func(c *ctx, cl *coll, s segment) (any, error) {
		ra := securableRoles(cl.owner)
		if !ra.unique {
			return nil, errServer("This operation is not allowed on an object that inherits permissions.")
		}
		principal, def := s.num("principalid", 0), s.num("roledefid", 1)
		if c.m.userByID(principal) == nil && c.m.groupByID(principal) == nil {
			return nil, errArgument("Principal cannot be found.")
		}
		if c.m.roleDefByID(def) == nil {
			return nil, errArgument("Role definition cannot be found.")
		}
		ra.assignments[principal] = append(ra.assignments[principal], def)
		return noContent{}, nil
	})
	onMethod("coll:roleassignments", "removeroleassignment", func(c *ctx, cl *coll, s segment) (any, error) {
		ra := securableRoles(cl.owner)
		if !ra.unique {
			return nil, errServer("This operation is not allowed on an object that inherits permissions.")
		}
		principal, def := s.num("principalid", 0), s.num("roledefid", 1)
		defs := ra.assignments[principal]
		for i, d := range defs {
			if d == def {
				ra.assignments[principal] = append(defs[:i], defs[i+1:]...)
				break
			}
		}
		return noContent{}, nil
	})
}

func securableRoles(v any) *roleAssignments {
	switch o := v.(type) {
	case *web:
		return o.roles
	case *list:
		return o.roles
	case *item:
		return o.roles
	}
	return &roleAssignments{assignments: map[int][]int{}}
}

func securableParentRoles(c *ctx, v any) *roleAssignments {
	switch o := v.(type) {
	case *list:
		return o.web.roles
	case *item:
		if o.list.roles.unique {
			return o.list.roles
		}
		return o.list.web.roles
	case *web:
		if o.parent != nil {
			return o.parent.roles
		}
	}
	return c.m.rootWeb.roles
}

/* Recycle bin */

func (ri *recycleItem) kind() string     { return "recycleitem" }
func (ri *recycleItem) typeName() string { return "SP.RecycleBinItem" }
func (ri *recycleItem) uri(c *ctx) string {
	return ri.web.apiBase(c) + "Web/RecycleBin('" + ri.id + "')"
}

func (ri *recycleItem) props(c *ctx) map[string]any {
	res := map[string]any{
		"Id":                        ri.id,
		"UniqueId":                  ri.id,
		"Title":                     ri.title,
		"LeafName":                  ri.leafName,
		"LeafNamePath":              complexValue{typ: "SP.ResourcePath", props: map[string]any{"DecodedUrl": ri.leafName}},
		"DirName":                   ri.dirName,
		"DirNamePath":               complexValue{typ: "SP.ResourcePath", props: map[string]any{"DecodedUrl": ri.dirName}},
		"ItemType":                  ri.itemType,
		"ItemState":                 1,
		"Size":                      strconv.Itoa(ri.size),
		"DeletedDate":               ri.deletedDate,
		"DeletedDateLocalFormatted": ri.deletedDate.Format("1/2/2006 3:04 PM"),
		"AuthorName":                "",
		"AuthorEmail":               "",
		"DeletedByName":             "",
		"DeletedByEmail":            "",
	}
	if ri.deletedBy != nil {
		res["DeletedByName"], res["DeletedByEmail"] = ri.deletedBy.title, ri.deletedBy.email
		res["AuthorName"], res["AuthorEmail"] = ri.deletedBy.title, ri.deletedBy.email
	}
	return res
}

// addRecycleItem registers a deleted object in the first stage recycle bin
func (m *model) addRecycleItem(c *ctx, w *web, title, leafName, dirName string, itemType, size int, restore func() error) *recycleItem {
	ri := &recycleItem{
		id:          newGUID(),
		title:       title,
		leafName:    leafName,
		dirName:     dirName,
		itemType:    itemType,
		size:        size,
		deletedDate: time.Now().UTC(),
		web:         w,
		restore:     restore,
	}
	if c != nil {
		ri.deletedBy = c.user
	}
	m.recycle = append(m.recycle, ri)
	return ri
}

func (m *model) removeRecycleItem(ri *recycleItem) {
	for i, x := range m.recycle {
		if x == ri {
			m.recycle = append(m.recycle[:i], m.recycle[i+1:]...)
			return
		}
	}
}

func recycleColl(c *ctx, w *web, curi string) *coll {
	var items []entity
	for _, ri := range c.m.recycle {
		if w == nil || ri.web == w {
			items = append(items, ri)
		}
	}
	return &coll{
		k: "recyclebin", typ: "SP.RecycleBinItem", curi: curi, items: items,
		index: func(c *ctx, s segment) (any, error) {
			id := s.str("", 0)
			for _, ri := range c.m.recycle {
				if strings.EqualFold(ri.id, id) {
					return ri, nil
				}
			}
			return nil, errArgument("Value does not fall within the expected range.")
		},
	}
}

func init() {
	onProp("web", "recyclebin", func(c *ctx, w *web, _ segment) (any, error) { return recycleColl(c, w, w.uri(c)+"/RecycleBin"), nil })
	onProp("site", "recyclebin", func(c *ctx, m *model, _ segment) (any, error) {
		return recycleColl(c, nil, m.uri(c)+"/RecycleBin"), nil
	})
	onMethod("coll:recyclebin", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) { return cl.index(c, s) })
	onMethod("recycleitem", "restore", func(c *ctx, ri *recycleItem, _ segment) (any, error) {
		if err := ri.restore(); err != nil {
			return nil, err
		}
		c.m.removeRecycleItem(ri)
		return noContent{}, nil
	})
	onMethod("recycleitem", "deleteobject", func(c *ctx, ri *recycleItem, _ segment) (any, error) {
		c.m.removeRecycleItem(ri)
		return noContent{}, nil
	})
	onDelete("recycleitem", func(c *ctx, ri *recycleItem) error {
		c.m.removeRecycleItem(ri)
		return nil
	})
	onMethod("coll:recyclebin", "deleteall", func(c *ctx, cl *coll, _ segment) (any, error) {
		for _, e := range cl.items {
			c.m.removeRecycleItem(e.(*recycleItem))
		}
		return noContent{}, nil
	})
	onMethod("coll:recyclebin", "restoreall", func(c *ctx, cl *coll, _ segment) (any, error) {
		for _, e := range cl.items {
			ri := e.(*recycleItem)
			if err := ri.restore(); err != nil {
				return nil, err
			}
			c.m.removeRecycleItem(ri)
		}
		return noContent{}, nil
	})
}
