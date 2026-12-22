// Package gen makes random filters and rows for tests, with a reference
// evaluation of each filter that shares no code with sieve.
package gen

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/luminyra/sieve"
)

// Row is a row of the test table. A nil pointer, slice or map is null.
type Row struct {
	ID      int
	Name    *string           `sieve:"name"`
	Note    *string           `sieve:"note"`
	Age     *int64            `sieve:"age"`
	Score   *float64          `sieve:"score"`
	Active  *bool             `sieve:"active"`
	Created *time.Time        `sieve:"created"`
	Took    *time.Duration    `sieve:"took"`
	Status  *string           `sieve:"status"`
	Tags    []string          `sieve:"tags"`
	Labels  map[string]string `sieve:"labels"`
	Author  *Author           `sieve:"author"`
}

// Author is a nested part of a row.
type Author struct {
	Name *string `sieve:"name"`
}

// Fields returns the schema of [Row]. Some columns have names that collide
// with those of JSON table functions.
func Fields() []sieve.Field {
	return []sieve.Field{
		{Name: "name", Type: sieve.String, Search: true},
		{Name: "note", Type: sieve.String, Search: true},
		{Name: "age", Type: sieve.Int},
		{Name: "score", Type: sieve.Float},
		{Name: "active", Type: sieve.Bool},
		{Name: "created", Type: sieve.Timestamp},
		{Name: "took", Type: sieve.Duration, Column: "books.took"},
		{Name: "status", Type: sieve.Enum, Values: Statuses},
		{Name: "tags", Type: sieve.StringList, Column: "value"},
		{Name: "labels", Type: sieve.StringMap, Column: "key"},
		{Name: "author.name", Type: sieve.String, Column: "doc"},
	}
}

// Statuses are the values of the enum field.
var Statuses = []string{"OPEN", "DONE", "open"}

// Strings are texts that databases compare, match or quote in surprising
// ways.
var Strings = []string{
	"", "a", "A", "ab", "aB", "AB", "b", "abab", "aab", "a b", " a", "a ", "a  ", "é", "e\u0301", "É", "e",
	"ß", "ss", "日本", "日本語", "ＡＢ", "😀", "😀a", "ﬁ", "İ", "i", "ı", "%", "_", "a%", "a_b", "%a%", "!", "!%", "a!b",
	"*", "a*b", "?", "[a]", "[", "]", "[^a]", "\\", "a\\b", "\\%", "'", "\"", "''", "`", "a\nb", "\t", "null", "true", "42",
	"AND", "or", "$1", "@filter1", "?1", ":a", "$.a", "'; DROP TABLE books; --", "' OR '1'='1", "\") OR 1=1 --",
	"\u00a0", "\u200b", "\uffff", "\U0010ffff", "<&>", "\u2028",
}

var ints = []int64{0, 1, -1, 41, 42, 43, 1 << 31, -(1 << 31) - 1, 1<<53 + 1, 1<<63 - 1, -1 << 63}

var floats = []float64{0, 1, -1, 0.1, 2.5, 2.4999999999999996, -2.5, 1e300, -1e300, 1e-300, 42}

var durations = []time.Duration{0, 1, -1, time.Second, -time.Second, 1500 * time.Millisecond, time.Hour, 1<<63 - 1, -1 << 63}

var times = []time.Time{
	time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC),
	time.Date(2026, 1, 31, 9, 30, 0, 0, time.UTC),
	time.Date(2026, 1, 31, 9, 30, 0, 1000, time.UTC),
	time.Date(2026, 1, 31, 9, 30, 0, 123456000, time.UTC),
	time.Date(2026, 1, 31, 9, 30, 0, 500000000, time.UTC),
	time.Date(1969, 12, 31, 23, 59, 59, 999999000, time.UTC),
	time.Date(9000, 1, 1, 0, 0, 0, 0, time.UTC),
}

// limits of the timestamps a filter can hold, which not every database can
// store.
var extremeTimes = []time.Time{
	time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC),
	time.Date(9999, 12, 31, 23, 59, 59, 999999000, time.UTC),
}

func pick[T any](r *rand.Rand, list []T) T { return list[r.IntN(len(list))] }

func maybe[T any](r *rand.Rand, list []T) *T {
	if r.IntN(5) == 0 {
		return nil
	}
	return new(pick(r, list))
}

