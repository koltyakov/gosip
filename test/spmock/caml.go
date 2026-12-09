package spmock

import (
	"encoding/xml"
	"fmt"
	"strconv"
	"strings"
)

type camlQuery struct {
	where    *camlNode
	rowLimit int
}

type camlNode struct {
	op       string // And, Or, Eq, Neq, Gt, Geq, Lt, Leq, Contains, BeginsWith, IsNull, IsNotNull, In
	field    string
	values   []string
	children []*camlNode
}

type camlXMLNode struct {
	XMLName  xml.Name
	Attrs    []xml.Attr    `xml:",any,attr"`
	Content  string        `xml:",chardata"`
	Children []camlXMLNode `xml:",any"`
}

func (n *camlXMLNode) child(name string) *camlXMLNode {
	for i := range n.Children {
		if strings.EqualFold(n.Children[i].XMLName.Local, name) {
			return &n.Children[i]
		}
	}
	return nil
}

func (n *camlXMLNode) attr(name string) string {
	for _, a := range n.Attrs {
		if strings.EqualFold(a.Name.Local, name) {
			return a.Value
		}
	}
	return ""
}

func parseCAML(viewXML string) (*camlQuery, error) {
	q := &camlQuery{}
	if strings.TrimSpace(viewXML) == "" {
		return q, nil
	}
	root := &camlXMLNode{}
	if err := xml.Unmarshal([]byte(viewXML), root); err != nil {
		return nil, err
	}
	view := root
	if !strings.EqualFold(root.XMLName.Local, "View") {
		view = &camlXMLNode{Children: []camlXMLNode{*root}}
	}
	if rl := view.child("RowLimit"); rl != nil {
		q.rowLimit, _ = strconv.Atoi(strings.TrimSpace(rl.Content))
	}
	query := view.child("Query")
	if query == nil && strings.EqualFold(root.XMLName.Local, "Query") {
		query = root
	}
	if query == nil {
		return q, nil
	}
	if where := query.child("Where"); where != nil && len(where.Children) > 0 {
		node, err := camlCondition(&where.Children[0])
		if err != nil {
			return nil, err
		}
		q.where = node
	}
	return q, nil
}

func camlCondition(n *camlXMLNode) (*camlNode, error) {
	op := n.XMLName.Local
	node := &camlNode{op: op}
	switch strings.ToLower(op) {
	case "and", "or":
		for i := range n.Children {
			c, err := camlCondition(&n.Children[i])
			if err != nil {
				return nil, err
			}
			node.children = append(node.children, c)
		}
		return node, nil
	}
	if fr := n.child("FieldRef"); fr != nil {
		node.field = fr.attr("Name")
	}
	if v := n.child("Value"); v != nil {
		node.values = append(node.values, strings.TrimSpace(v.Content))
	}
	if vs := n.child("Values"); vs != nil {
		for _, v := range vs.Children {
			node.values = append(node.values, strings.TrimSpace(v.Content))
		}
	}
	if node.field == "" {
		return nil, fmt.Errorf("FieldRef is missing in %s", op)
	}
	return node, nil
}

func (n *camlNode) match(props map[string]any) bool {
	switch strings.ToLower(n.op) {
	case "and":
		for _, c := range n.children {
			if !c.match(props) {
				return false
			}
		}
		return true
	case "or":
		for _, c := range n.children {
			if c.match(props) {
				return true
			}
		}
		return false
	}

	_, actual, _ := lookupProp(props, n.field)
	switch strings.ToLower(n.op) {
	case "isnull":
		return actual == nil || actual == ""
	case "isnotnull":
		return actual != nil && actual != ""
	}
	if len(n.values) == 0 {
		return false
	}
	expected := any(n.values[0])
	if f, err := strconv.ParseFloat(n.values[0], 64); err == nil {
		if _, ok := toFloat(actual); ok {
			expected = f
		}
	}
	str := strings.ToLower(fmt.Sprint(actual))
	switch strings.ToLower(n.op) {
	case "eq":
		return compareValues(actual, expected) == 0
	case "neq":
		return compareValues(actual, expected) != 0
	case "gt":
		return compareValues(actual, expected) > 0
	case "geq":
		return compareValues(actual, expected) >= 0
	case "lt":
		return compareValues(actual, expected) < 0
	case "leq":
		return compareValues(actual, expected) <= 0
	case "contains":
		return strings.Contains(str, strings.ToLower(n.values[0]))
	case "beginswith":
		return strings.HasPrefix(str, strings.ToLower(n.values[0]))
	case "in":
		for _, v := range n.values {
			if strings.EqualFold(fmt.Sprint(actual), v) {
				return true
			}
		}
	}
	return false
}
