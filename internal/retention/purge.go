package retention

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/servicegroup"
)

// Scope kinds of a purge request.
const (
	ScopeServices = "services"
	ScopeFilter   = "filter"
	ScopeAll      = "all"
)

// MaxPurgeServices bounds the services one purge may name.
const MaxPurgeServices = 5000

// ScopeRequest says what to purge.
type ScopeRequest struct {
	Kind string `json:"kind"`
	// ServiceIDs for kind "services". A service named here stands for the whole merged service it belongs to (the
	// services that read the same input service): every live member is purged. The server expands the ids when it
	// resolves the scope, so the request carries the ids the user picked, and the plan lists all the members.
	ServiceIDs []string `json:"serviceIds,omitempty"`
	// Tags and NameContains for kind "filter": services that carry any of
	// the tags (when given) and whose name contains the text (when given).
	Tags         []string `json:"tags,omitempty"`
	NameContains string   `json:"nameContains,omitempty"`
	// ExpectDigest is the digest of the plan the user reviewed (Resolved.Digest). A purge that is carried out
	// (not a dry run) of kind services or filter must send it; the scope is resolved again and the purge is refused
	// when it no longer covers exactly the services of that plan.
	ExpectDigest string `json:"expectDigest,omitempty"`
}

// ServiceRef names a service in a purge.
type ServiceRef struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Retired bool   `json:"retired,omitempty"`
}

// RequestedRef is a service the request named, as the merged service it stands for.
type RequestedRef struct {
	ID string `json:"id"`
	// Name is the name of the merged service; ServiceCount how many services it has (and so how many of Services
	// it accounts for).
	Name         string `json:"name"`
	ServiceCount int    `json:"serviceCount"`
}

// Resolved is a purge scope with its services looked up.
type Resolved struct {
	Kind string `json:"kind"`
	// Services are all the services the purge removes data of: for kind "services" the members of every merged
	// service the request named, not just the services named.
	Services []ServiceRef `json:"services"`
	// Requested, for kind "services", are the services the request named, with the merged service each stands for.
	Requested []RequestedRef `json:"requested"`
	// Count is the number of services (all services for kind "all").
	Count int `json:"serviceCount"`
	// Digest identifies the exact set of services (a hash of their ids). The plan carries it and the purge that is
	// carried out must send it back: see ScopeRequest.ExpectDigest.
	Digest string `json:"digest"`
}

// digestOf hashes the kind and the sorted service ids of a resolved scope.
func digestOf(kind string, services []ServiceRef) string {
	ids := make([]string, len(services))
	for i, sv := range services {
		ids[i] = strings.ToLower(sv.ID)
	}
	sort.Strings(ids)
	h := sha256.New()
	h.Write([]byte(kind))
	for _, id := range ids {
		h.Write([]byte{'\n'})
		h.Write([]byte(id))
	}
	return hex.EncodeToString(h.Sum(nil))[:32]
}

// needsDigest says whether a purge that is carried out of this kind must confirm the services it was shown.
func needsDigest(kind string) bool { return kind == ScopeServices || kind == ScopeFilter }

// All reports whether everything is purged.
func (r Resolved) All() bool { return r.Kind == ScopeAll }

// ConfirmWith is the exact text that must be sent as `confirm` to apply a
// purge of this scope: the service's name for one service, the number of
// services for several (the members of a merged service count one by one, so
// it is the number the plan lists), and a fixed phrase for everything.
func (r Resolved) ConfirmWith() string {
	switch {
	case r.All():
		return "purge all data"
	case len(r.Services) == 1:
		return r.Services[0].Name
	}
	return fmt.Sprintf("purge %d services", len(r.Services))
}

