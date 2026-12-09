package spmock

import (
	"strconv"
	"strings"
)

/*
User custom actions (SP.UserCustomAction) and event receivers
(SP.EventReceiverDefinition) of site collections, webs and lists.
*/

/* Custom actions */

// actionScope is a custom actions container: Site (2), Web (3) or List (4)
type actionScope struct {
	scope   int
	uri     string
	actions *[]*customAction
}

func listCustomActions(m *model, l *list) *[]*customAction {
	key := "customActions:" + l.id
	res, ok := m.ext[key].(*[]*customAction)
	if !ok {
		res = &[]*customAction{}
		m.ext[key] = res
	}
	return res
}

// actionNode is a custom action entity addressed in a scope
type actionNode struct {
	ca *customAction
	as *actionScope
}

func (n *actionNode) kind() string     { return "customaction" }
func (n *actionNode) typeName() string { return "SP.UserCustomAction" }
func (n *actionNode) uri(_ *ctx) string {
	return n.as.uri + "/UserCustomActions('" + n.ca.id + "')"
}

func (n *actionNode) props(_ *ctx) map[string]any { return customActionProps(n.ca) }

func customActionProps(ca *customAction) map[string]any {
	res := map[string]any{
		"ClientSideComponentId":         "00000000-0000-0000-0000-000000000000",
		"ClientSideComponentProperties": "",
		"CommandUIExtension":            nil,
		"Description":                   nil,
		"Group":                         nil,
		"HostProperties":                "",
		"Id":                            ca.id,
		"ImageUrl":                      nil,
		"Location":                      nil,
		"Name":                          "{" + ca.id + "}",
		"RegistrationId":                nil,
		"RegistrationType":              0,
		"Rights":                        complexValue{typ: "SP.BasePermissions", props: map[string]any{"High": "0", "Low": "0"}},
		"Scope":                         ca.scope,
		"ScriptBlock":                   nil,
		"ScriptSrc":                     nil,
		"Sequence":                      0,
		"Title":                         nil,
		"Url":                           nil,
		"VersionOfUserCustomAction":     "16.0.1.0",
	}
	for k, v := range ca.props {
		if key, _, ok := lookupProp(res, k); ok {
			k = key
		}
		if k == "Rights" {
			if m, ok := v.(map[string]any); ok {
				delete(m, "__metadata")
				v = complexValue{typ: "SP.BasePermissions", props: map[string]any{"High": anyToString(m["High"]), "Low": anyToString(m["Low"])}}
			}
		}
		res[k] = v
	}
	return res
}

// setCustomActionProps validates and applies SP.UserCustomAction properties
func setCustomActionProps(ca *customAction, body map[string]any) error {
	defaults := customActionProps(&customAction{props: map[string]any{}})
	for k, v := range body {
		key, _, ok := lookupProp(defaults, k)
		if !ok || strings.EqualFold(k, "Id") || strings.EqualFold(k, "Scope") || strings.EqualFold(k, "VersionOfUserCustomAction") {
			return errBadRequest("The property '" + k + "' does not exist on type 'SP.UserCustomAction'. Make sure to only use property names that are defined by the type.")
		}
		switch key {
		case "Sequence", "RegistrationType":
			n, ok := toFloat(v)
			if !ok {
				if s, isStr := v.(string); isStr {
					f, err := strconv.ParseFloat(s, 64)
					n, ok = f, err == nil
				}
			}
			if !ok {
				return errBadRequest("Cannot convert a primitive value to the expected type 'Edm.Int32'. See the inner exception for more details.")
			}
			v = int(n)
		}
		ca.props[key] = v
	}
	return nil
}

func (as *actionScope) coll() *coll {
	items := make([]entity, 0, len(*as.actions))
	for _, ca := range *as.actions {
		items = append(items, &actionNode{ca: ca, as: as})
	}
	return &coll{k: "customactions", typ: "SP.UserCustomAction", curi: as.uri + "/UserCustomActions", items: items, owner: as,
		index: func(c *ctx, s segment) (any, error) { return as.byID(s.str("", 0)) },
		add: func(c *ctx, body map[string]any) (any, error) {
			ca := &customAction{id: newGUID(), scope: as.scope, props: map[string]any{}}
			if err := setCustomActionProps(ca, body); err != nil {
				return nil, err
			}
			*as.actions = append(*as.actions, ca)
			return &actionNode{ca: ca, as: as}, nil
		},
	}
}

