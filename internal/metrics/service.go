package metrics

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/tsdb"
)

// Store is the time-series store as the query service sees it;
// *tsdb.Client implements it.
type Store interface {
	QueryRange(ctx context.Context, query string, start, end time.Time, step time.Duration) ([]tsdb.Series, error)
	Query(ctx context.Context, query string, at time.Time) ([]tsdb.Sample, error)
}

// Limits bound what one request may cost. The zero value of a field takes the
// default.
type Limits struct {
	MaxRange      time.Duration // longest from..to (default 31 days)
	MinStep       time.Duration // shortest step; the devices are scraped every 15 s (default 15 s)
	DefaultPoints int           // points per series when the request names none (default 600)
	MaxPoints     int           // most points per series the request may ask for (default 2000)
	MaxSeries     int           // series in one response; the rest are cut and the answer is partial (default 500)
	MaxMetrics    int           // metric keys in one request (default 40)
	MaxEntities   int           // blocks a service subject may expand to (default 100)
	Concurrency   int           // store queries in flight per request (default 6)
	Timeout       time.Duration // for all store queries of one request (default 30 s)
}

func (l Limits) withDefaults() Limits {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	if l.MaxRange <= 0 {
		l.MaxRange = 31 * 24 * time.Hour
	}
	if l.MinStep <= 0 {
		l.MinStep = 15 * time.Second
	}
	def(&l.DefaultPoints, 600)
	def(&l.MaxPoints, 2000)
	def(&l.MaxSeries, 500)
	def(&l.MaxMetrics, 40)
	def(&l.MaxEntities, 100)
	def(&l.Concurrency, 6)
	if l.Timeout <= 0 {
		l.Timeout = 30 * time.Second
	}
	return l
}

// hardMaxSteps is the most points per series any step may produce (the
// store's own limit is 11,000).
const hardMaxSteps = 5000

// annotationLimit caps the incidents attached to a response.
const annotationLimit = 100

// Service answers metric queries and catalogue questions.
type Service struct {
	Inv   Inventory
	Store Store // nil: every query answers partial with a warning
	Cat   *Catalogue
	// Custom, if set, adds the administrator's custom metrics to Cat (custom.go): the effective catalogue and panels
	// are its, swapped atomically when the setting is saved. Nil: the built-in catalogue only.
	Custom *Custom
	Limits Limits
	Clock  clock.Clock
	Log    *slog.Logger
}

func (s *Service) clock() clock.Clock {
	if s.Clock != nil {
		return s.Clock
	}
	return clock.Real{}
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) cat() *Catalogue {
	if s.Custom != nil {
		return s.Custom.Catalogue()
	}
	if s.Cat != nil {
		return s.Cat
	}
	return Default()
}

// ---- request and response ---------------------------------------------------

// Subject says what the metrics are about: {serviceId} (every block of the
// service), {serviceId, entityId} (one block of it), {entityId} or {vdcmId}
// (host and application metrics).
type Subject struct {
	ServiceID string `json:"serviceId,omitempty"`
	EntityID  string `json:"entityId,omitempty"`
	VDCMID    string `json:"vdcmId,omitempty"`
}

// Request is a range query.
type Request struct {
	Subject Subject  `json:"subject"`
	Metrics []string `json:"metrics"`
	// From and To default to the last hour. MaxPoints picks the step;
	// StepSeconds asks for one (raised to the minimum step and to what the
	// point limit allows).
	From        *time.Time `json:"from"`
	To          *time.Time `json:"to"`
	MaxPoints   int        `json:"maxPoints"`
	StepSeconds int        `json:"step"`
	// Raw serves counters as they are instead of as per-second rates.
	Raw bool `json:"raw"`
}

// Point is one value of a series: [unix seconds, value], value null where the
// store has no finite number.
type Point struct {
	T int64
	V float64
}

// MarshalJSON renders [t, v] with null for NaN.
func (p Point) MarshalJSON() ([]byte, error) {
	b := make([]byte, 0, 32)
	b = append(b, '[')
	b = strconv.AppendInt(b, p.T, 10)
	b = append(b, ',')
	if math.IsNaN(p.V) || math.IsInf(p.V, 0) {
		b = append(b, "null"...)
	} else {
		b = strconv.AppendFloat(b, p.V, 'g', -1, 64)
	}
	return append(b, ']'), nil
}

// UnmarshalJSON reads [t, v] (null is NaN); the API's clients are written in
// JavaScript, this is for Go callers and tests.
func (p *Point) UnmarshalJSON(b []byte) error {
	var raw [2]*float64
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	if raw[0] == nil {
		return errors.New("point without a time")
	}
	p.T, p.V = int64(*raw[0]), math.NaN()
	if raw[1] != nil {
		p.V = *raw[1]
	}
	return nil
}

