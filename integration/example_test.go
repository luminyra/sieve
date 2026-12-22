package integration

import (
	"context"
	"database/sql"
	"fmt"
	"log"

	"github.com/luminyra/cask"
	"github.com/luminyra/sieve"
)

// A filter becomes part of a cask query through its named arguments.
func Example_cask() {
	ctx := context.Background()
	pool, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		log.Fatal(err)
	}
	defer pool.Close()
	pool.SetMaxOpenConns(1)
	db, err := cask.New(pool, cask.Config{Dialect: cask.SQLite})
	if err != nil {
		log.Fatal(err)
	}
	if _, err := db.Exec(ctx, `CREATE TABLE books (title TEXT, tenant TEXT, pages INTEGER);
		INSERT INTO books VALUES ('Emma', 't1', 474), ('Ulysses', 't1', 730), ('Walden', 't2', 352)`); err != nil {
		log.Fatal(err)
	}

	books, err := sieve.New(sieve.Config{Fields: []sieve.Field{
		{Name: "title", Type: sieve.String},
		{Name: "pages", Type: sieve.Int},
	}})
	if err != nil {
		log.Fatal(err)
	}
	filter, err := books.Compile(`pages > 300 AND -title = "U*"`)
	if err != nil {
		log.Fatal(err)
	}
	where, args, err := filter.NamedSQL(sieve.SQLite, "filter")
	if err != nil {
		log.Fatal(err)
	}
	titles, err := db.List[string](ctx, "SELECT title FROM books WHERE tenant = @tenant AND "+where+" ORDER BY title",
		cask.Args{"tenant": "t1"}, cask.Args(args))
	fmt.Println(titles, err)
	// Output: [Emma] <nil>
}
