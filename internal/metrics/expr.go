package metrics

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Scrape intervals of the two endpoints (internal/scrape.ServiceInterval and
// HostInterval). They decide how wide the look-back window of an expression
// must be so that a step never falls into a gap between two scrapes.
const (
	svcScrape  = 15 * time.Second
	hostScrape = 30 * time.Second
)

// label names of the series the entity joins use.
const (
	labelVDCM    = "vdcm_id"
	labelSource  = "source"
	labelTS      = "TS"
	labelService = "service_id"
	labelUsertag = "usertag"
	labelGroup   = "group_id"
	labelPID     = "pid"
)

// quote renders s as a double-quoted PromQL/MetricsQL string literal. Only
// the characters that can end or break a literal are escaped; everything else
// (UTF-8 included) passes through.
func quote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// matcher is one label matcher: op is "=" or "=~".
type matcher struct{ label, op, value string }

func eq(label, value string) matcher { return matcher{label, "=", value} }
func ne(label, value string) matcher { return matcher{label, "!=", value} }

// selector renders family{matchers}. family and label names come from the
// catalogue or from constants in this package, never from a request; values
// are escaped here.
func selector(family string, ms []matcher) string {
	var b strings.Builder
	b.WriteString(family)
	b.WriteByte('{')
	for i, m := range ms {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(m.label)
		b.WriteString(m.op)
		b.WriteString(quote(m.value))
	}
	b.WriteByte('}')
	return b.String()
}

// regexMatcher matches label against any of values exactly (the store anchors
// label regexes itself). The values are regex-escaped here and string-escaped
// by selector.
func regexMatcher(label string, values []string) matcher {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = regexp.QuoteMeta(v)
	}
	return matcher{label, "=~", strings.Join(parts, "|")}
}

func dur(d time.Duration) string { return fmt.Sprintf("%ds", int64(d/time.Second)) }

// window is the look-back of one expression: wide enough to hold several
// scrapes, never narrower than the step so that every sample counts once.
func (m *Metric) window(step time.Duration) time.Duration {
	scrape := svcScrape
	if m.Source == "host" {
		scrape = hostScrape
	}
	n := 3
	if m.Kind != KindGauge {
		n = 4 // a rate needs two samples
	}
	return max(step, time.Duration(n)*scrape)
}

// groupLabels is the by-clause: the join labels of the metric plus the labels
// returned with the series, in a fixed order.
func (m *Metric) groupLabels() []string {
	var by []string
	switch m.Join {
	case JoinTS:
		by = []string{labelTS}
	case JoinTSService:
		by = []string{labelTS, labelService}
	case JoinUsertag:
		by = []string{labelUsertag}
	case JoinGroup:
		by = []string{labelGroup}
	}
	seen := map[string]bool{}
	for _, l := range by {
		seen[l] = true
	}
	for _, l := range m.Labels {
		if !seen[l] {
			by = append(by, l)
			seen[l] = true
		}
	}
	return by
}

// fallbackLabels is the by-clause of the fallback family: the labels of the
// metric without the PID, which the coarser family does not carry.
func (m *Metric) fallbackLabels() []string {
	var out []string
	for _, l := range m.groupLabels() {
		if l != labelPID {
			out = append(out, l)
		}
	}
	return out
}

// Expr builds the expression for one metric on one vDCM. join are the
// matchers that select the entities (empty for vDCM-level metrics). raw
// serves counters as they are instead of as a rate.
//
// An events metric (ModeEvents) is not differenced by the store: the
// expression returns the cumulative counter as it stands at each step, one
// series per device series (labels untouched), and eventsOf (events.go) takes
// the difference per series, so that a counter reset, a series that appears
// late and a gap are handled by code that is tested here and not by the
// extrapolation rules of a store function.
func (m *Metric) Expr(vdcmID string, join []matcher, step time.Duration, raw bool) string {
	ms := []matcher{eq(labelVDCM, vdcmID), eq(labelSource, m.Source)}
	ms = append(ms, join...)
	var fixed []string
	for k := range m.Match {
		fixed = append(fixed, k)
	}
	sort.Strings(fixed)
	for _, k := range fixed {
		ms = append(ms, eq(k, m.Match[k]))
	}
	by := strings.Join(m.groupLabels(), ",")
	w := dur(m.window(step))
	// The denominator of a ratio is not narrowed by match_not: "busy / all" has every mode below the line.
	denominator := ms
	var excluded []string
	for k := range m.MatchNot {
		excluded = append(excluded, k)
	}
	sort.Strings(excluded)
	for _, k := range excluded {
		ms = append(ms, ne(k, m.MatchNot[k]))
	}
	sel := func(family string) string { return selector(family, ms) + "[" + w + "]" }

	switch m.Kind {
	case KindCounter:
		if raw {
			e := fmt.Sprintf("max by (%s) (last_over_time(%s))", by, sel(m.Family))
			if m.Fallback != "" {
				e += fmt.Sprintf(" or max by (%s) (last_over_time(%s))", strings.Join(m.fallbackLabels(), ","), sel(m.Fallback))
			}
			return e
		}
		if m.Events() {
			e := fmt.Sprintf("last_over_time(%s)", sel(m.Family))
			if m.Fallback != "" {
				e += fmt.Sprintf(" or last_over_time(%s)", sel(m.Fallback))
			}
			return e
		}
		return m.scaled(fmt.Sprintf("sum by (%s) (rate(%s))", by, sel(m.Family)))
	case KindRatio:
		return m.scaled(fmt.Sprintf("sum by (%s) (rate(%s)) / (sum by (%s) (rate(%s[%s])) > 0)", by, sel(m.Family), by, selector(m.Denominator, denominator), w))
	default:
		switch m.Agg {
		case "max":
			return m.scaled(fmt.Sprintf("max by (%s) (max_over_time(%s))", by, sel(m.Family)))
		case "min":
			return m.scaled(fmt.Sprintf("min by (%s) (min_over_time(%s))", by, sel(m.Family)))
		}
		return m.scaled(fmt.Sprintf("avg by (%s) (avg_over_time(%s))", by, sel(m.Family)))
	}
}

