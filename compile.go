package sieve

import (
	"errors"
	"slices"
	"strings"
)

// Filter is a compiled filter expression. It is immutable and safe for
// concurrent use.
type Filter struct {
	schema *Schema
	expr   *expr // nil for a blank filter
	root   node
}

type nodeKind uint8

const (
	nodeAnd nodeKind = iota
	nodeOr
	nodePred
)

// node is a filter without negations: they are pushed down to the
// predicates, where null is handled. That way a predicate that is NULL in
// SQL and one that is false have the same effect. An AND without kids is
// true.
type node struct {
	kind nodeKind
	kids []node
	pred pred
}

type op uint8

// Operators in pairs of opposites, so op^1 is the opposite of op.
const (
	opEq op = iota
	opNe
	opLt
	opGe
	opGt
	opLe
	opLike
	opUnlike
	opPresent // no opposite
)

var compareOps = map[Ops]op{Eq: opEq, Has: opEq, Ne: opNe, Lt: opLt, Le: opLe, Gt: opGt, Ge: opGe}

// pred is a test of one field. It is false for null and, if negated, true
// for null.
type pred struct {
	field *field
	key   string // the key in a map; empty for the field itself
	op    op
	neg   bool
	val   value
	like  []string // the text around the wildcards, for opLike and opUnlike
}

// Compile parses a filter and checks it against the schema. A blank filter
// matches everything. The error is an [*Error] and can be returned to the
// client.
func (s *Schema) Compile(filter string) (*Filter, error) {
	e, err := parse(filter, s.limits)
	if err != nil {
		return nil, err
	}
	f := &Filter{schema: s, expr: e}
	if e != nil {
		c := compiler{schema: s}
		if f.root, err = c.compile(e, false); err != nil {
			return nil, err
		}
	}
	return f, nil
}

// String returns the filter in canonical form, with every AND spelled out
// and every OR inside an AND in parentheses: "a b OR c" becomes
// "a AND (b OR c)". It compiles to the same filter, unless the added
// characters exceed a limit. A blank filter is the empty string.
func (f *Filter) String() string {
	if f == nil || f.expr == nil {
		return ""
	}
	var b strings.Builder
	format(&b, f.expr)
	return b.String()
}

type compiler struct {
	schema    *Schema
	terms     int
	wildcards int
}

func (c *compiler) compile(e *expr, neg bool) (node, error) {
	switch e.kind {
	case exprNot:
		return c.compile(&e.kids[0], !neg)
	case exprAnd, exprOr:
		n := node{kind: nodeAnd, kids: make([]node, len(e.kids))}
		if (e.kind == exprOr) != neg {
			n.kind = nodeOr
		}
		for i := range e.kids {
			var err error
			if n.kids[i], err = c.compile(&e.kids[i], neg); err != nil {
				return node{}, err
			}
		}
		return n, nil
	}
	if len(e.path) == 0 {
		return c.bare(e, neg)
	}
	if err := c.count(e, 1); err != nil {
		return node{}, err
	}
	p, err := c.pred(e)
	if err != nil {
		return node{}, err
	}
	p.neg = p.neg != neg
	return node{kind: nodePred, pred: p}, nil
}

func (c *compiler) count(e *expr, terms int) error {
	if c.terms += terms; c.terms > c.schema.limits.Terms {
		return fail(e.pos, ErrLimit, "the filter has more than %d terms, counting a bare literal once per searched field", c.schema.limits.Terms)
	}
	return nil
}

// bare compiles a literal without a field: some searched field contains it.
func (c *compiler) bare(e *expr, neg bool) (node, error) {
	search := c.schema.search
	text := e.lit.parts[0]
	switch {
	case len(search) == 0:
		return node{}, fail(e.pos, ErrUnsupported, "%s stands alone; write a field, an operator and a value", excerpt(e.lit.raw()))
	case e.lit.wild():
		return node{}, fail(e.pos, ErrValue, "a wildcard needs a field, as in name = \"a*\"")
	case text == "":
		return node{}, fail(e.pos, ErrValue, "the text to search for is empty")
	}
	if err := c.count(e, len(search)); err != nil {
		return node{}, err
	}
	n := node{kind: nodeOr, kids: make([]node, len(search))}
	if neg {
		n.kind = nodeAnd
	}
	for i, f := range search {
		n.kids[i] = node{kind: nodePred, pred: pred{field: f, op: opLike, neg: neg, like: []string{"", text, ""}}}
	}
	return n, nil
}

