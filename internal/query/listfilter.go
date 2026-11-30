package query

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"vdcm-monitor/internal/alarmtimeline"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/textmatch"
)

// Filters the alarm list and the incident list share: a time range ("was it open at any time in [from, to]")
// and a free-text filter ("q"). Both are parameterised; the text of the user is never part of a pattern.

const (
	// maxFilterTextRunes bounds q; the UI input has the same limit.
	maxFilterTextRunes = 120
	// maxFilterTerms bounds the number of words of q that are used (each word costs one pass over the candidates).
	maxFilterTerms = 8
	// filterQueryTimeout bounds a list request that searches text: the scan is over every row the other
	// filters leave, so a request on a very large history must not hold a connection for long.
	filterQueryTimeout = 15 * time.Second
)

// alarmInServicesSQL is the condition "alarm a belongs to one of the services in ids" (a SQL expression of uuid[]: a
// placeholder or a parameter). An alarm belongs to a service when its entity is a member of it or, while a backup
// service is on air, when the incident engine derived the service for the alarm (service.DerivedImpactSQL): the
// alarms of the backup chain are listed under the main service as well. The alarm table is aliased a.
func alarmInServicesSQL(ids string) string {
	return `(EXISTS (SELECT 1 FROM service_member m WHERE m.service_id = ANY(` + ids + `::uuid[]) AND m.entity_id = a.entity_id)
 OR EXISTS (SELECT 1 FROM (` + service.DerivedImpactSQL + `) dv WHERE dv.alarm_uuid = a.id AND dv.service_uuid = ANY(` + ids + `::uuid[])))`
}

// alarmServicesSQL lists the services of the alarms in $1 (uuid[]), one row per (alarm id, service id, name, health),
// ordered by alarm and name: the members of the alarm's entity and the services derived for it (see alarmInServicesSQL).
const alarmServicesSQL = `SELECT DISTINCT x.alarm_id, s.id::text, s.name, s.health
 FROM (SELECT a.id::text AS alarm_id, m.service_id::text AS service_id FROM alarm a JOIN service_member m ON m.entity_id = a.entity_id WHERE a.id = ANY($1::uuid[])
       UNION
       SELECT d.alarm_id, d.service_id FROM (` + service.DerivedImpactSQL + `) d WHERE d.alarm_uuid = ANY($1::uuid[])) x
 JOIN service s ON s.id::text = x.service_id AND s.retired_at IS NULL ORDER BY 1, 3`

// timeRangeFilter reads `from` and `to` (RFC 3339) and adds the condition "was active at any time in the range":
// it began at or before `to` and had not ended before `from` (still going counts as not ended). It returns the
// problem text for a value that is not a time or a range that ends before it starts.
//
// beginCol and endCol are the columns of the row: opened_at / cleared_at for alarms, opened_at / resolved_at
// for incidents.
func timeRangeFilter(q url.Values, beginCol, endCol string, add func(cond string, v any)) string {
	var from, to time.Time
	for _, p := range []struct {
		name string
		dst  *time.Time
	}{{"from", &from}, {"to", &to}} {
		v := q.Get(p.name)
		if v == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339, v)
		if err != nil {
			return p.name + " must be an RFC 3339 time"
		}
		*p.dst = t
	}
	if !from.IsZero() && !to.IsZero() && from.After(to) {
		return "from must not be after to"
	}
	if !to.IsZero() {
		add(beginCol+" <= ?", to)
	}
	if !from.IsZero() {
		add("("+endCol+" IS NULL OR "+endCol+" >= ?)", from)
	}
	return ""
}

// filterTerms reads the text of q and the way to match it (qWord, qRegex: internal/textmatch) into the values that all
// have to match. It returns a problem for text that is too long or a pattern that does not parse.
func filterTerms(q url.Values) (terms []string, mode textmatch.Mode, problem string) {
	mode = textmatch.FromQuery(q)
	terms, problem = mode.Terms(q.Get("q"), maxFilterTerms, maxFilterTextRunes)
	return terms, mode, problem
}

// filterParts is filterTerms with the quoted names taken out first: `"Service Loss" esport` is the exact alarm name
// Service Loss (any case) and the word esport. A regular expression keeps its quotes. At most maxFilterTerms names and
// words together count.
func filterParts(q url.Values) (terms, names []string, mode textmatch.Mode, problem string) {
	mode = textmatch.FromQuery(q)
	if mode.Regex {
		terms, mode, problem = filterTerms(q)
		return terms, nil, mode, problem
	}
	if utf8.RuneCountInString(q.Get("q")) > maxFilterTextRunes {
		return nil, nil, mode, "q must be at most " + strconv.Itoa(maxFilterTextRunes) + " characters"
	}
	names, rest := textmatch.SplitQuoted(q.Get("q"))
	if len(names) > maxFilterTerms {
		names = names[:maxFilterTerms]
	}
	rq := url.Values{"q": {rest}}
	for _, k := range []string{"qWord", "qRegex"} {
		if v, ok := q[k]; ok {
			rq[k] = v
		}
	}
	terms, mode, problem = filterTerms(rq)
	if room := maxFilterTerms - len(names); len(terms) > room {
		terms = terms[:room]
	}
	return terms, names, mode, problem
}

