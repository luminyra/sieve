package sieve

import "strings"

// format writes e in canonical form: every AND spelled out and every OR
// inside an AND in parentheses. Parsing the result gives the same tree.
func format(b *strings.Builder, e *expr) {
	switch e.kind {
	case exprNot:
		b.WriteString("NOT ")
		formatInner(b, &e.kids[0])
	case exprAnd, exprOr:
		sep := " AND "
		if e.kind == exprOr {
			sep = " OR "
		}
		for i := range e.kids {
			if i > 0 {
				b.WriteString(sep)
			}
			if e.kids[i].kind == exprNot {
				format(b, &e.kids[i])
			} else {
				formatInner(b, &e.kids[i])
			}
		}
	default:
		for i := range e.path {
			if i > 0 {
				b.WriteByte('.')
			}
			formatLiteral(b, &e.path[i])
		}
		if e.op != 0 {
			if e.op != Has {
				b.WriteByte(' ')
			}
			b.WriteString(e.op.String())
			if e.op != Has {
				b.WriteByte(' ')
			}
		}
		formatLiteral(b, &e.lit)
	}
}

func formatInner(b *strings.Builder, e *expr) {
	if e.kind == exprTerm {
		format(b, e)
		return
	}
	b.WriteByte('(')
	format(b, e)
	b.WriteByte(')')
}

var literalEscapes = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `*`, `\*`)

func formatLiteral(b *strings.Builder, l *literal) {
	if !l.quoted {
		b.WriteString(l.raw())
		return
	}
	b.WriteByte('"')
	for i, part := range l.parts {
		if i > 0 {
			b.WriteByte('*')
		}
		literalEscapes.WriteString(b, part)
	}
	b.WriteByte('"')
}