// PurgeService plans and executes purges.
type PurgeService struct {
	Pool  *pgxpool.Pool
	Reg   *Registry
	Clock clock.Clock
	Log   *slog.Logger
	// TSDBURL is the base URL of VictoriaMetrics; empty skips the metrics with a
	// warning. ExtraURLs are further instances that receive the same writes
	// (tsdb_extra_urls): the series are deleted from them too.
	TSDBURL   string
	ExtraURLs []string
	HTTP      *http.Client
	// Batch bounds rows per call and Pause rests between calls, as in Job.
	Batch int
	Pause time.Duration
	// LockTimeout and StatementTimeout bound one call, as in Job.
	LockTimeout, StatementTimeout time.Duration
}

func (s *PurgeService) reg() *Registry {
	if s.Reg != nil {
		return s.Reg
	}
	return Default
}

func (s *PurgeService) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *PurgeService) now() time.Time {
	if s.Clock != nil {
		return s.Clock.Now()
	}
	return time.Now()
}

// Resolve looks up the services a request names. It returns a
// *ValidationError for a request that names none or names unknown ones.
func (s *PurgeService) Resolve(ctx context.Context, req ScopeRequest) (Resolved, error) {
	ve := &ValidationError{}
	fail := func(field, msg string) (Resolved, error) {
		ve.Fields = append(ve.Fields, FieldError{field, "invalid", msg})
		return Resolved{}, ve
	}
	switch req.Kind {
	case ScopeAll:
		var n int
		if err := s.Pool.QueryRow(ctx, `SELECT count(*) FROM service`).Scan(&n); err != nil {
			return Resolved{}, err
		}
		return Resolved{Kind: ScopeAll, Services: []ServiceRef{}, Requested: []RequestedRef{}, Count: n, Digest: digestOf(ScopeAll, nil)}, nil
	case ScopeServices:
		ids := dedupe(req.ServiceIDs)
		if len(ids) == 0 {
			return fail("scope.serviceIds", "name at least one service")
		}
		if len(ids) > MaxPurgeServices {
			return fail("scope.serviceIds", fmt.Sprintf("at most %d services", MaxPurgeServices))
		}
		for i, id := range ids {
			if !isUUID(id) {
				return fail("scope.serviceIds", "not a service ID: "+id)
			}
			ids[i] = strings.ToLower(id)
		}
		named, err := s.services(ctx, `WHERE id::text = ANY($1)`, ids)
		if err != nil {
			return Resolved{}, err
		}
		if len(named) != len(ids) {
			return fail("scope.serviceIds", "some of the services do not exist")
		}
		// A service stands for the whole merged service it belongs to: every live member is purged. The groups are read
		// now, at each resolve, so the preview and the purge that is carried out see the membership as it is at that
		// moment. A failed lookup stops the purge: it must never delete less or more than it shows.
		groups, err := servicegroup.Load(ctx, s.Pool)
		if err != nil {
			return Resolved{}, fmt.Errorf("merged services: %w", err)
		}
		all := groups.Expand(ids)
		if len(all) > MaxPurgeServices {
			return fail("scope.serviceIds", fmt.Sprintf("the services and their merged services make more than %d services", MaxPurgeServices))
		}
		refs, err := s.services(ctx, `WHERE id::text = ANY($1)`, all)
		if err != nil {
			return Resolved{}, err
		}
		if len(refs) != len(all) {
			return fail("scope.serviceIds", "some of the services do not exist")
		}
		labels, err := servicegroup.Labels(ctx, s.Pool, groups, ids)
		if err != nil {
			return Resolved{}, err
		}
		requested := make([]RequestedRef, 0, len(ids))
		for _, id := range ids {
			lb := labels[id]
			requested = append(requested, RequestedRef{ID: id, Name: lb.Name, ServiceCount: lb.MemberCount})
		}
		sort.SliceStable(requested, func(i, j int) bool { return strings.ToLower(requested[i].Name) < strings.ToLower(requested[j].Name) })
		return Resolved{Kind: ScopeServices, Services: refs, Requested: requested, Count: len(refs), Digest: digestOf(ScopeServices, refs)}, nil
	case ScopeFilter:
		tags, name := dedupe(req.Tags), strings.TrimSpace(req.NameContains)
		if len(tags) == 0 && name == "" {
			return fail("scope", "a filter needs at least one tag or a part of the name")
		}
		where, args := "WHERE true", []any{}
		if len(tags) > 0 {
			args = append(args, tags)
			where += fmt.Sprintf(" AND tags && $%d::text[]", len(args))
		}
		if name != "" {
			args = append(args, "%"+escapeLike(name)+"%")
			where += fmt.Sprintf(` AND name ILIKE $%d ESCAPE '\'`, len(args))
		}
		refs, err := s.services(ctx, where, args...)
		if err != nil {
			return Resolved{}, err
		}
		if len(refs) == 0 {
			return fail("scope", "the filter matches no service")
		}
		if len(refs) > MaxPurgeServices {
			return fail("scope", fmt.Sprintf("the filter matches more than %d services", MaxPurgeServices))
		}
		return Resolved{Kind: ScopeFilter, Services: refs, Requested: []RequestedRef{}, Count: len(refs), Digest: digestOf(ScopeFilter, refs)}, nil
	}
	return fail("scope.kind", "must be services, filter or all")
}

