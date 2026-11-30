package path

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/redgroup"
	"vdcm-monitor/internal/redstore"
	"vdcm-monitor/internal/service"
)

// Stored is a path version as it is read back.
type Stored struct {
	ServiceID  string    `json:"serviceId"`
	Version    int       `json:"version"`
	ComputedAt time.Time `json:"computedAt"`
	// LiveAt is the time the served graph was computed, in model groups: the topology is the version's, the state
	// (health, alarm counts, group states, splice) is that of this moment. Absent in the other models.
	LiveAt time.Time `json:"liveAt,omitempty"`
	// StateFrozen is true when the health of the graph is as of the write (or of an incident snapshot): a historic
	// ?version=N or ?at= in model groups, or the last path of a retired service. Absent otherwise.
	StateFrozen bool `json:"stateFrozen,omitempty"`
	Graph
	// Hash is the content hash of the graph; not part of the API.
	Hash string `json:"-"`
}

// MarshalJSON leaves liveAt out when it is zero (a struct value is never "empty" for encoding/json), so that a path
// served in the legacy model is byte-for-byte what it was.
func (st Stored) MarshalJSON() ([]byte, error) {
	type plain Stored // drops this method
	out := struct {
		plain
		LiveAt *time.Time `json:"liveAt,omitempty"`
	}{plain: plain(st)}
	if !st.LiveAt.IsZero() {
		t := st.LiveAt
		out.LiveAt = &t
	}
	return json.Marshal(out)
}

// Errors of the store.
var (
	ErrNoService = errors.New("no such service")
	ErrNoVersion = errors.New("no path version matches")
)

// FreshFor is how long a computed path is served without being recomputed
// when a client asks for the current one.
const FreshFor = 10 * time.Second

// chunk is the number of services the engine loads and computes at once.
const chunk = 200

// Store computes, versions and reads service paths.
type Store struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	Log   *slog.Logger
	// OnChange is called after a new version has been written (the hook for
	// the path.updated event of the WebSocket hub).
	OnChange func(serviceID string, version int)
	// Model reports the redundancy model (appsettings.ModelLegacy, ModelShadow, ModelGroups), read on every refresh; nil
	// or anything else is the legacy model, in which nothing here differs from before the rebuild
	// (appsettings.RedundancyModelCache.Model fits).
	Model func(ctx context.Context) string
	// Facts reads the live facts of the groups for the state of a served path; nil uses this package's own loader
	// (facts.go). The wiring may set it to redundancy.LoadGroupFacts so that the path and the alarms share one.
	Facts FactsFunc
	// groupsBuild replaces BuildGroups; tests use it to make the groups builder fail.
	groupsBuild func(Input) (Graph, error)

	mu         sync.Mutex
	verified   map[string]time.Time
	live       map[string]liveEntry // model groups: the graphs served within FreshFor
	shadowAt   map[string]time.Time // model shadow: when a service's groups graph was last computed
	shadowLast map[string]string    // model shadow: the hash pair of the last record written for a service
}

// ShadowEvery is how often the shadow model computes the groups graph of one service (docs/REDUNDANCY_REBUILD.md C,
// WP4): at most once per service per this time.
const ShadowEvery = 10 * time.Minute

// liveCap bounds the number of served graphs kept in memory.
const liveCap = 512

// liveEntry is a served graph of model groups.
type liveEntry struct {
	at         time.Time
	version    int
	computedAt time.Time
	hash       string
	graph      Graph
}

// model is the redundancy model in force: the groups model, the shadow model, or anything else (legacy).
func (s *Store) model(ctx context.Context) string {
	if s.Model == nil {
		return appsettings.ModelLegacy
	}
	switch m := s.Model(ctx); m {
	case appsettings.ModelGroups, appsettings.ModelShadow:
		return m
	}
	return appsettings.ModelLegacy
}

func (s *Store) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Result counts what one refresh did.
type Result struct {
	// Services is the number of services computed, Created the number of new
	// versions written, Unchanged those whose graph equals the latest version,
	// Empty those without members (nothing is stored for them).
	Services, Created, Unchanged, Empty int
}

