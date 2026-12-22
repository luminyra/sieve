package sieve

import (
	"cmp"
	"errors"
	"fmt"
	"reflect"
	"strings"
)

// Match reports whether a row matches. The lookup returns the value of a
// declared field by its name, or nil if it is null or missing; it is called
// for each term that has to be looked at. A string map is looked up as a
// whole, not by key.
//
// Pointers and driver.Valuer implementations such as sql.Null are followed.
// Integers of any size match Int, and an integral float64 does too, as JSON
// decodes to it. A Timestamp or Duration can also be a string in the form
// filters use. Any other value fails with [ErrRow].
func (f *Filter) Match(lookup func(field string) any) (bool, error) {
	return f.match(func(fd *field) (any, error) { return lookup(fd.Name), nil })
}

// MatchValue is [Filter.Match] for a struct, a pointer to one, or a
// map[string]any such as decoded JSON.
//
// A struct field is found by its sieve tag, else by the name in its json
// tag, else by its Go name. A dotted name such as "author.name" leads through
// nested structs or maps, and is null if one on the way is nil. A key missing
// from a map is null; a struct type that lacks a declared field fails with
// [ErrRow], whether the filter uses the field or not.
func (f *Filter) MatchValue(row any) (bool, error) {
	if m, ok := row.(map[string]any); ok {
		return f.match(func(fd *field) (any, error) { return walkMap(m, fd) })
	}
	rv := reflect.ValueOf(row)
	for rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return false, fmt.Errorf("%w: need a struct or a map[string]any, not %T", ErrRow, row)
	}
	if f == nil || f.schema == nil {
		return false, ErrNotCompiled
	}
	plan, ok := f.schema.plans.Load(rv.Type())
	if !ok {
		plan, _ = f.schema.plans.LoadOrStore(rv.Type(), f.schema.plan(rv.Type()))
	}
	p := plan.(rowPlan)
	if p.err != nil {
		return false, p.err
	}
	return f.match(func(fd *field) (any, error) { return walkStruct(rv, p.index[fd.index]), nil })
}

func walkMap(m map[string]any, fd *field) (any, error) {
	last := len(fd.path) - 1
	for _, name := range fd.path[:last] {
		next, ok := m[name].(map[string]any)
		if !ok && m[name] != nil {
			return nil, fmt.Errorf("%w: field %q leads through a %T", ErrRow, fd.Name, m[name])
		}
		m = next
	}
	return m[fd.path[last]], nil
}

// rowPlan holds, for each field of a schema, the steps to it in a struct
// type.
type rowPlan struct {
	index [][]int
	err   error
}

func (s *Schema) plan(t reflect.Type) rowPlan {
	p := rowPlan{index: make([][]int, len(s.fields))}
	for i, fd := range s.fields {
		at := t
		for _, name := range fd.path {
			for at.Kind() == reflect.Pointer {
				at = at.Elem()
			}
			var step *reflect.StructField
			if at.Kind() == reflect.Struct {
				step = findField(at, name)
			}
			if step == nil {
				return rowPlan{err: fmt.Errorf("%w: %s has no single field for %q", ErrRow, t, fd.Name)}
			}
			p.index[i] = append(p.index[i], step.Index...)
			at = step.Type
		}
	}
	return p
}

// findField returns the exported field called name, or nil if there is none
// or no single shallowest one.
func findField(t reflect.Type, name string) *reflect.StructField {
	var found *reflect.StructField
	unique := false
	for _, sf := range reflect.VisibleFields(t) {
		if !sf.IsExported() || rowName(sf) != name {
			continue
		}
		switch {
		case found == nil || len(sf.Index) < len(found.Index):
			found, unique = &sf, true
		case len(sf.Index) == len(found.Index):
			unique = false
		}
	}
	if !unique {
		return nil
	}
	return found
}

func rowName(sf reflect.StructField) string {
	if tag, ok := sf.Tag.Lookup("sieve"); ok {
		return tag
	}
	if tag, _, _ := strings.Cut(sf.Tag.Get("json"), ","); tag != "" && tag != "-" {
		return tag
	}
	return sf.Name
}

func walkStruct(rv reflect.Value, index []int) any {
	for _, i := range index {
		for rv.Kind() == reflect.Pointer {
			if rv.IsNil() {
				return nil
			}
			rv = rv.Elem()
		}
		rv = rv.Field(i)
	}
	return rv.Interface()
}

type getter func(*field) (any, error)