func (s *PurgeService) services(ctx context.Context, where string, args ...any) ([]ServiceRef, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text, name, retired_at IS NOT NULL FROM service `+where+` ORDER BY lower(name), id LIMIT `+strconv.Itoa(MaxPurgeServices+1), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ServiceRef{}
	for rows.Next() {
		var r ServiceRef
		if err := rows.Scan(&r.ID, &r.Name, &r.Retired); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

func (r Resolved) scope() PurgeScope {
	if r.All() {
		return PurgeScope{All: true}
	}
	ids := make([]string, len(r.Services))
	for i, sv := range r.Services {
		ids[i] = strings.ToLower(sv.ID)
	}
	return PurgeScope{ServiceIDs: ids}
}

// TableCount is how many rows a purge removes from one table.
type TableCount struct {
	Key       string `json:"key"`
	Title     string `json:"title"`
	Rows      int64  `json:"rows"`
	Estimated bool   `json:"estimated,omitempty"`
	Error     string `json:"error,omitempty"`
}

// MetricsPlan describes what happens to the series in the metrics store.
type MetricsPlan struct {
	// Enabled is false when metrics are not included or the store is not configured.
	Enabled bool `json:"enabled"`
	// Selectors are the series selectors that will be deleted.
	Selectors []string `json:"selectors"`
	// Series is the number of series the selectors match now; null when it could not be counted.
	Series *int `json:"series"`
	// SeriesCapped says there are more than Series (the count stops at a limit).
	SeriesCapped bool   `json:"seriesCapped,omitempty"`
	Warning      string `json:"warning,omitempty"`
}

// Plan is what a purge would remove.
type Plan struct {
	Scope       Resolved     `json:"scope"`
	ConfirmWith string       `json:"confirmWith"`
	Tables      []TableCount `json:"tables"`
	TotalRows   int64        `json:"totalRows"`
	Metrics     MetricsPlan  `json:"metrics"`
}

const countTimeout = 30 * time.Second
const seriesCountLimit = 10000

var errSeriesLimit = errors.New("the selection exceeds the series limit of the metrics store")

// Plan counts the rows per table and, if metrics are included, the series.
func (s *PurgeService) Plan(ctx context.Context, res Resolved, includeMetrics bool) (Plan, error) {
	plan := Plan{Scope: res, ConfirmWith: res.ConfirmWith(), Tables: []TableCount{}}
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return plan, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL statement_timeout = '%dms'`, countTimeout.Milliseconds())); err != nil {
		return plan, err
	}
	for _, p := range s.reg().Purgers() {
		tc := TableCount{Key: p.Key, Title: p.Title}
		// A savepoint per table, so one that fails to count does not abort the rest.
		sp, err := tx.Begin(ctx)
		if err != nil {
			return plan, err
		}
		n, est, err := p.Count(ctx, PurgeEnv{DB: sp, Scope: res.scope()})
		if err != nil {
			_ = sp.Rollback(ctx)
			tc.Error = "could not be counted"
			s.log().Warn("counting a purge table", "table", p.Key, "error", err.Error())
		} else {
			_ = sp.Commit(ctx)
			tc.Rows, tc.Estimated = n, est
			plan.TotalRows += n
		}
		plan.Tables = append(plan.Tables, tc)
	}
	plan.Metrics = s.metricsPlan(ctx, res, includeMetrics)
	return plan, nil
}