// Refresh computes the paths of the given services (all non-retired services
// when ids is nil) and writes a new version for each one whose graph differs
// from the latest stored version. Identical input writes nothing.
//
// The inputs are read in one read-only transaction that first takes the
// advisory lock of the service writers (service.AdvisoryLockKey), so the
// snapshot is never older than the last commit of a Syncer or of the
// correlation engine; the lock is released before anything is written. Each
// write takes a lock of its own per service, so concurrent refreshes (the
// engine loop and an API request) cannot both create the same version.
func (s *Store) Refresh(ctx context.Context, ids []string) (Result, error) {
	var res Result
	if ids == nil {
		all, err := s.serviceIDs(ctx)
		if err != nil {
			return res, err
		}
		for len(all) > 0 {
			n := min(chunk, len(all))
			r, err := s.refreshChunk(ctx, all[:n], nil)
			res.add(r)
			if err != nil {
				return res, err
			}
			all = all[n:]
		}
		return res, nil
	}
	return s.refreshChunk(ctx, ids, nil)
}

func (r *Result) add(o Result) {
	r.Services += o.Services
	r.Created += o.Created
	r.Unchanged += o.Unchanged
	r.Empty += o.Empty
}

func (s *Store) serviceIDs(ctx context.Context) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT id::text FROM service WHERE retired_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// latestRow is the newest stored version of a service.
type latestRow struct {
	version    int
	computedAt time.Time
	hash       string
}

// snapshot reads the inputs and the latest versions of the services.
func (s *Store) snapshot(ctx context.Context, ids []string, model string, now time.Time) (map[string]*Input, map[string]latestRow, error) {
	tx, err := s.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // read only: nothing to commit
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, service.AdvisoryLockKey); err != nil {
		return nil, nil, err
	}
	inputs, err := load(ctx, tx, ids, model, now)
	if err != nil {
		return nil, nil, err
	}
	rows, err := latestRows(ctx, tx, ids)
	return inputs, rows, err
}

// graphFor builds the graph of a service in the model, and says which rule makes its content hash. Only the groups model
// builds with groups; the shadow model stores the legacy graph. A failure of the groups builder falls back to the legacy
// graph of that service (and its rule) and is logged: nothing is retired and no stored version is touched.
func (s *Store) graphFor(in *Input, model string) (Graph, hashRule) {
	if model == appsettings.ModelGroups {
		build := BuildGroups
		if s.groupsBuild != nil {
			build = s.groupsBuild
		}
		g, err := Checked(*in, build)
		if err == nil {
			return g, ruleTopology
		}
		s.log().Error("building the groups path failed, serving the legacy path of this service", "service", in.ServiceID, "error", err.Error())
		legacy := *in
		legacy.Model, legacy.RGroups = appsettings.ModelLegacy, nil
		return BuildChecked(legacy), ruleLegacy
	}
	return BuildChecked(*in), ruleLegacy
}

