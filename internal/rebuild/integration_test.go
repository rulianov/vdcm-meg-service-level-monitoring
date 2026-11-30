//go:build integration

package rebuild

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
	"vdcm-monitor/test/corpusdb"
)

// The fixture: corpus ts_backup_n3 (a receiver dev-01 with a TS backup group of three backups, fed by dev-02 and dev-03). On the
// installation with history, dev-03 renames its programmes after the services were formed (prog-0x becomes prog-7x), as an upstream
// failover makes a sender take the active service's name: in the groups model the sticky same-programme rule keeps dev-03's leg in the
// service it was in, so the regular round changes nothing while a fresh installation of the same device data forms the services
// otherwise. The rebuild with regroup must give exactly the fresh installation's services and paths, keep every service ID it can and
// every user-made setting, write nothing in its dry run, and a second rebuild must change nothing.

const fixture = "ts_backup_n3"

// renamedDevice is the corpus device that renames its programmes.
const renamedDevice = "dev-03"

type install struct {
	t     *testing.T
	ctx   context.Context
	pool  *pgxpool.Pool
	l     *corpusdb.Loaded
	model string
	order []string // corpus device ids in the order they are synced
	eng   *correlation.Engine
	syn   *service.Syncer
	ps    *path.Store
	svc   *Service
	audit *auditRec
}

type auditRec struct {
	mu      sync.Mutex
	actions []string
}

func (a *auditRec) record(_ context.Context, p *auth.Principal, action, target string, _, _ any) {
	a.mu.Lock()
	defer a.mu.Unlock()
	who := "system"
	if p != nil {
		who = p.Username
	}
	a.actions = append(a.actions, action+" "+who+" "+strings.SplitN(target, "/", 2)[0])
}

func (a *auditRec) list() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.actions...)
}

func renamed(t *testing.T, c correlation.Corpus) correlation.Corpus {
	t.Helper()
	for i, e := range c.Entities {
		if e.VDCMID != renamedDevice {
			continue
		}
		raw, err := json.Marshal(e)
		if err != nil {
			t.Fatal(err)
		}
		var ne correlation.Entity
		if err := json.Unmarshal([]byte(strings.ReplaceAll(string(raw), "prog-0", "prog-7")), &ne); err != nil {
			t.Fatal(err)
		}
		c.Entities[i] = ne
	}
	return c
}