// Matchers

// vmQuote renders a label value as a double-quoted selector string.
func vmQuote(v string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range v {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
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

func vmRegex(values []string) string {
	parts := make([]string, len(values))
	for i, v := range values {
		parts[i] = regexpQuote(v)
	}
	return strings.Join(parts, "|")
}

func regexpQuote(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`\.+*?()|[]{}^$`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// AllSeriesSelector selects every series the monitor writes. Everything the
// monitor sends to the store goes through tsdb.Writer.Samples, fed by the
// scrapers; scrape.Reduce stamps each of those samples with the labels
// vdcm_id and source (internal/scrape/reduce.go). A series without a vdcm_id
// was not written by the monitor and is left alone.
const AllSeriesSelector = `{vdcm_id!=""}`

// SeriesMember is the metrics identity of a service member entity: the labels its series carry.
type SeriesMember struct {
	VDCM, Kind, TS, SID, Usertag, Group string
}

// SeriesSelectors builds the selectors of the series that belong to the
// entities of the services. A vDCM's series carry vdcm_id; the labels that
// say which entity of it follow the joins of internal/metrics: TS for
// transport-stream level series, TS and service_id for service level ones,
// usertag for processing services and group_id for packagers. Series that are
// per transport stream (without service_id) are shared by all services of a
// multi-programme stream: they go when any of those services is purged.
func SeriesSelectors(members []SeriesMember) []string {
	type perVDCM struct {
		ts, usertag, group map[string]bool
		sidsByTS           map[string]map[string]bool
	}
	by := map[string]*perVDCM{}
	for _, m := range members {
		v := by[m.VDCM]
		if v == nil {
			v = &perVDCM{ts: map[string]bool{}, usertag: map[string]bool{}, group: map[string]bool{}, sidsByTS: map[string]map[string]bool{}}
			by[m.VDCM] = v
		}
		if m.TS != "" {
			v.ts[m.TS] = true
			if m.SID != "" {
				if v.sidsByTS[m.TS] == nil {
					v.sidsByTS[m.TS] = map[string]bool{}
				}
				v.sidsByTS[m.TS][m.SID] = true
			}
		}
		if m.Usertag != "" {
			v.usertag[m.Usertag] = true
		}
		if m.Group != "" {
			v.group[m.Group] = true
		}
	}
	vdcms := make([]string, 0, len(by))
	for id := range by {
		vdcms = append(vdcms, id)
	}
	sort.Strings(vdcms)
	var out []string
	for _, id := range vdcms {
		v := by[id]
		base := "vdcm_id=" + vmQuote(id)
		if ts := keys(v.ts); len(ts) > 0 {
			out = append(out, fmt.Sprintf(`{%s,TS=~%s,service_id=""}`, base, vmQuote(vmRegex(ts))))
			for _, t := range ts {
				if sids := keys(v.sidsByTS[t]); len(sids) > 0 {
					out = append(out, fmt.Sprintf(`{%s,TS=%s,service_id=~%s}`, base, vmQuote(t), vmQuote(vmRegex(sids))))
				}
			}
		}
		if u := keys(v.usertag); len(u) > 0 {
			out = append(out, fmt.Sprintf(`{%s,usertag=~%s}`, base, vmQuote(vmRegex(u))))
		}
		if g := keys(v.group); len(g) > 0 {
			out = append(out, fmt.Sprintf(`{%s,group_id=~%s}`, base, vmQuote(vmRegex(g))))
		}
	}
	return out
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func (s *PurgeService) members(ctx context.Context, ids []string) ([]SeriesMember, error) {
	rows, err := s.Pool.Query(ctx, `SELECT DISTINCT e.vdcm_id::text, e.kind, coalesce(e.attrs->>'metricTS',''),
		coalesce(e.attrs->>'serviceId', e.attrs->>'sid',''), coalesce(e.attrs->>'usertag',''),
		CASE WHEN e.kind='packager' THEN e.name ELSE '' END
		FROM service_member m JOIN entity e ON e.id = m.entity_id WHERE m.service_id::text = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SeriesMember
	for rows.Next() {
		var m SeriesMember
		if err := rows.Scan(&m.VDCM, &m.Kind, &m.TS, &m.SID, &m.Usertag, &m.Group); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *PurgeService) selectors(ctx context.Context, res Resolved) ([]string, error) {
	if res.All() {
		return []string{AllSeriesSelector}, nil
	}
	ids := make([]string, len(res.Services))
	for i, sv := range res.Services {
		ids[i] = strings.ToLower(sv.ID)
	}
	ms, err := s.members(ctx, ids)
	if err != nil {
		return nil, err
	}
	return SeriesSelectors(ms), nil
}

func (s *PurgeService) metricsPlan(ctx context.Context, res Resolved, include bool) MetricsPlan {
	mp := MetricsPlan{Selectors: []string{}}
	if !include {
		return mp
	}
	if s.TSDBURL == "" {
		mp.Warning = "the metrics store (tsdb_url) is not configured: no series are deleted"
		return mp
	}
	sels, err := s.selectors(ctx, res)
	if err != nil {
		mp.Warning = "could not work out which series belong to the services"
		return mp
	}
	if len(sels) == 0 {
		mp.Warning = "the services have no entity with a metrics label: there are no series to delete"
		return mp
	}
	mp.Enabled, mp.Selectors = true, sels
	n, capped, err := s.countSeries(ctx, sels)
	if errors.Is(err, errSeriesLimit) {
		mp.Warning = "more series match than the metrics store will list (its search limit); all of them are deleted"
		return mp
	}
	if err != nil {
		mp.Warning = "the series could not be counted: " + err.Error()
		return mp
	}
	mp.Series, mp.SeriesCapped = &n, capped
	return mp
}

// countSeries counts the series matching the selectors, up to a limit.
func (s *PurgeService) countSeries(ctx context.Context, sels []string) (int, bool, error) {
	hc := s.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 60 * time.Second}
	}
	form := url.Values{"match[]": sels, "start": {"0"}, "end": {strconv.FormatInt(s.now().Unix(), 10)},
		"limit": {strconv.Itoa(seriesCountLimit + 1)}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, vmURL(s.TSDBURL, "/api/v1/series"), strings.NewReader(form.Encode()))
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	res, err := hc.Do(req)
	if err != nil {
		return 0, false, errors.New("the metrics store cannot be reached")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		// VictoriaMetrics refuses to list more series than -search.maxUniqueTimeseries (30 000 by default).
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		if res.StatusCode == http.StatusUnprocessableEntity && strings.Contains(string(b), "exceeds") {
			return 0, false, errSeriesLimit
		}
		return 0, false, fmt.Errorf("the metrics store answered %d", res.StatusCode)
	}
	var doc struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&doc); err != nil {
		return 0, false, errors.New("unreadable answer from the metrics store")
	}
	if len(doc.Data) > seriesCountLimit {
		return seriesCountLimit, true, nil
	}
	return len(doc.Data), false, nil
}

// TableResult is the outcome of one table in an executed purge.
type TableResult struct {
	Key     string `json:"key"`
	Title   string `json:"title"`
	Deleted int64  `json:"deleted"`
	Error   string `json:"error,omitempty"`
}

// MetricsResult is the outcome of the series deletion.
type MetricsResult struct {
	Attempted bool   `json:"attempted"`
	Deleted   bool   `json:"deleted"`
	Warning   string `json:"warning,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Outcome is the result of an executed purge.
type Outcome struct {
	Tables  []TableResult `json:"tables"`
	Metrics MetricsResult `json:"metrics"`
	Failed  bool          `json:"failed"`
}

// Execute removes the data in bounded batches, table by table in dependency
// order. A table that fails is reported and the others still run. Then, if
// asked, the series are deleted from the metrics store.
func (s *PurgeService) Execute(ctx context.Context, res Resolved, includeMetrics bool) Outcome {
	out := Outcome{Tables: []TableResult{}}
	batch := orDefault(s.Batch, DefaultBatch)
	scope := res.scope()
	for _, p := range s.reg().Purgers() {
		tr := TableResult{Key: p.Key, Title: p.Title}
		for {
			b, err := s.callOnce(ctx, p, PurgeEnv{Scope: scope, Limit: batch})
			tr.Deleted += b.Deleted
			if err != nil {
				tr.Error = "failed: " + err.Error()
				s.log().Warn("purge failed", "table", p.Key, "error", err.Error())
				break
			}
			if !b.More || ctx.Err() != nil {
				break
			}
			if s.Pause > 0 {
				select {
				case <-ctx.Done():
				case <-time.After(s.Pause):
				}
			}
		}
		if tr.Error != "" {
			out.Failed = true
		}
		out.Tables = append(out.Tables, tr)
	}
	if includeMetrics {
		out.Metrics = s.deleteSeries(ctx, res)
		if out.Metrics.Error != "" {
			out.Failed = true
		}
	}
	return out
}

func (s *PurgeService) callOnce(ctx context.Context, p Purger, env PurgeEnv) (Batch, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return Batch{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	lt, stt := orDefault(s.LockTimeout, DefaultLockTimeout), orDefault(s.StatementTimeout, DefaultStmtTimeout)
	if _, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL lock_timeout = '%dms'; SET LOCAL statement_timeout = '%dms'`, lt.Milliseconds(), stt.Milliseconds())); err != nil {
		return Batch{}, err
	}
	env.DB = tx
	b, err := p.Delete(ctx, env)
	if err != nil {
		return b, err
	}
	return b, tx.Commit(ctx)
}

func (s *PurgeService) deleteSeries(ctx context.Context, res Resolved) MetricsResult {
	mr := MetricsResult{}
	if s.TSDBURL == "" {
		mr.Warning = "the metrics store (tsdb_url) is not configured: no series were deleted"
		return mr
	}
	sels, err := s.selectors(ctx, res)
	if err != nil {
		mr.Error = "could not work out which series belong to the services"
		return mr
	}
	if len(sels) == 0 {
		mr.Warning = "no series to delete"
		return mr
	}
	mr.Attempted = true
	var failures []string
	for _, base := range append([]string{s.TSDBURL}, s.ExtraURLs...) {
		status, body, err := vmForm(ctx, s.HTTP, vmURL(base, "/api/v1/admin/tsdb/delete_series"), url.Values{"match[]": sels})
		switch {
		case err != nil:
			failures = append(failures, "a metrics store cannot be reached")
		case status == http.StatusNoContent || status == http.StatusOK:
		default:
			failures = append(failures, fmt.Sprintf("a metrics store refused the deletion (%d): %s", status, truncate(body, 200)))
		}
	}
	if len(failures) > 0 {
		mr.Error = strings.Join(failures, "; ")
		return mr
	}
	mr.Deleted = true
	return mr
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