// refreshChunk computes and stores the paths of the services. keep names the services whose graph is kept as the live
// graph that Current serves (model groups only): their group states and splice state are read too.
func (s *Store) refreshChunk(ctx context.Context, ids []string, keep map[string]bool) (Result, error) {
	var res Result
	model := s.model(ctx)
	now := s.Clock.Now()
	inputs, latest, err := s.snapshot(ctx, ids, model, now)
	if err != nil {
		return res, err
	}
	order, graphs, empty, res := s.buildGraphs(ctx, ids, inputs, model, now, keep)
	for _, id := range empty {
		s.dropLive(id)
	}
	var pending []*liveItem
	for _, id := range order {
		b := graphs[id]
		in, g, rule := b.in, b.g, b.rule
		hash, err := hashBy(rule, g)
		if err != nil {
			return res, err
		}
		cur := latest[id]
		if cur.hash == hash {
			res.Unchanged++
		} else {
			restore := stripLive(&g) // a stored version holds the topology, never the live state of this moment
			created, version, at, err := s.save(ctx, id, g, rule, hash, now)
			restore()
			if err != nil {
				return res, fmt.Errorf("service %s: %w", id, err)
			}
			if created {
				res.Created++
				s.dropLive(id) // a graph served from the cache would still name the version before this one
			} else {
				res.Unchanged++
			}
			cur = latestRow{version: version, computedAt: at, hash: hash}
		}
		s.touch(id, now)
		if model == appsettings.ModelShadow {
			s.shadowPath(ctx, in, g, now)
		}
		if model == appsettings.ModelGroups && keep[id] {
			pending = append(pending, &liveItem{id: id, in: in, g: g, hash: hash, version: cur.version, computedAt: cur.computedAt})
		}
	}
	if len(pending) > 0 {
		for _, it := range pending {
			s.setLive(it.id, liveEntry{at: now, version: it.version, computedAt: it.computedAt, hash: it.hash, graph: it.g})
		}
	}
	return res, nil
}

// built is the graph of one service as a refresh computed it.
type built struct {
	in   *Input
	g    Graph
	rule hashRule
}

// buildGraphs builds the graph of every service of ids that has an input, in the order of ids. In model groups the live state of the
// groups is then read for all of them and the carrying legs of a graph are made the ones that state names (reconcileCarry), so that
// the topology that is hashed and stored, the legs and edges the Path tab draws and the actions of the service say what the header
// says: a switch changes the stored path at the next run, not when the stored REST flag of the group catches up. It returns the
// services with a graph (order), the graphs, the services without stages (empty: nothing is stored for them) and the counts.
func (s *Store) buildGraphs(ctx context.Context, ids []string, inputs map[string]*Input, model string, now time.Time,
	keep map[string]bool) (order []string, graphs map[string]*built, empty []string, res Result) {
	order = make([]string, 0, len(ids))
	graphs = map[string]*built{}
	var items []*liveItem
	for _, id := range ids {
		in := inputs[id]
		if in == nil {
			continue // retired or gone
		}
		res.Services++
		g, rule := s.graphFor(in, model)
		if len(g.Stages) == 0 {
			res.Empty++
			empty = append(empty, id)
			continue
		}
		order = append(order, id)
		graphs[id] = &built{in: in, g: g, rule: rule}
		if model == appsettings.ModelGroups && (keep[id] || (rule == ruleTopology && g.Schema >= SchemaV3)) {
			items = append(items, &liveItem{id: id, in: in, g: g})
		}
	}
	if len(items) > 0 {
		s.fillLive(ctx, items, now)
		for _, it := range items {
			reconcileCarry(&it.g)
			graphs[it.id].g = it.g
		}
	}
	return order, graphs, empty, res
}

