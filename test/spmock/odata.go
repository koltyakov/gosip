package spmock

import (
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

/* $select / $expand */

type selectTree struct {
	all      bool
	children map[string]*selectTree
}

func newSelectTree() *selectTree { return &selectTree{children: map[string]*selectTree{}} }

func (t *selectTree) add(path string) {
	cur := t
	for part := range strings.SplitSeq(path, "/") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part == "*" {
			cur.all = true
			continue
		}
		next := cur.lookup(part)
		if next == nil {
			next = newSelectTree()
			cur.children[part] = next
		}
		cur = next
	}
}

func (t *selectTree) lookup(name string) *selectTree {
	if c, ok := t.children[name]; ok {
		return c
	}
	for k, c := range t.children {
		if strings.EqualFold(k, name) {
			return c
		}
	}
	return nil
}

func (t *selectTree) includes(name string) bool {
	return t.all || t.lookup(name) != nil
}

// child returns a nested select tree, nil means everything is selected
func (t *selectTree) child(name string) *selectTree {
	c := t.lookup(name)
	if c == nil || (len(c.children) == 0 && !c.all) {
		return nil
	}
	return c
}

func parseSelect(q string) *selectTree {
	if strings.TrimSpace(q) == "" {
		return nil
	}
	t := newSelectTree()
	for part := range strings.SplitSeq(q, ",") {
		t.add(part)
	}
	if t.all && len(t.children) == 0 {
		return nil
	}
	return t
}

func parseExpand(q string) *selectTree {
	if strings.TrimSpace(q) == "" {
		return nil
	}
	t := newSelectTree()
	for part := range strings.SplitSeq(q, ",") {
		t.add(part)
	}
	return t
}

/* Collection queries: $filter, $orderby, $skiptoken, $top */

func (c *ctx) queryCollection(cl *coll) ([]entity, string, error) {
	items := append([]entity(nil), cl.items...)

	if f := strings.TrimSpace(c.query.Get("$filter")); f != "" {
		pred, err := parseFilter(f)
		if err != nil {
			return nil, "", errBadRequest("The expression \"" + f + "\" is not valid. " + err.Error())
		}
		filtered := items[:0]
		for _, e := range items {
			if pred(e.props(c)) {
				filtered = append(filtered, e)
			}
		}
		items = filtered
	}

	if ob := strings.TrimSpace(c.query.Get("$orderby")); ob != "" {
		type key struct {
			field string
			desc  bool
		}
		var keys []key
		for part := range strings.SplitSeq(ob, ",") {
			fields := strings.Fields(part)
			if len(fields) == 0 {
				continue
			}
			keys = append(keys, key{field: fields[0], desc: len(fields) > 1 && strings.EqualFold(fields[1], "desc")})
		}
		propsCache := make(map[entity]map[string]any, len(items))
		props := func(e entity) map[string]any {
			if p, ok := propsCache[e]; ok {
				return p
			}
			p := e.props(c)
			propsCache[e] = p
			return p
		}
		sort.SliceStable(items, func(i, j int) bool {
			for _, k := range keys {
				_, a, _ := lookupProp(props(items[i]), k.field)
				_, b, _ := lookupProp(props(items[j]), k.field)
				cmp := compareValues(a, b)
				if cmp == 0 {
					continue
				}
				if k.desc {
					return cmp > 0
				}
				return cmp < 0
			}
			return false
		})
	}

	if cl.pageID != nil {
		if token := c.query.Get("$skiptoken"); token != "" {
			vals, _ := url.ParseQuery(token)
			after, _ := strconv.Atoi(vals.Get("p_ID"))
			kept := items[:0]
			for _, e := range items {
				if cl.pageID(e) > after {
					kept = append(kept, e)
				}
			}
			items = kept
		}
	}

	next := ""
	if top := c.query.Get("$top"); top != "" {
		n, err := strconv.Atoi(top)
		if err != nil || n < 0 {
			return nil, "", errBadRequest("Invalid $top value")
		}
		if len(items) > n {
			if cl.pageID != nil && n > 0 {
				q := url.Values{}
				for k, v := range c.query {
					q[k] = v
				}
				q.Set("$skiptoken", "Paged=TRUE&p_ID="+strconv.Itoa(cl.pageID(items[n-1])))
				next = "https://" + c.site.Host + c.r.URL.EscapedPath() + "?" + q.Encode()
			}
			items = items[:n]
		}
	}

	return items, next, nil
}