// Series is one line of a chart.
type Series struct {
	Metric string `json:"metric"`
	Unit   string `json:"unit"`
	// Kind is gauge, rate (a counter served as a rate), events (a counter
	// served as events per step: Unit is what is counted, Response.Step the
	// length of a step), counter (raw) or ratio.
	Kind string `json:"kind"`
	// Entity is the block the series belongs to; absent for vDCM metrics, which carry VDCM.
	Entity *Entity           `json:"entity,omitempty"`
	VDCM   *VDCM             `json:"vdcm,omitempty"`
	Labels map[string]string `json:"labels"`
	Points []Point           `json:"points"`
}

// Response is the answer to a Request.
type Response struct {
	From        time.Time    `json:"from"`
	To          time.Time    `json:"to"`
	Step        int          `json:"step"` // seconds
	Series      []Series     `json:"series"`
	Annotations []Annotation `json:"annotations"`
	// Partial says something is missing: the store did not answer for some
	// query, or the series limit cut the answer. Warnings explain.
	Partial  bool     `json:"partial"`
	Warnings []string `json:"warnings,omitempty"`
}

// RequestError is a request the service refuses (HTTP 400).
type RequestError struct {
	Detail string
	Fields []httpx.FieldError
}

func (e *RequestError) Error() string { return e.Detail }

func bad(field, code, msg string) *RequestError {
	return &RequestError{Detail: msg, Fields: []httpx.FieldError{{Field: field, Code: code, Message: msg}}}
}

func apiKind(m *Metric, raw bool) string {
	switch {
	case m.Kind == KindCounter && raw:
		return "counter"
	case m.Events():
		return "events"
	case m.Kind == KindCounter:
		return "rate"
	default:
		return string(m.Kind)
	}
}

// ---- planning ---------------------------------------------------------------

// niceSteps are the steps chosen automatically, so that the grid of two
// charts of the same range lines up.
var niceSteps = []time.Duration{15 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute,
	10 * time.Minute, 15 * time.Minute, 30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 6 * time.Hour,
	12 * time.Hour, 24 * time.Hour}

// window validates the time parameters and returns the aligned start, end and step.
func (s *Service) window(req Request) (start, end time.Time, step time.Duration, err error) {
	l := s.Limits.withDefaults()
	to := s.clock().Now()
	if req.To != nil {
		to = *req.To
	}
	from := to.Add(-time.Hour)
	if req.From != nil {
		from = *req.From
	}
	if !from.Before(to) {
		return start, end, 0, bad("from", "range", "from must be before to")
	}
	if to.Sub(from) > l.MaxRange {
		return start, end, 0, bad("from", "range", fmt.Sprintf("the range is limited to %s", l.MaxRange))
	}
	span := to.Sub(from)
	if req.StepSeconds > 0 {
		step = max(time.Duration(req.StepSeconds)*time.Second, l.MinStep)
		if span/step > hardMaxSteps {
			step = (span/hardMaxSteps/time.Second + 1) * time.Second
		}
	} else {
		points := req.MaxPoints
		if points <= 0 {
			points = l.DefaultPoints
		}
		points = min(max(points, 10), l.MaxPoints)
		want := max(span/time.Duration(points), l.MinStep)
		step = niceSteps[len(niceSteps)-1]
		for _, n := range niceSteps {
			if n >= want {
				step = n
				break
			}
		}
		if step < want { // beyond the table: whole days
			step = (want/(24*time.Hour) + 1) * 24 * time.Hour
		}
	}
	st := int64(step / time.Second)
	start = time.Unix(from.Unix()/st*st, 0).UTC()
	end = time.Unix(to.Unix()/st*st, 0).UTC()
	return start, end, step, nil
}

// job is one store query: a metric on one vDCM, for a batch of entities.
type job struct {
	m    *Metric
	vdcm VDCM
	ents []Entity // entity scope
}

type resolved struct {
	ents    []Entity
	vdcm    *VDCM
	notices []string
}