func (f *Filter) match(get getter) (bool, error) {
	if f == nil || f.schema == nil {
		return false, ErrNotCompiled
	}
	return f.root.match(get)
}

func (n *node) match(get getter) (bool, error) {
	if n.kind == nodePred {
		return n.pred.match(get)
	}
	for i := range n.kids {
		ok, err := n.kids[i].match(get)
		if err != nil {
			return false, err
		}
		if ok == (n.kind == nodeOr) {
			return ok, nil
		}
	}
	return n.kind == nodeAnd, nil
}

func (p *pred) match(get getter) (bool, error) {
	raw, err := get(p.field)
	if err != nil {
		return false, err
	}
	v, err := settle(p.field.Type, raw)
	if err != nil {
		return false, fmt.Errorf("%w: field %q: %w", ErrRow, p.field.Name, err)
	}
	ok := false
	switch p.field.Type {
	case StringList:
		ok, err = p.list(v)
	case StringMap:
		ok, err = p.mapping(v)
	default:
		var x value
		x, err = scalar(p.field.Type, v)
		ok = err == nil && !x.null && p.test(&x)
	}
	if err != nil {
		if errors.Is(err, errType) {
			return false, fmt.Errorf("%w: field %q is a %T, not a %s", ErrRow, p.field.Name, raw, p.field.Type)
		}
		return false, fmt.Errorf("%w: field %q: %w", ErrRow, p.field.Name, err)
	}
	return ok != p.neg, nil
}

// test compares a value that is not null.
func (p *pred) test(x *value) bool {
	var c int
	switch {
	case p.op == opPresent:
		return true
	case p.op >= opLike:
		return like(p.like, x.s) == (p.op == opLike)
	case p.field.Type == Float:
		c = cmp.Compare(x.f, p.val.f)
	case p.field.Type >= Enum || p.field.Type == String:
		c = strings.Compare(x.s, p.val.s)
	default:
		c = cmp.Compare(x.i, p.val.i)
	}
	switch p.op {
	case opEq:
		return c == 0
	case opNe:
		return c != 0
	case opLt:
		return c < 0
	case opGe:
		return c >= 0
	case opGt:
		return c > 0
	}
	return c <= 0
}

// list reports whether an element passes the test, or whether there is any.
func (p *pred) list(v any) (bool, error) {
	if v == nil {
		return false, nil
	}
	if list, ok := v.([]string); ok {
		for _, s := range list {
			if p.test(&value{s: s}) {
				return true, nil
			}
		}
		return false, nil
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Slice {
		return false, errType
	}
	found := false
	for i := range rv.Len() {
		s, ok := text(rv.Index(i))
		if !ok {
			return false, errType
		}
		found = found || p.test(&value{s: s})
	}
	return found, nil
}

func (p *pred) mapping(v any) (bool, error) {
	if v == nil {
		return false, nil
	}
	m, ok := v.(map[string]string)
	if !ok {
		return p.anyMap(reflect.ValueOf(v))
	}
	if p.key == "" {
		return len(m) > 0, nil
	}
	s, ok := m[p.key]
	return ok && p.test(&value{s: s}), nil
}

func (p *pred) anyMap(rv reflect.Value) (bool, error) {
	if rv.Kind() != reflect.Map || rv.Type().Key().Kind() != reflect.String {
		return false, errType
	}
	if p.key == "" {
		return rv.Len() > 0, nil
	}
	e := rv.MapIndex(reflect.ValueOf(p.key).Convert(rv.Type().Key()))
	if !e.IsValid() {
		return false, nil
	}
	s, ok := text(e)
	if !ok {
		return false, errType
	}
	return p.test(&value{s: s}), nil
}

// text returns the string in v, which may be inside an interface.
func text(v reflect.Value) (string, bool) {
	if v.Kind() == reflect.Interface {
		v = v.Elem()
	}
	return v.String(), v.Kind() == reflect.String
}

// like matches s against text with a wildcard between each two parts. It
// takes the leftmost occurrence of each part, so it never backtracks.
func like(parts []string, s string) bool {
	last := len(parts) - 1
	s, ok := strings.CutPrefix(s, parts[0])
	if !ok {
		return false
	}
	if s, ok = strings.CutSuffix(s, parts[last]); !ok {
		return false
	}
	for _, part := range parts[1:last] {
		if _, s, ok = strings.Cut(s, part); !ok {
			return false
		}
	}
	return true
}
