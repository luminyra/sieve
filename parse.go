package sieve

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

type exprKind uint8

const (
	exprTerm exprKind = iota
	exprAnd
	exprOr
	exprNot
)

// expr is a parsed filter. Groups are flat: no AND holds an AND directly,
// and no OR an OR.
type expr struct {
	kind exprKind
	kids []expr    // of a group or a negation
	path []literal // the field of a term; empty for a bare literal
	op   Ops       // the operator of a term with a field
	lit  literal   // the value of a term
	pos  int
}

// literal is a value or one step of a field path.
type literal struct {
	parts  []string // the text around each wildcard; one part means none
	quoted bool
	pos    int
}

func (l *literal) wild() bool { return len(l.parts) > 1 }

// any reports whether the literal is a single wildcard.
func (l *literal) any() bool { return len(l.parts) == 2 && l.parts[0] == "" && l.parts[1] == "" }

// raw is the text with wildcards as stars.
func (l *literal) raw() string { return strings.Join(l.parts, "*") }

// parser reads the grammar of AIP-160 by recursive descent. Only
// parentheses recurse, and their depth is limited.
type parser struct {
	src    string
	i      int
	limits Limits
	terms  int
}

// parse returns the expression in src, or nil if src is blank.
func parse(src string, limits Limits) (*expr, error) {
	if len(src) > limits.Length {
		return nil, fail(limits.Length, ErrLimit, "the filter is longer than %d bytes", limits.Length)
	}
	for i, r := range src {
		if r == utf8.RuneError {
			if _, size := utf8.DecodeRuneInString(src[i:]); size == 1 {
				return nil, fail(i, ErrSyntax, "the filter is not valid UTF-8")
			}
		}
		if r == 0 {
			return nil, fail(i, ErrSyntax, "the filter contains a NUL character")
		}
	}
	p := &parser{src: src, limits: limits}
	p.space()
	if p.done() {
		return nil, nil
	}
	e, err := p.expression(0)
	if err != nil {
		return nil, err
	}
	if !p.done() {
		return nil, fail(p.i, ErrSyntax, "')' has no matching '('")
	}
	return &e, nil
}

func (p *parser) done() bool { return p.i == len(p.src) }

// at reports whether the next byte is c.
func (p *parser) at(c byte) bool { return p.i < len(p.src) && p.src[p.i] == c }

// space skips white space and reports whether there was any.
func (p *parser) space() bool {
	start := p.i
	for p.i < len(p.src) && isSpace(p.src[p.i]) {
		p.i++
	}
	return p.i > start
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }

// word returns the unquoted text at the current position, up to a dot.
func (p *parser) word() string {
	end := p.i
	for end < len(p.src) {
		if c := p.src[end]; c < utf8.RuneSelf {
			if !isText(c) {
				break
			}
			end++
			continue
		}
		r, size := utf8.DecodeRuneInString(p.src[end:])
		if !unicode.In(r, unicode.L, unicode.M, unicode.N, unicode.So) {
			break
		}
		end += size
	}
	return p.src[p.i:end]
}

func isText(c byte) bool {
	return isNameByte(c) || c == '-' || c == '+' || c == '*' || c == '/' || c == '@'
}

func isNameByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_'
}

func isKeyword(s string) bool { return s == "AND" || s == "OR" || s == "NOT" }

// unexpected describes the character at the current position.
func (p *parser) unexpected() error {
	if p.done() {
		return fail(p.i, ErrSyntax, "the filter ends where a term is expected")
	}
	rest := p.src[p.i:]
	r, _ := utf8.DecodeRuneInString(rest)
	hint := ""
	switch {
	case strings.HasPrefix(rest, "&&"):
		hint = "; write AND"
	case strings.HasPrefix(rest, "||"):
		hint = "; write OR"
	case r == '!':
		hint = "; write NOT or -"
	case r == '[':
		hint = "; elements cannot be addressed by index, use the : operator"
	case strings.ContainsRune("=<>:", r):
		hint = "; an operator needs a field before it"
	case r != '.' && r != ',' && r != ')':
		hint = "; put values with special characters in quotes"
	}
	return fail(p.i, ErrSyntax, "unexpected %q%s", r, hint)
}

// expression reads sequences joined by AND, up to a closing parenthesis or
// the end. A sequence, terms separated by white space, is an AND too.
func (p *parser) expression(depth int) (expr, error) {
	var items []expr
	for {
		item, err := p.factor(depth)
		if err != nil {
			return expr{}, err
		}
		items = append(items, item)
		spaced := p.space()
		if p.done() || p.at(')') {
			return group(exprAnd, items), nil
		}
		if !spaced {
			if p.at('(') || p.at('"') || p.at('\'') || p.word() != "" {
				return expr{}, fail(p.i, ErrSyntax, "terms must be separated by white space")
			}
			return expr{}, p.unexpected()
		}
		if p.word() == "AND" {
			if err := p.keyword("AND"); err != nil {
				return expr{}, err
			}
		}
	}
}