// resolve turns a subject into entities or a vDCM.
func (s *Service) resolve(ctx context.Context, sub Subject) (resolved, error) {
	var r resolved
	l := s.Limits.withDefaults()
	for _, c := range []struct{ field, id string }{{"subject.serviceId", sub.ServiceID}, {"subject.entityId", sub.EntityID}, {"subject.vdcmId", sub.VDCMID}} {
		if c.id != "" && !IsID(c.id) {
			return r, bad(c.field, "invalid", "not a valid id")
		}
	}
	switch {
	case sub.VDCMID != "" && (sub.ServiceID != "" || sub.EntityID != ""):
		return r, bad("subject", "invalid", "vdcmId cannot be combined with serviceId or entityId")
	case sub.VDCMID != "":
		v, err := s.Inv.VDCM(ctx, sub.VDCMID)
		if err != nil {
			return r, err
		}
		r.vdcm = &v
	case sub.ServiceID != "":
		es, _, err := s.Inv.ServiceEntities(ctx, sub.ServiceID)
		if err != nil {
			return r, err
		}
		if sub.EntityID != "" {
			var one []Entity
			for _, e := range es {
				if e.ID == sub.EntityID {
					one = append(one, e)
				}
			}
			if len(one) == 0 {
				return r, fmt.Errorf("entity %s is not part of the service: %w", sub.EntityID, ErrNotFound)
			}
			es = one
		}
		if len(es) > l.MaxEntities {
			r.notices = append(r.notices, fmt.Sprintf("the service has %d blocks: only the first %d are served", len(es), l.MaxEntities))
			es = es[:l.MaxEntities]
		}
		r.ents = es
	case sub.EntityID != "":
		e, err := s.Inv.Entity(ctx, sub.EntityID)
		if err != nil {
			return r, err
		}
		r.ents = []Entity{e}
	default:
		return r, bad("subject", "required", "name a serviceId, an entityId or a vdcmId")
	}
	return r, nil
}

// plan expands metrics over the resolved subject into store queries.
func (s *Service) plan(req Request, r resolved) ([]job, []string, error) {
	l := s.Limits.withDefaults()
	if len(req.Metrics) == 0 {
		return nil, nil, bad("metrics", "required", "name at least one metric")
	}
	if len(req.Metrics) > l.MaxMetrics {
		return nil, nil, bad("metrics", "too_many", fmt.Sprintf("at most %d metrics per request", l.MaxMetrics))
	}
	var jobs []job
	var warns []string
	seen := map[string]bool{}
	var unknown []string
	var ms []*Metric
	for _, k := range req.Metrics {
		if seen[k] {
			continue
		}
		seen[k] = true
		m, ok := s.cat().Lookup(k)
		if !ok {
			unknown = append(unknown, k)
			continue
		}
		ms = append(ms, m)
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return nil, nil, bad("metrics", "unknown", "unknown metric: "+strings.Join(unknown, ", "))
	}
	for _, m := range ms {
		switch {
		case r.vdcm != nil:
			if m.Scope() != "vdcm" {
				warns = append(warns, fmt.Sprintf("%s describes a block of a service, not a device: ask with an entityId or a serviceId", m.Key))
				continue
			}
			jobs = append(jobs, job{m: m, vdcm: *r.vdcm})
		default:
			if m.Scope() == "vdcm" {
				warns = append(warns, fmt.Sprintf("%s describes a device, not a block of a service: ask with a vdcmId", m.Key))
				continue
			}
			byVDCM := map[string]*job{}
			var order []string
			for _, e := range r.ents {
				if !m.AppliesTo(e.Kind) || joinKey(m.Join, e) == "" {
					continue
				}
				j := byVDCM[e.VDCMID]
				if j == nil {
					j = &job{m: m, vdcm: VDCM{ID: e.VDCMID, Name: e.VDCMName}}
					byVDCM[e.VDCMID] = j
					order = append(order, e.VDCMID)
				}
				j.ents = append(j.ents, e)
			}
			if len(order) == 0 {
				warns = append(warns, fmt.Sprintf("%s does not apply to any block of this subject", m.Key))
			}
			for _, id := range order {
				jobs = append(jobs, *byVDCM[id])
			}
		}
	}
	return jobs, warns, nil
}

