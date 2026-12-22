package integration

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/luminyra/cask"
	"github.com/luminyra/sieve"
	"github.com/luminyra/sieve/internal/gen"
)

const (
	rowCount    = 150
	filterCount = 4000
)

// target is a database under test with an empty table books.
type target struct {
	db      *sql.DB
	dialect sieve.Dialect
	cask    cask.Dialect
	// explain is the start of a statement that shows the plan of a query.
	explain string
	// list encodes a string list for its column.
	list func([]string) any
}

func jsonOf(v any) any {
	text, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return string(text)
}

func (tg *target) exec(t *testing.T, query string, args ...any) {
	t.Helper()
	if _, err := tg.db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

func (tg *target) quote(name string) string {
	if tg.dialect == sieve.MySQL {
		return "`" + name + "`"
	}
	return `"` + name + `"`
}

func (tg *target) insert(t *testing.T, row *gen.Row) {
	t.Helper()
	var author, created, tags, labels any
	if row.Author != nil {
		author = row.Author.Name
	}
	if row.Created != nil {
		created = *row.Created
		if tg.dialect == sieve.SQLite {
			created = row.Created.UnixMicro()
		}
	}
	if row.Tags != nil {
		tags = tg.list(row.Tags)
	}
	if row.Labels != nil {
		labels = jsonOf(row.Labels)
	}
	args := []any{row.ID, row.Name, row.Note, row.Age, row.Score, row.Active, created, (*int64)(row.Took), row.Status, tags, labels, author}
	marks := make([]string, len(args))
	for i := range marks {
		marks[i] = "?"
		if tg.dialect == sieve.Postgres {
			marks[i] = fmt.Sprintf("$%d", i+1)
		}
	}
	tg.exec(t, "INSERT INTO books (id, name, note, age, score, active, created, took, status, "+
		tg.quote("value")+", "+tg.quote("key")+", doc) VALUES ("+strings.Join(marks, ", ")+")", args...)
}

func (tg *target) ids(t *testing.T, query string, args ...any) []int {
	t.Helper()
	rows, err := tg.db.QueryContext(t.Context(), query, args...)
	if err != nil {
		t.Fatalf("%s\nargs %q: %v", query, args, err)
	}
	defer rows.Close()
	var ids []int
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s\nargs %q: %v", query, args, err)
	}
	return ids
}

func newSchema(t *testing.T) *sieve.Schema {
	t.Helper()
	schema, err := sieve.New(sieve.Config{Fields: gen.Fields(), Limits: sieve.Limits{Length: 16384, Depth: 50, Terms: 500, Wildcards: 50}})
	if err != nil {
		t.Fatal(err)
	}
	return schema
}

