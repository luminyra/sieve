package sieve

import (
	"database/sql/driver"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// value is a scalar of any type: a string or enum in s, a float in f, and
// anything else in i, with timestamps in Unix microseconds and durations in
// nanoseconds.
type value struct {
	s    string
	i    int64
	f    float64
	null bool
}

var (
	errType     = errors.New("wrong type")
	errRange    = errors.New("out of range")
	errFraction = errors.New("too precise")
)

// The range of a protobuf Timestamp.
var (
	minTime = time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro()
	maxTime = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMicro() - 1
)

// parseValue reads the text of a value in a filter as type t.
func parseValue(t Type, text string) (value, error) {
	switch t {
	case Int:
		n, err := parseInt(text)
		return value{i: n}, err
	case Float:
		f, err := parseFloat(text)
		return value{f: f}, err
	case Bool:
		switch text {
		case "true":
			return value{i: 1}, nil
		case "false":
			return value{}, nil
		}
		return value{}, errType
	case Timestamp:
		ts, err := parseTime(text)
		if err != nil {
			return value{}, err
		}
		if ts.Nanosecond()%1000 != 0 {
			return value{}, errFraction
		}
		return value{i: ts.UnixMicro()}, nil
	case Duration:
		d, err := parseDuration(text)
		return value{i: d}, err
	}
	return value{s: text}, nil
}

// digits returns the number of decimal digits s starts with.
func digits(s string) int {
	n := 0
	for n < len(s) && s[n] >= '0' && s[n] <= '9' {
		n++
	}
	return n
}

func parseInt(s string) (int64, error) {
	abs := strings.TrimPrefix(s, "-")
	if n := digits(abs); n == 0 || n != len(abs) {
		return 0, errType
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, errRange
	}
	return n, nil
}

// parseFloat accepts decimal notation with an optional exponent, and none of
// the other forms of strconv.ParseFloat, such as "inf" and "0x1p-2".
func parseFloat(s string) (float64, error) {
	rest := strings.TrimPrefix(s, "-")
	n := digits(rest)
	if n == 0 {
		return 0, errType
	}
	rest = rest[n:]
	if fraction, ok := strings.CutPrefix(rest, "."); ok {
		if n = digits(fraction); n == 0 {
			return 0, errType
		}
		rest = fraction[n:]
	}
	if rest != "" {
		if rest[0] != 'e' && rest[0] != 'E' {
			return 0, errType
		}
		rest = rest[1:]
		if rest != "" && (rest[0] == '+' || rest[0] == '-') {
			rest = rest[1:]
		}
		if n = digits(rest); n == 0 || n != len(rest) {
			return 0, errType
		}
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, errRange
	}
	return f, nil
}

func parseTime(s string) (time.Time, error) {
	ts, err := time.Parse(time.RFC3339, s)
	// Parse also takes an hour of one digit, a decimal comma and offsets that
	// RFC 3339 does not have.
	if err != nil || s[len("2006-01-02T15")] != ':' || strings.Contains(s, ",") {
		return ts, errType
	}
	if n := len(s); s[n-1] != 'Z' && (s[n-5:n-3] > "23" || s[n-2:] > "59") {
		return ts, errType
	}
	if us := ts.UnixMicro(); us < minTime || us > maxTime {
		return ts, errRange
	}
	return ts, nil
}

// parseDuration reads seconds with up to nine decimals and an "s", exactly.
func parseDuration(s string) (int64, error) {
	number, ok := strings.CutSuffix(s, "s")
	if !ok {
		return 0, errType
	}
	whole, fraction, dot := strings.Cut(number, ".")
	abs := strings.TrimPrefix(whole, "-")
	if n := digits(abs); n == 0 || n != len(abs) || digits(fraction) != len(fraction) || dot && fraction == "" {
		return 0, errType
	}
	fraction = strings.TrimRight(fraction, "0")
	if len(fraction) > 9 {
		return 0, errFraction
	}
	n, err := strconv.ParseInt(whole+fraction+strings.Repeat("0", 9-len(fraction)), 10, 64)
	if err != nil {
		return 0, errRange
	}
	return n, nil
}

// settle follows pointers and driver.Valuer to a plain value. A nil pointer
// and SQL NULL become nil. The Valuer of a list or map is left alone, as it
// encodes the whole for a column.
func settle(t Type, v any) (any, error) {
	switch v.(type) {
	case nil, string, int64, int, float64, bool, time.Time, time.Duration, []string, map[string]string:
		return v, nil
	}
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return nil, nil
		}
		rv = rv.Elem()
	}
	v = rv.Interface()
	if valuer, ok := v.(driver.Valuer); ok && t < StringList {
		return valuer.Value()
	}
	return v, nil
}

// scalar converts a settled Go value to type t.
func scalar(t Type, v any) (value, error) {
	if v == nil {
		return value{null: true}, nil
	}
	switch t {
	case Int:
		n, err := toInt(v)
		return value{i: n}, err
	case Float:
		f, err := toFloat(v)
		return value{f: f, null: f != f}, err
	case Bool:
		rv := reflect.ValueOf(v)
		if rv.Kind() != reflect.Bool {
			return value{}, errType
		}
		if rv.Bool() {
			return value{i: 1}, nil
		}
		return value{}, nil
	case Timestamp:
		ts, ok := v.(time.Time)
		if s, text := v.(string); text {
			var err error
			if ts, err = parseTime(s); err != nil {
				return value{}, err
			}
		} else if !ok {
			return value{}, errType
		}
		return value{i: ts.UnixMicro()}, nil
	case Duration:
		if s, ok := v.(string); ok {
			d, err := parseDuration(s)
			return value{i: d}, err
		}
		d, ok := v.(time.Duration)
		if !ok {
			return value{}, errType
		}
		return value{i: int64(d)}, nil
	}
	if s, ok := v.(string); ok {
		return value{s: s}, nil
	}
	if rv := reflect.ValueOf(v); rv.Kind() == reflect.String {
		return value{s: rv.String()}, nil
	}
	return value{}, errType
}

func toInt(v any) (int64, error) {
	switch v := v.(type) {
	case int64:
		return v, nil
	case int:
		return int64(v), nil
	case json.Number:
		return parseInt(string(v))
	case time.Duration:
		return 0, errType
	}
	rv := reflect.ValueOf(v)
	switch {
	case rv.CanInt():
		return rv.Int(), nil
	case rv.CanUint():
		if rv.Uint() > math.MaxInt64 {
			return 0, errRange
		}
		return int64(rv.Uint()), nil
	case rv.CanFloat():
		// JSON decodes numbers to float64.
		f := rv.Float()
		if f != math.Trunc(f) {
			return 0, errType
		}
		if f < math.MinInt64 || f >= math.MaxInt64 {
			return 0, errRange
		}
		return int64(f), nil
	}
	return 0, errType
}

func toFloat(v any) (float64, error) {
	if n, ok := v.(json.Number); ok {
		return parseFloat(string(n))
	}
	rv := reflect.ValueOf(v)
	switch {
	case rv.CanFloat():
		return rv.Float(), nil
	case rv.CanInt() && rv.Type() != reflect.TypeFor[time.Duration]():
		return float64(rv.Int()), nil
	case rv.CanUint():
		return float64(rv.Uint()), nil
	}
	return 0, errType
}
