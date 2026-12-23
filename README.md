<img align="right" src="https://images.luminyra.dev/luminyra/github/sieve/logo-v6.webp" alt="A sieve catching red berries." width="96" height="96">

# sieve

[![Go Reference](https://pkg.go.dev/badge/github.com/luminyra/sieve.svg)](https://pkg.go.dev/github.com/luminyra/sieve)
[![CI](https://github.com/luminyra/sieve/actions/workflows/ci.yml/badge.svg)](https://github.com/luminyra/sieve/actions/workflows/ci.yml)
[![Go Report Card](https://goreportcard.com/badge/github.com/luminyra/sieve)](https://goreportcard.com/report/github.com/luminyra/sieve)
[![Go 1.27+](https://img.shields.io/badge/Go-1.27%2B-00ADD8?logo=go&logoColor=white)](https://go.dev/doc/devel/release)

sieve lets users and API clients type filters such as `status = OPEN AND -title:"draft*"` and runs them safely, in memory or as a SQL condition. Like a kitchen sieve, it lets through only what fits: a filter can use the fields, operators and values you declared, and every row passes the same mesh whether it is tested in Go or in the database.

- **A known language.** The filter syntax of Google's [AIP-160](https://google.aip.dev/160), as used by the `filter` parameter of many Google APIs. What sieve leaves out is refused with an error, never ignored; [every deviation is listed](#deviations-from-aip-160).
- **Only what you declare.** A schema names each field with its type, operators and column. Everything else is an error with a byte position that you can return to the client.
- **SQL without injection.** Values are always arguments. Column names come from the schema, are validated and quoted. `%`, `_` and the like in a value are escaped.
- **Same rows everywhere.** Null, case, Unicode, trailing spaces and wildcards give the same result in memory and on PostgreSQL, MySQL and SQLite, whose defaults differ. Random filters over random rows are compared on all of them.
- **Bounded.** Length, nesting, terms and wildcards are limited by default. There are no functions, arithmetic or loops.
- **Small.** The standard library only. Bring your own driver.

> **`OR` binds tighter than `AND`.** AIP-160 says so, to match how people speak: `a AND b OR c` means `a AND (b OR c)`, the reverse of SQL and Go. sieve follows it. Tell your users, suggest parentheses, and show them `filter.String()`, which writes the grouping out.

<p align="center"><img src="https://images.luminyra.dev/luminyra/github/sieve/cover.webp" alt="A sieve holds red berries while fine grains fall into a blue bowl." width="640"></p>

## Contents

- [When to use it](#when-to-use-it) · [Install](#install) · [Getting started](#getting-started) · [The language](#the-language)
- [Common tasks](#common-tasks) · [Null and missing values](#null-and-missing-values) · [Deviations from AIP-160](#deviations-from-aip-160)
- [How it works](#how-it-works) · [API at a glance](#api-at-a-glance) · [Development](#development)

## When to use it

Use sieve for the `filter` parameter of a list endpoint, the search box of an admin console, or a saved filter that decides which events a subscriber receives, and above all when the same filter must work in the database and in memory.

Do not use it for:

- **Rules and scripts.** sieve has no functions, arithmetic, variables or comparisons between two fields. For general expressions use [cel-go](https://github.com/google/cel-go), a typed and portable language with a formal definition, or [expr](https://github.com/expr-lang/expr), which feels closer to Go. Both are far more capable; neither turns an expression into SQL out of the box.
- **Filters that programmers write.** Conditions fixed in the code are clearer as SQL or with a query builder.
- **Full-text search.** A bare word is a plain substring search, without ranking, stemming or folding of case.
- **Ordering, pagination and aggregation.** A filter only chooses rows.

If your API is defined in protobuf and you want functions in filters, look at [aip-go](https://github.com/einride/aip-go), whose `filtering` package parses and type-checks AIP-160 and leaves the evaluation to you.

## Install

There is no tagged version yet, so install the main branch:

```sh
go get github.com/luminyra/sieve@main
```

Requires Go 1.27 or later. sieve imports only the standard library.

## Getting started

```go
package main

import (
	"fmt"
	"log"

	"github.com/luminyra/sieve"
)

func main() {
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
}
```

```text
status = OPEN AND (votes >= 10 OR labels.team = "core")
(("status" = $1) AND (("votes" >= CAST($2 AS bigint)) OR (("labels" ->> CAST($3 AS text)) = CAST($4 AS text))))
OPEN 10 team core
true <nil>
invalid filter at byte 26: "many" does not fit votes; expected an integer, such as 42
```

Build the schema once, at startup. A `Schema` and a `Filter` are immutable and safe for concurrent use.

<a href="https://images.luminyra.dev/luminyra/github/sieve/demo.webp"><img src="https://images.luminyra.dev/luminyra/github/sieve/demo.webp" alt="Open issues with 12 votes or with 3 votes on team core match. A closed issue with 12 votes on team core fails." width="960"></a>

## The language

| Write | Meaning |
| --- | --- |
| `a = 1`, `a != 1`, `a < 1`, `a <= 1`, `a > 1`, `a >= 1` | comparison; the field is on the left, a value on the right |
| `x AND y`, `x y` | both; white space between terms is an `AND` |
| `x OR y` | either; binds tighter than `AND` |
| `NOT x`, `-x` | not; applies to the one term or group after it |
| `(x OR y) z` | grouping |
| `author.name = Hugo` | a nested field, declared as `author.name` |
| `labels.env = prod`, `labels."app.io/name" = web` | the value of a key in a map |
| `tags:go` | a list contains an element |
| `labels:env` | a map has a key |
| `a:*` | the field is set: not null, and not an empty list or map |
| `name:Hugo` | the same as `name = Hugo` |
| `title = "Les *"`, `tags:"v1.*"` | `*` stands for any text, also none, in a string compared with `=`, `!=` or `:` |
| `Hugo`, `"Victor Hugo"` | a field with `Search` contains the text |

Keywords are written in capitals. Text of letters, digits, emoji and `_ - + * / @ .` needs no quotes; anything else goes in single or double quotes, where `\\`, `\"`, `\'` and `\*` stand for the character itself. Quotes do not change the type of a value: `votes = "10"` is a number comparison.

| Type | Values in a filter | Operators | Go value | PostgreSQL | MySQL | SQLite |
| --- | --- | --- | --- | --- | --- | --- |
| `String` | any text | all | `string` | `TEXT`, `VARCHAR` | the same, in `utf8mb4` | `TEXT` |
| `Int` | `42`, `-7` | all | any integer | integer types | integer types | `INTEGER` |
| `Float` | `2.5`, `1e9` | all | `float64`, `float32` | `DOUBLE PRECISION`, `NUMERIC` | `DOUBLE`, `DECIMAL` | `REAL` |
| `Bool` | `true`, `false` | `=` `!=` `:` | `bool` | `BOOLEAN` | `BOOLEAN` | 0 or 1 |
| `Timestamp` | `"2026-01-31T09:30:00Z"` | all | `time.Time` | `TIMESTAMPTZ` | `DATETIME(6)` in UTC | `INTEGER`, Unix microseconds |
| `Duration` | `20s`, `1.5s` | all | `time.Duration` | `BIGINT`, nanoseconds | the same | the same |
| `Enum` | one of `Values` | `=` `!=` `:` | `string` | text or a native enum | text or `ENUM` | `TEXT` |
| `StringList` | an element | `:` | `[]string` | `TEXT[]` | `JSON` array | JSON array |
| `StringMap` | a key, or the value of a key | `:` on the map, all on a key | `map[string]string` | `JSONB` object | `JSON` object | JSON object |

Strings compare byte by byte: case and accents matter, and `<` orders by code point. Timestamps compare to the microsecond, which is what the databases store.

## Common tasks

### Filter a list endpoint

```go
filter, err := issues.Compile(r.URL.Query().Get("filter"))
if err != nil {
	http.Error(w, err.Error(), http.StatusBadRequest) // no column or stored value in it
	return
}
where, args, err := filter.SQL(sieve.Postgres, tenant)
if err != nil {
	return err // the schema is wrong, not the client
}
rows, err := db.QueryContext(ctx, "SELECT id, title FROM issues WHERE tenant = $1 AND "+where, args...)
```

Pass the arguments of the placeholders before the condition to `SQL`. They come back first in `args`, and the placeholders of the condition count on from them, so no offset can be wrong. MySQL and SQLite use `?`, in the same order. A blank filter gives `TRUE`.

The condition is in parentheses and combines with `AND` and `OR`. For a row that does not match it may be `NULL` rather than false, so negate the filter with `NOT`, not the condition. Restrictions such as the tenant belong in your SQL, not in the text of the filter.

### Use it in a cask query

`NamedSQL` names the placeholders `@filter1`, `@filter2` and so on, and returns the arguments by name, which is what [cask](https://github.com/luminyra/cask) binds:

```go
where, args, err := filter.NamedSQL(sieve.Postgres, "filter")
if err != nil {
	return err
}
list, err := db.List[Issue](ctx, "SELECT * FROM issues WHERE tenant = @tenant AND "+where+" ORDER BY id LIMIT 50",
	cask.Args{"tenant": tenant}, cask.Args(args))
```

sieve does not import cask. The arguments are a plain `map[string]any`, so `pgx.NamedArgs(args)` works too. Choose a prefix that none of your own arguments start with.

### Match in memory

`MatchValue` takes a struct, a pointer to one or a `map[string]any`:

```go
type Issue struct {
	Title   string            `json:"title"`
	Status  string            `json:"status"`
	Votes   *int              `json:"votes"` // nil is null
	Created time.Time         `json:"create_time"`
	Labels  map[string]string `json:"labels"`
}

ok, err := filter.MatchValue(issue)
```

A struct field is found by its `sieve` tag, its `json` tag or its Go name. If the type lacks a field of the schema, every match fails, not only those that use it, so the first test shows it. Pointers, `sql.Null` and other `driver.Valuer` types are followed. Decoded JSON works as it is: integral `float64` values, `[]any`, and timestamps and durations as strings.

`Match` avoids reflection over the row by asking a function for each field:

```go
ok, err := filter.Match(func(field string) any {
	switch field {
	case "title":
		return issue.Title
	case "votes":
		return issue.Votes
	}
	return nil // null
})
```

An error from either means the row does not fit the schema; it is `ErrRow` and not the client's fault.

### Restrict operators

`Ops` narrows what can be written for a field, for example to keep filters to columns with an index:

```go
{Name: "email", Type: sieve.String, Ops: sieve.Eq},
{Name: "create_time", Type: sieve.Timestamp, Ops: sieve.Lt | sieve.Ge},
```

Negation stays possible: `NOT email = "a@b.c"`.

### Report errors

```go
if e, ok := errors.AsType[*sieve.Error](err); ok {
	return invalidArgument("filter", e.Pos, e.Detail)
}
```

`Pos` counts bytes from 0. `Reason`, or `errors.Is`, tells `ErrSyntax`, `ErrUnsupported`, `ErrField`, `ErrOperator`, `ErrValue` and `ErrLimit` apart. The text quotes at most 40 bytes of the filter, and lists the operators or enum values the field allows.

### Set limits

| Limit | Default | Most | Counts |
| --- | --- | --- | --- |
| `Length` | 4096 | 16384 | bytes of the filter |
| `Depth` | 16 | 50 | nested parentheses |
| `Terms` | 50 | 500 | comparisons; a bare word counts once for each field with `Search` |
| `Wildcards` | 5 | 50 | stars in values, but not `a:*`; negative allows none |

The limits bound the work per row, not the rows: a filter on a column without an index, a leading wildcard or a bare word reads the whole table. Use `Ops`, a `LIMIT` and a query timeout too.

## Null and missing values

| Filter | Field is null | Map lacks the key | Reason |
| --- | --- | --- | --- |
| `a = 1`, `a < 1`, `a:*`, a bare word | no | no | there is nothing to compare |
| `a != 1` | **yes** | **no** | AIP-160: true unless `a` equals 1, but an entry whose map is not set is skipped |
| `NOT a = 1`, `NOT a < 1`, `NOT a:*` | yes | yes | true if the term is not true |

A filter and its negation always split the rows in two: there is no third outcome as with SQL's `NULL`. An empty list or map, a JSON `null` in its column and a null column are the same. The word `null` is not a value; write `NOT a:*`.

## Deviations from AIP-160

Refused, with `ErrUnsupported` or `ErrSyntax`:

- Functions, such as `regex(name, "a.*")`.
- A group as a value: write `(a = 1 OR a = 2)` instead of `a = (1 OR 2)`.
- `null` without quotes as a value.
- A field name in quotes, except for the key of a map.
- Special characters outside quotes, other than `_ - + * / @ .`. Timestamps therefore need quotes.
- `and`, `or` and `not` in small letters as bare words, which are almost always meant as operators. Quote them to search for them.
- A wildcard in a bare word or a map key, or with `<`, `<=`, `>` and `>=`.
- Lists of anything but strings, `:` into the fields of list elements (`r.foo:42`), and `:*` on a message such as `author:*`.

Different:

- `a:*` on a scalar tests for null. AIP-160 treats a field with its default value, such as 0 or `""`, as not present.
- `a.b != 1` on a declared nested field is true when `a` is not set, since a column does not tell the two apart. AIP-160 recommends skipping the row, as sieve does for maps.
- `NOT m.key = 1` is true when the map lacks the key, so that `NOT` always gives the opposite. Read strictly, AIP-160 skips the row there too.
- Bare words match the fields with `Search` only, exactly and with their case, and all of them have to match. AIP-160 allows any fuzzy matching.
- Booleans and enums allow `=` and `!=`, which AIP-160 advises against but uses in its examples. Set `Ops: sieve.Has` to follow the advice.
- Timestamps take at most 6 decimals (further zeros are fine) and the years 1 to 9999, durations about 292 years.

Beyond it: backslash escapes in strings, and `*` in the middle of a string.

## How it works

A hand-written parser follows the published grammar. Only parentheses recurse, and their depth is checked before going down. The compiler looks up each field, converts the value to the type of the field and pushes every negation down to the comparisons, where it becomes the opposite operator plus `OR a IS NULL`. That leaves a tree of `AND` and `OR` only, in which SQL's `NULL` and false have the same effect; memory and SQL are both produced from it.

Matching visits each term at most once and stops as soon as the result is known. A wildcard takes the leftmost occurrence of each piece and never backtracks.

The databases disagree about text, so the SQL says what it wants:

| | PostgreSQL | MySQL | SQLite |
| --- | --- | --- | --- |
| `a = "x"` | `=` | `=` on the plain column, so that an index can be used, `AND` the exact comparison | `COLLATE BINARY` |
| `a < "x"` | `COLLATE "C"` | `COLLATE utf8mb4_0900_bin` | `COLLATE BINARY` |
| `a = "x*"` | `LIKE`, escaped | `LIKE` in that collation, escaped | `GLOB`, escaped, since `LIKE` ignores case |
| `tags:x` | `@>`, which can use a GIN index | `MEMBER OF` | `json_each` |

PostgreSQL arguments are cast, so a number too large for a `SMALLINT` column is a comparison that fails, not a failing query. SQLite columns are quoted with backquotes, because SQLite takes an unknown name in double quotes for a string.

Things to know about the databases:

- **PostgreSQL:** `citext` columns and nondeterministic collations keep their own equality. A `String` column must be a text type; a `UUID` column fails with a type error. A `FLOAT` column should not hold `NaN`, which PostgreSQL orders above all numbers and sieve treats as null in memory.
- **MySQL:** version 8.0.17 or later. MariaDB lacks the collation and `MEMBER OF`. Use a `parseTime=true` DSN with the `loc` that the application writes with, normally UTC.
- **SQLite:** a time stored as text, as drivers do with a `time.Time`, cannot be compared; store Unix microseconds.
- **Lists and maps** must hold strings only, and on SQLite valid JSON.

## API at a glance

| Task | API |
| --- | --- |
| Declare fields | `New`, `Config`, `Field`, `Schema`, `ErrSchema` |
| Types | `String`, `Int`, `Float`, `Bool`, `Timestamp`, `Duration`, `Enum`, `StringList`, `StringMap` |
| Operators | `Ops`, `Eq`, `Ne`, `Lt`, `Le`, `Gt`, `Ge`, `Has` |
| Bound the cost | `Limits` |
| Compile | `Schema.Compile`, `Filter`, `Filter.String` |
| Match in memory | `Filter.Match`, `Filter.MatchValue`, `ErrRow` |
| Write SQL | `Filter.SQL`, `Filter.NamedSQL`, `Postgres`, `MySQL`, `SQLite` |
| Explain a refusal | `Error`, `ErrSyntax`, `ErrUnsupported`, `ErrField`, `ErrOperator`, `ErrValue`, `ErrLimit` |

A nil or zero `Filter` matches nothing: its methods fail with `ErrNotCompiled`, so an ignored compile error does not open the table.

## Development

`make check` checks formatting and module metadata, vets, runs shuffled race tests, enforces 95% statement coverage and fuzzes the parser and the compiler. To fuzz for longer, run `make fuzz FUZZTIME=1m`.

The tests generate random filters together with a reference evaluation that shares no code with sieve, and rows full of nulls, mixed case, combining characters, trailing spaces, quotes and SQL fragments. Matching must agree with the reference, and the rows each database selects must agree with matching. The [integration](integration) module does this on SQLite as part of `make check`; `make integration` adds PostgreSQL and MySQL in disposable Docker containers. `FuzzParse` checks that formatting a parsed filter and parsing it again gives the same tree.

Run `make bench` to measure compiling and matching. The [examples](example_test.go) are tested.

## Versioning

sieve follows [semantic versioning](https://semver.org/). No version has been released yet; until v1.0 the API may change. Changes are listed in the [changelog](CHANGELOG.md).

## Contributing

Questions, bug reports and pull requests are welcome. See the [contributing guide](https://github.com/luminyra/.github/blob/main/CONTRIBUTING.md) and [security policy](https://github.com/luminyra/.github/blob/main/SECURITY.md).

sieve is released under the [MIT License](LICENSE).