func (as *actionScope) byID(id string) (any, error) {
	id = strings.Trim(id, "{}")
	for _, ca := range *as.actions {
		if strings.EqualFold(ca.id, id) {
			return &actionNode{ca: ca, as: as}, nil
		}
	}
	if !isGUID(id) {
		return nil, errBadRequest("Guid should contain 32 digits with 4 dashes (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx).")
	}
	return nil, errArgument("Item does not exist. It may have been deleted by another user.")
}

func (n *actionNode) remove() bool {
	actions := n.as.actions
	for i, x := range *actions {
		if x == n.ca {
			*actions = append((*actions)[:i], (*actions)[i+1:]...)
			return true
		}
	}
	return false
}

func init() {
	onProp("site", "usercustomactions", func(c *ctx, m *model, _ segment) (any, error) {
		return (&actionScope{scope: 2, uri: m.uri(c), actions: &m.customActions}).coll(), nil
	})
	onProp("web", "usercustomactions", func(c *ctx, w *web, _ segment) (any, error) {
		return (&actionScope{scope: 3, uri: w.uri(c), actions: &w.customActions}).coll(), nil
	})
	onProp("list", "usercustomactions", func(c *ctx, l *list, _ segment) (any, error) {
		return (&actionScope{scope: 4, uri: l.uri(c), actions: listCustomActions(c.m, l)}).coll(), nil
	})
	onMethod("coll:customactions", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) {
		return cl.owner.(*actionScope).byID(s.str("", 0))
	})
	onMethod("coll:customactions", "clear", func(c *ctx, cl *coll, _ segment) (any, error) {
		*cl.owner.(*actionScope).actions = nil
		return voidResult(c, "Clear"), nil
	})
	onUpdate("customaction", func(c *ctx, n *actionNode, body map[string]any) (any, error) {
		return nil, setCustomActionProps(n.ca, body)
	})
	onDelete("customaction", func(c *ctx, n *actionNode) error {
		if !n.remove() {
			return errArgument("Item does not exist. It may have been deleted by another user.")
		}
		return nil
	})
	onMethod("customaction", "deleteobject", func(c *ctx, n *actionNode, _ segment) (any, error) {
		n.remove()
		return voidResult(c, "DeleteObject"), nil
	})
}

/* Event receivers */

// receiverScope is an event receivers container of a site, web or list
type receiverScope struct {
	uri       string
	receivers *[]*eventReceiver
}

// receiverNode is an event receiver entity addressed in a scope
type receiverNode struct {
	er *eventReceiver
	rs *receiverScope
}

func (n *receiverNode) kind() string     { return "eventreceiver" }
func (n *receiverNode) typeName() string { return "SP.EventReceiverDefinition" }
func (n *receiverNode) uri(_ *ctx) string {
	return n.rs.uri + "/EventReceivers('" + n.er.id + "')"
}

func (n *receiverNode) props(_ *ctx) map[string]any {
	er := n.er
	res := map[string]any{
		"ReceiverAssembly": "",
		"ReceiverClass":    "",
		"ReceiverId":       er.id,
		"ReceiverName":     "",
		"SequenceNumber":   10000,
		"Synchronization":  0,
		"EventType":        0,
		"ReceiverUrl":      nil,
	}
	for k, v := range er.props {
		res[k] = v
	}
	return res
}

func newEventReceiver(props map[string]any) *eventReceiver {
	return &eventReceiver{id: newGUID(), props: props}
}

// seedReceivers registers remote event receivers provisioned with the mock site
func seedReceivers(m *model, key string, receivers *[]*eventReceiver, seed map[string]any) {
	if _, ok := m.ext[key]; ok {
		return
	}
	m.ext[key] = true
	*receivers = append([]*eventReceiver{newEventReceiver(seed)}, *receivers...)
}

func listReceivers(m *model, l *list) *[]*eventReceiver {
	key := "eventReceivers:" + l.id
	res, ok := m.ext[key].(*[]*eventReceiver)
	if !ok {
		res = &[]*eventReceiver{}
		m.ext[key] = res
	}
	return res
}