// textFilter ANDs the values of q: every one has to match somewhere (substringSQL and patternSQL are the conditions for
// one value, with "?" for it: the first for a plain word, the second for a regular expression, which the
// textmatch.Mode says). A substring match is case-insensitive and uses strpos(), so "_" and "%" are ordinary
// characters; a pattern match is `~*`.
func textFilter(mode textmatch.Mode, terms []string, substringSQL, patternSQL string, add func(cond string, v any)) {
	termSQL := substringSQL
	if mode.Pattern() {
		termSQL = patternSQL
	}
	for _, t := range terms {
		add(termSQL, t)
	}
}

// hit is the condition "the text expr contains the value ?": a substring test without regard to case, or, when
// pattern is set, a case-insensitive regular expression match.
func hit(pattern bool, expr string) string {
	if pattern {
		return "(" + expr + ") ~* ?::text"
	}
	return "strpos(lower(" + expr + "), lower(?::text)) > 0"
}

// alarmTermSQL is the condition for one word of q on alarm a: the alarm's own text (name, subject, identity key and the
// values of the measure detail that identify what the alarm is about: PID, channel id, TS address, network address, source and port
// IP), the vDCM (name, device name, host), the entity it is bound to (label, software reference, channel id, TS
// address) and the services that entity belongs to (name, channel id), including the services derived for the alarm
// while a backup service is on air (service.DerivedImpactSQL). The subqueries do not look at the alarm, so the
// planner evaluates each of them once for the whole scan.
var (
	alarmTermSQL        = alarmTerm(false)
	alarmTermPatternSQL = alarmTerm(true)
)

func alarmTerm(pattern bool) string {
	return `(
 ` + hit(pattern, `concat_ws(' ', a.name, a.subject, a.identity_key,
   a.detail#>>'{measureDetail,PID}', a.detail#>>'{measureDetail,channel_id}', a.detail#>>'{measureDetail,TS}',
   a.detail#>>'{measureDetail,Source IP}', a.detail#>>'{measureDetail,Port IP}')`) + `
 OR a.vdcm_id IN (SELECT v.id FROM vdcm v WHERE ` + hit(pattern, `concat_ws(' ', v.name, v.device_name, v.mgmt_host)`) + `)
 OR a.entity_id IN (SELECT e.id FROM entity e WHERE ` + hit(pattern, `concat_ws(' ', e.name, e.sw_ref, e.attrs->>'channelId', e.attrs->>'metricTS', e.attrs->>'netAddress')`) + `)
 OR a.entity_id IN (SELECT m.entity_id FROM service_member m JOIN service s ON s.id = m.service_id
                    WHERE s.retired_at IS NULL AND ` + hit(pattern, `concat_ws(' ', s.name, s.channel_id)`) + `)
 OR a.id IN (SELECT d.alarm_uuid FROM (` + service.DerivedImpactSQL + `) d JOIN service s ON s.id = d.service_uuid
                   WHERE s.retired_at IS NULL AND ` + hit(pattern, `concat_ws(' ', s.name, s.channel_id)`) + `))`
}

// incidentTermSQL is the same for one word of q on incident i (its root-cause alarm ra and that alarm's entity e,
// which incidentFrom joins): the title, the root cause's own text and PID, its entity, its vDCM, and the services the
// incident affects.
var (
	incidentTermSQL        = incidentTerm(false)
	incidentTermPatternSQL = incidentTerm(true)
)

func incidentTerm(pattern bool) string {
	return `(
 ` + hit(pattern, `concat_ws(' ', i.title, ra.name, ra.subject, ra.identity_key, e.name, e.sw_ref,
   ra.detail#>>'{measureDetail,PID}', ra.detail#>>'{measureDetail,channel_id}', ra.detail#>>'{measureDetail,TS}')`) + `
 OR ra.vdcm_id IN (SELECT v.id FROM vdcm v WHERE ` + hit(pattern, `concat_ws(' ', v.name, v.device_name, v.mgmt_host)`) + `)
 OR EXISTS (SELECT 1 FROM incident_service s2 JOIN service s ON s.id = s2.service_id
            WHERE s2.incident_id = i.id AND ` + hit(pattern, `concat_ws(' ', s.name, s.channel_id)`) + `))`
}

// withFilterTimeout bounds a request that searches text.
func withFilterTimeout(r *http.Request) (*http.Request, context.CancelFunc) {
	if strings.TrimSpace(r.URL.Query().Get("q")) == "" {
		return r, func() {}
	}
	ctx, cancel := context.WithTimeout(r.Context(), filterQueryTimeout)
	return r.WithContext(ctx), cancel
}

// pidsOf lists the PIDs an alarm is about, from the measure detail of its detail document and, failing that,
// from its subject text. It is never nil, so the JSON is [] and not null.
func pidsOf(subject string, detail []byte) []string {
	var d struct {
		MeasureDetail json.RawMessage `json:"measureDetail"`
	}
	if len(detail) > 0 && json.Unmarshal(detail, &d) != nil {
		d.MeasureDetail = nil
	}
	if p := alarmtimeline.ExtractPIDs(subject, d.MeasureDetail); p != nil {
		return p
	}
	return []string{}
}