func latestRows(ctx context.Context, q querier, ids []string) (map[string]latestRow, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT ON (service_id) service_id::text, version, computed_at, content_hash FROM service_path
		WHERE `+filterOn("service_id", ids)+` ORDER BY service_id, version DESC`, argsOf(ids)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]latestRow{}
	for rows.Next() {
		var id string
		var r latestRow
		if err := rows.Scan(&id, &r.version, &r.computedAt, &r.hash); err != nil {
			return nil, err
		}
		r.computedAt = r.computedAt.UTC()
		out[id] = r
	}
	return out, rows.Err()
}

func (s *Store) touch(id string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.verified == nil {
		s.verified = map[string]time.Time{}
	}
	s.verified[id] = at
}

func (s *Store) isFresh(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.verified[id]
	return ok && s.Clock.Now().Sub(t) < FreshFor
}

// save writes g as the next version of the service unless it equals the latest one. It reports whether a version was
// written, and the version and time of the row that now is the latest.
//
// The hash is made by the rule of the model (hash, rule). When the latest stored version was hashed by the other rule
// (the first refresh after the model was switched, either way), the stored graph is decoded and hashed by the current
// rule: equal means the topology did not change, so only the content hash of that row is rewritten and no version is
// written; different means a new version. A service that did not change is therefore never given a version by a switch
// of the model.
func (s *Store) save(ctx context.Context, id string, g Graph, rule hashRule, hash string, now time.Time) (bool, int, time.Time, error) {
	body, err := Canonical(g)
	if err != nil {
		return false, 0, time.Time{}, err
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return false, 0, time.Time{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('service_path'), hashtext($1))`, id); err != nil {
		return false, 0, time.Time{}, err
	}
	var version int
	var latest string
	var at time.Time
	var old []byte
	err = tx.QueryRow(ctx, `SELECT version, content_hash, computed_at, graph FROM service_path WHERE service_id = $1::uuid ORDER BY version DESC LIMIT 1`, id).
		Scan(&version, &latest, &at, &old)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return false, 0, time.Time{}, err
	}
	have := err == nil
	if have && latest == hash {
		return false, version, at.UTC(), nil
	}
	if have && ruleOfHash(latest) != rule {
		var prev Graph
		if json.Unmarshal(old, &prev) == nil {
			if h, herr := hashBy(rule, prev); herr == nil && h == hash {
				if _, err := tx.Exec(ctx, `UPDATE service_path SET content_hash = $3 WHERE service_id = $1::uuid AND version = $2`, id, version, hash); err != nil {
					return false, 0, time.Time{}, err
				}
				if err := tx.Commit(ctx); err != nil {
					return false, 0, time.Time{}, err
				}
				return false, version, at.UTC(), nil
			}
		}
	}
	version++
	if _, err := tx.Exec(ctx, `INSERT INTO service_path (service_id, version, graph, computed_at, content_hash) VALUES ($1::uuid,$2,$3::jsonb,$4,$5)`,
		id, version, body, now, hash); err != nil {
		return false, 0, time.Time{}, err
	}
	b := &pgx.Batch{}
	for _, st := range g.Stages {
		if st.ReceiveOnly {
			continue // not on the path: the failover figures of the SLA read these rows
		}
		for _, h := range st.Hops {
			mode := ""
			if st.ActiveActive() {
				mode = HAModeActiveActive
			}
			b.Queue(`INSERT INTO hop (service_id, path_version, vdcm_id, stage, leg, active, health, ha_mode) VALUES ($1::uuid,$2,$3::uuid,$4,$5,$6,$7,$8)
				ON CONFLICT DO NOTHING`, id, version, h.VDCM.ID, st.Index, h.Leg, h.Active, h.Health, mode)
		}
	}
	if err := tx.SendBatch(ctx, b).Close(); err != nil {
		return false, 0, time.Time{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, 0, time.Time{}, err
	}
	if s.OnChange != nil {
		s.OnChange(id, version)
	}
	return true, version, now.UTC(), nil
}

// ---- model groups: the live graph --------------------------------------------------------------------------------

func (s *Store) setLive(id string, e liveEntry) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.live == nil {
		s.live = map[string]liveEntry{}
	}
	if _, ok := s.live[id]; !ok && len(s.live) >= liveCap {
		// Drop the oldest quarter: a busy server keeps the graphs it serves, an idle one forgets.
		type kv struct {
			id string
			at time.Time
		}
		var all []kv
		for k, v := range s.live {
			all = append(all, kv{k, v.at})
		}
		sort.Slice(all, func(i, j int) bool { return all[i].at.Before(all[j].at) })
		for _, x := range all[:len(all)/4+1] {
			delete(s.live, x.id)
		}
	}
	s.live[id] = e
}

// Forget drops what the store keeps for answering a request without computing: the live graph and the freshness stamp
// of the services named, of every service when none is. The next Current computes from the database again. A caller
// that has just changed what the graph is built from (the redundancy state of a device after a manual switch) uses it,
// so that the next read does not wait out FreshFor.
func (s *Store) Forget(ids ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(ids) == 0 {
		s.live, s.verified = nil, nil
		return
	}
	for _, id := range ids {
		delete(s.live, id)
		delete(s.verified, id)
	}
}

