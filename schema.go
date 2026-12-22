package sieve

import (
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

// Type is the type of a field.
type Type uint8

// Field types. The comments give the Go values that match them and the
// column types they compile to on PostgreSQL, MySQL and SQLite.
const (
	// String is a string, in a TEXT or VARCHAR column.
	String Type = iota + 1
	// Int is a signed 64-bit integer, in an integer column.
	Int
	// Float is a float64, in a floating-point or decimal column. NaN counts
	// as null.
	Float
	// Bool is a bool, in a BOOLEAN column; 0 or 1 on MySQL and SQLite.
	Bool
	// Timestamp is a time.Time compared to the microsecond, in a TIMESTAMPTZ
	// column on PostgreSQL, DATETIME(6) in UTC on MySQL and an INTEGER of Unix
	// microseconds on SQLite.
	Timestamp
	// Duration is a time.Duration, in a BIGINT column of nanoseconds.
	Duration
	// Enum is a string from Field.Values, in a TEXT, VARCHAR or native enum
	// column.
	Enum
	// StringList is a []string, in a TEXT[] column on PostgreSQL and a JSON
	// array of strings on MySQL and SQLite.
	StringList
	// StringMap is a map[string]string, in a JSONB column on PostgreSQL and a
	// JSON object on MySQL and SQLite, with string values only.
	StringMap
)

var typeNames = [...]string{"", "string", "int", "float", "bool", "timestamp", "duration", "enum", "string list", "string map"}

// String returns the name of the type.
func (t Type) String() string {
	if t == 0 || int(t) >= len(typeNames) {
		return fmt.Sprintf("Type(%d)", uint8(t))
	}
	return typeNames[t]
}

// Ops is a set of operators, combined with |.
type Ops uint8

// Operators.
const (
	Eq  Ops = 1 << iota // =
	Ne                  // !=
	Lt                  // <
	Le                  // <=
	Gt                  // >
	Ge                  // >=
	Has                 // :
)

const allOps = Eq | Ne | Lt | Le | Gt | Ge | Has

// opNames holds the name of each operator at the position of its bit.
var opNames = [...]string{"=", "!=", "<", "<=", ">", ">=", ":"}

// String lists the operators as they are written in a filter, such as
// "= != :".
func (o Ops) String() string {
	var names []string
	for i, name := range opNames {
		if o&(1<<i) != 0 {
			names = append(names, name)
		}
	}
	return strings.Join(names, " ")
}

// supported returns the operators that make sense for a type.
func (t Type) supported() Ops {
	switch t {
	case Bool, Enum:
		return Eq | Ne | Has
	case StringList:
		return Has
	}
	return allOps
}

// Field declares one field that filters may use.
type Field struct {
	// Name is how filters write the field: letters, digits and underscores,
	// with dots for a nested field, such as "author.name".
	Name string
	// Type is required.
	Type Type
	// Ops are the operators a filter may use; zero allows all that the type
	// supports. Negation is always possible, so a field that allows Eq can be
	// tested for inequality with NOT.
	Ops Ops
	// Column is the SQL column, optionally qualified, such as "b.title". It
	// is quoted, so its case must be exact. Empty means Name; a Name with
	// dots needs a Column to be compiled to SQL.
	Column string
	// Values are the allowed values of an Enum.
	Values []string
	// Search includes a String field in the search for bare literals: a
	// filter that is just a word matches rows where such a field contains it.
	Search bool
}

// Limits bounds what one filter may cost. A zero field means its default.
type Limits struct {
	Length    int // bytes of text; default 4096, at most 16384
	Depth     int // nested parentheses; default 16, at most 50
	Terms     int // comparisons; default 50, at most 500. A bare literal counts once per searched field.
	Wildcards int // stars in values; default 5, at most 50, negative for none. The presence test field:* is free.
}

// Config is what [New] builds a schema from.
type Config struct {
	Fields []Field
	Limits Limits
}

// Schema is the set of fields that filters may use. It is immutable and safe
// for concurrent use.
type Schema struct {
	fields []*field
	byName map[string]*field
	search []*field
	limits Limits
	noSQL  string   // a field without a usable column, or empty
	plans  sync.Map // reflect.Type to rowPlan, for MatchValue
}

type field struct {
	Field
	index  int
	path   []string // Name split at the dots
	column []string // Column split at the dots
}

// New checks the configuration and returns its schema. It fails with
// [ErrSchema].
func New(cfg Config) (*Schema, error) {
	s := &Schema{byName: make(map[string]*field, len(cfg.Fields)), limits: cfg.Limits}
	if err := s.limits.check(); err != nil {
		return nil, err
	}
	for _, def := range cfg.Fields {
		f := &field{Field: def, index: len(s.fields), path: strings.Split(def.Name, ".")}
		if err := f.check(); err != nil {
			return nil, fmt.Errorf("%w: field %q: %w", ErrSchema, def.Name, err)
		}
		if s.byName[f.Name] != nil {
			return nil, fmt.Errorf("%w: field %q is declared twice", ErrSchema, f.Name)
		}
		if f.column == nil && s.noSQL == "" {
			s.noSQL = f.Name
		}
		s.fields = append(s.fields, f)
		s.byName[f.Name] = f
		if f.Search {
			s.search = append(s.search, f)
		}
	}
	for _, f := range s.fields {
		for i := 1; i < len(f.path); i++ {
			if parent := strings.Join(f.path[:i], "."); s.byName[parent] != nil {
				return nil, fmt.Errorf("%w: field %q is inside field %q", ErrSchema, f.Name, parent)
			}
		}
	}
	return s, nil
}

func (l *Limits) check() error {
	for _, v := range []struct {
		name     string
		value    *int
		def, max int
	}{
		{"Length", &l.Length, 4096, 16384},
		{"Depth", &l.Depth, 16, 50},
		{"Terms", &l.Terms, 50, 500},
		{"Wildcards", &l.Wildcards, 5, 50},
	} {
		switch {
		case *v.value == 0:
			*v.value = v.def
		case v.value == &l.Wildcards && *v.value < 0:
			*v.value = 0
		case *v.value < 0 || *v.value > v.max:
			return fmt.Errorf("%w: Limits.%s must be between 1 and %d", ErrSchema, v.name, v.max)
		}
	}
	return nil
}

func (f *field) check() error {
	if !isPath(f.path) {
		return fmt.Errorf("the name must be letters, digits and underscores, separated by dots")
	}
	if isKeyword(f.path[0]) {
		return fmt.Errorf("the name starts with a keyword")
	}
	if f.Type < String || f.Type > StringMap {
		return fmt.Errorf("unknown type %d", f.Type)
	}
	if f.Ops == 0 {
		f.Ops = f.Type.supported()
	}
	if extra := f.Ops &^ f.Type.supported(); extra != 0 {
		return fmt.Errorf("a %s does not support the operators %s (%#x)", f.Type, extra, uint8(extra))
	}
	switch {
	case f.Column != "":
		f.column = strings.Split(f.Column, ".")
		if !isPath(f.column) || len(f.column) > 3 {
			return fmt.Errorf("invalid column %q", f.Column)
		}
	case len(f.path) == 1:
		f.column = f.path
	}
	if f.Search && f.Type != String {
		return fmt.Errorf("only a string field can be searched")
	}
	if (f.Type == Enum) != (len(f.Values) > 0) {
		return fmt.Errorf("an enum needs Values and other types must not have them")
	}
	f.Values = slices.Clone(f.Values)
	for i, v := range f.Values {
		if v == "" || !utf8.ValidString(v) || strings.IndexByte(v, 0) >= 0 || slices.Contains(f.Values[:i], v) {
			return fmt.Errorf("the enum value %q is empty, repeated or not text", v)
		}
	}
	return nil
}

// isPath reports whether every part is an identifier that all databases
// accept in full: PostgreSQL would silently cut a longer one.
func isPath(parts []string) bool {
	for _, part := range parts {
		if part == "" || len(part) > 63 || part[0] >= '0' && part[0] <= '9' {
			return false
		}
		for i := range len(part) {
			if !isNameByte(part[i]) {
				return false
			}
		}
	}
	return true
}
