package tsdb

import (
	"math"
	"sort"
	"strconv"
	"strings"
)

// appendSample appends one sample in the Prometheus text exposition format as
// accepted by VictoriaMetrics' /api/v1/import/prometheus:
//
//	name{l1="v1",l2="v2"} value timestamp_ms
//
// Labels are written in name order, so the same series always has the same
// text. It reports false (and appends nothing) for a value that is not worth
// storing (NaN, ±Inf) or a name that is not a valid metric name.
func appendSample(dst []byte, name string, labels map[string]string, value float64, tsMs int64) ([]byte, bool) {
	if math.IsNaN(value) || math.IsInf(value, 0) || !validName(name, true) {
		return dst, false
	}
	dst = append(dst, name...)
	if len(labels) > 0 {
		keys := make([]string, 0, len(labels))
		for k := range labels {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		dst = append(dst, '{')
		first := true
		for _, k := range keys {
			if !validName(k, false) {
				continue
			}
			if !first {
				dst = append(dst, ',')
			}
			first = false
			dst = append(dst, k...)
			dst = append(dst, '=', '"')
			dst = appendEscaped(dst, labels[k])
			dst = append(dst, '"')
		}
		dst = append(dst, '}')
	}
	dst = append(dst, ' ')
	dst = strconv.AppendFloat(dst, value, 'g', -1, 64)
	dst = append(dst, ' ')
	dst = strconv.AppendInt(dst, tsMs, 10)
	dst = append(dst, '\n')
	return dst, true
}

// appendEscaped writes a label value with the three escapes of the text
// format: backslash, double quote and newline.
func appendEscaped(dst []byte, v string) []byte {
	if !strings.ContainsAny(v, "\\\"\n") {
		return append(dst, v...)
	}
	for i := 0; i < len(v); i++ {
		switch c := v[i]; c {
		case '\\':
			dst = append(dst, '\\', '\\')
		case '"':
			dst = append(dst, '\\', '"')
		case '\n':
			dst = append(dst, '\\', 'n')
		default:
			dst = append(dst, c)
		}
	}
	return dst
}

// validName reports whether s is a legal metric name (colons allowed) or label
// name. The scrape parser only produces legal ones; the check keeps a bad line
// from poisoning a whole import request.
func validName(s string, colon bool) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c == '_':
		case c >= '0' && c <= '9':
			if i == 0 {
				return false
			}
		case c == ':' && colon:
		default:
			return false
		}
	}
	return true
}
