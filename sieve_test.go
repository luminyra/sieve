package sieve_test

import (
	"database/sql"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/luminyra/sieve"
	"github.com/luminyra/sieve/internal/gen"
)

func newSchema(t testing.TB, fields []sieve.Field, limits sieve.Limits) *sieve.Schema {
	t.Helper()
	s, err := sieve.New(sieve.Config{Fields: fields, Limits: limits})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func compile(t testing.TB, s *sieve.Schema, filter string) *sieve.Filter {
	t.Helper()
	f, err := s.Compile(filter)
	if err != nil {
		t.Fatalf("Compile(%q): %v", filter, err)
	}
	return f
}

func TestCanonical(t *testing.T) {
	s := newSchema(t, gen.Fields(), sieve.Limits{})
	for _, tt := range []struct{ in, want string }{
		{"", ""},
		{" \t\r\n", ""},
		{"prod", "prod"},
		// OR binds tighter than AND, and white space is an AND.
		{"a AND b OR c", "a AND (b OR c)"},
		{"a OR b AND c", "(a OR b) AND c"},
		{"a b AND c AND d", "a AND b AND c AND d"},
		{"(a b) AND c AND d", "a AND b AND c AND d"},
		{"New York Giants OR Yankees", "New AND York AND (Giants OR Yankees)"},
		{"New York (Giants OR Yankees)", "New AND York AND (Giants OR Yankees)"},
		{"a AND (b AND c OR d)", "a AND b AND (c OR d)"},
		{"(a AND b) OR c", "(a AND b) OR c"},
		{"((a)) OR (b OR c)", "a OR b OR c"},
		{"-a", "NOT a"},
		{"NOT a OR b", "NOT a OR b"},
		{"NOT (a OR b)", "NOT (a OR b)"},
		{"-(-a)", "NOT (NOT a)"},
		{"NOT (a b) OR -c", "NOT (a AND b) OR NOT c"},
		{"-30", "NOT 30"},
		{"-name:\".java\"", `NOT name:".java"`},
		{"a-b", "a-b"},
		{"example.com", "example.com"},
		{"age=-30", "age = -30"},
		{"age  >=\n1", "age >= 1"},
		{"score<2.997e9", "score < 2.997e9"},
		{"name = com.google", "name = com.google"},
		{"name = 'it\\'s'", `name = "it's"`},
		{`name = "a**b*"`, `name = "a*b*"`},
		{`name = "\*\\\""`, `name = "\*\\\""`},
		{"name = *.foo", "name = *.foo"},
		{"name = 'and'", `name = "and"`},
		{"name = and", "name = and"},
		{"'AND'", `"AND"`},
		{"author.name : *", "author.name:*"},
		{`labels."app.io/name" = x`, `labels."app.io/name" = x`},
		{"labels.NOT = x", "labels.NOT = x"},
		{"名前", "名前"},
		{"😀", "😀"},
	} {
		if got := compile(t, s, tt.in).String(); got != tt.want {
			t.Errorf("%q: got %q, want %q", tt.in, got, tt.want)
		}
		if again := compile(t, s, tt.want).String(); again != tt.want {
			t.Errorf("%q does not round-trip: %q", tt.want, again)
		}
	}
	if got := (*sieve.Filter)(nil).String(); got != "" {
		t.Errorf("nil filter: %q", got)
	}
}

func TestCompileErrors(t *testing.T) {
	s := newSchema(t, append(gen.Fields(),
		sieve.Field{Name: "exact", Type: sieve.String, Ops: sieve.Eq},
		sieve.Field{Name: "many", Type: sieve.Enum, Values: []string{strings.Repeat("x", 150), strings.Repeat("y", 150)}},
	), sieve.Limits{Length: 200, Depth: 3, Terms: 6, Wildcards: 2})
	for _, tt := range []struct {
		filter string
		pos    int
		reason error
		detail string
	}{
		{"a\x00", 1, sieve.ErrSyntax, "NUL"},
		{"ab\xff", 2, sieve.ErrSyntax, "UTF-8"},
		{"(a", 0, sieve.ErrSyntax, "no matching ')'"},
		{"(", 0, sieve.ErrSyntax, "no matching ')'"},
		{"a)", 1, sieve.ErrSyntax, "no matching '('"},
		{"a ( )", 2, sieve.ErrSyntax, "empty"},
		{"a AND", 2, sieve.ErrSyntax, "AND needs a term"},
		{"(a OR )", 3, sieve.ErrSyntax, "OR needs a term"},
		{"NOT", 0, sieve.ErrSyntax, "NOT needs a term"},
		{"AND a", 0, sieve.ErrSyntax, "AND stands where a term is expected"},
		{"a OR OR b", 5, sieve.ErrSyntax, "OR stands where"},
		{"NOT(a)", 3, sieve.ErrSyntax, "NOT must be followed by white space"},
		{"a AND(b)", 5, sieve.ErrSyntax, "AND must be followed"},
		{"a OR(b)", 4, sieve.ErrSyntax, "OR must be followed"},
		{"- a", 0, sieve.ErrSyntax, "directly before"},
		{"a -", 2, sieve.ErrSyntax, "directly before"},
		{"--a", 1, sieve.ErrSyntax, "negated once"},
		{"NOT NOT a", 4, sieve.ErrSyntax, "negated once"},
		{"-(a", 1, sieve.ErrSyntax, "no matching ')'"},
		{"(a)(b)", 3, sieve.ErrSyntax, "white space"},
		{`"a""b"`, 3, sieve.ErrSyntax, "white space"},
		{`"a"b`, 3, sieve.ErrSyntax, "white space"},
		{`"a", b`, 3, sieve.ErrSyntax, "unexpected ','"},
		{"a && b", 2, sieve.ErrSyntax, "write AND"},
		{"a || b", 2, sieve.ErrSyntax, "write OR"},
		{"!a", 0, sieve.ErrSyntax, "write NOT"},
		{"tags[0] = a", 4, sieve.ErrSyntax, "by index"},
		{"= a", 0, sieve.ErrSyntax, "needs a field"},
		{"100%", 3, sieve.ErrSyntax, "in quotes"},
		{"a＝b", 1, sieve.ErrSyntax, "in quotes"},
		{"a\u00a0b", 1, sieve.ErrSyntax, "in quotes"},
		{".a", 0, sieve.ErrSyntax, "unexpected '.'"},
		{"a. b", 2, sieve.ErrSyntax, "after '.'"},
		{"a.", 2, sieve.ErrSyntax, "after '.'"},
		{"a or b", 2, sieve.ErrSyntax, "write OR in capitals"},
		{"Not a", 0, sieve.ErrSyntax, "write NOT in capitals"},
		{`"a"."b"`, 0, sieve.ErrSyntax, "as a whole"},
		{`"name" = a`, 0, sieve.ErrSyntax, "without quotes"},
		{`"a`, 0, sieve.ErrSyntax, "no closing quote"},
		{`"a\`, 0, sieve.ErrSyntax, "no closing quote"},
		{`name = "a`, 7, sieve.ErrSyntax, "no closing quote"},
		{`name."a`, 5, sieve.ErrSyntax, "no closing quote"},
		{`"\n"`, 1, sieve.ErrSyntax, "unknown escape"},
		{"name =", 6, sieve.ErrSyntax, "where a value"},
		{"name = )", 7, sieve.ErrSyntax, "expected a value"},
		{"name = a.", 9, sieve.ErrSyntax, "expected a value"},
		{"name == a", 6, sieve.ErrSyntax, "unknown operator"},
		{"name <> a", 6, sieve.ErrSyntax, "unknown operator"},
		{"name =~ a", 6, sieve.ErrSyntax, "unknown operator"},
		{"name = OR", 7, sieve.ErrSyntax, "quote OR"},
		{"name = a=b", 8, sieve.ErrSyntax, "in quotes"},
		{"created > 2026-01-31T09:30:00Z", 23, sieve.ErrSyntax, "timestamps"},
		{"regex(name)", 0, sieve.ErrUnsupported, "functions"},
		{"math.mem(1)", 0, sieve.ErrUnsupported, `functions such as "math.mem"()`},
		{"age = f(1)", 6, sieve.ErrUnsupported, "functions"},
		{"age = (1 OR 2)", 6, sieve.ErrUnsupported, "repeat the field"},
		{"name = null", 7, sieve.ErrUnsupported, "NOT name:*"},
		{"-labels:null", 8, sieve.ErrUnsupported, "null is not a value"},
		{"nope = 1", 0, sieve.ErrField, `unknown field "nope"`},
		{"a (nope = 1)", 3, sieve.ErrField, "unknown field"},
		{"NAME = a", 0, sieve.ErrField, "unknown field"},
		{"author = a", 0, sieve.ErrField, "unknown field"},
		{`author."name" = a`, 0, sieve.ErrField, "unknown field"},
		{strings.Repeat("名", 40) + " = 1", 0, sieve.ErrField, `"` + strings.Repeat("名", 13) + `"...`},
		{"age.x = 1", 4, sieve.ErrField, "age has type int and no fields"},
		{"tags.0 = a", 5, sieve.ErrField, "tags has type string list and no fields"},
		{"labels.a.b = 1", 7, sieve.ErrField, "must be quoted"},
		{"labels.a* = 1", 7, sieve.ErrUnsupported, "map key"},
		{`labels."" = 1`, 7, sieve.ErrValue, "key is empty"},
		{`labels:"a*"`, 7, sieve.ErrUnsupported, "map key"},
		{"labels = a", 0, sieve.ErrOperator, "compare one of its keys"},
		{"tags = a", 0, sieve.ErrOperator, "tags does not support =; it supports :"},
		{"active < true", 0, sieve.ErrOperator, "it supports = != :"},
		{"status >= OPEN", 0, sieve.ErrOperator, "does not support >="},
		{"exact:*", 0, sieve.ErrOperator, "does not support :"},
		{"exact != a", 0, sieve.ErrOperator, "does not support !="},
		{"age = hello", 6, sieve.ErrValue, "an integer"},
		{"age = 1.5", 6, sieve.ErrValue, "an integer"},
		{"age = -", 6, sieve.ErrValue, "an integer"},
		{"age = +1", 6, sieve.ErrValue, "an integer"},
		{"age = 9223372036854775808", 6, sieve.ErrValue, "out of range"},
		{"age = 4*", 6, sieve.ErrValue, "wildcards work on strings only"},
		{"score = NaN", 8, sieve.ErrValue, "a number"},
		{"score = inf", 8, sieve.ErrValue, "a number"},
		{"score = 0x1p4", 8, sieve.ErrValue, "a number"},
		{"score = 1e", 8, sieve.ErrValue, "a number"},
		{"score = '1.'", 8, sieve.ErrValue, "a number"},
		{"score = 1e+x", 8, sieve.ErrValue, "a number"},
		{"score = 1e999", 8, sieve.ErrValue, "out of range"},
		{"active = TRUE", 9, sieve.ErrValue, "true or false"},
		{"status = CLOSED", 9, sieve.ErrValue, "use one of OPEN, DONE, open"},
		{"many = z", 7, sieve.ErrValue, `"z" is not a value of many`},
		{"created = 2026-01-31", 10, sieve.ErrValue, "RFC 3339"},
		{"created = '2026-01-31T9:30:00Z'", 10, sieve.ErrValue, "RFC 3339"},
		{"created = '2026-01-31T09:30:00,5Z'", 10, sieve.ErrValue, "RFC 3339"},
		{"created = '2026-01-31T09:30:00+24:00'", 10, sieve.ErrValue, "RFC 3339"},
		{"created = '2026-01-31T09:30:00-01:60'", 10, sieve.ErrValue, "RFC 3339"},
		{"created = '2026-01-31T09:30:00.1234567Z'", 10, sieve.ErrValue, "too many decimals"},
		{"created = '0000-01-31T09:30:00Z'", 10, sieve.ErrValue, "out of range"},
		{"created = '9999-12-31T23:59:59-01:00'", 10, sieve.ErrValue, "out of range"},
		{"took = 5", 7, sieve.ErrValue, "seconds"},
		{"took = 5m", 7, sieve.ErrValue, "seconds"},
		{"took = '1.s'", 7, sieve.ErrValue, "seconds"},
		{"took = -s", 7, sieve.ErrValue, "seconds"},
		{"took = 1.1234567891s", 7, sieve.ErrValue, "too many decimals"},
		{"took = 9223372037s", 7, sieve.ErrValue, "out of range"},
		{"name < 'a*'", 7, sieve.ErrValue, "cannot be used with <"},
		{"foo*", 0, sieve.ErrValue, "needs a field"},
		{"a ''", 2, sieve.ErrValue, "empty"},
		{"name = '*a*' name = '*b'", 20, sieve.ErrLimit, "2 wildcards"},
		{"((((a))))", 3, sieve.ErrLimit, "3 deep"},
		{"age=1 age=1 age=1 age=1 age=1 age=1 age=1", 36, sieve.ErrLimit, "6 terms"},
		// Each bare literal is searched for in two fields.
		{"a b c d", 6, sieve.ErrLimit, "once per searched field"},
		{"a b c age=1", 6, sieve.ErrLimit, "6 terms"},
		{strings.Repeat("a", 201), 200, sieve.ErrLimit, "200 bytes"},
	} {
		f, err := s.Compile(tt.filter)
		e, ok := errors.AsType[*sieve.Error](err)
		if !ok || f != nil {
			t.Errorf("%q: got %v, %v", tt.filter, f, err)
			continue
		}
		if e.Pos != tt.pos || !errors.Is(err, tt.reason) || !strings.Contains(e.Detail, tt.detail) {
			t.Errorf("%q: got %d %v: %s\nwant %d %v: %s", tt.filter, e.Pos, e.Reason, e.Detail, tt.pos, tt.reason, tt.detail)
		}
		if len(err.Error()) > 500 {
			t.Errorf("%q: the error has %d bytes", tt.filter, len(err.Error()))
		}
	}

	plain := newSchema(t, []sieve.Field{{Name: "age", Type: sieve.Int}}, sieve.Limits{Wildcards: -1})
	if _, err := plain.Compile("age"); !errors.Is(err, sieve.ErrUnsupported) ||
		err.Error() != `invalid filter at byte 0: "age" stands alone; write a field, an operator and a value` {
		t.Errorf("bare literal without searched fields: %v", err)
	}
	none := newSchema(t, gen.Fields(), sieve.Limits{Wildcards: -1})
	compile(t, none, "name:*")
	if _, err := none.Compile("name = 'a*'"); !errors.Is(err, sieve.ErrLimit) {
		t.Errorf("wildcards are off: %v", err)
	}
}

func TestNewErrors(t *testing.T) {
	ok := sieve.Field{Name: "a", Type: sieve.String}
	for name, cfg := range map[string]sieve.Config{
		"no name":          {Fields: []sieve.Field{{Type: sieve.String}}},
		"bad name":         {Fields: []sieve.Field{{Name: "a-b", Type: sieve.String}}},
		"digit":            {Fields: []sieve.Field{{Name: "1a", Type: sieve.String}}},
		"dots":             {Fields: []sieve.Field{{Name: "a..b", Type: sieve.String}}},
		"long name":        {Fields: []sieve.Field{{Name: strings.Repeat("a", 64), Type: sieve.String}}},
		"keyword":          {Fields: []sieve.Field{{Name: "NOT", Type: sieve.String}}},
		"no type":          {Fields: []sieve.Field{{Name: "a"}}},
		"unknown type":     {Fields: []sieve.Field{{Name: "a", Type: 99}}},
		"operators":        {Fields: []sieve.Field{{Name: "a", Type: sieve.Bool, Ops: sieve.Lt}}},
		"unknown operator": {Fields: []sieve.Field{{Name: "a", Type: sieve.String, Ops: 128}}},
		"injected column":  {Fields: []sieve.Field{{Name: "a", Type: sieve.String, Column: `a" = "a" --`}}},
		"column parts":     {Fields: []sieve.Field{{Name: "a", Type: sieve.String, Column: "a.b.c.d"}}},
		"searched int":     {Fields: []sieve.Field{{Name: "a", Type: sieve.Int, Search: true}}},
		"enum":             {Fields: []sieve.Field{{Name: "a", Type: sieve.Enum}}},
		"values":           {Fields: []sieve.Field{{Name: "a", Type: sieve.Int, Values: []string{"a"}}}},
		"empty value":      {Fields: []sieve.Field{{Name: "a", Type: sieve.Enum, Values: []string{""}}}},
		"repeated value":   {Fields: []sieve.Field{{Name: "a", Type: sieve.Enum, Values: []string{"a", "a"}}}},
		"binary value":     {Fields: []sieve.Field{{Name: "a", Type: sieve.Enum, Values: []string{"\xff"}}}},
		"NUL value":        {Fields: []sieve.Field{{Name: "a", Type: sieve.Enum, Values: []string{"\x00"}}}},
		"twice":            {Fields: []sieve.Field{ok, ok}},
		"nested":           {Fields: []sieve.Field{{Name: "a.b.c", Type: sieve.Int, Column: "c"}, ok}},
		"length":           {Limits: sieve.Limits{Length: 16385}},
		"depth":            {Limits: sieve.Limits{Depth: -1}},
		"terms":            {Limits: sieve.Limits{Terms: 501}},
		"wildcards":        {Limits: sieve.Limits{Wildcards: 51}},
	} {
		if s, err := sieve.New(cfg); s != nil || !errors.Is(err, sieve.ErrSchema) {
			t.Errorf("%s: got %v, %v", name, s, err)
		}
	}
	values := []string{"A"}
	s := newSchema(t, []sieve.Field{{Name: "a", Type: sieve.Enum, Values: values}}, sieve.Limits{})
	values[0] = "B"
	compile(t, s, "a = A")
}

func TestNames(t *testing.T) {
	if got := sieve.Timestamp.String() + " " + sieve.Type(0).String() + " " + sieve.Type(99).String(); got != "timestamp Type(0) Type(99)" {
		t.Error(got)
	}
	if got := (sieve.Has | sieve.Eq | sieve.Le).String(); got != "= <= :" {
		t.Error(got)
	}
}

// TestMissing pins what null, a missing key and an empty collection match.
func TestMissing(t *testing.T) {
	s := newSchema(t, gen.Fields(), sieve.Limits{})
	null := map[string]any{}
	empty := map[string]any{"name": "", "age": 0, "tags": []string{}, "labels": map[string]string{}}
	for _, tt := range []struct {
		filter      string
		null, empty bool
	}{
		{"name = a", false, false},
		{"name != a", true, true},
		{"NOT name = a", true, true},
		{"NOT name != a", false, false},
		{"name < a", false, true},
		{"NOT name < a", true, false},
		{"name:*", false, true},
		{"NOT name:*", true, false},
		{"age = 0", false, true},
		{"tags:*", false, false},
		{"NOT tags:a", true, true},
		{"labels:*", false, false},
		{"NOT labels:env", true, true},
		{"labels.env != prod", false, false},
		{"NOT labels.env = prod", true, true},
		{"NOT labels.env != prod", true, true},
		{"foo", false, false},
		{"-foo", true, true},
	} {
		f := compile(t, s, tt.filter)
		for i, row := range []map[string]any{null, empty} {
			want := []bool{tt.null, tt.empty}[i]
			if got, err := f.MatchValue(row); err != nil || got != want {
				t.Errorf("%s on row %d: got %t, %v, want %t", tt.filter, i, got, err, want)
			}
		}
	}
}

type (
	kind  string
	level uint8
	// tags encodes itself for a JSON column; matching must not use that.
	tags []kind
)

func (tags) Value() (driver.Value, error) { return nil, errors.New("not called") }

func TestMatchTypes(t *testing.T) {
	s := newSchema(t, gen.Fields(), sieve.Limits{})
	at := time.Date(2026, 1, 31, 9, 30, 0, 123456789, time.UTC)
	for _, tt := range []struct {
		filter string
		field  string
		value  any
		want   bool
	}{
		{"name = a", "name", kind("a"), true},
		{"name = a", "name", new(new("a")), true},
		{"name = a", "name", (*string)(nil), false},
		{"name = a", "name", sql.NullString{String: "a", Valid: true}, true},
		{"name = a", "name", sql.NullString{String: "a"}, false},
		{"age = 7", "age", 7, true},
		{"age = 7", "age", int64(7), true},
		{"age = 7", "age", int8(7), true},
		{"age = 7", "age", level(7), true},
		{"age = 7", "age", 7.0, true},
		{"age = 7", "age", json.Number("7"), true},
		{"age = 7", "age", sql.Null[int64]{V: 7, Valid: true}, true},
		{"score = 2.5", "score", 2.5, true},
		{"score = 2.5", "score", float32(2.5), true},
		{"score = 2", "score", 2, true},
		{"score = 2", "score", level(2), true},
		{"score = 2.5", "score", json.Number("2.5"), true},
		{"score:*", "score", math.NaN(), false},
		{"score > 1", "score", math.Inf(1), true},
		{"active = true", "active", true, true},
		{"active:true", "active", false, false},
		{"created = '2026-01-31T09:30:00.123456Z'", "created", at, true},
		{"created = '2026-01-31T09:30:00.123456Z'", "created", &at, true},
		{"created = '2026-01-31T17:30:00.123456+08:00'", "created", at.Format(time.RFC3339Nano), true},
		{"took = 1.5s", "took", 1500 * time.Millisecond, true},
		{"took = 1.5s", "took", "1.50s", true},
		{"took < -0.000000001s", "took", "-0.5s", true},
		{"tags:a", "tags", []any{"b", "a"}, true},
		{"tags:a", "tags", tags{"b", "a"}, true},
		{"tags:a", "tags", nil, false},
		{"labels.a = b", "labels", map[string]any{"a": "b"}, true},
		{"labels.a = b", "labels", map[kind]kind{"a": "b"}, true},
		{"labels.a = b", "labels", map[string]any{"b": "b"}, false},
		{"labels:*", "labels", map[string]any{"b": 1}, true},
	} {
		f := compile(t, s, tt.filter)
		got, err := f.Match(func(name string) any {
			if name != tt.field {
				t.Errorf("%s looks up %s", tt.filter, name)
			}
			return tt.value
		})
		if err != nil || got != tt.want {
			t.Errorf("%s with %T(%v): got %t, %v", tt.filter, tt.value, tt.value, got, err)
		}
	}
}

type badValuer struct{}

func (badValuer) Value() (driver.Value, error) { return nil, errors.New("boom") }

func TestMatchErrors(t *testing.T) {
	s := newSchema(t, gen.Fields(), sieve.Limits{})
	for _, tt := range []struct {
		filter string
		value  any
	}{
		{"name = a", 1},
		{"name = a", []byte("a")},
		{"name = a", badValuer{}},
		{"age = 1", "1"},
		{"age = 1", 1.5},
		{"age = 1", 1e19},
		{"age = 1", uint64(1) << 63},
		{"age = 1", time.Second},
		{"age = 1", json.Number("1.5")},
		{"score = 1", "1"},
		{"score = 1", time.Second},
		{"active = true", 1},
		{"created > '2026-01-31T09:30:00Z'", 1},
		{"created > '2026-01-31T09:30:00Z'", "yesterday"},
		{"took = 1s", 1},
		{"took = 1s", "1m"},
		{"tags:a", "a"},
		{"tags:a", []any{"a", 1}},
		{"tags:a", []any{nil}},
		{"labels.a:*", "a"},
		{"labels.a:*", map[int]string{}},
		{"labels.a:*", map[string]any{"a": 1}},
	} {
		if got, err := compile(t, s, tt.filter).Match(func(string) any { return tt.value }); got || !errors.Is(err, sieve.ErrRow) {
			t.Errorf("%s with %T(%v): got %t, %v", tt.filter, tt.value, tt.value, got, err)
		}
	}

	for name, f := range map[string]*sieve.Filter{"nil": nil, "zero": new(sieve.Filter{})} {
		if got, err := f.Match(func(string) any { return nil }); got || !errors.Is(err, sieve.ErrNotCompiled) {
			t.Errorf("Match of a %s filter: %t, %v", name, got, err)
		}
		if got, err := f.MatchValue(struct{}{}); got || !errors.Is(err, sieve.ErrNotCompiled) {
			t.Errorf("MatchValue of a %s filter: %t, %v", name, got, err)
		}
		if _, _, err := f.SQL(sieve.Postgres); !errors.Is(err, sieve.ErrNotCompiled) {
			t.Errorf("SQL of a %s filter: %v", name, err)
		}
	}
}

func TestMatchValue(t *testing.T) {
	s := newSchema(t, []sieve.Field{{Name: "id", Type: sieve.Int}, {Name: "author.name", Type: sieve.String}}, sieve.Limits{})
	f := compile(t, s, "id = 1 AND author.name = Hugo")

	type person struct {
		Name string `json:"name,omitempty"`
	}
	type base struct {
		Ident int `json:"id"`
	}
	type book struct {
		base
		Author **person `json:"-" sieve:"author"`
	}
	hugo := &person{Name: "Hugo"}
	for i, row := range []any{
		book{base{1}, &hugo},
		&book{base{1}, &hugo},
		struct {
			ID     int `sieve:"id"`
			Author person
			author int
			Extra  person `sieve:"author"`
		}{ID: 1, Extra: *hugo},
		struct {
			*base
			Author person `json:"author"`
		}{&base{1}, *hugo},
		map[string]any{"id": 1.0, "author": map[string]any{"name": "Hugo"}},
	} {
		if got, err := f.MatchValue(row); err != nil || !got {
			t.Errorf("row %d: got %t, %v", i, got, err)
		}
	}
	for i, row := range []any{
		book{base{1}, nil},
		book{base{1}, new((*person)(nil))},
		map[string]any{"id": 1},
		map[string]any{"id": 1, "author": nil},
		struct {
			*base
			Author person `json:"author"`
		}{},
	} {
		if got, err := f.MatchValue(row); err != nil || got {
			t.Errorf("row %d without an author: got %t, %v", i, got, err)
		}
	}
	type twin struct {
		Ident int `sieve:"id"`
	}
	for i, row := range []any{
		nil,
		1,
		(*book)(nil),
		struct{ ID int }{},
		struct {
			ID     int    `json:"id"`
			Author string `json:"author"`
		}{},
		struct {
			base
			twin
			Author person `json:"author"`
		}{},
		map[string]any{"id": 1, "author": "Hugo"},
	} {
		if got, err := f.MatchValue(row); got || !errors.Is(err, sieve.ErrRow) {
			t.Errorf("bad row %d: got %t, %v", i, got, err)
		}
	}
}

func TestConcurrentUse(t *testing.T) {
	s := newSchema(t, gen.Fields(), sieve.Limits{})
	row := gen.Row{Name: new("a")}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			f, err := s.Compile("name = a AND NOT tags:x")
			if err != nil {
				t.Error(err)
				return
			}
			for range 100 {
				if ok, err := f.MatchValue(row); err != nil || !ok {
					t.Error(ok, err)
				}
				if _, _, err := f.SQL(sieve.MySQL); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
}

func TestSQL(t *testing.T) {
	s := newSchema(t, gen.Fields(), sieve.Limits{})
	at := time.Date(2026, 1, 31, 9, 30, 0, 0, time.UTC)
	ts := "created >= '2026-01-31T17:30:00+08:00'"
	for _, tt := range []struct {
		filter  string
		dialect sieve.Dialect
		want    string
		args    []any
	}{
		{"", sieve.Postgres, "TRUE", nil},
		{"name = a", sieve.Postgres, `("name" = CAST($1 AS text))`, []any{"a"}},
		{"name = a", sieve.MySQL, "(`name` = ? AND `name` COLLATE utf8mb4_0900_bin = ?)", []any{"a", "a"}},
		{"name = a", sieve.SQLite, "(`name` COLLATE BINARY = ?)", []any{"a"}},
		{"name != a", sieve.Postgres, `("name" <> CAST($1 AS text) OR "name" IS NULL)`, []any{"a"}},
		{"name < a", sieve.Postgres, `("name" COLLATE "C" < CAST($1 AS text))`, []any{"a"}},
		{"name = '50%_!*'", sieve.Postgres, `("name" LIKE CAST($1 AS text) ESCAPE '!')`, []any{"50!%!_!!%"}},
		{"name != '[?]*\\*'", sieve.SQLite, "(`name` NOT GLOB ? OR `name` IS NULL)", []any{"[[][?]]*[*]"}},
		{"age > 1 active = false", sieve.Postgres, `(("age" > CAST($1 AS bigint)) AND ("active" = CAST($2 AS boolean)))`, []any{int64(1), false}},
		{"NOT (age > 1 OR score <= 2)", sieve.SQLite, "((`age` <= ? OR `age` IS NULL) AND (`score` > ? OR `score` IS NULL))", []any{int64(1), 2.0}},
		{ts, sieve.Postgres, `("created" >= CAST($1 AS timestamptz))`, []any{at}},
		{ts, sieve.MySQL, "(`created` >= CAST(? AS DATETIME(6)))", []any{at}},
		{ts, sieve.SQLite, "(`created` >= ?)", []any{at.UnixMicro()}},
		{"created >= '0001-01-01T00:00:00Z'", sieve.MySQL, "(`created` >= CAST(? AS DATETIME(6)))", []any{time.Time{}.Add(time.Microsecond)}},
		{"took = 1.5s", sieve.SQLite, "(`books`.`took` = ?)", []any{int64(1500000000)}},
		{"status = OPEN", sieve.Postgres, `("status" = $1)`, []any{"OPEN"}},
		{"-status:*", sieve.Postgres, `("status" IS NULL)`, nil},
		{"tags:a", sieve.Postgres, `("value" @> ARRAY[CAST($1 AS text)])`, []any{"a"}},
		{"-tags:a", sieve.MySQL, "(NOT (? MEMBER OF (`value`)) OR `value` IS NULL)", []any{"a"}},
		{"tags:*", sieve.Postgres, `(cardinality("value") > 0)`, nil},
		{"tags:*", sieve.MySQL, "(JSON_TYPE(`value`) = 'ARRAY' AND JSON_LENGTH(`value`) > 0)", nil},
		{"tags:*", sieve.SQLite, "(json_array_length(`value`) > 0)", nil},
		{"tags:'a*'", sieve.Postgres, `(EXISTS (SELECT 1 FROM unnest("value") AS sieve_e(value) WHERE sieve_e.value LIKE CAST($1 AS text) ESCAPE '!'))`, []any{"a%"}},
		{"tags:'a*'", sieve.MySQL, "((SELECT COUNT(*) FROM JSON_TABLE(`value`, '$[*]' COLUMNS (value LONGTEXT PATH '$')) AS sieve_e" +
			" WHERE sieve_e.value COLLATE utf8mb4_0900_bin LIKE ? ESCAPE '!') > 0)", []any{"a%"}},
		{"tags:a", sieve.SQLite, "(EXISTS (SELECT 1 FROM (SELECT `value` AS doc) AS sieve_d, json_each(sieve_d.doc) AS sieve_e" +
			" WHERE sieve_e.value COLLATE BINARY = ?))", []any{"a"}},
		{"-labels:*", sieve.Postgres, `(NOT (jsonb_typeof("key") = 'object' AND "key" <> CAST('{}' AS jsonb)) OR "key" IS NULL)`, nil},
		{"labels:*", sieve.MySQL, "(JSON_TYPE(`key`) = 'OBJECT' AND JSON_LENGTH(`key`) > 0)", nil},
		{"labels:*", sieve.SQLite, "(json_type(`key`) = 'object' AND EXISTS (SELECT 1 FROM (SELECT `key` AS doc) AS sieve_d, json_each(sieve_d.doc) AS sieve_e))", nil},
		{"labels.a:*", sieve.SQLite, "((SELECT sieve_e.value FROM (SELECT `key` AS doc) AS sieve_d, json_each(sieve_d.doc) AS sieve_e" +
			" WHERE sieve_e.key = ? LIMIT 1) IS NOT NULL)", []any{"a"}},
		{"labels:a", sieve.Postgres, `(("key" ->> CAST($1 AS text)) IS NOT NULL)`, []any{"a"}},
		{`labels."a\"b<" = c`, sieve.MySQL, "(JSON_UNQUOTE(JSON_EXTRACT(`key`, ?)) COLLATE utf8mb4_0900_bin = ?)", []any{`$."a\"b<"`, "c"}},
		{"foo", sieve.Postgres, `(("name" LIKE CAST($1 AS text) ESCAPE '!') OR ("note" LIKE CAST($2 AS text) ESCAPE '!'))`, []any{"%foo%", "%foo%"}},
	} {
		where, args, err := compile(t, s, tt.filter).SQL(tt.dialect)
		if err != nil || where != tt.want || !reflect.DeepEqual(args, tt.args) {
			t.Errorf("%s:\ngot  %s %v, %v\nwant %s %v", tt.filter, where, args, err, tt.want, tt.args)
		}
	}
}

func TestSQLArguments(t *testing.T) {
	s := newSchema(t, []sieve.Field{{Name: "a", Type: sieve.Int}}, sieve.Limits{})
	f := compile(t, s, "a = 1 OR a = 2")
	before := make([]any, 2, 10)
	where, args, err := f.SQL(sieve.Postgres, before...)
	if err != nil || where != `(("a" = CAST($3 AS bigint)) OR ("a" = CAST($4 AS bigint)))` || len(args) != 4 {
		t.Errorf("got %s %v, %v", where, args, err)
	}
	if before[:3][2] != nil {
		t.Error("SQL writes into the array of the caller")
	}
	where, named, err := f.NamedSQL(sieve.SQLite, "f_")
	if err != nil || where != "((`a` = @f_1) OR (`a` = @f_2))" || !reflect.DeepEqual(named, map[string]any{"f_1": int64(1), "f_2": int64(2)}) {
		t.Errorf("got %s %v, %v", where, named, err)
	}

	for _, d := range []sieve.Dialect{0, 4} {
		if _, _, err := f.SQL(d); !errors.Is(err, sieve.ErrSchema) {
			t.Errorf("dialect %d: %v", d, err)
		}
		if _, _, err := f.NamedSQL(d, "f"); !errors.Is(err, sieve.ErrSchema) {
			t.Errorf("dialect %d: %v", d, err)
		}
	}
	for _, prefix := range []string{"", "1", "a b", "a.b", "x) OR (1=1"} {
		if _, _, err := f.NamedSQL(sieve.Postgres, prefix); !errors.Is(err, sieve.ErrSchema) {
			t.Errorf("prefix %q: %v", prefix, err)
		}
	}
	// A nested field has no obvious column, whether the filter uses it or not.
	s = newSchema(t, []sieve.Field{{Name: "a", Type: sieve.Int}, {Name: "b.c", Type: sieve.Int}}, sieve.Limits{})
	if _, _, err := compile(t, s, "a = 1").SQL(sieve.Postgres); !errors.Is(err, sieve.ErrSchema) || !strings.Contains(err.Error(), `"b.c"`) {
		t.Errorf("field without a column: %v", err)
	}
}