// run holds the checks that every database must pass.
func run(t *testing.T, tg *target) {
	schema := newSchema(t)
	r := rand.New(rand.NewPCG(3, 4))
	rows := make([]gen.Row, rowCount)
	for i := range rows {
		rows[i] = gen.NewRow(r, i)
		tg.insert(t, &rows[i])
	}
	// The JSON null that encoding a nil slice or map gives counts as null.
	if tg.dialect != sieve.Postgres {
		tg.exec(t, "INSERT INTO books (id, "+tg.quote("value")+", "+tg.quote("key")+") VALUES (?, 'null', 'null')", rowCount)
	} else {
		tg.exec(t, `INSERT INTO books (id, "key") VALUES ($1, 'null')`, rowCount)
	}
	rows = append(rows, gen.Row{ID: rowCount})

	db, err := cask.New(tg.db, cask.Config{Dialect: tg.cask})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("differential", func(t *testing.T) {
		first := "?"
		if tg.dialect == sieve.Postgres {
			first = "$1"
		}
		for range filterCount {
			e := gen.NewExpr(r, r.IntN(4))
			f, err := schema.Compile(e.Text)
			if err != nil {
				t.Fatalf("Compile(%q): %v", e.Text, err)
			}
			var want []int
			for i := range rows {
				got, err := f.MatchValue(&rows[i])
				if err != nil || got != e.Match(&rows[i]) {
					t.Fatalf("%q on %+v: got %t, %v", e.Text, rows[i], got, err)
				}
				if got && rows[i].ID >= 10 {
					want = append(want, rows[i].ID)
				}
			}
			where, args, err := f.SQL(tg.dialect, 10)
			if err != nil {
				t.Fatal(err)
			}
			if got := tg.ids(t, "SELECT id FROM books WHERE id >= "+first+" AND "+where+" ORDER BY id", args...); !slices.Equal(got, want) {
				t.Fatalf("%q\n%s\nargs %q\nselects %v\nwant    %v", e.Text, where, args, got, want)
			}

			where, named, err := f.NamedSQL(tg.dialect, "filter")
			if err != nil {
				t.Fatal(err)
			}
			got, err := db.List[int](t.Context(), "SELECT id FROM books WHERE id >= @from AND "+where+" ORDER BY id",
				cask.Args{"from": 10}, cask.Args(named))
			if err != nil || !slices.Equal(got, want) {
				t.Fatalf("%q through cask\n%s\nselects %v, %v\nwant    %v", e.Text, where, got, err, want)
			}
		}
	})

	t.Run("limits", func(t *testing.T) {
		// Every filter within the largest limits must run.
		deep := strings.Repeat("(age = 1 OR (age = 2 AND ", 25) + "age = 3" + strings.Repeat("))", 25)
		for name, filter := range map[string]string{
			"and":       strings.TrimSuffix(strings.Repeat("age != 1 AND ", 500), " AND "),
			"or":        strings.TrimSuffix(strings.Repeat("name = a OR ", 500), " OR "),
			"map":       strings.TrimSuffix(strings.Repeat("-labels.a = b ", 500), " "),
			"depth":     deep,
			"not":       strings.Repeat("-(", 50) + "age = 1" + strings.Repeat(")", 50),
			"wildcards": `name = "` + strings.Repeat("*a", 50) + `"`,
			"length":    `name = "*` + strings.Repeat("[", 16000) + `"`,
			"percent":   `name = "*` + strings.Repeat("%", 16000) + `"`,
		} {
			f, err := schema.Compile(filter)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			var want []int
			for i := range rows {
				if ok, _ := f.MatchValue(&rows[i]); ok {
					want = append(want, rows[i].ID)
				}
			}
			where, args, err := f.SQL(tg.dialect)
			if err != nil {
				t.Fatal(err)
			}
			if got := tg.ids(t, "SELECT id FROM books WHERE "+where+" ORDER BY id", args...); !slices.Equal(got, want) {
				t.Errorf("%s: selects %v, want %v", name, got, want)
			}
		}
	})

	t.Run("narrow columns", func(t *testing.T) {
		// Values beyond the range of the column must not fail in the database.
		schema, err := sieve.New(sieve.Config{Fields: []sieve.Field{{Name: "small", Type: sieve.Int}, {Name: "single", Type: sieve.Float}}})
		if err != nil {
			t.Fatal(err)
		}
		tg.exec(t, "DROP TABLE IF EXISTS narrow")
		tg.exec(t, "CREATE TABLE narrow (id INTEGER PRIMARY KEY, small SMALLINT, single REAL)")
		tg.exec(t, "INSERT INTO narrow VALUES (1, 7, 2.5)")
		for filter, want := range map[string]int{"small < 9223372036854775807": 1, "small = -9223372036854775808": 0,
			"single < 1e308": 1, "single = 1e308": 0, "small = 7 single = 2.5": 1} {
			f, err := schema.Compile(filter)
			if err != nil {
				t.Fatal(err)
			}
			where, args, err := f.SQL(tg.dialect)
			if err != nil {
				t.Fatal(err)
			}
			if got := tg.ids(t, "SELECT id FROM narrow WHERE "+where, args...); len(got) != want {
				t.Errorf("%s selects %v, want %d rows", filter, got, want)
			}
		}
	})

	t.Run("index", func(t *testing.T) {
		// Equality on a string must be able to use a plain index.
		tg.exec(t, "DROP TABLE IF EXISTS indexed")
		tg.exec(t, "CREATE TABLE indexed (id INTEGER PRIMARY KEY, name VARCHAR(100))")
		tg.exec(t, "CREATE INDEX by_name ON indexed (name)")
		for i := range 1000 {
			tg.exec(t, fmt.Sprintf("INSERT INTO indexed VALUES (%d, 'name %d')", i, i))
		}
		if tg.dialect == sieve.MySQL {
			tg.exec(t, "ANALYZE TABLE indexed")
		} else {
			tg.exec(t, "ANALYZE indexed")
		}
		schema, err := sieve.New(sieve.Config{Fields: []sieve.Field{{Name: "name", Type: sieve.String}}})
		if err != nil {
			t.Fatal(err)
		}
		f, err := schema.Compile(`name = "name 7"`)
		if err != nil {
			t.Fatal(err)
		}
		where, args, err := f.SQL(tg.dialect)
		if err != nil {
			t.Fatal(err)
		}
		if plan := tg.plan(t, "SELECT id FROM indexed WHERE "+where, args...); !strings.Contains(plan, "by_name") {
			t.Errorf("%s does not use the index:\n%s", where, plan)
		}
	})
}

func (tg *target) plan(t *testing.T, query string, args ...any) string {
	t.Helper()
	rows, err := tg.db.QueryContext(t.Context(), tg.explain+query, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	for rows.Next() {
		cells := make([]sql.NullString, len(columns))
		into := make([]any, len(columns))
		for i := range cells {
			into[i] = &cells[i]
		}
		if err := rows.Scan(into...); err != nil {
			t.Fatal(err)
		}
		for _, cell := range cells {
			b.WriteString(cell.String + " ")
		}
		b.WriteByte('\n')
	}
	return b.String()
}
