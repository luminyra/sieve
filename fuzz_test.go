package sieve

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

// strip removes the positions from a tree, which formatting changes.
func strip(e *expr) {
	e.pos, e.lit.pos = 0, 0
	for i := range e.path {
		e.path[i].pos = 0
	}
	for i := range e.kids {
		strip(&e.kids[i])
	}
}

// FuzzParse checks that any text gives a tree or a well-formed error, and
// that formatting a tree and parsing it again gives the same tree.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		"", "a AND b OR NOT c", "-(a b) OR (c)", `name = "a*b\*\"\\"`, "a.b.'c d' >= -2.5e3", "r:* m:foo", "x != 'it\\'s'",
		"名前 = 日本", "\"\xff\"", "((((((", "a AND", "and", "NOT NOT a", "f(a, b)", `"a"."b"`, "a = *.foo.**", "a:=b", "\\",
	} {
		f.Add(s)
	}
	limits := Limits{Length: 1 << 20, Depth: 100, Terms: 1 << 20}
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 1<<12 {
			return
		}
		e, err := parse(src, limits)
		if err != nil {
			checkError(t, src, err)
			return
		}
		if e == nil {
			if strings.Trim(src, " \t\r\n") != "" {
				t.Fatalf("%q parses to nothing", src)
			}
			return
		}
		var b strings.Builder
		format(&b, e)
		// An OR inside an AND gains parentheses.
		again, err := parse(b.String(), Limits{Length: 1 << 20, Depth: 1000, Terms: 1 << 20})
		if err != nil {
			t.Fatalf("%q formats to %q: %v", src, b.String(), err)
		}
		strip(e)
		strip(again)
		if !reflect.DeepEqual(e, again) {
			t.Fatalf("%q formats to %q, which parses to another tree:\n%+v\n%+v", src, b.String(), e, again)
		}
	})
}

func checkError(t *testing.T, src string, err error) {
	t.Helper()
	e, ok := errors.AsType[*Error](err)
	if !ok || e.Pos < 0 || e.Pos > len(src) || e.Reason == nil || e.Detail == "" || !utf8.ValidString(e.Detail) || len(e.Detail) > 1000 {
		t.Fatalf("%q: bad error %#v", src, err)
	}
	if e.Pos < len(src) && e.Detail != "the filter is not valid UTF-8" && utf8.ValidString(src) && !utf8.RuneStart(src[e.Pos]) {
		t.Fatalf("%q: position %d is inside a character", src, e.Pos)
	}
}

// FuzzCompile checks that a filter that compiles can be matched and turned
// into SQL whose text holds nothing of the filter.
func FuzzCompile(f *testing.F) {
	fields := []Field{
		{Name: "s", Type: String, Search: true}, {Name: "i", Type: Int}, {Name: "f", Type: Float}, {Name: "b", Type: Bool},
		{Name: "t", Type: Timestamp}, {Name: "d", Type: Duration}, {Name: "e", Type: Enum, Values: []string{"A", "B"}},
		{Name: "l", Type: StringList}, {Name: "m", Type: StringMap},
	}
	schema, err := New(Config{Fields: fields})
	if err != nil {
		f.Fatal(err)
	}
	for _, s := range []string{
		"s = 'a*' i > 1 OR f < 2.5", "b = true AND NOT t > '2026-01-31T09:30:00Z'", "d:1.5s e != A", "l:x m:y m.k = 'v' foo",
		"s = \"'; DROP TABLE x; --\"", `m."\") OR 1=1 --" = '$1'`, "d = -0.5s", "f = -1e-5",
	} {
		f.Add(s)
	}
	row := map[string]any{"s": "abc", "i": 1, "f": 2.5, "b": true, "t": "2026-01-31T09:30:00Z", "d": "1s", "e": "A",
		"l": []string{"x"}, "m": map[string]string{"k": "v"}}
	f.Fuzz(func(t *testing.T, src string) {
		filter, err := schema.Compile(src)
		if err != nil {
			checkError(t, src, err)
			return
		}
		not, err := schema.Compile("-(" + src + ")")
		for _, r := range []map[string]any{row, {}} {
			ok, matchErr := filter.MatchValue(r)
			if matchErr != nil {
				t.Fatalf("%q: %v", src, matchErr)
			}
			if err == nil {
				if opposite, _ := not.MatchValue(r); opposite == ok {
					t.Fatalf("%q and its negation both give %t", src, ok)
				}
			}
		}
		for d, marks := range map[Dialect]string{Postgres: "$", MySQL: "?", SQLite: "?"} {
			where, args, err := filter.SQL(d)
			if err != nil {
				t.Fatalf("%q: %v", src, err)
			}
			if n := strings.Count(where, marks); d != MySQL && n != len(args) {
				t.Fatalf("%q: %d placeholders and %d arguments in %s", src, n, len(args), where)
			}
			for _, r := range where {
				if r > '~' || r < ' ' || strings.ContainsRune(`;\#`, r) {
					t.Fatalf("%q: unexpected %q in %s", src, r, where)
				}
			}
			if strings.Contains(where, "--") || strings.Contains(where, "/*") || strings.Count(where, "(") != strings.Count(where, ")") {
				t.Fatalf("%q: malformed SQL %s", src, where)
			}
		}
	})
}
