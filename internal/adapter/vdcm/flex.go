package vdcm

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// The vDCM API documentation states that enums and optional elements can be
// added without a version change, and the lab captures contain many nulls.
// Every scalar read from a payload therefore goes through one of these
// tolerant types: a null, a value of an unexpected JSON type, or an object where
// a scalar was expected decodes to the zero value instead of failing the whole
// list. Unknown enum values are kept verbatim as strings.

// str is a tolerant string: numbers and booleans are kept as their JSON text,
// null, objects and arrays decode to "".
type str string

// UnmarshalJSON implements json.Unmarshaler.
func (s *str) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil
	}
	switch b[0] {
	case '"':
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return nil //nolint:nilerr // tolerant decoding by design
		}
		*s = str(v)
	case '{', '[':
		*s = ""
	default:
		if string(b) == "null" {
			*s = ""
			return nil
		}
		*s = str(b)
	}
	return nil
}

func (s str) String() string { return string(s) }

// trimmed returns the value without surrounding white space.
func (s str) trimmed() string { return strings.TrimSpace(string(s)) }

// num is a tolerant number: numeric strings are accepted, anything else is 0.
type num float64

// UnmarshalJSON implements json.Unmarshaler.
func (n *num) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	if b[0] == '"' {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return nil //nolint:nilerr // tolerant decoding by design
		}
		f, err := strconv.ParseFloat(strings.TrimSpace(strings.ReplaceAll(v, ",", ".")), 64)
		if err == nil {
			*n = num(f)
		}
		return nil
	}
	if f, err := strconv.ParseFloat(string(b), 64); err == nil {
		*n = num(f)
	}
	return nil
}

// int returns the value as an int.
func (n num) int() int { return int(n) }

// int64 returns the value as an int64.
func (n num) int64() int64 { return int64(n) }

// flag is a tolerant boolean: the strings "true"/"false" are accepted.
type flag bool

// UnmarshalJSON implements json.Unmarshaler.
func (f *flag) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	switch strings.Trim(strings.ToLower(string(b)), `"`) {
	case "true":
		*f = true
	default:
		*f = false
	}
	return nil
}

// strList is a tolerant list of strings: a single string is read as a list of
// one, null and other shapes as an empty list.
type strList []string

// UnmarshalJSON implements json.Unmarshaler.
func (l *strList) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 {
		return nil
	}
	switch b[0] {
	case '[':
		var raw []json.RawMessage
		if err := json.Unmarshal(b, &raw); err != nil {
			return nil //nolint:nilerr // tolerant decoding by design
		}
		out := make([]string, 0, len(raw))
		for _, r := range raw {
			var s str
			_ = s.UnmarshalJSON(r)
			if s != "" {
				out = append(out, string(s))
			}
		}
		*l = out
	case '"':
		var s str
		_ = s.UnmarshalJSON(b)
		if s != "" {
			*l = strList{string(s)}
		}
	}
	return nil
}

// isSentinel reports whether n is vDCM's 0x7FFFFFFFFFFFFFFF "not applicable"
// marker. The value is not exactly representable as a float64, so compare
// with a margin.
func (n num) isSentinel() bool { return float64(n) >= 9.2e18 }

// decodeTolerant unmarshals body into v. A member whose JSON type does not
// fit its Go type (a block that is a string in one release and an object in
// another) is skipped by encoding/json, which carries on with the rest; that
// is accepted here. Only a body that is not JSON at all is an error.
func decodeTolerant(body []byte, v any) error {
	err := json.Unmarshal(body, v)
	var typeErr *json.UnmarshalTypeError
	if err == nil || errors.As(err, &typeErr) {
		return nil
	}
	return fmt.Errorf("%w: %v", ErrDecode, err)
}
