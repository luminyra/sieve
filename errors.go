package sieve

import (
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"
)

// Reasons a filter is refused. [Schema.Compile] returns them wrapped in an
// [*Error] that says where.
var (
	// ErrSyntax means the text is not a filter.
	ErrSyntax = errors.New("syntax error")
	// ErrUnsupported means the text uses a part of AIP-160 that sieve leaves
	// out, such as functions.
	ErrUnsupported = errors.New("not supported")
	// ErrField means a field the schema does not declare.
	ErrField = errors.New("unknown field")
	// ErrOperator means an operator the field does not allow.
	ErrOperator = errors.New("operator not allowed")
	// ErrValue means a value that does not fit the type of the field.
	ErrValue = errors.New("invalid value")
	// ErrLimit means a filter beyond one of the [Limits].
	ErrLimit = errors.New("limit exceeded")
)

// Errors that point to the program rather than to the filter. Do not send
// them to clients.
var (
	// ErrSchema means [New] was given an invalid [Config], or a schema that
	// cannot be compiled to SQL as asked.
	ErrSchema = errors.New("sieve: invalid schema")
	// ErrRow means a value to match does not have the type its field
	// declares.
	ErrRow = errors.New("sieve: invalid row")
	// ErrNotCompiled means a nil or zero [Filter], which matches nothing
	// rather than everything.
	ErrNotCompiled = errors.New("sieve: filter was not compiled")
)

// Error is what is wrong with a filter. Its text holds the position, the
// offending part of the filter and what the schema expects there, never a
// column name or a stored value, so it can be returned to the client.
type Error struct {
	Pos    int    // byte offset in the filter
	Reason error  // ErrSyntax, ErrUnsupported, ErrField, ErrOperator, ErrValue or ErrLimit
	Detail string // what is wrong, in English
}

// Error returns the position and the detail.
func (e *Error) Error() string {
	return "invalid filter at byte " + strconv.Itoa(e.Pos) + ": " + e.Detail
}

// Unwrap returns the reason, for errors.Is.
func (e *Error) Unwrap() error { return e.Reason }

func fail(pos int, reason error, format string, args ...any) error {
	return &Error{Pos: pos, Reason: reason, Detail: fmt.Sprintf(format, args...)}
}

// excerpt quotes s for an error, shortened to a bounded length.
func excerpt(s string) string {
	const limit = 40
	if len(s) <= limit {
		return strconv.Quote(s)
	}
	end := limit
	for !utf8.RuneStart(s[end]) {
		end--
	}
	return strconv.Quote(s[:end]) + "..."
}
