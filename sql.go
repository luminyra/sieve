package sieve

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Dialect selects the SQL that a filter is compiled to.
type Dialect uint8

// Dialects.
const (
	// Postgres is PostgreSQL, with $1 placeholders.
	Postgres Dialect = iota + 1
	// MySQL is MySQL 8.0.17 or later, with ? placeholders. String columns
	// must use the character set utf8mb4.
	MySQL
	// SQLite is SQLite with its JSON functions, with ? placeholders.
	SQLite
)

// SQL returns the filter as a condition for a WHERE clause, and the
// arguments of the statement. The condition is in parentheses, or TRUE for a
// blank filter, so it can be joined to others with AND and OR.
//
// The arguments of the condition follow before, the arguments of the
// statement's earlier placeholders, and PostgreSQL placeholders are numbered
// accordingly:
//
//	where, args, err := filter.SQL(sieve.Postgres, tenant)
//	rows, err := db.QueryContext(ctx, "SELECT id FROM books WHERE tenant = $1 AND "+where, args...)
//
// The condition may be NULL instead of false for a row that does not match.
// To negate it, negate the filter, not the condition.
//
// SQL fails with [ErrSchema] if the dialect is unknown or a field of the
// schema has no column, whether the filter uses it or not.
func (f *Filter) SQL(d Dialect, before ...any) (string, []any, error) {
	b := sqlBuilder{dialect: d}
	b.args = append(b.args, before...)
	if err := b.build(f); err != nil {
		return "", nil, err
	}
	return b.String(), b.args, nil
}

// NamedSQL is [Filter.SQL] with placeholders such as @filter1, made of prefix
// and a number, for libraries that bind arguments by name. The arguments are
// keyed by the name without the @. Choose a prefix that no other argument of
// the statement starts with.
func (f *Filter) NamedSQL(d Dialect, prefix string) (string, map[string]any, error) {
	if !isPath([]string{prefix}) {
		return "", nil, fmt.Errorf("%w: invalid argument prefix %q", ErrSchema, prefix)
	}
	b := sqlBuilder{dialect: d, prefix: prefix}
	if err := b.build(f); err != nil {
		return "", nil, err
	}
	args := make(map[string]any, len(b.args))
	for i, arg := range b.args {
		args[prefix+strconv.Itoa(i+1)] = arg
	}
	return b.String(), args, nil
}

type sqlBuilder struct {
	strings.Builder
	dialect Dialect
	prefix  string // of named placeholders
	args    []any
}

func (b *sqlBuilder) build(f *Filter) error {
	switch {
	case f == nil || f.schema == nil:
		return ErrNotCompiled
	case b.dialect < Postgres || b.dialect > SQLite:
		return fmt.Errorf("%w: unknown dialect %d", ErrSchema, b.dialect)
	case f.schema.noSQL != "":
		return fmt.Errorf("%w: field %q needs a Column", ErrSchema, f.schema.noSQL)
	case f.expr == nil:
		b.WriteString("TRUE")
	default:
		b.node(&f.root)
	}
	return nil
}

func (b *sqlBuilder) node(n *node) {
	b.WriteByte('(')
	if n.kind == nodePred {
		b.pred(&n.pred)
	}
	for i := range n.kids {
		if i > 0 {
			if n.kind == nodeOr {
				b.WriteString(" OR ")
			} else {
				b.WriteString(" AND ")
			}
		}
		b.node(&n.kids[i])
	}
	b.WriteByte(')')
}

// bind writes a placeholder for v, with a cast that keeps PostgreSQL from
// inferring a narrower type than the value has.
func (b *sqlBuilder) bind(v any, cast string) {
	b.args = append(b.args, v)
	mark := "?"
	if b.prefix != "" {
		mark = "@" + b.prefix + strconv.Itoa(len(b.args))
	} else if b.dialect == Postgres {
		mark = "$" + strconv.Itoa(len(b.args))
	}
	if cast != "" {
		mark = "CAST(" + mark + " AS " + cast + ")"
	}
	b.WriteString(mark)
}

// bindText binds a string.
func (b *sqlBuilder) bindText(s string) {
	if b.dialect == Postgres {
		b.bind(s, "text")
	} else {
		b.bind(s, "")
	}
}