// factor reads terms joined by OR, which binds tighter than AND.
func (p *parser) factor(depth int) (expr, error) {
	var items []expr
	for {
		item, err := p.term(depth)
		if err != nil {
			return expr{}, err
		}
		items = append(items, item)
		end := p.i
		if !p.space() || p.word() != "OR" {
			p.i = end
			return group(exprOr, items), nil
		}
		if err := p.keyword("OR"); err != nil {
			return expr{}, err
		}
	}
}

// group joins items, merging groups of the same kind.
func group(kind exprKind, items []expr) expr {
	if len(items) == 1 {
		return items[0]
	}
	kids := make([]expr, 0, len(items))
	for _, item := range items {
		if item.kind == kind {
			kids = append(kids, item.kids...)
		} else {
			kids = append(kids, item)
		}
	}
	return expr{kind: kind, kids: kids, pos: items[0].pos}
}

// keyword consumes word, which must be followed by white space and a term.
func (p *parser) keyword(word string) error {
	pos := p.i
	p.i += len(word)
	if !p.space() && !p.done() {
		return fail(p.i, ErrSyntax, "%s must be followed by white space", word)
	}
	if p.done() || p.at(')') {
		return fail(pos, ErrSyntax, "%s needs a term after it", word)
	}
	return nil
}

// term reads an optional negation and a comparison, a bare literal or a
// parenthesized expression.
func (p *parser) term(depth int) (expr, error) {
	pos := p.i
	switch {
	case p.at('-'):
		p.i++
		if p.done() || isSpace(p.src[p.i]) {
			return expr{}, fail(pos, ErrSyntax, "'-' must stand directly before the term it negates")
		}
	case p.word() == "NOT":
		if err := p.keyword("NOT"); err != nil {
			return expr{}, err
		}
	default:
		return p.simple(depth)
	}
	if p.at('-') || p.word() == "NOT" {
		return expr{}, fail(p.i, ErrSyntax, "a term can be negated once; use parentheses to negate it again")
	}
	e, err := p.simple(depth)
	if err != nil {
		return expr{}, err
	}
	return expr{kind: exprNot, kids: []expr{e}, pos: pos}, nil
}

func (p *parser) simple(depth int) (expr, error) {
	if !p.at('(') {
		return p.restriction()
	}
	pos := p.i
	if depth == p.limits.Depth {
		return expr{}, fail(pos, ErrLimit, "parentheses are nested more than %d deep", p.limits.Depth)
	}
	p.i++
	p.space()
	if p.done() {
		return expr{}, fail(pos, ErrSyntax, "'(' has no matching ')'")
	}
	if p.at(')') {
		return expr{}, fail(pos, ErrSyntax, "the parentheses are empty")
	}
	e, err := p.expression(depth + 1)
	if err != nil {
		return expr{}, err
	}
	if p.done() {
		return expr{}, fail(pos, ErrSyntax, "'(' has no matching ')'")
	}
	p.i++
	return e, nil
}

// restriction reads a field, an operator and a value, or a bare literal.
func (p *parser) restriction() (expr, error) {
	pos := p.i
	if p.terms++; p.terms > p.limits.Terms {
		return expr{}, fail(pos, ErrLimit, "the filter has more than %d terms", p.limits.Terms)
	}
	path, err := p.member()
	if err != nil {
		return expr{}, err
	}
	end := p.i
	p.space()
	op := p.comparator()
	if op == 0 {
		p.i = end
		return p.bare(path, pos)
	}
	if path[0].quoted {
		return expr{}, fail(pos, ErrSyntax, "a field name is written without quotes")
	}
	p.space()
	lit, err := p.argument()
	if err != nil {
		return expr{}, err
	}
	return expr{path: path, op: op, lit: lit, pos: pos}, nil
}

func (p *parser) bare(path []literal, pos int) (expr, error) {
	lit := path[0]
	if len(path) > 1 {
		for i := range path {
			if path[i].quoted {
				return expr{}, fail(pos, ErrSyntax, "a value is quoted as a whole or not at all")
			}
		}
		lit = unquoted(p.src[pos:p.i], pos)
	}
	if !lit.quoted && isKeyword(strings.ToUpper(lit.raw())) {
		return expr{}, fail(pos, ErrSyntax, "write %s in capitals, or quote it to search for the word", strings.ToUpper(lit.raw()))
	}
	return expr{lit: lit, pos: pos}, nil
}

