package sla

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// MaxRange is the longest period the API computes for one request.
const MaxRange = 400 * 24 * time.Hour

// ParseRange reads the `from` and `to` query parameters (RFC 3339, or a
// plain date meaning UTC midnight). `to` defaults to now, `from` to
// def before `to`. It returns a message for the client when the range is
// unusable.
func ParseRange(r *http.Request, now time.Time, def time.Duration) (Span, string) {
	q := r.URL.Query()
	parse := func(name string) (time.Time, bool, string) {
		v := strings.TrimSpace(q.Get(name))
		if v == "" {
			return time.Time{}, false, ""
		}
		for _, layout := range []string{time.RFC3339Nano, "2006-01-02"} {
			if t, err := time.Parse(layout, v); err == nil {
				return t.UTC(), true, ""
			}
		}
		return time.Time{}, false, fmt.Sprintf("%s must be an RFC 3339 time or a date", name)
	}
	to, hasTo, msg := parse("to")
	if msg != "" {
		return Span{}, msg
	}
	if !hasTo {
		to = now.UTC()
	}
	from, hasFrom, msg := parse("from")
	if msg != "" {
		return Span{}, msg
	}
	if !hasFrom {
		from = to.Add(-def)
	}
	if !to.After(from) {
		return Span{}, "from must be before to"
	}
	if to.Sub(from) > MaxRange {
		return Span{}, "the range is longer than 400 days"
	}
	return Span{from, to}, ""
}

// Multi reads a query parameter that may be repeated or comma separated.
func Multi(r *http.Request, name string) []string {
	var out []string
	for _, v := range r.URL.Query()[name] {
		for _, p := range strings.Split(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

// IntParam reads an integer query parameter with a default and a bound.
func IntParam(r *http.Request, name string, def, max int) int {
	n, err := strconv.Atoi(r.URL.Query().Get(name))
	if err != nil || n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}
