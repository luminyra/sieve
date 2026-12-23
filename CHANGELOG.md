# Changelog

All notable changes to this project are documented in this file. The format
is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and this
project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.0] - 2026-12-23

Released as `v0.1.0`.

### Added

- `New` builds a `Schema` from the fields that filters may use: strings, integers, floats, booleans, timestamps, durations, enums, string lists and string maps, each with its allowed operators and SQL column.
- `Schema.Compile` parses the filter language of AIP-160, in which `OR` binds tighter than `AND`, and checks it against the schema. An `Error` holds a byte position, a reason and a text that can be returned to clients. What is not supported, such as functions, is refused.
- `Limits` bounds the length, nesting, terms and wildcards of a filter, with defaults.
- `Filter.String` writes a filter in canonical form with its grouping spelled out.
- `Filter.Match` and `Filter.MatchValue` test a row in memory, through a lookup function or from a struct or `map[string]any`.
- `Filter.SQL` returns a condition for PostgreSQL, MySQL or SQLite with positional placeholders that continue those of the surrounding statement, and `Filter.NamedSQL` one with named placeholders. The condition selects the rows that match in memory, whatever the collation of the columns.