// column writes the quoted column. SQLite takes a name in double quotes that
// it does not know for a string, so it gets backquotes too.
func (b *sqlBuilder) column(f *field) {
	quote := byte('`')
	if b.dialect == Postgres {
		quote = '"'
	}
	for i, part := range f.column {
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteByte(quote)
		b.WriteString(part)
		b.WriteByte(quote)
	}
}

// pred writes a predicate that is true or not true: NULL counts as false.
func (b *sqlBuilder) pred(p *pred) {
	if p.field.Type == StringList || p.op == opPresent && p.key == "" && p.field.Type == StringMap {
		if p.neg {
			b.WriteString("NOT (")
		}
		if p.field.Type == StringList {
			b.list(p)
		} else {
			b.nonEmptyMap(p.field)
		}
		if p.neg {
			b.WriteString(") OR ")
			b.column(p.field)
			b.WriteString(" IS NULL")
		}
		return
	}
	if p.op == opPresent {
		b.value(p)
		if p.neg {
			b.WriteString(" IS NULL")
		} else {
			b.WriteString(" IS NOT NULL")
		}
		return
	}
	if !p.neg {
		b.compare(p, p.op)
		return
	}
	b.compare(p, p.op^1)
	b.WriteString(" OR ")
	b.value(p)
	b.WriteString(" IS NULL")
}

// value writes the column or, for a map, the value of the key.
func (b *sqlBuilder) value(p *pred) {
	switch {
	case p.key == "":
		b.column(p.field)
	case b.dialect == Postgres:
		b.WriteByte('(')
		b.column(p.field)
		b.WriteString(" ->> ")
		b.bindText(p.key)
		b.WriteByte(')')
	case b.dialect == MySQL:
		b.WriteString("JSON_UNQUOTE(JSON_EXTRACT(")
		b.column(p.field)
		b.WriteString(", ")
		b.bind(jsonPath(p.key), "")
		b.WriteString("))")
	default:
		b.WriteString("(SELECT sieve_e.value")
		b.each(p.field)
		b.WriteString(" WHERE sieve_e.key = ")
		b.bind(p.key, "")
		b.WriteString(" LIMIT 1)")
	}
}

// jsonPath returns the MySQL path of a key, which is quoted like a JSON
// string.
func jsonPath(key string) string {
	var s strings.Builder
	s.WriteString("$.")
	enc := json.NewEncoder(&s)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(key) // a string always encodes
	return strings.TrimSuffix(s.String(), "\n")
}

// each writes a FROM clause with a row for each member of a JSON column on
// SQLite. The inner SELECT keeps the column from being taken for one that
// json_each returns, such as "value" or "key".
func (b *sqlBuilder) each(f *field) {
	b.WriteString(" FROM (SELECT ")
	b.column(f)
	b.WriteString(" AS doc) AS sieve_d, json_each(sieve_d.doc) AS sieve_e")
}

func (b *sqlBuilder) list(p *pred) {
	switch {
	case p.op == opPresent && b.dialect == Postgres:
		b.WriteString("cardinality(")
		b.column(p.field)
		b.WriteString(") > 0")
	case p.op == opPresent && b.dialect == MySQL:
		b.nonEmptyJSON(p.field, "ARRAY")
	case p.op == opPresent:
		b.WriteString("json_array_length(")
		b.column(p.field)
		b.WriteString(") > 0")
	case p.op == opEq && b.dialect == Postgres:
		b.column(p.field)
		b.WriteString(" @> ARRAY[")
		b.bindText(p.val.s)
		b.WriteByte(']')
	case p.op == opEq && b.dialect == MySQL:
		b.bind(p.val.s, "")
		b.WriteString(" MEMBER OF (")
		b.column(p.field)
		b.WriteByte(')')
	case b.dialect == MySQL:
		// MySQL 8.4 turns EXISTS over JSON_TABLE into a semijoin that may read
		// the table function before the row it depends on, and loses rows.
		b.WriteString("(SELECT COUNT(*) FROM JSON_TABLE(")
		b.column(p.field)
		b.WriteString(", '$[*]' COLUMNS (value LONGTEXT PATH '$')) AS sieve_e WHERE sieve_e.value")
		b.compareText(p, p.op)
		b.WriteString(") > 0")
	default:
		b.WriteString("EXISTS (SELECT 1")
		if b.dialect == Postgres {
			b.WriteString(" FROM unnest(")
			b.column(p.field)
			b.WriteString(") AS sieve_e(value)")
		} else {
			b.each(p.field)
		}
		b.WriteString(" WHERE sieve_e.value")
		b.compareText(p, p.op)
		b.WriteByte(')')
	}
}