func (s *Store) dropLive(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.live, id)
}

// liveFresh returns the live graph of the service when it was computed within FreshFor.
func (s *Store) liveFresh(id string) (liveEntry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	e, ok := s.live[id]
	if !ok || s.Clock.Now().Sub(e.at) >= FreshFor {
		return liveEntry{}, false
	}
	return e, true
}

// served makes the Stored of a live graph. The graph is a copy: the cache is never handed out.
func (e liveEntry) served(id string) Stored {
	st := Stored{ServiceID: id, Version: e.version, ComputedAt: e.computedAt.UTC(), LiveAt: e.at.UTC(), Graph: clone(e.graph), Hash: e.hash}
	st.fill()
	return st
}

// ---- model shadow ------------------------------------------------------------------------------------------------

// shadowPath computes the groups graph of the service next to the legacy one that was just stored, at most once per
// ShadowEvery, and records the difference (scope "path", docs/REDUNDANCY_REBUILD.md A.4): same when the two have the same
// topology hash, topology when not, with the lines of the structure that differ. Nothing is shown and nothing is stored
// in a version. A record is written when the pair of hashes changed since the last one written for the service (and once
// after a restart), not at every run, so a quiet lab writes nothing.
func (s *Store) shadowPath(ctx context.Context, in *Input, legacy Graph, now time.Time) {
	s.mu.Lock()
	if s.shadowAt == nil {
		s.shadowAt, s.shadowLast = map[string]time.Time{}, map[string]string{}
	}
	if last, ok := s.shadowAt[in.ServiceID]; ok && now.Sub(last) < ShadowEvery {
		s.mu.Unlock()
		return
	}
	s.shadowAt[in.ServiceID] = now
	s.mu.Unlock()

	v3, err := Checked(*in, BuildGroups)
	if err != nil {
		s.log().Warn("shadow path: building the groups graph failed", "service", in.ServiceID, "error", err.Error())
		return
	}
	before, err1 := TopologyHash(legacy)
	after, err2 := TopologyHash(v3)
	if err1 != nil || err2 != nil {
		return
	}
	key := before + "|" + after
	s.mu.Lock()
	same := s.shadowLast[in.ServiceID] == key
	s.mu.Unlock()
	if same {
		return
	}
	groups := 0
	for _, st := range v3.Stages {
		for _, h := range st.Hops {
			groups += len(h.Groups)
		}
	}
	change := "same"
	if before != after {
		change = "topology"
	}
	subject := in.Name
	if subject == "" {
		subject = in.ServiceID
	}
	rec := redgroup.ShadowRecord{RunAt: now, Scope: "path", ServiceID: in.ServiceID, Subject: subject, Change: change,
		Detail: map[string]any{"hashBefore": before, "hashAfter": after, "groups": groups, "diff": diffGraphs(legacy, v3)}}
	if err := redstore.WriteShadow(ctx, s.Pool, []redgroup.ShadowRecord{rec}); err != nil {
		s.log().Warn("shadow path: writing the record failed", "service", in.ServiceID, "error", err.Error())
		return
	}
	s.mu.Lock()
	s.shadowLast[in.ServiceID] = key
	s.mu.Unlock()
}

// maxDiffLines bounds the diff of one shadow record.
const maxDiffLines = 60

// diffGraphs lists the structure that differs between two graphs as lines ("- " only in a, "+ " only in b): the hops, the
// inputs with their role and activity, the groups and their legs. Health and counts are not structure.
func diffGraphs(a, b Graph) []string {
	la, lb := structureLines(a), structureLines(b)
	in := func(list []string) map[string]bool {
		m := map[string]bool{}
		for _, x := range list {
			m[x] = true
		}
		return m
	}
	ina, inb := in(la), in(lb)
	out := []string{}
	for _, x := range la {
		if !inb[x] {
			out = append(out, "- "+x)
		}
	}
	for _, x := range lb {
		if !ina[x] {
			out = append(out, "+ "+x)
		}
	}
	if len(out) > maxDiffLines {
		n := len(out) - maxDiffLines
		out = append(out[:maxDiffLines], fmt.Sprintf("... %d more lines", n))
	}
	return out
}