func (rs *receiverScope) coll() *coll {
	items := make([]entity, 0, len(*rs.receivers))
	for _, er := range *rs.receivers {
		items = append(items, &receiverNode{er: er, rs: rs})
	}
	return &coll{k: "eventreceivers", typ: "SP.EventReceiverDefinition", curi: rs.uri + "/EventReceivers", items: items, owner: rs,
		index: func(c *ctx, s segment) (any, error) { return rs.byID(s.str("", 0)) },
		add: func(c *ctx, body map[string]any) (any, error) {
			name := strParam(body, "ReceiverName")
			eventType, ok := intParam(body, "EventType")
			if name == "" || !ok || eventType <= 0 {
				return nil, errBadRequest("The ReceiverName and EventType properties are required.")
			}
			props := map[string]any{"ReceiverName": name, "EventType": eventType}
			if u := strParam(body, "ReceiverUrl"); u != "" {
				if !strings.HasPrefix(strings.ToLower(u), "https://") && !strings.HasPrefix(strings.ToLower(u), "http://") {
					return nil, errArgument("Value does not fall within the expected range.")
				}
				props["ReceiverUrl"] = u
			} else if strParam(body, "ReceiverAssembly") == "" || strParam(body, "ReceiverClass") == "" {
				return nil, errArgument("Either ReceiverUrl or ReceiverAssembly and ReceiverClass must be provided.")
			}
			props["ReceiverAssembly"] = strParam(body, "ReceiverAssembly")
			props["ReceiverClass"] = strParam(body, "ReceiverClass")
			if n, ok := intParam(body, "SequenceNumber"); ok {
				props["SequenceNumber"] = n
			}
			if n, ok := intParam(body, "Synchronization"); ok {
				props["Synchronization"] = n
			}
			er := newEventReceiver(props)
			*rs.receivers = append(*rs.receivers, er)
			return &receiverNode{er: er, rs: rs}, nil
		},
	}
}

func (rs *receiverScope) byID(id string) (any, error) {
	id = strings.Trim(id, "{}")
	for _, er := range *rs.receivers {
		if strings.EqualFold(er.id, id) {
			return &receiverNode{er: er, rs: rs}, nil
		}
	}
	if !isGUID(id) {
		return nil, errBadRequest("Guid should contain 32 digits with 4 dashes (xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx).")
	}
	return nil, errArgument("Event receiver with ID '" + id + "' was not found.")
}

func (n *receiverNode) remove() bool {
	receivers := n.rs.receivers
	for i, x := range *receivers {
		if x == n.er {
			*receivers = append((*receivers)[:i], (*receivers)[i+1:]...)
			return true
		}
	}
	return false
}

const mockReceiverURL = "https://" + WebhookHost + "/api/rer"

func init() {
	onProp("site", "eventreceivers", func(c *ctx, m *model, _ segment) (any, error) {
		seedReceivers(m, "eventReceivers:seeded", &m.eventReceivers, map[string]any{
			"ReceiverName": "WebDeletingReceiver", "EventType": 10201, "ReceiverUrl": mockReceiverURL,
			"Synchronization": 1, "SequenceNumber": 10000,
		})
		return (&receiverScope{uri: m.uri(c), receivers: &m.eventReceivers}).coll(), nil
	})
	onProp("web", "eventreceivers", func(c *ctx, w *web, _ segment) (any, error) {
		seedReceivers(w.m, "eventReceivers:seeded:"+w.id, &w.eventReceivers, map[string]any{
			"ReceiverName": "ListAddedReceiver", "EventType": 10104, "ReceiverUrl": mockReceiverURL,
			"Synchronization": 2, "SequenceNumber": 10000,
		})
		return (&receiverScope{uri: w.uri(c), receivers: &w.eventReceivers}).coll(), nil
	})
	onProp("list", "eventreceivers", func(c *ctx, l *list, _ segment) (any, error) {
		return (&receiverScope{uri: l.uri(c), receivers: listReceivers(c.m, l)}).coll(), nil
	})
	onMethod("coll:eventreceivers", "getbyid", func(c *ctx, cl *coll, s segment) (any, error) {
		return cl.owner.(*receiverScope).byID(s.str("", 0))
	})
	onDelete("eventreceiver", func(c *ctx, n *receiverNode) error {
		if !n.remove() {
			return errArgument("Event receiver with ID '" + n.er.id + "' was not found.")
		}
		return nil
	})
	onMethod("eventreceiver", "deleteobject", func(c *ctx, n *receiverNode, _ segment) (any, error) {
		n.remove()
		return voidResult(c, "DeleteObject"), nil
	})
}
