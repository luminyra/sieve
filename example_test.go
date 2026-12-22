package sieve_test

import (
	"errors"
	"fmt"
	"log"

	"github.com/luminyra/sieve"
)

func Example() {
	issues, err := sieve.New(sieve.Config{Fields: []sieve.Field{
		{Name: "title", Type: sieve.String, Search: true},
		{Name: "status", Type: sieve.Enum, Values: []string{"OPEN", "CLOSED"}},
		{Name: "votes", Type: sieve.Int},
		{Name: "create_time", Type: sieve.Timestamp, Column: "created_at"},
		{Name: "labels", Type: sieve.StringMap},
	}})
	if err != nil {
		log.Fatal(err)
	}

	filter, err := issues.Compile(`status = OPEN AND votes >= 10 OR labels.team = "core"`)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(filter)

	where, args, err := filter.SQL(sieve.Postgres)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(where)
	fmt.Println(args...)

	ok, err := filter.MatchValue(map[string]any{"status": "OPEN", "votes": 12})
	fmt.Println(ok, err)

	_, err = issues.Compile(`status = OPEN AND votes > many`)
	fmt.Println(err)
	// Output:
	// status = OPEN AND (votes >= 10 OR labels.team = "core")
	// (("status" = $1) AND (("votes" >= CAST($2 AS bigint)) OR (("labels" ->> CAST($3 AS text)) = CAST($4 AS text))))
	// OPEN 10 team core
	// true <nil>
	// invalid filter at byte 26: "many" does not fit votes; expected an integer, such as 42
}

func ExampleFilter_String() {
	s, err := sieve.New(sieve.Config{Fields: []sieve.Field{{Name: "a", Type: sieve.Int}, {Name: "b", Type: sieve.Int}}})
	if err != nil {
		log.Fatal(err)
	}
	for _, text := range []string{"a = 1 AND a = 2 OR b = 3", "(a = 1 AND a = 2) OR b = 3", "a = 1 -b = 2"} {
		filter, err := s.Compile(text)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println(filter)
	}
	// Output:
	// a = 1 AND (a = 2 OR b = 3)
	// (a = 1 AND a = 2) OR b = 3
	// a = 1 AND NOT b = 2
}

func ExampleFilter_SQL() {
	s, err := sieve.New(sieve.Config{Fields: []sieve.Field{{Name: "title", Type: sieve.String, Column: "b.title"}}})
	if err != nil {
		log.Fatal(err)
	}
	filter, err := s.Compile(`title = "100%*"`)
	if err != nil {
		log.Fatal(err)
	}
	where, args, err := filter.SQL(sieve.Postgres, "tenant-7")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("SELECT b.id FROM books b WHERE b.tenant = $1 AND " + where)
	fmt.Printf("%q\n", args)
	// Output:
	// SELECT b.id FROM books b WHERE b.tenant = $1 AND ("b"."title" LIKE CAST($2 AS text) ESCAPE '!')
	// ["tenant-7" "100!%%"]
}

func ExampleFilter_NamedSQL() {
	s, err := sieve.New(sieve.Config{Fields: []sieve.Field{{Name: "pages", Type: sieve.Int}}})
	if err != nil {
		log.Fatal(err)
	}
	filter, err := s.Compile("pages > 100 pages < 200")
	if err != nil {
		log.Fatal(err)
	}
	where, args, err := filter.NamedSQL(sieve.SQLite, "filter")
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(where)
	fmt.Println(args)
	// Output:
	// ((`pages` > @filter1) AND (`pages` < @filter2))
	// map[filter1:100 filter2:200]
}

func ExampleFilter_Match() {
	s, err := sieve.New(sieve.Config{Fields: []sieve.Field{{Name: "path", Type: sieve.String}, {Name: "size", Type: sieve.Int}}})
	if err != nil {
		log.Fatal(err)
	}
	filter, err := s.Compile(`path = "*.go" AND size > 1000`)
	if err != nil {
		log.Fatal(err)
	}
	ok, err := filter.Match(func(field string) any {
		switch field {
		case "path":
			return "cmd/main.go"
		case "size":
			return 2048
		}
		return nil
	})
	fmt.Println(ok, err)
	// Output: true <nil>
}

func ExampleError() {
	s, err := sieve.New(sieve.Config{Fields: []sieve.Field{{Name: "votes", Type: sieve.Int}}})
	if err != nil {
		log.Fatal(err)
	}
	_, err = s.Compile("votes > 1 AND secret = 1")
	if e, ok := errors.AsType[*sieve.Error](err); ok {
		fmt.Println(e.Pos, errors.Is(err, sieve.ErrField))
		fmt.Println(e)
	}
	// Output:
	// 14 true
	// invalid filter at byte 14: unknown field "secret"
}