// structureLines describes the structure of a graph, one line per hop, input, group and leg.
func structureLines(g Graph) []string {
	var out []string
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			p := fmt.Sprintf("stage %d %s", st.Index, h.VDCM.Name)
			out = append(out, fmt.Sprintf("%s leg=%s active=%v", p, h.Leg, h.Active))
			for _, n := range h.Inputs {
				out = append(out, fmt.Sprintf("%s input %q role=%s active=%v", p, n.Entity.Label, n.Role, n.Active))
			}
			for _, rg := range h.Groups {
				out = append(out, fmt.Sprintf("%s group %s level=%s selection=%s mode=%q", p, rg.ID, rg.Level, rg.Selection, rg.Policy.Mode))
				for i, l := range rg.Legs {
					out = append(out, fmt.Sprintf("%s group %s leg %d role=%s entity=%s via=%s active=%v upstream=%s", p, rg.ID, i, l.Role, l.Entity, l.Via, l.Active, l.Upstream))
				}
			}
		}
	}
	return out
}

// Selector picks a stored version: the current one (zero value), an exact
// version, or the one that was valid at a time.
type Selector struct {
	Version int
	At      time.Time
}

// Get reads a stored version. ErrNoVersion means the service has none that
// matches.
func (s *Store) Get(ctx context.Context, id string, sel Selector) (Stored, error) {
	q := `SELECT version, computed_at, content_hash, graph FROM service_path WHERE service_id = $1::uuid`
	args := []any{id}
	switch {
	case sel.Version > 0:
		q += ` AND version=$2`
		args = append(args, sel.Version)
	case !sel.At.IsZero():
		q += ` AND computed_at <= $2`
		args = append(args, sel.At)
	}
	q += ` ORDER BY version DESC LIMIT 1`
	st := Stored{ServiceID: id}
	var raw []byte
	err := s.Pool.QueryRow(ctx, q, args...).Scan(&st.Version, &st.ComputedAt, &st.Hash, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, ErrNoVersion
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(raw, &st.Graph); err != nil {
		return st, fmt.Errorf("stored path of %s version %d: %w", id, st.Version, err)
	}
	st.ComputedAt = st.ComputedAt.UTC()
	st.fill()
	return st, nil
}

// fill makes the empty slices non-nil so that they encode as [].
func (st *Stored) fill() {
	if st.Stages == nil {
		st.Stages = []Stage{}
	}
	if st.Edges == nil {
		st.Edges = []Edge{}
	}
	if st.Unresolved == nil {
		st.Unresolved = []Unresolved{}
	}
	for i := range st.Stages {
		if st.Stages[i].Hops == nil {
			st.Stages[i].Hops = []Hop{}
		}
	}
}

// exists returns ErrNoService when the service is unknown (a retired one still
// exists, so that old incidents can show its path).
func (s *Store) exists(ctx context.Context, id string) error {
	var ok bool
	if err := s.Pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM service WHERE id = $1::uuid)`, id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return ErrNoService
	}
	return nil
}

// Current returns the current path of a service, computing it first when it
// is missing or was not verified within FreshFor. A service without members
// has no path: it answers version 0 with no stages. ErrNoService is returned
// for a service that does not exist, or one that is retired and has no
// stored path.
//
// In model groups the answer is the live graph (docs/REDUNDANCY_REBUILD.md A.8): the topology of the latest stored
// version with the health, alarm counts, group states and splice state of this moment. It is computed at most once per
// FreshFor per service, and a version is written only when the topology hash differs from the latest stored one.
func (s *Store) Current(ctx context.Context, id string) (Stored, error) {
	var retired bool
	err := s.Pool.QueryRow(ctx, `SELECT retired_at IS NOT NULL FROM service WHERE id = $1::uuid`, id).Scan(&retired)
	if errors.Is(err, pgx.ErrNoRows) {
		return Stored{}, ErrNoService
	}
	if err != nil {
		return Stored{}, err
	}
	groups := s.model(ctx) == appsettings.ModelGroups
	if groups && !retired {
		if e, ok := s.liveFresh(id); ok {
			return e.served(id), nil
		}
		if _, err := s.refreshChunk(ctx, []string{id}, map[string]bool{id: true}); err != nil {
			return Stored{}, err
		}
		if e, ok := s.liveFresh(id); ok {
			return e.served(id), nil
		}
	} else if !retired && !s.isFresh(id) {
		if _, err := s.Refresh(ctx, []string{id}); err != nil {
			return Stored{}, err
		}
	}
	st, err := s.Get(ctx, id, Selector{})
	if errors.Is(err, ErrNoVersion) {
		if retired {
			return Stored{}, ErrNoService
		}
		empty := Stored{ServiceID: id, ComputedAt: s.Clock.Now()}
		empty.fill()
		return empty, nil
	}
	if err == nil && groups && retired {
		st.StateFrozen = true // the last path of a retired service: its health is as of the write
	}
	return st, err
}

// Protections returns the protection view of each service (Protection of its live graph) that has one: the services that
// are protected by a redundancy group or a standby device. Only model groups serves a view: in any other model the
// result is empty, and the legacy rows keep what they show. The graphs are the ones the Path tab serves, taken from the
// live cache when they were computed within FreshFor and computed here, in chunks, when not, so a page of a list costs
// one computation per cold service per FreshFor and no call to a device. A service that is retired or has no path is
// left out.
func (s *Store) Protections(ctx context.Context, ids []string) (map[string]*ProtectionView, error) {
	out := map[string]*ProtectionView{}
	if len(ids) == 0 || s.model(ctx) != appsettings.ModelGroups {
		return out, nil
	}
	var cold []string
	for _, id := range ids {
		if e, ok := s.liveFresh(id); ok {
			if v := Protection(e.graph); v != nil {
				out[id] = v
			}
			continue
		}
		cold = append(cold, id)
	}
	keep := make(map[string]bool, len(cold))
	for _, id := range cold {
		keep[id] = true
	}
	for len(cold) > 0 {
		n := min(chunk, len(cold))
		if _, err := s.refreshChunk(ctx, cold[:n], keep); err != nil {
			return out, err
		}
		for _, id := range cold[:n] {
			if e, ok := s.liveFresh(id); ok {
				if v := Protection(e.graph); v != nil {
					out[id] = v
				}
			}
		}
		cold = cold[n:]
	}
	return out, nil
}

// IncidentState reads the state snapshot taken for an incident (table incident_path_state, written by the incident
// engine from SnapshotState): the path version it was taken on, and the snapshot. kind is "open" or "resolved". ok is
// false when the incident has no such snapshot for the service.
func (s *Store) IncidentState(ctx context.Context, incidentID, serviceID, kind string) (snap StateSnapshot, version int, ok bool, err error) {
	var raw []byte
	err = s.Pool.QueryRow(ctx, `SELECT path_version, state FROM incident_path_state WHERE incident_id = $1::uuid AND service_id = $2::uuid AND kind = $3`,
		incidentID, serviceID, kind).Scan(&version, &raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return StateSnapshot{}, 0, false, nil
	}
	if err != nil {
		return StateSnapshot{}, 0, false, err
	}
	if err := json.Unmarshal(raw, &snap); err != nil {
		return StateSnapshot{}, 0, false, fmt.Errorf("incident path state of %s: %w", incidentID, err)
	}
	return snap, version, true, nil
}

// GroupsModel reports whether the store runs the groups model now (the HTTP layer applies the frozen flag and the
// incident overlay only then).
func (s *Store) GroupsModel(ctx context.Context) bool { return s.model(ctx) == appsettings.ModelGroups }
