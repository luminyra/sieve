// Package sieve checks filter expressions that users or API clients type,
// such as
//
//	status = OPEN AND (assignee = "ada" OR labels.team = "core") AND -title:"draft*"
//
// and evaluates them in memory or compiles them to a SQL condition. The
// language is the filtering language of Google's API Improvement Proposal
// 160, https://google.aip.dev/160.
//
// # Schema
//
// [New] takes the fields that filters may use, each with a type, the allowed
// operators and a SQL column. [Schema.Compile] parses a filter and checks it
// against them. Anything not declared, not supported or not of the right type
// is an [*Error] with a byte position, which is safe to return to the client.
//
// # Precedence
//
// As AIP-160 has it, OR binds tighter than AND, unlike in SQL and most
// programming languages: "a AND b OR c" means "a AND (b OR c)".
// [Filter.String] shows how a filter was understood. White space between
// terms is an AND.
//
// # Evaluation
//
// [Filter.Match] and [Filter.MatchValue] test one row in memory.
// [Filter.SQL] and [Filter.NamedSQL] return a condition for PostgreSQL, MySQL
// or SQLite that selects the same rows. Values are always arguments and
// columns come from the schema only. Strings compare byte by byte in both,
// also in a column whose collation ignores case; only a nondeterministic
// collation or the citext type of PostgreSQL is not overridden.
//
// # Null
//
// A comparison with null is false, except that "a != 1" is true, and NOT
// turns either around: a filter and its negation never both miss a row. A key
// that a map lacks is different in one way: "m.key != 1" is false without
// the key, while "NOT m.key = 1" is true. An empty list or map is the same as
// null.
//
// # Limits
//
// [Limits] bounds the length of a filter, its nesting, its terms and its
// wildcards, with defaults that apply without being set. Matching a row looks
// at each term at most once.
package sieve