func compareValues(a, b any) int {
	if a == nil && b == nil {
		return 0
	}
	if a == nil {
		return -1
	}
	if b == nil {
		return 1
	}
	if fa, ok := toFloat(a); ok {
		if fb, ok := toFloat(b); ok {
			switch {
			case fa < fb:
				return -1
			case fa > fb:
				return 1
			}
			return 0
		}
	}
	if ta, ok := a.(time.Time); ok {
		if tb, ok := b.(time.Time); ok {
			return ta.Compare(tb)
		}
	}
	sa, sb := strings.ToLower(fmt.Sprint(a)), strings.ToLower(fmt.Sprint(b))
	return strings.Compare(sa, sb)
}

func toFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case float64:
		return t, true
	case bool:
		if t {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

/* $filter parser */

type predicate func(props map[string]any) bool
type operand func(props map[string]any) any

type filterParser struct {
	toks []string
	pos  int
}

func parseFilter(expr string) (predicate, error) {
	toks, err := tokenizeFilter(expr)
	if err != nil {
		return nil, err
	}
	p := &filterParser{toks: toks}
	pred, err := p.parseOr()
	if err != nil {
		return nil, err
	}
	if p.pos != len(p.toks) {
		return nil, fmt.Errorf("unexpected token %q", p.toks[p.pos])
	}
	return pred, nil
}

func tokenizeFilter(s string) ([]string, error) {
	var toks []string
	for i := 0; i < len(s); {
		ch := s[i]
		switch ch {
		case ' ', '\t':
			i++
		case '(', ')', ',':
			toks = append(toks, string(ch))
			i++
		case '\'':
			j := i + 1
			for ; j < len(s); j++ {
				if s[j] == '\'' {
					if j+1 < len(s) && s[j+1] == '\'' {
						j++
						continue
					}
					break
				}
			}
			if j >= len(s) {
				return nil, fmt.Errorf("unterminated string literal")
			}
			toks = append(toks, s[i:j+1])
			i = j + 1
		default:
			j := i
			for j < len(s) && s[j] != ' ' && s[j] != '(' && s[j] != ')' && s[j] != ',' {
				if s[j] == '\'' { // datetime'...', guid'...'
					k := strings.IndexByte(s[j+1:], '\'')
					if k < 0 {
						return nil, fmt.Errorf("unterminated literal")
					}
					j += k + 2
					continue
				}
				j++
			}
			toks = append(toks, s[i:j])
			i = j
		}
	}
	return toks, nil
}

func (p *filterParser) peek() string {
	if p.pos < len(p.toks) {
		return p.toks[p.pos]
	}
	return ""
}

func (p *filterParser) next() string {
	t := p.peek()
	p.pos++
	return t
}

func (p *filterParser) parseOr() (predicate, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for strings.EqualFold(p.peek(), "or") {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		l := left
		left = func(m map[string]any) bool { return l(m) || right(m) }
	}
	return left, nil
}

func (p *filterParser) parseAnd() (predicate, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for strings.EqualFold(p.peek(), "and") {
		p.next()
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		l := left
		left = func(m map[string]any) bool { return l(m) && right(m) }
	}
	return left, nil
}

func (p *filterParser) parseUnary() (predicate, error) {
	if strings.EqualFold(p.peek(), "not") {
		p.next()
		inner, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return func(m map[string]any) bool { return !inner(m) }, nil
	}
	if p.peek() == "(" {
		p.next()
		inner, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.next() != ")" {
			return nil, fmt.Errorf("missing closing parenthesis")
		}
		return inner, nil
	}
	return p.parseComparison()
}

func (p *filterParser) parseComparison() (predicate, error) {
	left, isFunc, err := p.parseOperand()
	if err != nil {
		return nil, err
	}
	op := strings.ToLower(p.peek())
	switch op {
	case "eq", "ne", "gt", "ge", "lt", "le":
		p.next()
	default:
		if isFunc {
			return func(m map[string]any) bool { b, _ := left(m).(bool); return b }, nil
		}
		return nil, fmt.Errorf("comparison operator expected")
	}
	right, _, err := p.parseOperand()
	if err != nil {
		return nil, err
	}
	return func(m map[string]any) bool {
		a, b := left(m), right(m)
		var cmp int
		if sa, ok := a.(string); ok {
			if sb, ok := b.(string); ok {
				cmp = strings.Compare(strings.ToLower(sa), strings.ToLower(sb))
			} else {
				cmp = compareValues(a, b)
			}
		} else {
			cmp = compareValues(a, b)
		}
		switch op {
		case "eq":
			return cmp == 0
		case "ne":
			return cmp != 0
		case "gt":
			return cmp > 0
		case "ge":
			return cmp >= 0
		case "lt":
			return cmp < 0
		}
		return cmp <= 0
	}, nil
}

func (p *filterParser) parseOperand() (operand, bool, error) {
	tok := p.next()
	if tok == "" {
		return nil, false, fmt.Errorf("operand expected")
	}
	lower := strings.ToLower(tok)

	// functions
	if p.peek() == "(" {
		p.next()
		var args []operand
		for p.peek() != ")" {
			a, _, err := p.parseOperand()
			if err != nil {
				return nil, false, err
			}
			args = append(args, a)
			if p.peek() == "," {
				p.next()
			}
			if p.peek() == "" {
				return nil, false, fmt.Errorf("missing closing parenthesis")
			}
		}
		p.next()
		str := func(o operand, m map[string]any) string { return strings.ToLower(fmt.Sprint(o(m))) }
		switch lower {
		case "substringof":
			if len(args) != 2 {
				return nil, false, fmt.Errorf("substringof expects 2 arguments")
			}
			return func(m map[string]any) any { return strings.Contains(str(args[1], m), str(args[0], m)) }, true, nil
		case "startswith":
			if len(args) != 2 {
				return nil, false, fmt.Errorf("startswith expects 2 arguments")
			}
			return func(m map[string]any) any { return strings.HasPrefix(str(args[0], m), str(args[1], m)) }, true, nil
		}
		return nil, false, fmt.Errorf("unsupported function %s", tok)
	}

	switch {
	case strings.HasPrefix(tok, "'"):
		v := strings.ReplaceAll(tok[1:len(tok)-1], "''", "'")
		return func(map[string]any) any { return v }, false, nil
	case strings.HasPrefix(lower, "datetime'"):
		t, err := time.Parse(time.RFC3339, strings.TrimSuffix(tok[9:], "'"))
		if err != nil {
			return nil, false, err
		}
		return func(map[string]any) any { return t }, false, nil
	case strings.HasPrefix(lower, "guid'"):
		v := strings.TrimSuffix(tok[5:], "'")
		return func(map[string]any) any { return v }, false, nil
	case lower == "true" || lower == "false":
		v := lower == "true"
		return func(map[string]any) any { return v }, false, nil
	case lower == "null":
		return func(map[string]any) any { return nil }, false, nil
	}
	if n, err := strconv.ParseFloat(tok, 64); err == nil {
		return func(map[string]any) any { return n }, false, nil
	}

	// Property path, e.g. Title or Author/Title
	path := strings.Split(tok, "/")
	return func(m map[string]any) any {
		var cur any = m
		for _, part := range path {
			mm, ok := cur.(map[string]any)
			if !ok {
				return nil
			}
			_, v, ok := lookupProp(mm, part)
			if !ok {
				return nil
			}
			cur = v
		}
		if t, ok := cur.(time.Time); ok {
			return t
		}
		return cur
	}, false, nil
}