func (c *compiler) pred(e *expr) (pred, error) {
	f, key, err := c.resolve(e)
	if err != nil {
		return pred{}, err
	}
	p := pred{field: f, key: key}
	lit := &e.lit
	if f.Type == StringMap && key == "" && e.op != Has {
		return p, fail(e.pos, ErrOperator, "%s is a map; compare one of its keys, as in %s.key = \"value\"", f.Name, f.Name)
	}
	if f.Ops&e.op == 0 {
		return p, fail(e.pos, ErrOperator, "%s does not support %s; it supports %s", f.Name, e.op, f.Ops)
	}
	if e.op == Has && lit.any() {
		p.op = opPresent
		return p, nil
	}
	if !lit.quoted && lit.raw() == "null" {
		return p, fail(lit.pos, ErrUnsupported, "null is not a value; use NOT %s:* to match what is not set, or quote it", f.Name)
	}
	if f.Type == StringMap && key == "" {
		p.key, err = mapKey(lit)
		p.op = opPresent
		return p, err
	}
	p.op = compareOps[e.op]
	if lit.wild() {
		switch {
		case f.Type != String && f.Type != StringList && f.Type != StringMap:
			return p, fail(lit.pos, ErrValue, "wildcards work on strings only and %s has type %s", f.Name, f.Type)
		case e.op&(Eq|Ne|Has) == 0:
			return p, fail(lit.pos, ErrValue, `a wildcard cannot be used with %s; write \* in quotes for a star`, e.op)
		}
		if c.wildcards += len(lit.parts) - 1; c.wildcards > c.schema.limits.Wildcards {
			return p, fail(lit.pos, ErrLimit, "the filter has more than %d wildcards", c.schema.limits.Wildcards)
		}
		p.op += opLike - opEq
		p.like = lit.parts
	} else if p.val, err = c.value(f, lit); err != nil {
		return p, err
	}
	// "a != 42" is true unless a is 42, so also for null. AIP-160 skips an
	// entry whose map lacks the key, even for !=.
	if key == "" && (p.op == opNe || p.op == opUnlike) {
		p.op ^= 1
		p.neg = true
	}
	return p, nil
}

// resolve finds the field a path names, and the key if it leads into a map.
func (c *compiler) resolve(e *expr) (*field, string, error) {
	fields := c.schema.byName
	names := make([]string, len(e.path))
	plain := len(e.path) // steps before the first quoted one
	for i := range e.path {
		names[i] = e.path[i].raw()
		if e.path[i].quoted {
			plain = min(plain, i)
		}
	}
	if plain == len(names) {
		if f := fields[strings.Join(names, ".")]; f != nil {
			return f, "", nil
		}
	}
	for n := 1; n < len(names) && n <= plain; n++ {
		f := fields[strings.Join(names[:n], ".")]
		if f == nil {
			continue
		}
		pos := e.path[n].pos
		switch {
		case f.Type != StringMap:
			return nil, "", fail(pos, ErrField, "%s has type %s and no fields", f.Name, f.Type)
		case n+1 < len(names):
			return nil, "", fail(pos, ErrField, "a key of %s that contains dots must be quoted, as in %s.\"a.b\"", f.Name, f.Name)
		}
		key, err := mapKey(&e.path[n])
		return f, key, err
	}
	return nil, "", fail(e.pos, ErrField, "unknown field %s", excerpt(strings.Join(names, ".")))
}

func mapKey(l *literal) (string, error) {
	switch {
	case l.wild():
		return "", fail(l.pos, ErrUnsupported, "a wildcard cannot be used in a map key")
	case l.parts[0] == "":
		return "", fail(l.pos, ErrValue, "the map key is empty")
	}
	return l.parts[0], nil
}

var valueForms = map[Type]string{
	Int:       "an integer, such as 42",
	Float:     "a number, such as 2.5 or 1e9",
	Bool:      "true or false",
	Timestamp: `an RFC 3339 timestamp, such as "2026-01-31T09:30:00Z"`,
	Duration:  "a number of seconds, such as 1.5s",
}

func (c *compiler) value(f *field, lit *literal) (value, error) {
	text := lit.parts[0]
	if f.Type == Enum && !slices.Contains(f.Values, text) {
		// The allowed values are listed if they are few.
		if all := strings.Join(f.Values, ", "); len(all) <= 200 {
			return value{}, fail(lit.pos, ErrValue, "%s is not a value of %s; use one of %s", excerpt(text), f.Name, all)
		}
		return value{}, fail(lit.pos, ErrValue, "%s is not a value of %s", excerpt(text), f.Name)
	}
	v, err := parseValue(f.Type, text)
	switch {
	case err == nil:
		return v, nil
	case errors.Is(err, errRange):
		return v, fail(lit.pos, ErrValue, "%s is out of range for %s", excerpt(text), f.Name)
	case errors.Is(err, errFraction):
		return v, fail(lit.pos, ErrValue, "%s has too many decimals for %s: a timestamp has 6, a duration 9", excerpt(text), f.Name)
	}
	return v, fail(lit.pos, ErrValue, "%s does not fit %s; expected %s", excerpt(text), f.Name, valueForms[f.Type])
}