// member reads a value followed by any number of .field.
func (p *parser) member() ([]literal, error) {
	var path []literal
	for {
		if p.at('"') || p.at('\'') {
			lit, err := p.quoted()
			if err != nil {
				return nil, err
			}
			path = append(path, lit)
		} else {
			w := p.word()
			switch {
			case w == "" && len(path) > 0:
				return nil, fail(p.i, ErrSyntax, "expected a field name after '.'")
			case w == "":
				return nil, p.unexpected()
			case len(path) == 0 && isKeyword(w):
				return nil, fail(p.i, ErrSyntax, "%s stands where a term is expected; quote it to use it as a value", w)
			}
			path = append(path, unquoted(w, p.i))
			p.i += len(w)
			if p.at('(') {
				return nil, p.function(path[0].pos)
			}
		}
		if !p.at('.') {
			return path, nil
		}
		p.i++
	}
}

func (p *parser) function(pos int) error {
	return fail(pos, ErrUnsupported, "functions such as %s() are not supported", excerpt(p.src[pos:p.i]))
}

// comparator reads the longest operator at the current position, or returns
// zero.
func (p *parser) comparator() Ops {
	var found Ops
	size := 0
	for i, name := range opNames {
		if len(name) > size && strings.HasPrefix(p.src[p.i:], name) {
			found, size = 1<<i, len(name)
		}
	}
	p.i += size
	return found
}

// argument reads the value of a comparison. An unquoted one may contain
// dots, as in 2.5 or example.com, and start with a minus sign.
func (p *parser) argument() (literal, error) {
	if p.done() {
		return literal{}, fail(p.i, ErrSyntax, "the filter ends where a value is expected")
	}
	if p.at('"') || p.at('\'') {
		return p.quoted()
	}
	if p.at('(') {
		return literal{}, fail(p.i, ErrUnsupported, "a parenthesized value is not supported; repeat the field, as in (a = 1 OR a = 2)")
	}
	if strings.IndexByte("=<>~", p.src[p.i]) >= 0 {
		return literal{}, fail(p.i, ErrSyntax, "unknown operator; use =, !=, <, <=, >, >= or :")
	}
	pos := p.i
	for {
		w := p.word()
		if w == "" {
			return literal{}, fail(p.i, ErrSyntax, "expected a value; put values with special characters in quotes")
		}
		p.i += len(w)
		if !p.at('.') {
			break
		}
		p.i++
	}
	text := p.src[pos:p.i]
	switch {
	case p.at('('):
		return literal{}, p.function(pos)
	case !p.done() && !p.at(')') && !isSpace(p.src[p.i]):
		return literal{}, fail(p.i, ErrSyntax, "put values with special characters in quotes, such as timestamps")
	case isKeyword(text):
		return literal{}, fail(pos, ErrSyntax, "quote %s to use it as a value", text)
	}
	return unquoted(text, pos), nil
}

func unquoted(text string, pos int) literal {
	var s splitter
	for i := range len(text) {
		s.add(text[i], text[i] == '*')
	}
	return literal{parts: s.done(), pos: pos}
}

// quoted reads a string in single or double quotes. A backslash makes the
// quotes, the backslash and the star literal.
func (p *parser) quoted() (literal, error) {
	pos, quote := p.i, p.src[p.i]
	var s splitter
	for p.i++; p.i < len(p.src); p.i++ {
		c := p.src[p.i]
		switch c {
		case quote:
			p.i++
			return literal{parts: s.done(), quoted: true, pos: pos}, nil
		case '\\':
			p.i++
			if p.done() {
				continue
			}
			if c = p.src[p.i]; strings.IndexByte(`\"'*`, c) < 0 {
				return literal{}, fail(p.i-1, ErrSyntax, `unknown escape; use \\, \", \' or \*`)
			}
			s.add(c, false)
		default:
			s.add(c, c == '*')
		}
	}
	return literal{}, fail(pos, ErrSyntax, "the string has no closing quote")
}

// splitter cuts a value at its wildcards. Adjacent wildcards count as one.
type splitter struct {
	parts []string
	text  []byte
}

func (s *splitter) add(c byte, wildcard bool) {
	switch {
	case !wildcard:
		s.text = append(s.text, c)
	case len(s.parts) == 0 || len(s.text) > 0:
		s.parts = append(s.parts, string(s.text))
		s.text = s.text[:0]
	}
}

func (s *splitter) done() []string { return append(s.parts, string(s.text)) }