func (b *sqlBuilder) nonEmptyMap(f *field) {
	switch b.dialect {
	case Postgres:
		b.WriteString("jsonb_typeof(")
		b.column(f)
		b.WriteString(") = 'object' AND ")
		b.column(f)
		b.WriteString(" <> CAST('{}' AS jsonb)")
	case MySQL:
		b.nonEmptyJSON(f, "OBJECT")
	default:
		b.WriteString("json_type(")
		b.column(f)
		b.WriteString(") = 'object' AND EXISTS (SELECT 1")
		b.each(f)
		b.WriteByte(')')
	}
}

// nonEmptyJSON tests a JSON column on MySQL, where the length of a scalar,
// and so of a JSON null, is 1.
func (b *sqlBuilder) nonEmptyJSON(f *field, kind string) {
	b.WriteString("JSON_TYPE(")
	b.column(f)
	b.WriteString(") = '" + kind + "' AND JSON_LENGTH(")
	b.column(f)
	b.WriteString(") > 0")
}

var opSQL = [...]string{opEq: " = ", opNe: " <> ", opLt: " < ", opGe: " >= ", opGt: " > ", opLe: " <= "}

func (b *sqlBuilder) compare(p *pred, o op) {
	t := p.field.Type
	if t == String || t == Enum || t == StringMap {
		if b.dialect == MySQL && o == opEq && p.key == "" {
			// The comparison in the collation of the column can use an index. It
			// is never stricter than the exact one that follows.
			b.column(p.field)
			b.WriteString(" = ")
			b.bind(p.val.s, "")
			b.WriteString(" AND ")
		}
		b.value(p)
		b.compareText(p, o)
		return
	}
	b.value(p)
	b.WriteString(opSQL[o])
	var arg any
	cast := ""
	switch t {
	case Float:
		arg, cast = p.val.f, "double precision"
	case Bool:
		arg, cast = p.val.i == 1, "boolean"
	case Timestamp:
		arg, cast = b.timeArg(p.val.i), "timestamptz"
	default:
		arg, cast = p.val.i, "bigint"
	}
	switch {
	case b.dialect == MySQL && t == Timestamp:
		cast = "DATETIME(6)"
	case b.dialect != Postgres:
		cast = ""
	}
	b.bind(arg, cast)
}

func (b *sqlBuilder) timeArg(us int64) any {
	switch {
	case b.dialect == SQLite:
		return us
	case b.dialect == MySQL && us == minTime:
		us++ // the driver sends the zero time as 0000-00-00, which strict mode refuses
	}
	return time.UnixMicro(us).UTC()
}

// compareText writes the operator and the text, comparing bytes whatever the
// collation of the column.
func (b *sqlBuilder) compareText(p *pred, o op) {
	switch b.dialect {
	case MySQL:
		b.WriteString(" COLLATE utf8mb4_0900_bin")
	case SQLite:
		if o < opLike {
			b.WriteString(" COLLATE BINARY")
		}
	default:
		// Equality is exact in every deterministic collation.
		if o >= opLt && o < opLike {
			b.WriteString(` COLLATE "C"`)
		}
	}
	if o < opLike {
		b.WriteString(opSQL[o])
		if b.dialect == Postgres && p.field.Type == Enum {
			b.bind(p.val.s, "") // the column may be a native enum
			return
		}
		b.bindText(p.val.s)
		return
	}
	if o == opUnlike {
		b.WriteString(" NOT")
	}
	if b.dialect == SQLite {
		// LIKE ignores the case of ASCII letters on SQLite.
		b.WriteString(" GLOB ")
		b.bind(pattern(p.like, "*", globEscapes), "")
		return
	}
	b.WriteString(" LIKE ")
	b.bindText(pattern(p.like, "%", likeEscapes))
	b.WriteString(" ESCAPE '!'")
}

var (
	likeEscapes = strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
	globEscapes = strings.NewReplacer("*", "[*]", "?", "[?]", "[", "[[]")
)

func pattern(parts []string, wildcard string, escapes *strings.Replacer) string {
	var s strings.Builder
	for i, part := range parts {
		if i > 0 {
			s.WriteString(wildcard)
		}
		_, _ = escapes.WriteString(&s, part)
	}
	return s.String()
}