// scaled applies the catalogue's scale to a finished expression. The factor is a number from the catalogue
// (validated when it is parsed), never client input.
func (m *Metric) scaled(e string) string {
	if f := m.Factor(); f != 1 {
		return "(" + e + ") * " + strconv.FormatFloat(f, 'g', -1, 64)
	}
	return e
}

// joinMatchers returns the matchers that select the given entities.
func joinMatchers(j Join, es []Entity) []matcher {
	var ts, svc, tag, grp []string
	for _, e := range es {
		switch j {
		case JoinTS:
			ts = appendUnique(ts, e.MetricTS)
		case JoinTSService:
			ts = appendUnique(ts, e.MetricTS)
			svc = appendUnique(svc, e.ServiceID)
		case JoinUsertag:
			tag = appendUnique(tag, e.Usertag)
		case JoinGroup:
			grp = appendUnique(grp, e.Group)
		}
	}
	var out []matcher
	add := func(label string, vals []string) {
		if len(vals) > 0 {
			out = append(out, regexMatcher(label, vals))
		}
	}
	add(labelTS, ts)
	add(labelService, svc)
	add(labelUsertag, tag)
	add(labelGroup, grp)
	return out
}

func appendUnique(s []string, v string) []string {
	if v == "" {
		return s
	}
	for _, x := range s {
		if x == v {
			return s
		}
	}
	return append(s, v)
}

// joinKey is the identity of an entity in a series' labels, per join kind; ""
// means the entity cannot be joined (the inventory lacks the label value).
func joinKey(j Join, e Entity) string {
	switch j {
	case JoinTS:
		return e.MetricTS
	case JoinTSService:
		if e.MetricTS == "" || e.ServiceID == "" {
			return ""
		}
		return e.MetricTS + "\x00" + e.ServiceID
	case JoinUsertag:
		return e.Usertag
	case JoinGroup:
		return e.Group
	}
	return ""
}

// seriesKey is joinKey computed from the labels of a result series.
func seriesKey(j Join, l map[string]string) string {
	switch j {
	case JoinTS:
		return l[labelTS]
	case JoinTSService:
		return l[labelTS] + "\x00" + l[labelService]
	case JoinUsertag:
		return l[labelUsertag]
	case JoinGroup:
		return l[labelGroup]
	}
	return ""
}

// PreviewExpr counts the series one block gets from the metric: the most, over every device and every block, of the
// number of label combinations the metric returns for one block (or one device). It reads the family without the
// scope of a request, and answers one number, no series. The administrator's save is refused when it is above
// MaxSeriesPerSubject.
func (m *Metric) PreviewExpr() string {
	ms := []matcher{eq(labelSource, m.Source)}
	var join []string
	for _, l := range (&Metric{Join: m.Join}).groupLabels() {
		join = append(join, l)
		ms = append(ms, ne(l, ""))
	}
	var fixed []string
	for k := range m.Match {
		fixed = append(fixed, k)
	}
	sort.Strings(fixed)
	for _, k := range fixed {
		ms = append(ms, eq(k, m.Match[k]))
	}
	subject := strings.Join(append([]string{labelVDCM}, join...), ",")
	series := strings.Join(append([]string{labelVDCM}, m.groupLabels()...), ",")
	return fmt.Sprintf("max(count by (%s) (count by (%s) (last_over_time(%s[%s]))))", subject, series, selector(m.Family, ms), dur(m.window(0)))
}