// Query runs a range query.
func (s *Service) Query(ctx context.Context, req Request) (*Response, error) {
	start, end, step, err := s.window(req)
	if err != nil {
		return nil, err
	}
	r, err := s.resolve(ctx, req.Subject)
	if err != nil {
		return nil, err
	}
	jobs, warns, err := s.plan(req, r)
	if err != nil {
		return nil, err
	}
	resp := &Response{From: start, To: end, Step: int(step / time.Second), Series: []Series{}, Annotations: []Annotation{}, Warnings: append(r.notices, warns...)}

	results := make([][]Series, len(jobs))
	if len(jobs) > 0 {
		if s.Store == nil {
			resp.Partial = true
			resp.Warnings = append(resp.Warnings, "the metrics store is not configured")
		} else {
			resp.Partial = s.run(ctx, jobs, results, start, end, step, req.Raw, resp)
		}
	}
	for _, rs := range results {
		resp.Series = append(resp.Series, rs...)
	}
	if l := s.Limits.withDefaults(); len(resp.Series) > l.MaxSeries {
		resp.Warnings = append(resp.Warnings, fmt.Sprintf("the answer was cut to %d of %d series: ask for fewer metrics or blocks", l.MaxSeries, len(resp.Series)))
		resp.Series = resp.Series[:l.MaxSeries]
		resp.Partial = true
	}

	sort.Strings(resp.Warnings)
	if as, err := s.Inv.Incidents(ctx, req.Subject, start, end, annotationLimit); err != nil {
		s.log().Warn("loading incidents for chart annotations", "error", err.Error())
		resp.Warnings = append(resp.Warnings, "incident markers are unavailable")
	} else if as != nil {
		resp.Annotations = as
	}
	return resp, nil
}

// run executes the jobs with bounded concurrency, storing each job's series
// in results[i]. It reports whether any query failed.
func (s *Service) run(ctx context.Context, jobs []job, results [][]Series, start, end time.Time, step time.Duration, raw bool, resp *Response) (partial bool) {
	l := s.Limits.withDefaults()
	ctx, cancel := context.WithTimeout(ctx, l.Timeout)
	defer cancel()
	sem := make(chan struct{}, l.Concurrency)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for i := range jobs {
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			j := jobs[i]
			expr := j.m.Expr(j.vdcm.ID, joinMatchers(j.m.Join, j.ents), step, raw)
			from := start
			if j.m.Events() && !raw {
				from = start.Add(-step) // the first step has a value to be differenced against
			}
			rs, err := s.Store.QueryRange(ctx, expr, from, end, step)
			if err != nil {
				mu.Lock()
				defer mu.Unlock()
				partial = true
				s.log().Warn("metrics query failed", "metric", j.m.Key, "vdcm", j.vdcm.ID, "error", err.Error())
				var qe *tsdb.QueryError
				if errors.As(err, &qe) {
					resp.Warnings = append(resp.Warnings, fmt.Sprintf("%s on %s: the metrics store rejected the query (too many series?)", j.m.Key, j.vdcm.Name))
				} else {
					resp.Warnings = append(resp.Warnings, fmt.Sprintf("%s on %s: the metrics store did not answer", j.m.Key, j.vdcm.Name))
				}
				return
			}
			if j.m.Events() && !raw {
				results[i] = s.shapeEvents(j, rs, start, step)
				return
			}
			results[i] = s.shape(j, rs, raw)
		}()
	}
	wg.Wait()
	return partial
}

// shape attaches the series of one store answer to their entities and keeps
// only the labels the catalogue names.
func (s *Service) shape(j job, rs []tsdb.Series, raw bool) []Series {
	byKey := map[string]int{} // join key -> index of the first entity with it
	for i, e := range j.ents {
		k := joinKey(j.m.Join, e)
		if _, dup := byKey[k]; !dup {
			byKey[k] = i
		}
	}
	type item struct {
		s   Series
		ent int
		lbl string
	}
	var items []item
	for _, r := range rs {
		it := item{s: Series{Metric: j.m.Key, Unit: j.m.Unit, Kind: apiKind(j.m, raw), Labels: map[string]string{}}}
		if j.m.Join == JoinVDCM {
			v := j.vdcm
			it.s.VDCM = &v
		} else {
			idx, ok := byKey[seriesKey(j.m.Join, r.Labels)]
			if !ok {
				continue // matched by the regex but not one of ours (cross product of TS and service_id)
			}
			c := j.ents[idx]
			it.s.Entity = &c
			it.ent = idx
		}
		var lb []string
		for _, l := range j.m.Labels {
			if v, ok := r.Labels[l]; ok && v != "" {
				it.s.Labels[l] = v
				lb = append(lb, l+"="+v)
			}
		}
		it.lbl = strings.Join(lb, "\x00")
		it.s.Points = make([]Point, len(r.Points))
		for i, p := range r.Points {
			it.s.Points[i] = Point{T: p.T, V: p.V}
		}
		items = append(items, it)
	}
	sort.SliceStable(items, func(a, b int) bool {
		if items[a].ent != items[b].ent {
			return items[a].ent < items[b].ent
		}
		return items[a].lbl < items[b].lbl
	})
	out := make([]Series, len(items))
	for i := range items {
		out[i] = items[i].s
	}
	return out
}