// NewRow returns a random row.
func NewRow(r *rand.Rand, id int) Row {
	row := Row{ID: id, Name: maybe(r, Strings), Note: maybe(r, Strings), Age: maybe(r, ints), Score: maybe(r, floats),
		Active: maybe(r, []bool{false, true}), Created: maybe(r, times), Took: maybe(r, durations), Status: maybe(r, Statuses)}
	switch r.IntN(4) {
	case 0:
	case 1:
		row.Tags, row.Labels = []string{}, map[string]string{}
	default:
		row.Labels = map[string]string{}
		for range 1 + r.IntN(3) {
			row.Tags = append(row.Tags, pick(r, Strings))
			row.Labels[key(r)] = pick(r, Strings)
		}
	}
	if r.IntN(5) > 0 {
		row.Author = &Author{Name: maybe(r, Strings)}
	}
	return row
}

func key(r *rand.Rand) string {
	if r.IntN(2) == 0 {
		return pick(r, []string{"a", "b"})
	}
	return pick(r, Strings[1:])
}

// Expr is a filter as text, with a function that says which rows it matches.
type Expr struct {
	Text  string
	Match func(*Row) bool
	kind  byte // 't' for a term, 'n', '&' or '|'
}

// NewExpr returns a random valid filter with groups nested up to depth.
func NewExpr(r *rand.Rand, depth int) Expr {
	if depth == 0 || r.IntN(4) == 0 {
		return term(r)
	}
	if r.IntN(3) == 0 {
		e := NewExpr(r, depth-1)
		if e.kind != 't' || r.IntN(4) == 0 {
			e = parens(r, e)
		}
		return Expr{pick(r, []string{"-", "NOT ", "NOT  "}) + e.Text, func(row *Row) bool { return !e.Match(row) }, 'n'}
	}
	kids := make([]Expr, 2+r.IntN(2))
	kind := pick(r, []byte{'&', '|'})
	var b strings.Builder
	for i := range kids {
		kids[i] = NewExpr(r, depth-1)
		// OR binds tighter than AND, so only an AND inside an OR needs
		// parentheses.
		if kind == '|' && kids[i].kind == '&' || r.IntN(6) == 0 {
			kids[i] = parens(r, kids[i])
		}
		switch {
		case i == 0:
		case kind == '|':
			b.WriteString(" OR ")
		default:
			b.WriteString(pick(r, []string{" AND ", " ", "\n AND\t", "  "}))
		}
		b.WriteString(kids[i].Text)
	}
	return Expr{b.String(), func(row *Row) bool {
		for _, kid := range kids {
			if kid.Match(row) == (kind == '|') {
				return kind == '|'
			}
		}
		return kind == '&'
	}, kind}
}

func parens(r *rand.Rand, e Expr) Expr {
	space := pick(r, []string{"", " "})
	return Expr{"(" + space + e.Text + space + ")", e.Match, 't'}
}

func term(r *rand.Rand) Expr {
	text, match := comparison(r)
	return Expr{text, match, 't'}
}

func comparison(r *rand.Rand) (string, func(*Row) bool) {
	op := pick(r, []string{"=", "!=", "<", "<=", ">", ">=", ":"})
	same := pick(r, []string{"=", "!=", ":"})
	switch r.IntN(13) {
	case 0:
		return text(r, "name", op, false, func(row *Row) *string { return row.Name })
	case 1:
		return text(r, "note", same, false, func(row *Row) *string { return row.Note })
	case 2:
		n := pick(r, ints)
		return scalar(r, "age", op, strconv.FormatInt(n, 10), n, func(row *Row) *int64 { return row.Age }, compare[int64])
	case 3:
		f := pick(r, floats)
		return scalar(r, "score", op, strconv.FormatFloat(f, pick(r, []byte("gef")), -1, 64), f, func(row *Row) *float64 { return row.Score }, compare[float64])
	case 4:
		v := r.IntN(2) == 0
		return scalar(r, "active", same, strconv.FormatBool(v), v, func(row *Row) *bool { return row.Active }, func(a, b bool) int {
			if a == b {
				return 0
			}
			return 1
		})
	case 5:
		at := pick(r, append(slices.Clone(times), extremeTimes...))
		zoned := at
		if y := at.Year(); y > 1 && y < 9999 {
			zoned = at.In(time.FixedZone("", pick(r, []int{0, 8 * 3600, -5*3600 - 1800})))
		}
		return scalar(r, "created", op, strconv.Quote(zoned.Format(time.RFC3339Nano)), at, func(row *Row) *time.Time { return row.Created }, time.Time.Compare)
	case 6:
		d := pick(r, durations)
		return scalar(r, "took", op, seconds(d), d, func(row *Row) *time.Duration { return row.Took }, compare[time.Duration])
	case 7:
		s := pick(r, Statuses)
		return scalar(r, "status", same, literal(r, s), s, func(row *Row) *string { return row.Status }, strings.Compare)
	case 8:
		if r.IntN(4) == 0 {
			return "tags:*", func(row *Row) bool { return len(row.Tags) > 0 }
		}
		lit, match := pattern(r)
		return "tags:" + lit, func(row *Row) bool { return slices.ContainsFunc(row.Tags, match) }
	case 9:
		k := key(r)
		switch r.IntN(4) {
		case 0:
			return "labels:*", func(row *Row) bool { return len(row.Labels) > 0 }
		case 1:
			return "labels:" + literal(r, k), func(row *Row) bool { _, ok := row.Labels[k]; return ok }
		}
		return "labels." + literal(r, k) + ":*", func(row *Row) bool { _, ok := row.Labels[k]; return ok }
	case 10:
		k := key(r)
		return text(r, "labels."+literal(r, k), op, true, func(row *Row) *string {
			if v, ok := row.Labels[k]; ok {
				return &v
			}
			return nil
		})
	case 11:
		s := pick(r, Strings[1:])
		return literal(r, s), func(row *Row) bool {
			return row.Name != nil && strings.Contains(*row.Name, s) || row.Note != nil && strings.Contains(*row.Note, s)
		}
	}
	return text(r, "author.name", op, false, func(row *Row) *string {
		if row.Author == nil {
			return nil
		}
		return row.Author.Name
	})
}