// newInstall loads the fixture into a scratch database of its own (dropped at the end) with the ids the salt gives; with fresh the
// corpus is loaded already renamed (a fresh installation of today's device data), otherwise as it was before the rename.
func newInstall(t *testing.T, model, salt string, fresh bool, order []string) *install {
	t.Helper()
	base := os.Getenv("VDCM_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	dsn, drop, err := corpusdb.Scratch(ctx, base, "rb_test")
	if err != nil {
		t.Skipf("no scratch database: %v", err)
	}
	t.Cleanup(drop)
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	c, err := corpusdb.Read(filepath.Join("..", "correlation", "testdata", "corpus", fixture+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if fresh {
		c = renamed(t, c)
	}
	l, err := corpusdb.LoadSalted(ctx, pool, c, salt)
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
	in := &install{t: t, ctx: ctx, pool: pool, l: l, model: model, order: order, audit: &auditRec{},
		eng: &correlation.Engine{Pool: pool, Clock: clk, Model: mf},
		syn: &service.Syncer{Pool: pool, Clock: clk, Model: mf},
		ps:  &path.Store{Pool: pool, Clock: clk, Model: mf}}
	in.svc = &Service{Pool: pool, Clock: clk, Engine: in.eng, Paths: in.ps, Syncer: in.syn, Model: mf, Record: in.audit.record,
		BusyRetry: 10 * time.Millisecond, BusyWait: time.Second}
	return in
}

// settle is what a running monitor does: the Syncers, the correlation engine, twice, then the paths.
func (in *install) settle() {
	in.t.Helper()
	for i := 0; i < 2; i++ {
		for _, d := range in.order {
			if _, err := in.syn.Sync(in.ctx, in.l.VDCM[d]); err != nil {
				in.t.Fatal(err)
			}
		}
		if _, err := in.eng.RunOnce(in.ctx, true); err != nil {
			in.t.Fatal(err)
		}
	}
	if _, err := in.ps.Refresh(in.ctx, nil); err != nil {
		in.t.Fatal(err)
	}
}

// rename makes the renamed device rename its programmes in the stored inventory, as its next discovery would store it.
func (in *install) rename() {
	in.t.Helper()
	v := in.l.VDCM[renamedDevice]
	for _, q := range []string{
		`UPDATE entity SET name = replace(name, 'prog-0', 'prog-7'), attrs = replace(attrs::text, 'prog-0', 'prog-7')::jsonb WHERE vdcm_id = $1::uuid`,
		`UPDATE correlation_key SET key_value = replace(key_value, 'prog-0', 'prog-7') WHERE entity_id IN (SELECT id FROM entity WHERE vdcm_id = $1::uuid)`,
	} {
		if _, err := in.pool.Exec(in.ctx, q, v); err != nil {
			in.t.Fatal(err)
		}
	}
}

func (in *install) exec(q string, args ...any) {
	in.t.Helper()
	if _, err := in.pool.Exec(in.ctx, q, args...); err != nil {
		in.t.Fatal(err)
	}
}

func (in *install) count(q string, args ...any) int {
	in.t.Helper()
	var n int
	if err := in.pool.QueryRow(in.ctx, q, args...).Scan(&n); err != nil {
		in.t.Fatal(err)
	}
	return n
}

// dump is what the installation shows, in the words of the devices: every id put back to its corpus name. With versions it also
// lists the path version of every service and the number of stored versions (only comparable within one installation).
func (in *install) dump(versions bool) string {
	in.t.Helper()
	back := map[string]string{}
	for k, v := range in.l.VDCM {
		back[v] = k
	}
	for k, v := range in.l.Entity {
		back[v] = k
	}
	members := func(id string) string {
		var ms []string
		if err := in.pool.QueryRow(in.ctx, `SELECT coalesce(array_agg(e.kind || ' ' || e.native_id || ' ' || m.role || ' @' || e.vdcm_id::text), '{}')
			FROM service_member m JOIN entity e ON e.id = m.entity_id WHERE m.service_id = $1::uuid`, id).Scan(&ms); err != nil {
			in.t.Fatal(err)
		}
		for i := range ms {
			for k, v := range in.l.VDCM {
				ms[i] = strings.ReplaceAll(ms[i], "@"+v, "@"+k)
			}
		}
		sort.Strings(ms)
		return strings.Join(ms, ", ")
	}
	rows, err := in.pool.Query(in.ctx, `SELECT id::text, name, channel_id, coalesce(identity_basis, ''), coalesce(identity_confidence, 0)::text,
		coalesce(identity_reason, ''), functions::text FROM service WHERE retired_at IS NULL`)
	if err != nil {
		in.t.Fatal(err)
	}
	type svc struct{ id, line string }
	var svcs []svc
	for rows.Next() {
		var id, name, ch, basis, conf, reason, fns string
		if err := rows.Scan(&id, &name, &ch, &basis, &conf, &reason, &fns); err != nil {
			in.t.Fatal(err)
		}
		svcs = append(svcs, svc{id: id, line: fmt.Sprintf("service %s channel=%q identity=%s %s %q functions=%s", name, ch, basis, conf, reason, fns)})
		back[id] = "svc/" + name
	}
	rows.Close()
	for i := range svcs {
		svcs[i].line += "\n  members: " + members(svcs[i].id)
	}
	sort.Slice(svcs, func(i, j int) bool { return svcs[i].line < svcs[j].line })
	// Links are made by the engine with ids of their own: named by what they join.
	rows, err = in.pool.Query(in.ctx, `SELECT id::text, 'ha/' || name, '' FROM ha_group UNION ALL SELECT id::text, from_entity::text, to_entity::text FROM link`)
	if err != nil {
		in.t.Fatal(err)
	}
	for rows.Next() {
		var id, name, to string
		_ = rows.Scan(&id, &name, &to)
		if to != "" {
			name = "link/" + back[name] + ">" + back[to]
		}
		back[id] = name
	}
	rows.Close()
	var out strings.Builder
	for _, s := range svcs {
		out.WriteString(s.line + "\n")
		var version int
		var graph []byte
		if err := in.pool.QueryRow(in.ctx, `SELECT version, graph FROM service_path WHERE service_id = $1::uuid ORDER BY version DESC LIMIT 1`, s.id).
			Scan(&version, &graph); err != nil {
			out.WriteString("  no path\n")
			continue
		}
		if versions {
			fmt.Fprintf(&out, "  path version %d\n", version)
		}
		var g path.Graph
		if err := json.Unmarshal(graph, &g); err != nil {
			in.t.Fatal(err)
		}
		out.WriteString(canonical(in.t, g, back))
	}
	if versions {
		fmt.Fprintf(&out, "path versions stored: %d; services retired: %d\n", in.count(`SELECT count(*) FROM service_path`),
			in.count(`SELECT count(*) FROM service WHERE retired_at IS NOT NULL`))
	}
	return out.String()
}

// canonical is the JSON of a graph with every id replaced by its corpus name, the lists kept in id order re-sorted by the names, and
// the time it was computed left out (the same rule as the determinism test of the correlation package).
func canonical(t *testing.T, g path.Graph, back map[string]string) string {
	t.Helper()
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	s := string(raw)
	keys := make([]string, 0, len(back))
	for k := range back {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return len(keys[i]) > len(keys[j]) })
	for _, k := range keys {
		s = strings.ReplaceAll(s, k, back[k])
	}
	var tree map[string]any
	if err := json.Unmarshal([]byte(s), &tree); err != nil {
		t.Fatal(err)
	}
	delete(tree, "computedAt")
	for _, k := range []string{"edges", "unresolved", "loopbacks"} {
		list, _ := tree[k].([]any)
		sort.SliceStable(list, func(i, j int) bool {
			a, _ := list[i].(map[string]any)["id"].(string)
			b, _ := list[j].(map[string]any)["id"].(string)
			return a < b
		})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", " ")
	if err := enc.Encode(tree); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func lineDiff(a, b string) string {
	x, y := strings.Split(a, "\n"), strings.Split(b, "\n")
	for i := 0; i < len(x) && i < len(y); i++ {
		if x[i] != y[i] {
			lo := max(0, i-8)
			return fmt.Sprintf("line %d\n--- want ---\n%s\n--- got ---\n%s", i+1, strings.Join(x[lo:min(len(x), i+4)], "\n"), strings.Join(y[lo:min(len(y), i+4)], "\n"))
		}
	}
	return fmt.Sprintf("%d lines and %d lines", len(x), len(y))
}

// sideEffects counts every table a dry run must not write.
func (in *install) sideEffects() string {
	in.t.Helper()
	var parts []string
	for _, tbl := range []string{"service", "service_member", "service_path", "hop", "link", "correlation_key", "event", "audit_log",
		"alarm_mask", "silence", "maintenance_window", "redundancy_leg", "rebuild_job", "state_interval"} {
		parts = append(parts, fmt.Sprintf("%s=%d", tbl, in.count(`SELECT count(*) FROM `+tbl)))
	}
	parts = append(parts, fmt.Sprintf("members=%s", in.dumpMembers()))
	return strings.Join(parts, " ")
}

func (in *install) dumpMembers() string {
	var s string
	if err := in.pool.QueryRow(in.ctx, `SELECT coalesce(md5(string_agg(service_id::text || entity_id::text || role, ',' ORDER BY service_id, entity_id)), '')
		FROM service_member`).Scan(&s); err != nil {
		in.t.Fatal(err)
	}
	return s
}

// rebuild runs a dry run and confirms it, and waits for the run.
func (in *install) rebuild(o Options) (Plan, Job) {
	in.t.Helper()
	p, err := in.svc.Plan(in.ctx, o)
	if err != nil {
		in.t.Fatal(err)
	}
	admin := &auth.Principal{Username: "admin", Role: auth.RoleAdmin}
	j, err := in.svc.Start(in.ctx, admin, StartRequest{Options: o, Digest: p.Digest, Confirm: p.ConfirmWith})
	if err != nil {
		in.t.Fatal(err)
	}
	in.svc.Wait()
	j, err = in.svc.Get(in.ctx, j.ID)
	if err != nil {
		in.t.Fatal(err)
	}
	if j.State != StateDone {
		in.t.Fatalf("run %s: %s %s; steps %+v", j.ID, j.State, j.Error, j.Steps)
	}
	return p, j
}

var order = []string{"dev-01", "dev-02", "dev-03"}

func TestRebuildRegroupGivesWhatAFreshInstallGives(t *testing.T) {
	for _, model := range []string{"", "groups"} {
		t.Run("model="+model, func(t *testing.T) {
			// The installation with history: formed before the rename, then renamed. Only in the groups model: the sticky rules that
			// make history are the groups model's, and in the legacy model the renamed corpus has two live services on one anchor that
			// the Syncer of dev-03 and the engine fight over in some installations, rebuild or not (it depends on the generated ids:
			// docs/DESIGN_REBUILD_DISCOVERY.md section 9). There the rebuild must keep everything as it is.
			history := model == "groups"
			a := newInstall(t, model, "lab", false, []string{"dev-03", "dev-01", "dev-02"})
			a.settle()
			if history {
				a.rename()
				a.settle()
			}
			a.settle()
			// User-made settings on every live service: an operator name on one, a tag, a service mask and a maintenance window on each.
			rows, err := a.pool.Query(a.ctx, `SELECT id::text FROM service WHERE retired_at IS NULL ORDER BY name, id`)
			if err != nil {
				t.Fatal(err)
			}
			var live []string
			for rows.Next() {
				var id string
				_ = rows.Scan(&id)
				live = append(live, id)
			}
			rows.Close()
			for i, id := range live {
				a.exec(`UPDATE service SET tags = ARRAY['keep-me'] WHERE id = $1::uuid`, id)
				a.exec(`INSERT INTO alarm_mask (scope_kind, service_id, alarm_name, reason, created_by) VALUES ('service', $1::uuid, 'ts_loss', 'test', 'tester')`, id)
				a.exec(`INSERT INTO maintenance_window (scope, starts_at, ends_at, created_by) VALUES (jsonb_build_object('serviceIds', jsonb_build_array($1::text)),
					now(), now() + interval '1 day', 'tester')`, id)
				// An operator name only in the groups model: in the legacy model this corpus after the rename has two live services on
				// one anchor, and an operator name on one of them makes the Syncer of dev-03 and the engine fight in some installations
				// (it depends on the generated service IDs; it happens without any rebuild: docs/DESIGN_REBUILD_DISCOVERY.md section 9).
				if i == 0 && model == "groups" {
					a.exec(`UPDATE service SET name = 'Operator name', name_source = 'operator' WHERE id = $1::uuid`, id)
				}
			}
			masks, windows := a.count(`SELECT count(*) FROM alarm_mask`), a.count(`SELECT count(*) FROM maintenance_window`)

			// The fresh installation of today's device data, with other ids and another discovery order.
			b := newInstall(t, model, "k3s", history, order)
			b.settle()
			b.settle()

			// Without regroup the regular round has nothing to do.
			p, err := a.svc.Plan(a.ctx, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if n := len(p.Services.Changed) + len(p.Services.Created) + len(p.Services.Retired); n != 0 || p.ConfirmWith != "rebuild" {
				t.Fatalf("the regular round would change %d services (%+v), confirm %q", n, p.Services, p.ConfirmWith)
			}

			// The dry run with regroup: says what changes and why, writes nothing.
			before := a.sideEffects()
			p, err = a.svc.Plan(a.ctx, Options{Regroup: true})
			if err != nil {
				t.Fatal(err)
			}
			if got := a.sideEffects(); got != before {
				t.Fatalf("the dry run wrote something:\nbefore %s\nafter  %s", before, got)
			}
			n := len(p.Services.Changed) + len(p.Services.Created) + len(p.Services.Retired)
			if model == "groups" {
				if n == 0 {
					t.Fatalf("the fresh grouping changes nothing: %+v", p.Services)
				}
				for _, c := range p.Services.Changed {
					if c.Cause != CauseHistory {
						t.Errorf("change of %s: cause %s, want history", c.Name, c.Cause)
					}
				}
				if p.ConfirmWith != fmt.Sprintf("rebuild and change %d services", n) {
					t.Errorf("confirm with %q", p.ConfirmWith)
				}
			}
			if testing.Verbose() {
				pb, _ := json.MarshalIndent(p, "", " ")
				t.Logf("plan:\n%s", pb)
			}
			if len(p.Kept) == 0 || len(p.History) == 0 || p.Digest == "" {
				t.Fatalf("plan without kept/history/digest: %+v", p)
			}

			// The run.
			_, j := a.rebuild(Options{Regroup: true})
			if j.Result == nil || j.Result.Remaining != 0 || !j.Result.Settled {
				t.Fatalf("result %+v", j.Result)
			}
			if !j.HasSnapshot {
				t.Fatal("no snapshot point")
			}
			for _, st := range j.Steps {
				want := StepDone
				if st.ID == StepDiscover {
					want = StepSkipped
				}
				if st.State != want {
					t.Errorf("step %s: %s (%s), want %s", st.ID, st.State, st.Detail, want)
				}
			}
			var snap Snapshot
			raw, err := a.svc.SnapshotOf(a.ctx, j.ID)
			if err != nil || json.Unmarshal(raw, &snap) != nil || len(snap.Services) != len(live) {
				t.Fatalf("snapshot: %v, %d services, want %d", err, len(snap.Services), len(live))
			}
			if got := a.list(); !equal(got, []string{"rebuild.start admin rebuild", "rebuild.finish admin rebuild"}) {
				t.Errorf("audit %v", got)
			}

			// The result is the fresh installation's, in the words of the devices; there an operator gives the service the same name.
			if model == "groups" {
				if a.count(`SELECT count(*) FROM service WHERE id = $1::uuid AND retired_at IS NULL`, live[0]) != 1 {
					t.Fatalf("the service with the operator name was retired")
				}
				// The service of b with exactly the members of the operator-named service of a.
				b.exec(`UPDATE service s SET name = 'Operator name', name_source = 'operator' WHERE s.retired_at IS NULL
					AND (SELECT array_agg(m.entity_id::text ORDER BY m.entity_id::text) FROM service_member m WHERE m.service_id = s.id) =
					    (SELECT array_agg(x ORDER BY x) FROM unnest($1::text[]) x)`, a.entitiesOf(live[0], b))
				if b.count(`SELECT count(*) FROM service WHERE name = 'Operator name'`) != 1 {
					t.Fatal("no service of the fresh installation has the members of the operator-named one")
				}
				if _, err := b.ps.Refresh(b.ctx, nil); err != nil {
					t.Fatal(err)
				}
			}
			if got, want := a.dump(false), b.dump(false); got != want {
				t.Fatalf("after the rebuild the installation differs from a fresh one:\n%s", lineDiff(want, got))
			}
			if testing.Verbose() {
				t.Logf("after:\n%s", a.dump(true))
			}
			// User-made settings: none lost; each names a live service.
			if got := a.count(`SELECT count(*) FROM alarm_mask`); got != masks {
				t.Errorf("%d masks, had %d", got, masks)
			}
			if got := a.count(`SELECT count(*) FROM maintenance_window`); got != windows {
				t.Errorf("%d windows, had %d", got, windows)
			}
			if got := a.count(`SELECT count(*) FROM alarm_mask m JOIN service s ON s.id = m.service_id WHERE s.retired_at IS NOT NULL`); got != 0 {
				t.Errorf("%d masks name a retired service", got)
			}
			if got := a.count(`SELECT count(*) FROM maintenance_window w, jsonb_array_elements_text(w.scope->'serviceIds') x JOIN service s ON s.id = x::uuid
				WHERE s.retired_at IS NOT NULL`); got != 0 {
				t.Errorf("%d windows name a retired service", got)
			}
			if got := a.count(`SELECT count(*) FROM service WHERE retired_at IS NULL AND NOT tags @> ARRAY['keep-me']`); got != 0 {
				t.Errorf("%d live services lost the tag", got)
			}
			if got := a.count(`SELECT count(*) FROM service WHERE id = $1::uuid AND name = 'Operator name' AND name_source = 'operator'`, live[0]); model == "groups" && got != 1 {
				t.Errorf("the operator name is lost")
			}
			// Kept service IDs: every service of before that is still live keeps its history.
			kept := a.count(`SELECT count(*) FROM service WHERE id = ANY($1::uuid[]) AND retired_at IS NULL`, live)
			if model == "" && kept != len(live) {
				t.Errorf("legacy: %d of %d services kept their ID", kept, len(live))
			}

			// Determinism: a second rebuild changes nothing, not even a path version.
			first := a.dump(true)
			p2, j2 := a.rebuild(Options{Regroup: true})
			if n := len(p2.Services.Changed) + len(p2.Services.Created) + len(p2.Services.Retired); n != 0 || len(p2.Paths.New) != 0 || p2.ConfirmWith != "rebuild" {
				t.Fatalf("a second rebuild would change %d services and %d paths: %+v", n, len(p2.Paths.New), p2.Services)
			}
			if r := j2.Result; r.ServicesCreated+r.ServicesUpdated+r.ServicesRetired+r.PathsNew+r.Remaining != 0 {
				t.Fatalf("the second rebuild wrote %+v", r)
			}
			if got := a.dump(true); got != first {
				t.Fatalf("a second rebuild changed the installation:\n%s", lineDiff(first, got))
			}
		})
	}
}

// entitiesOf maps the members of a service of this installation to the entity ids of another installation of the same corpus.
func (in *install) entitiesOf(serviceID string, other *install) []string {
	in.t.Helper()
	back := map[string]string{}
	for k, v := range in.l.Entity {
		back[v] = k
	}
	rows, err := in.pool.Query(in.ctx, `SELECT entity_id::text FROM service_member WHERE service_id = $1::uuid`, serviceID)
	if err != nil {
		in.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		out = append(out, other.l.Entity[back[id]])
	}
	return out
}

func (in *install) list() []string { return in.audit.list() }

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Two installations with other ids, other discovery orders and other histories give the same result after a rebuild, and a rebuild
// of the same data twice gives the same result.
func TestRebuildIsAFunctionOfTheDeviceData(t *testing.T) {
	var want string
	for i, c := range []struct {
		salt    string
		history bool
		order   []string
	}{
		{"one", true, []string{"dev-03", "dev-02", "dev-01"}},
		{"two", false, order},
		{"three", true, []string{"dev-02", "dev-01", "dev-03"}},
	} {
		in := newInstall(t, "groups", c.salt, !c.history, c.order)
		in.settle()
		if c.history {
			in.rename()
			in.settle()
		}
		in.rebuild(Options{Regroup: true})
		got := in.dump(false)
		in.rebuild(Options{Regroup: true})
		if again := in.dump(false); again != got {
			t.Fatalf("install %d: a second rebuild differs:\n%s", i, lineDiff(got, again))
		}
		if i == 0 {
			want = got
			continue
		}
		if got != want {
			t.Fatalf("install %d (salt %s) differs:\n%s", i, c.salt, lineDiff(want, got))
		}
	}
}

func TestRebuildGuards(t *testing.T) {
	a := newInstall(t, "groups", "", false, order)
	a.settle()
	a.rename()
	a.settle()
	admin := &auth.Principal{Username: "admin", Role: auth.RoleAdmin}
	o := Options{Regroup: true}
	p, err := a.svc.Plan(a.ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	var changed *PlanChangedError
	if _, err := a.svc.Start(a.ctx, admin, StartRequest{Options: o, Digest: "stale", Confirm: p.ConfirmWith}); !errors.As(err, &changed) {
		t.Fatalf("a stale digest: %v", err)
	}
	if _, err := a.svc.Start(a.ctx, admin, StartRequest{Options: Options{}, Digest: p.Digest, Confirm: "rebuild"}); !errors.As(err, &changed) {
		t.Fatalf("the digest of other options: %v", err)
	}
	var confirm *ConfirmError
	if _, err := a.svc.Start(a.ctx, admin, StartRequest{Options: o, Digest: p.Digest, Confirm: "rebuild"}); !errors.As(err, &confirm) || confirm.Want != p.ConfirmWith {
		t.Fatalf("a wrong confirmation: %v", err)
	}
	if n := a.count(`SELECT count(*) FROM rebuild_job`); n != 0 {
		t.Fatalf("%d runs recorded by refused requests", n)
	}

	// A run in progress in another process (fresh heartbeat): busy. Once its heartbeat is stale it is marked interrupted.
	a.exec(`INSERT INTO rebuild_job (requested_by, state, steps, heartbeat_at) VALUES ('other', 'running',
		'[{"id":"snapshot","state":"done"},{"id":"sync","state":"running"}]'::jsonb, now())`)
	p, err = a.svc.Plan(a.ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if p.Running == nil || p.Running.RequestedBy != "other" {
		t.Fatalf("running %+v", p.Running)
	}
	if _, err := a.svc.Start(a.ctx, admin, StartRequest{Options: o, Digest: p.Digest, Confirm: p.ConfirmWith}); !errors.Is(err, ErrBusy) {
		t.Fatalf("a second run: %v", err)
	}
	a.exec(`UPDATE rebuild_job SET heartbeat_at = now() - interval '10 minutes'`)
	list, err := a.svc.List(a.ctx, 10)
	if err != nil || len(list) != 1 || list[0].State != StateInterrupted || !strings.Contains(list[0].Error, "no heartbeat") {
		t.Fatalf("list %+v %v", list, err)
	}
	j, err := a.svc.Get(a.ctx, list[0].ID)
	if err != nil || j.Steps[1].State != StepFailed || j.Steps[0].State != StepDone {
		t.Fatalf("steps of the interrupted run %+v %v", j.Steps, err)
	}
	if _, err := a.svc.Get(a.ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrNoJob) {
		t.Fatalf("unknown run: %v", err)
	}
	// Now it may run.
	a.rebuild(o)
}

// The rediscovery reads every enabled device through Discover (and nothing else): a device busy with its own discovery is waited
// for, a device that cannot be read is reported and does not fail the run, a disabled device is not read.
func TestRebuildRediscover(t *testing.T) {
	a := newInstall(t, "groups", "", false, order)
	a.settle()
	a.exec(`UPDATE vdcm SET enabled = false WHERE id = $1::uuid`, a.l.VDCM["dev-02"])
	var mu sync.Mutex
	calls := map[string]int{}
	a.svc.Discover = func(ctx context.Context, id string) error {
		mu.Lock()
		calls[id]++
		n := calls[id]
		mu.Unlock()
		switch id {
		case a.l.VDCM["dev-01"]:
			if n == 1 {
				return discovery.ErrBusy // the periodic discovery is running: wait for it
			}
			return nil
		case a.l.VDCM["dev-03"]:
			return errors.New("read device info: the device cannot be reached")
		}
		return nil
	}
	p, err := a.svc.Plan(a.ctx, Options{Rediscover: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(calls) != 0 {
		t.Fatalf("the dry run read devices: %v", calls)
	}
	if len(p.Notes) == 0 || !strings.Contains(p.Notes[0], "read only when the rebuild runs") {
		t.Fatalf("notes %v", p.Notes)
	}
	_, j := a.rebuild(Options{Rediscover: true})
	if calls[a.l.VDCM["dev-01"]] != 2 || calls[a.l.VDCM["dev-03"]] != 1 || calls[a.l.VDCM["dev-02"]] != 0 {
		t.Fatalf("calls %v", calls)
	}
	if j.Result.Devices != 2 || j.Result.Discovered != 1 || j.Result.DiscoverFailed != 1 {
		t.Fatalf("result %+v", j.Result)
	}
	if st := j.Steps[1]; st.ID != StepDiscover || st.State != StepDone || !strings.Contains(st.Detail, "dev-03: read device info") {
		t.Fatalf("discover step %+v", st)
	}

	// Without a collector role in the process the step is skipped.
	a.svc.Discover = nil
	_, j = a.rebuild(Options{Rediscover: true})
	if st := j.Steps[1]; st.State != StepSkipped || !strings.Contains(st.Detail, "collector role") {
		t.Fatalf("discover step %+v", st)
	}
}

// A server that stops during a run leaves it interrupted (not running), with the running step failed; a new run can start.
func TestRebuildStopsWithTheServer(t *testing.T) {
	a := newInstall(t, "", "", false, order)
	a.settle()
	base, stop := context.WithCancel(context.Background())
	a.svc.Base = base
	started := make(chan struct{})
	a.svc.Discover = func(ctx context.Context, id string) error {
		select {
		case started <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return ctx.Err()
	}
	p, err := a.svc.Plan(a.ctx, Options{Rediscover: true})
	if err != nil {
		t.Fatal(err)
	}
	j, err := a.svc.Start(a.ctx, nil, StartRequest{Options: Options{Rediscover: true}, Digest: p.Digest, Confirm: p.ConfirmWith})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	stop()
	a.svc.Wait()
	j, err = a.svc.Get(a.ctx, j.ID)
	if err != nil || j.State != StateInterrupted || j.FinishedAt == nil {
		t.Fatalf("run %+v %v", j.JobSummary, err)
	}
	if st := j.Steps[1]; st.State != StepFailed {
		t.Fatalf("discover step %+v", st)
	}
	a.svc.Base, a.svc.Discover = context.Background(), nil
	a.rebuild(Options{})
}

type allow struct{ p *auth.Principal }

func (a allow) Require(_ auth.Role, next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next(w, r.WithContext(auth.WithPrincipal(r.Context(), a.p)))
	})
}

func TestRebuildHTTP(t *testing.T) {
	a := newInstall(t, "groups", "", false, order)
	a.settle()
	a.rename()
	a.settle()
	mux := http.NewServeMux()
	(&Handlers{Service: a.svc, Auth: allow{&auth.Principal{Username: "root", Role: auth.RoleAdmin}}}).Register(mux)
	do := func(method, target, body string) (*httptest.ResponseRecorder, map[string]any) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, target, strings.NewReader(body)))
		var m map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &m)
		return rec, m
	}
	rec, plan := do("POST", "/api/v1/admin/rebuild/plan", `{"rediscover":false,"regroup":true}`)
	if rec.Code != 200 || plan["digest"] == "" {
		t.Fatalf("plan %d %s", rec.Code, rec.Body)
	}
	if rec, _ := do("POST", "/api/v1/admin/rebuild/plan", `{"regroop":true}`); rec.Code != 400 {
		t.Fatalf("unknown field: %d", rec.Code)
	}
	if rec, m := do("POST", "/api/v1/admin/rebuild", fmt.Sprintf(`{"regroup":true,"digest":%q,"confirm":"yes"}`, plan["digest"])); rec.Code != 422 ||
		!strings.Contains(rec.Body.String(), "mismatch") {
		t.Fatalf("wrong confirm: %d %v", rec.Code, m)
	}
	if rec, _ := do("POST", "/api/v1/admin/rebuild", fmt.Sprintf(`{"regroup":true,"digest":"x","confirm":%q}`, plan["confirmWith"])); rec.Code != 409 ||
		!strings.Contains(rec.Body.String(), "plan_changed") {
		t.Fatalf("stale digest: %d %s", rec.Code, rec.Body)
	}
	rec, job := do("POST", "/api/v1/admin/rebuild", fmt.Sprintf(`{"regroup":true,"digest":%q,"confirm":%q}`, plan["digest"], plan["confirmWith"]))
	if rec.Code != 202 {
		t.Fatalf("start %d %s", rec.Code, rec.Body)
	}
	a.svc.Wait()
	id, _ := job["id"].(string)
	if rec, j := do("GET", "/api/v1/admin/rebuild/jobs/"+id, ""); rec.Code != 200 || j["state"] != StateDone || j["requestedBy"] != "root" {
		t.Fatalf("get %d %s", rec.Code, rec.Body)
	}
	if rec, l := do("GET", "/api/v1/admin/rebuild/jobs", ""); rec.Code != 200 || len(l["items"].([]any)) != 1 {
		t.Fatalf("list %d %s", rec.Code, rec.Body)
	}
	rec, _ = do("GET", "/api/v1/admin/rebuild/jobs/"+id+"/snapshot", "")
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Content-Disposition"), "attachment") || !strings.Contains(rec.Body.String(), `"services"`) {
		t.Fatalf("snapshot %d %v", rec.Code, rec.Header())
	}
	for _, target := range []string{"/api/v1/admin/rebuild/jobs/nope", "/api/v1/admin/rebuild/jobs/00000000-0000-0000-0000-000000000000",
		"/api/v1/admin/rebuild/jobs/00000000-0000-0000-0000-000000000000/snapshot"} {
		if rec, _ := do("GET", target, ""); rec.Code != 404 {
			t.Fatalf("%s: %d", target, rec.Code)
		}
	}
}
