//go:build integration

package correlation_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/hostid"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/test/corpusdb"
)

// The whole pipeline for the owner's case, on a fresh scratch database per test: the lab fixture of the pair `oci` is loaded
// (corpusdb), settled by the Syncers and the correlation engine, and the paths are built by the path store, in both redundancy
// models and both modes of the pair. What the owner saw (two stages, links between the two devices, WARNING, PROTECTED, ON BACKUP)
// must not appear; what the lab never saw (the feed by FQDN) must.

type pipeline struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	l    *corpusdb.Loaded
	eng  *correlation.Engine
	syn  *service.Syncer
	ps   *path.Store
}

func newPipeline(t *testing.T, corpus, model string, mutate func(*correlation.Corpus), hosts *hostid.Resolver) *pipeline {
	t.Helper()
	base := os.Getenv("VDCM_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	dsn, drop, err := corpusdb.Scratch(ctx, base, "pp_pipe")
	if err != nil {
		t.Skipf("no scratch database: %v", err)
	}
	t.Cleanup(drop)
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	c, err := corpusdb.Read(filepath.Join("testdata", "corpus", corpus+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if mutate != nil {
		mutate(&c)
	}
	l, err := corpusdb.Load(ctx, pool, c)
	if err != nil {
		t.Fatal(err)
	}
	if model != "" {
		if _, err := pool.Exec(ctx, `INSERT INTO app_setting (key, value) VALUES ('redundancy_model', jsonb_build_object('model', $1::text, 'fastLoopSeconds', 30))
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, model); err != nil {
			t.Fatal(err)
		}
	}
	mf := func(context.Context) string { return model }
	clk := clock.Real{}
	p := &pipeline{t: t, ctx: ctx, pool: pool, l: l,
		eng: &correlation.Engine{Pool: pool, Clock: clk, Model: mf, Hosts: hosts},
		syn: &service.Syncer{Pool: pool, Clock: clk, Model: mf},
		ps:  &path.Store{Pool: pool, Clock: clk, Model: mf}}
	return p
}

func (p *pipeline) vdcmIDs() []string {
	var ids []string
	for _, v := range p.l.VDCM {
		ids = append(ids, v)
	}
	sort.Strings(ids)
	return ids
}

func (p *pipeline) sync() {
	p.t.Helper()
	for _, v := range p.vdcmIDs() {
		if _, err := p.syn.Sync(p.ctx, v); err != nil {
			p.t.Fatal(err)
		}
	}
}

// settle runs the Syncers, the engine, the Syncers again, the engine again.
func (p *pipeline) settle() correlation.ApplyResult {
	p.t.Helper()
	p.sync()
	if _, err := p.eng.RunOnce(p.ctx, true); err != nil {
		p.t.Fatal(err)
	}
	p.sync()
	res, err := p.eng.RunOnce(p.ctx, true)
	if err != nil {
		p.t.Fatal(err)
	}
	return res
}

func (p *pipeline) liveIDs() []string {
	rows, err := p.pool.Query(p.ctx, `SELECT id::text FROM service WHERE retired_at IS NULL ORDER BY id`)
	if err != nil {
		p.t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	return ids
}

// pathOf refreshes every path and returns the one of the service that holds the devices named by their corpus ids.
func (p *pipeline) pathOf(devs ...string) path.Stored {
	p.t.Helper()
	ids := p.liveIDs()
	if _, err := p.ps.Refresh(p.ctx, ids); err != nil {
		p.t.Fatal(err)
	}
	var found []path.Stored
	for _, id := range ids {
		st, err := p.ps.Get(p.ctx, id, path.Selector{})
		if err != nil {
			continue
		}
		have := map[string]bool{}
		for _, s := range st.Stages {
			for _, h := range s.Hops {
				have[h.VDCM.ID] = true
			}
		}
		all := true
		for _, d := range devs {
			all = all && have[p.l.VDCM[d]]
		}
		if all {
			found = append(found, st)
		}
	}
	if len(found) != 1 {
		p.t.Fatalf("%d services hold %v, want 1", len(found), devs)
	}
	return found[0]
}

func (p *pipeline) count(q string, args ...any) (n int) {
	if err := p.pool.QueryRow(p.ctx, q, args...).Scan(&n); err != nil {
		p.t.Fatal(err)
	}
	return n
}

func (p *pipeline) linksBetween(a, b string) int {
	return p.count(`SELECT count(*) FROM link l JOIN entity f ON f.id=l.from_entity JOIN entity t ON t.id=l.to_entity
		WHERE (f.vdcm_id::text=$1 AND t.vdcm_id::text=$2) OR (f.vdcm_id::text=$2 AND t.vdcm_id::text=$1)`, p.l.VDCM[a], p.l.VDCM[b])
}

func setMode(mode string) func(*correlation.Corpus) {
	return func(c *correlation.Corpus) {
		for i := range c.Devices {
			if c.Devices[i].HAType == "pair" {
				c.Devices[i].HAMode = mode
			}
		}
	}
}

// Devices of the fixture: dev-01 the feeding device, dev-02 and dev-03 the pair, dev-04 a transcoder fed by dev-01 as well.
func TestOwnerCaseWholePipeline(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		for _, mode := range []string{"active_active", "active_standby"} {
			t.Run(fmt.Sprintf("model=%s/mode=%s", model, mode), func(t *testing.T) {
				p := newPipeline(t, "pair_oci_fqdn", model, setMode(mode), nil)
				p.settle()
				if n := p.linksBetween("dev-02", "dev-03"); n != 0 {
					t.Fatalf("%d links between the two devices of the pair", n)
				}
				if n := p.count(`SELECT count(*) FROM link l JOIN entity t ON t.id=l.to_entity WHERE t.vdcm_id::text = ANY($1) AND l.rule='srt'`,
					[]string{p.l.VDCM["dev-02"], p.l.VDCM["dev-03"]}); n != 2 {
					t.Fatalf("%d SRT links into the pair, want 2 (one per device, by the FQDN)", n)
				}
				st := p.pathOf("dev-01", "dev-02", "dev-03")
				var pairStage *path.Stage
				for i := range st.Stages {
					s := &st.Stages[i]
					d2, d3 := false, false
					for _, h := range s.Hops {
						d2 = d2 || h.VDCM.ID == p.l.VDCM["dev-02"]
						d3 = d3 || h.VDCM.ID == p.l.VDCM["dev-03"]
					}
					if d2 != d3 {
						t.Fatalf("the two devices of the pair are on different stages: %+v", st.Stages)
					}
					if d2 {
						pairStage = s
					}
				}
				if pairStage == nil || pairStage.Redundancy != path.RedPair || pairStage.Index != 2 {
					t.Fatalf("no pair stage at stage 2: %+v", st.Stages)
				}
				if st.Stages[0].Hops[0].VDCM.ID != p.l.VDCM["dev-01"] {
					t.Fatalf("stage 1 is the feeding device")
				}
				aa := mode == "active_active"
				if pairStage.ActiveActive() != aa {
					t.Fatalf("mode %s: stage mode %+v", mode, pairStage.HAGroup)
				}
				for _, e := range st.Edges {
					if strings.HasPrefix(e.ID, "x:") && !strings.Contains(e.Label, ":") && e.Label != "" {
						t.Errorf("edge label %q", e.Label)
					}
				}
				if len(st.Diagnostics) != 0 {
					t.Fatalf("diagnostics on a clean path: %+v", st.Diagnostics)
				}
				if aa {
					if r := path.ProtectionReasons(st.Graph, "failover"); len(r) != 0 {
						t.Fatalf("an active/active pair is never on backup: %+v", r)
					}
					for _, h := range pairStage.Hops {
						if !h.Active {
							t.Errorf("%s is not active in an active/active pair", h.VDCM.Name)
						}
					}
				}
				// Stable: a further round writes no link and no key, and the picture of the pair does not change. In the groups model
				// it writes nothing at all. (In the legacy model the Syncer and the engine disagree about two services of this
				// fixture that touch a TS-backup group, with the callers by IP as much as by name: not caused by this work, see
				// docs/DESIGN_PATH_PAIR_ROBUST.md section 13.)
				res := p.settle()
				if res.LinksCreated+res.LinksUpdated+res.LinksRemoved+res.KeysAdded+res.KeysRemoved != 0 || (model == "groups" && res.Changed()) {
					t.Fatalf("not stable: %+v", res)
				}
				again := p.pathOf("dev-01", "dev-02", "dev-03")
				if len(again.Stages) != len(st.Stages) || again.Stages[1].Redundancy != st.Stages[1].Redundancy || len(again.Stages[1].Hops) != len(st.Stages[1].Hops) {
					t.Fatalf("the picture of the pair changed between rounds")
				}
				if model == "groups" && again.Version != st.Version {
					t.Fatalf("a new path version without a change: %d -> %d", st.Version, again.Version)
				}
			})
		}
	}
}

// The pair alone: no feed the monitor knows, the same label on both devices. One stage, both side by side, nothing between them.
func TestPairWithoutAFeedIsOnePairStage(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		for _, mode := range []string{"active_active", "active_standby"} {
			t.Run(fmt.Sprintf("model=%s/mode=%s", model, mode), func(t *testing.T) {
				p := newPipeline(t, "pair_oci_pair_only", model, setMode(mode), nil)
				p.settle()
				if n := p.count(`SELECT count(*) FROM link`); n != 0 {
					t.Fatalf("%d links", n)
				}
				st := p.pathOf("dev-01", "dev-02")
				if len(st.Stages) != 1 || len(st.Stages[0].Hops) != 2 || st.Stages[0].Redundancy != path.RedPair {
					t.Fatalf("stages %+v", st.Stages)
				}
				if len(st.Edges) != 0 && func() bool {
					for _, e := range st.Edges {
						if strings.HasPrefix(e.ID, "x:") {
							return true
						}
					}
					return false
				}() {
					t.Fatalf("a link is drawn: %+v", st.Edges)
				}
				if mode == "active_active" {
					if !st.Stages[0].ActiveActive() || len(path.ProtectionReasons(st.Graph, "failover")) != 0 {
						t.Fatalf("active/active pair: %+v", st.Stages[0].HAGroup)
					}
				}
			})
		}
	}
}

// The feed by FQDN through the real resolver: the pair is registered by IP, the callers name it, DNS answers late, goes away, comes
// back. Links appear when the table says so, stay while the last answer is stale, and the engine never waits for DNS.
func TestPairFedByNamesThroughTheResolver(t *testing.T) {
	strip := func(c *correlation.Corpus) {
		setMode("active_active")(c)
		for i := range c.Devices {
			c.Devices[i].Host, c.Devices[i].Aliases = "", nil
		}
	}
	dns := map[string][]string{}
	fail := false
	clk := clock.NewFake(time.Date(2026, 11, 14, 6, 0, 0, 0, time.UTC))
	res := &hostid.Resolver{Clock: clk, Lookup: func(_ context.Context, h string) ([]string, error) {
		if fail {
			return nil, fmt.Errorf("servfail")
		}
		return dns[h], nil
	}}
	p := newPipeline(t, "pair_oci_fqdn", "", strip, res)
	changed := 0
	res.OnChange = func() { changed++ }
	p.settle() // the names are pending: no link, no wait
	if n := p.count(`SELECT count(*) FROM link WHERE rule='srt'`); n != 0 {
		// the lab corpus has caller links by IP elsewhere (dev-01 -> dev-04); only links into the pair matter
		_ = n
	}
	intoPair := func() int {
		return p.count(`SELECT count(*) FROM link l JOIN entity t ON t.id=l.to_entity WHERE t.vdcm_id::text = ANY($1)`,
			[]string{p.l.VDCM["dev-02"], p.l.VDCM["dev-03"]})
	}
	if intoPair() != 0 {
		t.Fatal("a name that nobody resolved linked")
	}
	// The addresses of the pair devices in the corpus.
	var a2, a3 []string
	if err := p.pool.QueryRow(p.ctx, `SELECT ip_addresses FROM vdcm_interface WHERE vdcm_id::text=$1`, p.l.VDCM["dev-02"]).Scan(&a2); err != nil {
		t.Fatal(err)
	}
	if err := p.pool.QueryRow(p.ctx, `SELECT ip_addresses FROM vdcm_interface WHERE vdcm_id::text=$1`, p.l.VDCM["dev-03"]).Scan(&a3); err != nil {
		t.Fatal(err)
	}
	dns["dev-02.lab.invalid"], dns["dev-03.lab.invalid"] = a2, a3
	res.Step(p.ctx)
	if changed == 0 {
		t.Fatal("the resolver did not say that its table changed")
	}
	p.settle()
	if intoPair() != 2 {
		t.Fatalf("%d links into the pair after DNS answered, want 2", intoPair())
	}
	if p.linksBetween("dev-02", "dev-03") != 0 {
		t.Fatal("a link between the pair")
	}
	// DNS fails: the last answer stays usable (stale), nothing flaps.
	fail = true
	clk.Advance(11 * time.Minute)
	res.Step(p.ctx)
	// (Links and keys only: the legacy Syncer and the engine still disagree about two services of this fixture, section 15.)
	if r := p.settle(); r.LinksCreated+r.LinksUpdated+r.LinksRemoved+r.KeysAdded+r.KeysRemoved != 0 || intoPair() != 2 {
		t.Fatalf("a DNS outage changed the links: %+v, %d", r, intoPair())
	}
	// Much later the answer is dropped; the links go, the pair stays one service.
	clk.Advance(7 * time.Hour)
	res.Expire()
	res.Step(p.ctx)
	p.settle()
	if intoPair() != 0 {
		t.Fatalf("%d links after the answer expired", intoPair())
	}
	_ = p.pathOf("dev-02", "dev-03")
}

// S1 of an internal note that is not part of this repository: a restart must not flap the links that only DNS supports. The state is read from the database,
// the resolver starts empty and every name is pending until its first answer.
func TestRestartDoesNotFlapLinksThatOnlyDNSSupports(t *testing.T) {
	strip := func(c *correlation.Corpus) {
		setMode("active_active")(c)
		for i := range c.Devices {
			c.Devices[i].Host, c.Devices[i].Aliases = "", nil
		}
	}
	answers := map[string][]string{}
	newResolver := func() *hostid.Resolver {
		return &hostid.Resolver{Clock: clock.Real{}, Lookup: func(_ context.Context, h string) ([]string, error) { return answers[h], nil }}
	}
	res := newResolver()
	p := newPipeline(t, "pair_oci_fqdn", "groups", strip, res)
	for _, d := range []string{"dev-02", "dev-03"} {
		var a []string
		if err := p.pool.QueryRow(p.ctx, `SELECT ip_addresses FROM vdcm_interface WHERE vdcm_id::text=$1`, p.l.VDCM[d]).Scan(&a); err != nil {
			t.Fatal(err)
		}
		answers[d+".lab.invalid"] = a
	}
	p.settle() // the names are pending
	res.Step(p.ctx)
	p.settle() // answered: the links exist
	intoPair := func() int {
		return p.count(`SELECT count(*) FROM link l JOIN entity t ON t.id=l.to_entity WHERE t.vdcm_id::text = ANY($1)`, []string{p.l.VDCM["dev-02"], p.l.VDCM["dev-03"]})
	}
	if intoPair() != 2 {
		t.Fatalf("%d links into the pair in the steady state", intoPair())
	}
	live := func() int { return p.count(`SELECT count(*) FROM service WHERE retired_at IS NULL`) }
	rows := func() int { return p.count(`SELECT count(*) FROM service`) }
	events := func() int { return p.count(`SELECT count(*) FROM event`) }
	liveBefore, rowsBefore, eventsBefore := live(), rows(), events()

	// The restart: a new engine, an empty resolver. The first run sees every name pending.
	res2 := newResolver()
	p.eng = &correlation.Engine{Pool: p.pool, Clock: clock.Real{}, Model: func(context.Context) string { return "groups" }, Hosts: res2}
	r1, err := p.eng.RunOnce(p.ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if r1.LinksRemoved != 0 || r1.ServicesCreated != 0 || r1.ServicesRetired != 0 || r1.Changed() {
		t.Fatalf("the first run after a restart changed %+v", r1)
	}
	if intoPair() != 2 {
		t.Fatalf("%d links into the pair right after the restart", intoPair())
	}
	res2.Step(p.ctx)
	r2, err := p.eng.RunOnce(p.ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if r2.Changed() || intoPair() != 2 || live() != liveBefore || rows() != rowsBefore || events() != eventsBefore {
		t.Fatalf("after the answers: %+v, links %d, live %d/%d, rows %d/%d, events %d/%d", r2, intoPair(), live(), liveBefore, rows(), rowsBefore, events(), eventsBefore)
	}
	// A name that does not resolve any more: the link goes once the negative answer is in, not before.
	answers["dev-02.lab.invalid"] = nil
	res3 := newResolver()
	p.eng = &correlation.Engine{Pool: p.pool, Clock: clock.Real{}, Model: func(context.Context) string { return "groups" }, Hosts: res3}
	if _, err := p.eng.RunOnce(p.ctx, true); err != nil {
		t.Fatal(err)
	}
	if intoPair() != 2 {
		t.Fatal("pending: kept")
	}
	res3.Step(p.ctx)
	if _, err := p.eng.RunOnce(p.ctx, false); err != nil {
		t.Fatal(err)
	}
	if intoPair() != 1 {
		t.Fatalf("a name that does not resolve keeps its link: %d", intoPair())
	}
}

// S7: the kill switch of the host identity through the engine: the link by the registered name goes with it and comes back without it.
func TestHostFormsKillSwitchThroughTheEngine(t *testing.T) {
	p := newPipeline(t, "pair_oci_fqdn", "groups", setMode("active_active"), nil)
	off := false
	p.eng.HostFormsOff = func(context.Context) bool { return off }
	p.settle()
	intoPair := func() int {
		return p.count(`SELECT count(*) FROM link l JOIN entity t ON t.id=l.to_entity WHERE t.vdcm_id::text = ANY($1)`, []string{p.l.VDCM["dev-02"], p.l.VDCM["dev-03"]})
	}
	if intoPair() != 2 {
		t.Fatalf("on: %d", intoPair())
	}
	off = true
	if _, err := p.eng.RunOnce(p.ctx, false); err != nil { // not forced: the fingerprint carries the switch
		t.Fatal(err)
	}
	if intoPair() != 0 {
		t.Fatalf("off: %d links into the pair, want 0 (the names no longer stand for addresses)", intoPair())
	}
	if p.linksBetween("dev-02", "dev-03") != 0 {
		t.Fatal("the same-group rule is not part of the switch")
	}
	off = false
	if _, err := p.eng.RunOnce(p.ctx, false); err != nil {
		t.Fatal(err)
	}
	if intoPair() != 2 {
		t.Fatalf("on again: %d", intoPair())
	}
}

// docs/DESIGN_PROGRAMME_LEVEL.md section 5: the programme split is the only thing that changes when it is switched on. Every service that is not
// split keeps its id, name, members, tags, masks, windows and history; the service that is split keeps its id for the older row and its history,
// and the other programme is one new service that starts with its tags; nothing is retired.
func TestProgrammeSplitChangesOnlyTheServiceItSplits(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		t.Run("model="+model, func(t *testing.T) {
			p := newPipeline(t, "pair_oci_fqdn", model, setMode("active_active"), nil)
			off := true
			yes := func(context.Context) bool { return off }
			p.eng.ProgrammeSplitOff, p.syn.ProgrammeSplitOff = yes, yes
			p.settle()
			type snapshot struct {
				name, members string
			}
			state := func() map[string]snapshot {
				out := map[string]snapshot{}
				rows, err := p.pool.Query(p.ctx, `SELECT s.id::text, s.name, coalesce((SELECT string_agg(m.entity_id::text || ':' || m.role, ',' ORDER BY m.entity_id) FROM service_member m WHERE m.service_id = s.id), '')
					FROM service s WHERE s.retired_at IS NULL`)
				if err != nil {
					t.Fatal(err)
				}
				defer rows.Close()
				for rows.Next() {
					var id string
					var sn snapshot
					_ = rows.Scan(&id, &sn.name, &sn.members)
					out[id] = sn
				}
				return out
			}
			before := state()
			retiredBefore := p.count(`SELECT count(*) FROM service WHERE retired_at IS NOT NULL`)
			i := 0
			for id := range before { // what an operator and the monitor attached to every service
				i++
				if _, err := p.pool.Exec(p.ctx, `UPDATE service SET tags = ARRAY[$2::text] WHERE id::text = $1`, id, fmt.Sprintf("tag-%d", i)); err != nil {
					t.Fatal(err)
				}
				for _, q := range []string{
					`INSERT INTO alarm_mask (scope_kind, service_id, alarm_name, reason, created_by) VALUES ('service', $1::uuid, 'x', 'r', 't')`,
					`INSERT INTO kpi_daily (service_id, day, seconds_ok) VALUES ($1::uuid, current_date, 3600)`,
				} {
					if _, err := p.pool.Exec(p.ctx, q, id); err != nil {
						t.Fatal(err)
					}
				}
				if _, err := p.pool.Exec(p.ctx, `INSERT INTO maintenance_window (scope, starts_at, ends_at, created_by) VALUES (jsonb_build_object('serviceIds', jsonb_build_array($1::text)), now(), now() + interval '1 hour', 't')`, id); err != nil {
					t.Fatal(err)
				}
			}
			off = false
			p.settle()
			p.settle()
			after := state()
			if got := p.count(`SELECT count(*) FROM service WHERE retired_at IS NOT NULL`); got != retiredBefore {
				t.Fatalf("the split retired %d services", got-retiredBefore)
			}
			created := 0
			for id := range after {
				if _, ok := before[id]; !ok {
					created++
				}
			}
			if created != 1 || len(after) != len(before)+1 {
				t.Fatalf("created %d, live %d -> %d, want exactly one new service", created, len(before), len(after))
			}
			changed := 0
			for id, b := range before {
				a, ok := after[id]
				if !ok {
					t.Fatalf("service %s disappeared", id)
				}
				if a != b {
					changed++
				}
			}
			if changed != 1 {
				t.Fatalf("%d existing services changed, want exactly the one that was split", changed)
			}
			// Masks, kpi rows and windows are still on the ids they were written for; the new service starts with the tags of the one it was split from.
			for id := range before {
				if p.count(`SELECT count(*) FROM alarm_mask WHERE service_id::text=$1`, id) != 1 || p.count(`SELECT count(*) FROM kpi_daily WHERE service_id::text=$1`, id) != 1 ||
					p.count(`SELECT count(*) FROM maintenance_window WHERE scope->'serviceIds' ? $1`, id) != 1 {
					t.Fatalf("service %s lost a mask, a window or its history", id)
				}
			}
			var newID, tags string
			for id := range after {
				if _, ok := before[id]; !ok {
					newID = id
				}
			}
			if err := p.pool.QueryRow(p.ctx, `SELECT coalesce(array_to_string(tags, ','), '') FROM service WHERE id::text=$1`, newID).Scan(&tags); err != nil || tags == "" {
				t.Fatalf("the new programme starts with the tags of its origin: %q %v", tags, err)
			}
			// And it is stable.
			if res := p.settle(); res.LinksCreated+res.LinksRemoved+res.LinksUpdated != 0 || (model == "groups" && res.Changed()) {
				t.Fatalf("not stable: %+v", res)
			}
			if len(state()) != len(after) {
				t.Fatal("the number of services moved on a further round")
			}
		})
	}
}

// an internal note that is not part of this repository S6: the identity list is the whole correlation; viewers asking for it must not each recompute it. It is cached by the
// engine fingerprint (inputs, model, switches, DNS digest) and recomputed when an input changes.
func TestIdentitiesAreCachedByTheFingerprint(t *testing.T) {
	p := newPipeline(t, "pair_oci_pair_only", "groups", setMode("active_active"), nil)
	p.settle()
	a, err := p.eng.Identities(p.ctx)
	if err != nil || len(a) == 0 {
		t.Fatalf("%v %d", err, len(a))
	}
	b, err := p.eng.Identities(p.ctx)
	if err != nil || &a[0] != &b[0] {
		t.Fatal("the second answer is not the cached one")
	}
	off := true
	p.eng.ProgrammeSplitOff = func(context.Context) bool { return off }
	c, _ := p.eng.Identities(p.ctx)
	if &c[0] == &a[0] {
		t.Fatal("a switch is an input of the list")
	}
	if _, err := p.pool.Exec(p.ctx, `UPDATE service SET name = name || ' x', name_source = 'operator' WHERE id = (SELECT id FROM service WHERE retired_at IS NULL LIMIT 1)`); err != nil {
		t.Fatal(err)
	}
	d, _ := p.eng.Identities(p.ctx)
	if &d[0] == &c[0] {
		t.Fatal("a renamed service must recompute the list")
	}
}