func scalar[T any](r *rand.Rand, field, op, lit string, want T, get func(*Row) *T, cmp func(a, b T) int) (string, func(*Row) bool) {
	if r.IntN(8) == 0 {
		return field + ":*", func(row *Row) bool { return get(row) != nil }
	}
	return spaced(r, field, op, lit), func(row *Row) bool {
		v := get(row)
		if v == nil {
			return op == "!="
		}
		return holds(op, cmp(*v, want))
	}
}

// text compares a string. A missing key of a map does not match !=, unlike a
// null field.
func text(r *rand.Rand, field, op string, inMap bool, get func(*Row) *string) (string, func(*Row) bool) {
	if op == "<" || op == "<=" || op == ">" || op == ">=" {
		s := pick(r, Strings)
		return spaced(r, field, op, literal(r, s)), func(row *Row) bool {
			v := get(row)
			return v != nil && holds(op, strings.Compare(*v, s))
		}
	}
	lit, match := pattern(r)
	return spaced(r, field, op, lit), func(row *Row) bool {
		v := get(row)
		if v == nil {
			return op == "!=" && !inMap
		}
		return match(*v) == (op != "!=")
	}
}

// pattern returns a string value, half of the time with wildcards, and the
// strings it stands for.
func pattern(r *rand.Rand) (string, func(string) bool) {
	s := pick(r, Strings)
	if r.IntN(2) == 0 {
		return literal(r, s), func(v string) bool { return v == s }
	}
	runes := []rune(s)
	from := r.IntN(len(runes) + 1)
	to := from + r.IntN(len(runes)-from+1)
	parts := []string{string(runes[:from]), string(runes[to:])}
	if r.IntN(3) == 0 {
		parts = append(parts, pick(r, []string{"", "a", "b"}))
	}
	quoted := make([]string, len(parts))
	for i, part := range parts {
		quoted[i] = escape(part)
	}
	return `"` + strings.Join(quoted, "*") + `"`, func(v string) bool { return glob(parts, v) }
}

// glob tries every way to match, unlike sieve.
func glob(parts []string, s string) bool {
	rest, ok := strings.CutPrefix(s, parts[0])
	if !ok {
		return false
	}
	if len(parts) == 1 {
		return rest == ""
	}
	for i := range len(rest) + 1 {
		if glob(parts[1:], rest[i:]) {
			return true
		}
	}
	return false
}

func escape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, `*`, `\*`).Replace(s)
}

// literal writes s as a value, without quotes now and then if it can be.
func literal(r *rand.Rand, s string) string {
	plain := s != "" && !slices.Contains([]string{"and", "or", "not", "null"}, strings.ToLower(s))
	for i := range len(s) {
		c := s[i]
		plain = plain && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9')
	}
	switch {
	case plain && r.IntN(2) == 0:
		return s
	case r.IntN(4) == 0:
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`, `*`, `\*`).Replace(s) + "'"
	}
	return `"` + escape(s) + `"`
}

func spaced(r *rand.Rand, field, op, lit string) string {
	return field + pick(r, []string{"", " "}) + op + pick(r, []string{"", " "}) + lit
}

func seconds(d time.Duration) string {
	sign, abs := "", uint64(d)
	if d < 0 {
		sign, abs = "-", -abs
	}
	return fmt.Sprintf("%s%d.%09ds", sign, abs/1e9, abs%1e9)
}

func compare[T int64 | float64 | time.Duration](a, b T) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

func holds(op string, c int) bool {
	switch op {
	case "!=":
		return c != 0
	case "<":
		return c < 0
	case "<=":
		return c <= 0
	case ">":
		return c > 0
	case ">=":
		return c >= 0
	}
	return c == 0
}
