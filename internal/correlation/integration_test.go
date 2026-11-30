//go:build integration

package correlation

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// These tests run the whole pipeline against PostgreSQL: discovery applies an
// inventory, the Syncer builds the single-device services, the Engine links
// and joins them. Every test creates its own vDCMs with random addresses and
// removes them again; the multicast groups are random as well, so that other
// data in the database does not matter.

type rig struct {
	t    *testing.T
	ctx  context.Context
	pool *pgxpool.Pool
	clk  *clock.Fake
	app  *discovery.Applier
	syn  *service.Syncer
	eng  *Engine
	tag  string
	ids  map[string]string // name -> vdcm id
}

func newRig(t *testing.T) *rig {
	t.Helper()
	dsn := os.Getenv("VDCM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	clk := clock.NewFake(time.Date(2026, 11, 6, 6, 0, 0, 0, time.UTC))
	r := &rig{t: t, ctx: ctx, pool: pool, clk: clk, tag: hex.EncodeToString(b), ids: map[string]string{},
		app: &discovery.Applier{Pool: pool, Clock: clk},
		syn: &service.Syncer{Pool: pool, Clock: clk},
		eng: &Engine{Pool: pool, Clock: clk}}
	t.Cleanup(r.cleanup)
	return r
}

func (r *rig) cleanup() {
	var ids []string
	for _, id := range r.ids {
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return
	}
	ctx := context.Background()
	for _, q := range []string{
		`DELETE FROM service WHERE id IN (SELECT m.service_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE e.vdcm_id::text = ANY($1))
		   OR anchor_key LIKE ANY(SELECT x||':%' FROM unnest($1::text[]) x) OR anchor_key LIKE ANY(SELECT 'xd:'||x||':%' FROM unnest($1::text[]) x)`,
		`DELETE FROM event WHERE vdcm_id::text = ANY($1)`,
		`DELETE FROM vdcm WHERE id::text = ANY($1)`,
	} {
		if _, err := r.pool.Exec(ctx, q, ids); err != nil {
			r.t.Logf("cleanup: %v", err)
		}
	}
	if _, err := r.pool.Exec(ctx, `DELETE FROM ha_group WHERE name LIKE $1`, "t"+r.tag+"%"); err != nil {
		r.t.Logf("cleanup: %v", err)
	}
}

// device registers a vDCM; addrs are its data interface addresses.
func (r *rig) device(name string, addrs ...string) string {
	r.t.Helper()
	var id string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, svc_metrics_state) VALUES ($1,$2,8443,'up','up') RETURNING id::text`,
		name+"-"+r.tag, fmt.Sprintf("10.%d.%d.%d", 200+len(r.ids), mustByte(r.tag[:2]), mustByte(r.tag[2:4]))).Scan(&id); err != nil {
		r.t.Fatal(err)
	}
	r.ids[name] = id
	r.dev(name, addrs...)
	return id
}

func mustByte(h string) int { b, _ := hex.DecodeString(h); return int(b[0]) }

var devInfo = map[string]*vdcm.DeviceInfo{}
var devMu sync.Mutex

func (r *rig) dev(name string, addrs ...string) {
	devMu.Lock()
	defer devMu.Unlock()
	devInfo[r.ids[name]] = &vdcm.DeviceInfo{Name: name, Interfaces: []vdcm.Interface{{Name: "Data1", Addrs: addrs, Kind: vdcm.InterfaceData}}}
}

func (r *rig) apply(name string, es []vdcm.Entity, ed []vdcm.Edge) {
	r.t.Helper()
	r.clk.Advance(time.Minute)
	devMu.Lock()
	dev := devInfo[r.ids[name]]
	devMu.Unlock()
	if _, err := r.app.Apply(r.ctx, r.ids[name], vdcm.Inventory{Entities: es, Edges: ed}, dev); err != nil {
		r.t.Fatal(err)
	}
	if _, err := r.syn.Sync(r.ctx, r.ids[name]); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) run() ApplyResult {
	r.t.Helper()
	r.clk.Advance(time.Minute)
	res, err := r.eng.RunOnce(r.ctx, true)
	if err != nil {
		r.t.Fatal(err)
	}
	return res
}

// pass is a pass-through service: source S -> input service I -> output service
// O -> output TS T.
func pass(name string, sid int, in, out []vdcm.Key) ([]vdcm.Entity, []vdcm.Edge) {
	src := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S", Name: "in " + name, Keys: in, Attrs: map[string]any{}}
	isvc := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I", Name: name, Attrs: map[string]any{"serviceId": sid, "sourceId": "S", "serviceSystemName": name}}
	osvc := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O", Name: name, Attrs: map[string]any{"sid": sid}}
	ots := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T", Name: "out " + name, Keys: out, Attrs: map[string]any{}}
	ed := []vdcm.Edge{
		{From: src.Ref(), To: isvc.Ref(), Kind: vdcm.EdgeContains},
		{From: ots.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeContains},
		{From: isvc.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeRoutes},
	}
	return []vdcm.Entity{src, isvc, osvc, ots}, ed
}

func uk(dir vdcm.Direction, group, sender string) []vdcm.Key {
	k := vdcm.Key{Type: vdcm.KeyUDP, Value: "udp:" + group + ":50000", Direction: dir}
	if sender != "" {
		k.Attrs = map[string]string{"sender": sender}
	}
	return []vdcm.Key{k}
}

func (r *rig) group(n int) string {
	return fmt.Sprintf("233.%d.%d.%d", mustByte(r.tag[:2]), mustByte(r.tag[2:4]), n)
}

func (r *rig) count(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, q, args...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return n
}

// activeServices lists the active services that have a member on the vDCM.
func (r *rig) activeServices(name string) (ids []string) {
	rows, err := r.pool.Query(r.ctx, `SELECT DISTINCT s.id::text FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id::text=$1 ORDER BY 1`, r.ids[name])
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		_ = rows.Scan(&id)
		ids = append(ids, id)
	}
	return ids
}

func (r *rig) serviceVDCMs(id string) (n int) {
	return r.count(`SELECT count(DISTINCT e.vdcm_id) FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE m.service_id::text=$1`, id)
}

func (r *rig) linksOf(name string) int {
	return r.count(`SELECT count(*) FROM link l JOIN entity e ON e.id=l.to_entity OR e.id=l.from_entity WHERE e.vdcm_id::text=$1`, r.ids[name])
}

func TestEngineJoinsAChainAndIsIdempotent(t *testing.T) {
	r := newRig(t)
	g, x, p := r.device("g", "172.16.1.1"), r.device("x", "172.16.2.1"), r.device("p", "172.16.3.1")
	_, _, _ = g, x, p
	grp := r.group(1)
	es, ed := pass("news", 1, nil, uk(vdcm.DirOut, grp, "172.16.1.1"))
	r.apply("g", es, ed)
	es, ed = pass("news hd", 1, uk(vdcm.DirIn, grp, ""), []vdcm.Key{{Type: vdcm.KeySRT, Value: "srt:172.16.3.1:7001", Direction: vdcm.DirOut, Attrs: map[string]string{"mode": "caller"}}})
	r.apply("x", es, ed)
	es, ed = pass("news packaged", 1, []vdcm.Key{{Type: vdcm.KeySRT, Value: "srt:172.16.3.1:7001", Direction: vdcm.DirIn, Attrs: map[string]string{"mode": "listener"}}}, nil)
	r.apply("p", es, ed)

	// Three device services before the engine runs.
	for _, d := range []string{"g", "x", "p"} {
		if n := len(r.activeServices(d)); n != 1 {
			t.Fatalf("%s: %d services before correlation", d, n)
		}
	}
	res := r.run()
	if res.LinksCreated != 2 || res.ServicesRetired != 2 {
		t.Fatalf("first run: %+v", res)
	}
	// One service on three vDCMs; the older device service survived and the
	// others point to it.
	sg := r.activeServices("g")
	if len(sg) != 1 || r.serviceVDCMs(sg[0]) != 3 {
		t.Fatalf("services of g: %v on %d vDCMs", sg, r.serviceVDCMs(sg[0]))
	}
	if x, p := r.activeServices("x"), r.activeServices("p"); len(x) != 1 || x[0] != sg[0] || len(p) != 1 || p[0] != sg[0] {
		t.Fatalf("x %v p %v g %v", x, p, sg)
	}
	var name string
	_ = r.pool.QueryRow(r.ctx, `SELECT name FROM service WHERE id::text=$1`, sg[0]).Scan(&name)
	if name != "news packaged" {
		t.Errorf("the service is named after the last stage's output, got %q", name)
	}
	if n := r.count(`SELECT count(*) FROM service WHERE forwarded_to::text=$1 AND retired_at IS NOT NULL`, sg[0]); n != 2 {
		t.Errorf("%d retired services forward to the survivor", n)
	}
	if n := r.count(`SELECT count(*) FROM event WHERE kind='correlation_change' AND service_id::text=$1`, sg[0]); n < 2 {
		t.Errorf("merge events on the survivor: %d", n)
	}
	if n := r.count(`SELECT count(*) FROM event WHERE kind='correlation_change' AND payload->>'change'='link_added' AND vdcm_id::text = ANY($1)`, []string{r.ids["x"], r.ids["p"]}); n != 2 {
		t.Errorf("link_added events: %d", n)
	}

	// Unchanged input writes nothing, forced or not.
	if res := r.run(); res.Changed() || res.Events != 0 {
		t.Fatalf("second run wrote: %+v", res)
	}
	if res, err := r.eng.RunOnce(r.ctx, false); err != nil || res.Changed() {
		t.Fatalf("non-forced run: %+v %v", res, err)
	}

	// The Syncer of each vDCM keeps the joined service as it is.
	for _, d := range []string{"g", "x", "p"} {
		sr, err := r.syn.Sync(r.ctx, r.ids[d])
		if err != nil {
			t.Fatal(err)
		}
		if sr.Changed() {
			t.Errorf("Sync(%s) after correlation changed the services: %+v", d, sr)
		}
	}
	if res := r.run(); res.Changed() {
		t.Fatalf("run after the syncers: %+v", res)
	}
	// Rediscovery of an unchanged inventory leaves everything alone.
	es, ed = pass("news hd", 1, uk(vdcm.DirIn, grp, ""), []vdcm.Key{{Type: vdcm.KeySRT, Value: "srt:172.16.3.1:7001", Direction: vdcm.DirOut, Attrs: map[string]string{"mode": "caller"}}})
	r.apply("x", es, ed)
	if res := r.run(); res.Changed() {
		t.Fatalf("run after rediscovery: %+v", res)
	}
	if n := len(r.activeServices("x")); n != 1 {
		t.Errorf("x has %d services", n)
	}
}

func TestDownstreamAddedLaterKeepsTheServiceID(t *testing.T) { // COR-19 and the split of a link
	r := newRig(t)
	r.device("g", "172.16.1.1")
	grp := r.group(2)
	es, ed := pass("news", 1, nil, uk(vdcm.DirOut, grp, "172.16.1.1"))
	r.apply("g", es, ed)
	r.run()
	before := r.activeServices("g")
	if len(before) != 1 {
		t.Fatalf("%v", before)
	}

	r.device("x", "172.16.2.1")
	es, ed = pass("news hd", 1, uk(vdcm.DirIn, grp, ""), nil)
	r.apply("x", es, ed)
	if res := r.run(); res.LinksCreated != 1 || res.ServicesRetired != 1 {
		t.Fatalf("%+v", res)
	}
	after := r.activeServices("g")
	if len(after) != 1 || after[0] != before[0] || r.serviceVDCMs(after[0]) != 2 {
		t.Fatalf("service of g before %v after %v on %d vDCMs: the ID must be kept", before, after, r.serviceVDCMs(after[0]))
	}

	// The downstream input moves to another group: the link goes, the service splits.
	es, ed = pass("news hd", 1, uk(vdcm.DirIn, r.group(99), ""), nil)
	r.apply("x", es, ed)
	res := r.run()
	if res.LinksRemoved != 1 || res.ServicesCreated != 1 {
		t.Fatalf("split: %+v", res)
	}
	g2, x2 := r.activeServices("g"), r.activeServices("x")
	if len(g2) != 1 || g2[0] != before[0] || len(x2) != 1 || x2[0] == before[0] {
		t.Fatalf("g %v x %v: the part holding the anchor keeps the ID", g2, x2)
	}
	if n := r.count(`SELECT count(*) FROM event WHERE kind='correlation_change' AND payload->>'change'='split' AND service_id::text = ANY($1)`, []string{g2[0], x2[0]}); n != 2 {
		t.Errorf("split events on both services: %d", n)
	}
	if res := r.run(); res.Changed() {
		t.Fatalf("settled state wrote %+v", res)
	}
}

// fakeAuth lets every request through and records the audit trail.
type fakeAuth struct {
	mu            sync.Mutex
	audit         []string
	before, after []any
}

func (f *fakeAuth) Require(min auth.Role, next http.HandlerFunc) http.Handler { return next }
func (f *fakeAuth) Audit(_ context.Context, _ *auth.Principal, action, target string, before, after any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audit = append(f.audit, action+" "+target)
	f.before, f.after = append(f.before, before), append(f.after, after)
}

func (r *rig) api() (*http.ServeMux, *fakeAuth) {
	fa := &fakeAuth{}
	mux := http.NewServeMux()
	(&Handlers{Pool: r.pool, Auth: fa, Clock: r.clk, Engine: r.eng}).Register(mux)
	return mux, fa
}

func call(t *testing.T, mux *http.ServeMux, method, path string, body any, hdr ...string) (int, map[string]any, http.Header) {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	for i := 0; i+1 < len(hdr); i += 2 {
		req.Header.Set(hdr[i], hdr[i+1])
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out, rec.Header()
}

func items(m map[string]any) []map[string]any {
	var out []map[string]any
	for _, v := range m["items"].([]any) {
		out = append(out, v.(map[string]any))
	}
	return out
}

func TestAmbiguousLinkReviewConfirmRejectReset(t *testing.T) { // COR-16, COR-17
	r := newRig(t)
	r.device("a", "172.16.1.1")
	r.device("b", "172.16.1.2")
	r.device("x", "172.16.2.1")
	grp := r.group(3)
	es, ed := pass("news", 1, nil, uk(vdcm.DirOut, grp, "172.16.1.1"))
	r.apply("a", es, ed)
	es, ed = pass("news", 1, nil, uk(vdcm.DirOut, grp, "172.16.1.2"))
	r.apply("b", es, ed)
	es, ed = pass("news hd", 1, uk(vdcm.DirIn, grp, ""), nil) // no sender named
	r.apply("x", es, ed)
	if res := r.run(); res.LinksCreated != 2 {
		t.Fatalf("%+v", res)
	}
	mux, fa := r.api()

	// Two ambiguous links; the review queue has one item with two candidates.
	code, body, _ := call(t, mux, "GET", "/api/v1/correlation/links?status=ambiguous&vdcmId="+r.ids["x"], nil)
	if code != 200 || len(items(body)) != 2 || body["total"].(float64) != 2 {
		t.Fatalf("%d %v", code, body)
	}
	code, body, _ = call(t, mux, "GET", "/api/v1/correlation/review", nil)
	var mine []map[string]any
	for _, it := range items(body) {
		if it["input"].(map[string]any)["vdcmId"] == r.ids["x"] {
			mine = append(mine, it)
		}
	}
	if code != 200 || len(mine) != 1 || len(mine[0]["candidates"].([]any)) != 2 || mine[0]["kind"] != "ambiguous" {
		t.Fatalf("review: %d %v", code, body)
	}
	if !strings.Contains(mine[0]["explanation"].(string), "names no sender") {
		t.Errorf("explanation: %v", mine[0]["explanation"])
	}
	// The provisional (best) candidate leads the service.
	if n := len(r.activeServices("x")); n != 1 {
		t.Fatalf("x has %d services", n)
	}

	// Confirm the link from b: it is pinned, the other candidate disappears.
	var linkB string
	for _, l := range items(mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["b"])) {
		linkB = l["id"].(string)
	}
	code, body, _ = call(t, mux, "POST", "/api/v1/correlation/links/"+linkB+"/confirm", nil)
	if code != 200 || body["status"] != "pinned" || body["decidedBy"] != "system" {
		t.Fatalf("confirm: %d %v", code, body)
	}
	r.run()
	got := items(mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["x"]))
	if len(got) != 1 || got[0]["status"] != "pinned" || got[0]["from"].(map[string]any)["vdcmId"] != r.ids["b"] {
		t.Fatalf("after confirm: %v", got)
	}
	// The decision survives a re-run and a rediscovery.
	es, ed = pass("news hd", 1, uk(vdcm.DirIn, grp, ""), nil)
	r.apply("x", es, ed)
	r.run()
	got = items(mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["x"]))
	if len(got) != 1 || got[0]["status"] != "pinned" {
		t.Fatalf("after rediscovery: %v", got)
	}
	if res := r.run(); res.Changed() {
		t.Fatalf("pinned state is not stable: %+v", res)
	}

	// Reject the pinned link: it stays as a rejected row, a's candidate comes back as the single one.
	code, body, _ = call(t, mux, "POST", "/api/v1/correlation/links/"+linkB+"/reject", nil)
	if code != 200 || body["status"] != "rejected" {
		t.Fatalf("reject: %d %v", code, body)
	}
	r.run()
	got = items(mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["x"]))
	statuses := map[string]string{}
	for _, l := range got {
		statuses[l["from"].(map[string]any)["vdcmName"].(string)] = l["status"].(string)
	}
	if statuses["b-"+r.tag] != "rejected" || statuses["a-"+r.tag] != "auto" || len(got) != 2 {
		t.Fatalf("after reject: %v", statuses)
	}
	if res := r.run(); res.Changed() {
		t.Fatalf("rejected state is not stable: %+v", res)
	}

	// Reset removes the decision: the pair is ambiguous again.
	code, _, _ = call(t, mux, "POST", "/api/v1/correlation/links/"+linkB+"/reset", nil)
	if code != 200 {
		t.Fatalf("reset: %d", code)
	}
	if code, _, _ = call(t, mux, "POST", "/api/v1/correlation/links/"+linkB+"/reset", nil); code != 404 {
		t.Errorf("second reset: %d", code)
	}
	r.run()
	got = items(mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["x"]+"&status=ambiguous"))
	if len(got) != 2 {
		t.Fatalf("after reset: %v", got)
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/correlation/links/00000000-0000-0000-0000-000000000000/confirm", nil); code != 404 {
		t.Errorf("unknown link: %d", code)
	}
	fa.mu.Lock()
	defer fa.mu.Unlock()
	var verbs []string
	for _, a := range fa.audit {
		verbs = append(verbs, strings.Fields(a)[0])
	}
	if strings.Join(verbs, ",") != "correlation.link.confirm,correlation.link.reject,correlation.link.reset" {
		t.Errorf("audit trail: %v", fa.audit)
	}
}

func mustGet(t *testing.T, mux *http.ServeMux, path string) map[string]any {
	t.Helper()
	code, body, _ := call(t, mux, "GET", path, nil)
	if code != 200 {
		t.Fatalf("GET %s: %d %v", path, code, body)
	}
	return body
}

func TestLinkFilters(t *testing.T) {
	r := newRig(t)
	r.device("a", "172.16.1.1")
	r.device("b", "172.16.1.2")
	r.device("x", "172.16.2.1")
	grp := r.group(4)
	es, ed := pass("news", 1, nil, uk(vdcm.DirOut, grp, "172.16.1.1"))
	r.apply("a", es, ed)
	es, ed = pass("other", 1, nil, uk(vdcm.DirOut, r.group(5), "172.16.1.2"))
	r.apply("b", es, ed)
	es, ed = pass("hd", 1, uk(vdcm.DirIn, grp, "172.16.1.1"), nil)
	r.apply("x", es, ed)
	r.run()
	mux, _ := r.api()
	if n := len(items(mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["a"]))); n != 1 {
		t.Errorf("by vDCM: %d", n)
	}
	if n := len(items(mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["b"]))); n != 0 {
		t.Errorf("unlinked vDCM: %d", n)
	}
	if n := len(items(mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["x"]+"&minConfidence=0.9"))); n != 1 {
		t.Errorf("min confidence: %d", n)
	}
	if n := len(items(mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["x"]+"&maxConfidence=0.5"))); n != 0 {
		t.Errorf("max confidence: %d", n)
	}
	if n := len(items(mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["x"]+"&status=ambiguous&status=rejected"))); n != 0 {
		t.Errorf("status: %d", n)
	}
	for _, bad := range []string{"status=maybe", "minConfidence=2", "maxConfidence=x"} {
		if code, _, _ := call(t, mux, "GET", "/api/v1/correlation/links?"+bad, nil); code != 400 {
			t.Errorf("%s: %d", bad, code)
		}
	}
	body := mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["x"])
	l := items(body)[0]
	ev := l["explanation"].(map[string]any)
	if l["rule"] != "udp" || ev["resolution"] != "single" || l["confidence"].(float64) < 0.9 || ev["sender"].(map[string]any)["state"] != "output" {
		t.Errorf("link body: %v", l)
	}
}

func TestHealthOfAServiceAcrossDevices(t *testing.T) {
	r := newRig(t)
	r.device("g", "172.16.1.1")
	r.device("x", "172.16.2.1")
	grp := r.group(6)
	es, ed := pass("news", 1, nil, uk(vdcm.DirOut, grp, "172.16.1.1"))
	r.apply("g", es, ed)
	es, ed = pass("news hd", 1, uk(vdcm.DirIn, grp, ""), nil)
	r.apply("x", es, ed)
	r.run()
	sid := r.activeServices("x")[0]
	up := &service.HealthUpdater{Pool: r.pool, Clock: r.clk}
	health := func() (h string) {
		r.clk.Advance(10 * time.Second)
		if _, err := up.Refresh(r.ctx); err != nil {
			t.Fatal(err)
		}
		_ = r.pool.QueryRow(r.ctx, `SELECT health FROM service WHERE id::text=$1`, sid).Scan(&h)
		return
	}
	setState := func(name, rest, svc string) {
		if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET rest_state=$2, svc_metrics_state=$3 WHERE id::text=$1`, r.ids[name], rest, svc); err != nil {
			t.Fatal(err)
		}
	}
	alarm := func(vdcmName, kind, native, cat, sev string) {
		if _, err := r.pool.Exec(r.ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
			SELECT $1::uuid,'vdcm',$2,'x',$5,$4,e.id,now(),'open' FROM entity e WHERE e.vdcm_id=$1::uuid AND e.native_id=$6 AND e.kind=$3`,
			r.ids[vdcmName], "k"+vdcmName+native+r.tag, kind, cat, sev, native); err != nil {
			t.Fatal(err)
		}
	}
	if h := health(); h != "OK" {
		t.Fatalf("both vDCMs up, no alarms: %s", h)
	}
	// An alarm on a member that lies on the upstream vDCM puts the service in ALARM.
	alarm("g", "source", "S", "etr290_p1", "major")
	if h := health(); h != "ALARM" {
		t.Fatalf("alarm on the upstream member: %s", h)
	}
	if _, err := r.pool.Exec(r.ctx, `UPDATE alarm SET state='cleared' WHERE vdcm_id::text=$1`, r.ids["g"]); err != nil {
		t.Fatal(err)
	}
	if h := health(); h != "OK" {
		t.Fatalf("cleared: %s", h)
	}
	// A warning on the downstream member only warns.
	alarm("x", "output_service", "O", "etr290_p2", "minor")
	if h := health(); h != "WARNING" {
		t.Fatalf("minor alarm downstream: %s", h)
	}
	// Reachability applies per member vDCM: one unreachable vDCM makes the
	// service UNKNOWN, a partial outage (REST down, metrics up) does not.
	setState("g", "down", "up")
	if h := health(); h != "WARNING" {
		t.Fatalf("partial outage upstream: %s", h)
	}
	setState("g", "down", "down")
	if h := health(); h != "UNKNOWN" {
		t.Fatalf("upstream vDCM unreachable: %s", h)
	}
	setState("g", "up", "up")
	setState("x", "down", "down")
	if h := health(); h != "UNKNOWN" {
		t.Fatalf("downstream vDCM unreachable: %s", h)
	}
}

func TestHAGroupsAPI(t *testing.T) {
	r := newRig(t)
	for _, n := range []string{"m1", "m2", "b1", "b2"} {
		r.device(n, "172.16.9.1")
	}
	mux, fa := r.api()
	name := "t" + r.tag + "-pool"
	code, body, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": name, "type": "pool", "members": []map[string]any{
		{"vdcmId": r.ids["m1"], "role": "member"}, {"vdcmId": r.ids["m2"], "role": "member"},
		{"vdcmId": r.ids["b1"], "role": "spare"}, {"vdcmId": r.ids["b2"], "role": "spare"}}})
	// Standby nodes whose activation is not known yet count as spares.
	if code != 201 || body["type"] != "pool" || body["spares"].(float64) != 2 {
		t.Fatalf("create: %d %v", code, body)
	}
	gid := body["id"].(string)
	// m1, m2 active; b1, b2 standing by.
	for _, n := range []string{"m1", "m2"} {
		_, _ = r.pool.Exec(r.ctx, `UPDATE vdcm SET node_active=true WHERE id::text=$1`, r.ids[n])
	}
	for _, n := range []string{"b1", "b2"} {
		_, _ = r.pool.Exec(r.ctx, `UPDATE vdcm SET node_active=false WHERE id::text=$1`, r.ids[n])
	}
	spares := func() (float64, float64) {
		b := mustGet(t, mux, "/api/v1/ha-groups/"+gid)
		return b["spares"].(float64), b["spareTotal"].(float64)
	}
	if s, tot := spares(); s != 2 || tot != 2 {
		t.Fatalf("spares %v/%v", s, tot)
	}
	// b1 takes over (active); b2 becomes unreachable.
	_, _ = r.pool.Exec(r.ctx, `UPDATE vdcm SET node_active=true WHERE id::text=$1`, r.ids["b1"])
	if s, _ := spares(); s != 1 {
		t.Fatalf("after take-over: %v", s)
	}
	_, _ = r.pool.Exec(r.ctx, `UPDATE vdcm SET rest_state='down', svc_metrics_state='down' WHERE id::text=$1`, r.ids["b2"])
	b := mustGet(t, mux, "/api/v1/ha-groups/"+gid)
	if b["spares"].(float64) != 0 || b["warning"] != "pool has no backup available" || len(b["activeLegs"].([]any)) != 1 {
		t.Fatalf("no spare left: %v", b)
	}
	if n := len(items(mustGet(t, mux, "/api/v1/ha-groups"))); n < 1 {
		t.Errorf("list: %d", n)
	}

	// A vDCM is in one group only; bad requests are refused.
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": "t" + r.tag + "-x", "type": "pair", "members": []map[string]any{{"vdcmId": r.ids["m1"], "role": "main"}}}); code != 409 {
		t.Errorf("vDCM in two groups: %d", code)
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": name, "type": "pool"}); code != 409 {
		t.Errorf("duplicate name: %d", code)
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": "t" + r.tag + "-y", "type": "pair", "members": []map[string]any{
		{"vdcmId": r.ids["m1"], "role": "main"}, {"vdcmId": r.ids["m2"], "role": "main"}}}); code != 422 {
		t.Errorf("pair with two mains: %d", code)
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": "t" + r.tag + "-z", "type": "pair", "members": []map[string]any{
		{"vdcmId": "00000000-0000-0000-0000-000000000000", "role": "main"}}}); code != 422 {
		t.Errorf("unknown vDCM: %d", code)
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": "", "type": "pair"}); code != 422 {
		t.Errorf("empty name: %d", code)
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": "q", "type": "pair", "bogus": 1}); code != 400 {
		t.Errorf("unknown field: %d", code)
	}

	// Update: drop a member and rename.
	code, body, _ = call(t, mux, "PATCH", "/api/v1/ha-groups/"+gid, map[string]any{"name": name + "2", "members": []map[string]any{
		{"vdcmId": r.ids["m1"], "role": "member"}, {"vdcmId": r.ids["b1"], "role": "spare"}}})
	if code != 200 || body["name"] != name+"2" || len(body["members"].([]any)) != 2 {
		t.Fatalf("patch: %d %v", code, body)
	}
	if n := r.count(`SELECT count(*) FROM vdcm WHERE id::text=$1 AND ha_group_id IS NULL AND ha_role='standalone'`, r.ids["m2"]); n != 1 {
		t.Errorf("a removed member becomes stand-alone")
	}
	if code, _, _ := call(t, mux, "PATCH", "/api/v1/ha-groups/00000000-0000-0000-0000-000000000000", map[string]any{"name": "n"}); code != 404 {
		t.Errorf("patch unknown: %d", code)
	}
	if code, _, _ := call(t, mux, "DELETE", "/api/v1/ha-groups/"+gid, nil); code != 204 {
		t.Errorf("delete: %d", code)
	}
	if code, _, _ := call(t, mux, "DELETE", "/api/v1/ha-groups/"+gid, nil); code != 404 {
		t.Errorf("delete twice: %d", code)
	}
	if n := r.count(`SELECT count(*) FROM vdcm WHERE id::text=$1 AND ha_group_id IS NULL AND ha_role='standalone'`, r.ids["m1"]); n != 1 {
		t.Errorf("members become stand-alone after delete")
	}
	fa.mu.Lock()
	defer fa.mu.Unlock()
	if len(fa.audit) != 3 { // create, update, delete
		t.Errorf("audit trail: %v", fa.audit)
	}
}

// The operating mode of a pair: default active_standby, set on create and on update, refused for a pool and for an
// unknown value, audited with before and after, and a pool that was never active/active reads active_standby.
func TestHAGroupMode(t *testing.T) {
	r := newRig(t)
	for _, n := range []string{"m1", "b1", "p1", "p2"} {
		r.device(n, "172.16.8.1")
	}
	mux, fa := r.api()
	pair := func(extra map[string]any) (int, map[string]any) {
		body := map[string]any{"name": "t" + r.tag + "-pair", "type": "pair", "members": []map[string]any{
			{"vdcmId": r.ids["m1"], "role": "main"}, {"vdcmId": r.ids["b1"], "role": "backup"}}}
		for k, v := range extra {
			body[k] = v
		}
		code, out, _ := call(t, mux, "POST", "/api/v1/ha-groups", body)
		return code, out
	}
	// Refused before anything is stored.
	if code, _ := pair(map[string]any{"mode": "both"}); code != 422 {
		t.Errorf("unknown mode: %d", code)
	}
	if code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": "t" + r.tag + "-pool", "type": "pool", "mode": "active_active"}); code != 422 {
		t.Errorf("a pool cannot be active_active: %d", code)
	}
	// Default.
	code, body := pair(nil)
	if code != 201 || body["mode"] != "active_standby" {
		t.Fatalf("default: %d %v", code, body)
	}
	gid := body["id"].(string)
	if code, _, _ := call(t, mux, "PATCH", "/api/v1/ha-groups/"+gid, map[string]any{"mode": ""}); code != 422 {
		t.Errorf("an empty mode: %d", code)
	}
	// Set and read back.
	code, body, _ = call(t, mux, "PATCH", "/api/v1/ha-groups/"+gid, map[string]any{"mode": "active_active"})
	if code != 200 || body["mode"] != "active_active" || len(body["members"].([]any)) != 2 {
		t.Fatalf("patch: %d %v", code, body)
	}
	if b := mustGet(t, mux, "/api/v1/ha-groups/"+gid); b["mode"] != "active_active" {
		t.Errorf("get: %v", b)
	}
	listed := false
	for _, g := range items(mustGet(t, mux, "/api/v1/ha-groups")) {
		if g["id"] == gid {
			listed = g["mode"] == "active_active"
		}
	}
	if !listed {
		t.Error("the list does not show the mode")
	}
	// Another change keeps the mode; moving the pair to a pool resets it; a pool cannot be set back.
	if code, body, _ = call(t, mux, "PATCH", "/api/v1/ha-groups/"+gid, map[string]any{"name": "t" + r.tag + "-pair2"}); code != 200 || body["mode"] != "active_active" {
		t.Errorf("rename: %d %v", code, body)
	}
	if code, body, _ = call(t, mux, "PATCH", "/api/v1/ha-groups/"+gid, map[string]any{"type": "pool", "mode": "active_active"}); code != 422 {
		t.Errorf("pool with active_active: %d %v", code, body)
	}
	if code, body, _ = call(t, mux, "PATCH", "/api/v1/ha-groups/"+gid, map[string]any{"type": "pool"}); code != 200 || body["mode"] != "active_standby" || body["modeHint"] != nil {
		t.Errorf("pair to pool: %d %v", code, body)
	}
	// The database refuses a pool that is active_active even if the API did not.
	if _, err := r.pool.Exec(r.ctx, `UPDATE ha_group SET mode='active_active' WHERE id::text=$1`, gid); err == nil {
		t.Error("the CHECK constraint accepts an active_active pool")
	}
	// A create with the mode set, and the hint on an active_standby pair whose devices are both active.
	if code, _, _ := call(t, mux, "DELETE", "/api/v1/ha-groups/"+gid, nil); code != 204 {
		t.Fatalf("delete: %d", code)
	}
	code, body = pair(map[string]any{"mode": "active_active"})
	if code != 201 || body["mode"] != "active_active" {
		t.Fatalf("create active_active: %d %v", code, body)
	}
	gid = body["id"].(string)
	_, _ = r.pool.Exec(r.ctx, `UPDATE vdcm SET node_active=true WHERE id::text = ANY($1)`, []string{r.ids["m1"], r.ids["b1"]})
	if b := mustGet(t, mux, "/api/v1/ha-groups/"+gid); b["modeHint"] != nil || len(b["activeLegs"].([]any)) != 0 {
		t.Errorf("an active_active pair needs no hint: %v", b)
	}
	call(t, mux, "PATCH", "/api/v1/ha-groups/"+gid, map[string]any{"mode": "active_standby"})
	b := mustGet(t, mux, "/api/v1/ha-groups/"+gid)
	if b["modeHint"] != "active_active" || b["modeHintReason"] == "" || b["mode"] != "active_standby" {
		t.Errorf("hint for two active devices: %v", b)
	}
	// Audit: the mode is in the create record and in the before and after of every update.
	fa.mu.Lock()
	defer fa.mu.Unlock()
	sawCreate, sawFlip := false, false
	for i, a := range fa.audit {
		after, _ := fa.after[i].(map[string]any)
		switch {
		case strings.HasPrefix(a, "ha_group.create") && after["mode"] == "active_active":
			sawCreate = true
		case strings.HasPrefix(a, "ha_group.update"):
			before, _ := fa.before[i].(HAGroupState)
			now, _ := fa.after[i].(HAGroupState)
			if before.Mode == "active_standby" && now.Mode == "active_active" {
				sawFlip = true
			}
		}
	}
	if !sawCreate || !sawFlip {
		t.Errorf("the mode is not audited (create %v, change %v): %v", sawCreate, sawFlip, fa.audit)
	}
}

func TestHASuggestionsAndTwinning(t *testing.T) {
	r := newRig(t)
	r.device("a", "172.16.1.1")
	r.device("b", "172.16.1.2")
	r.device("x", "172.16.2.1")
	// a and b send the same 8 groups.
	for _, d := range []string{"a", "b"} {
		var es []vdcm.Entity
		var ed []vdcm.Edge
		for i := 0; i < 8; i++ {
			e, g := pass(fmt.Sprintf("svc%d", i), i+1, uk(vdcm.DirIn, fmt.Sprintf("239.%d.%d.%d", mustByte(r.tag[:2]), mustByte(r.tag[2:4]), i), ""), uk(vdcm.DirOut, r.group(10+i), map[string]string{"a": "172.16.1.1", "b": "172.16.1.2"}[d]))
			for k := range e {
				e[k].NativeID = fmt.Sprintf("%s%d", e[k].NativeID, i)
				if e[k].Kind == vdcm.KindInputService {
					e[k].Attrs["sourceId"] = fmt.Sprintf("S%d", i)
				}
			}
			for k := range g {
				g[k].From.NativeID += fmt.Sprint(i)
				g[k].To.NativeID += fmt.Sprint(i)
			}
			es, ed = append(es, e...), append(ed, g...)
		}
		r.apply(d, es, ed)
	}
	es, ed := pass("hd", 1, uk(vdcm.DirIn, r.group(10), ""), nil) // fed by both
	r.apply("x", es, ed)
	r.run()
	mux, _ := r.api()

	// Two devices that only send the same outputs are no suggestion (two setups fed by the same sources do that).
	for _, s := range items(mustGet(t, mux, "/api/v1/ha-groups/suggestions")) {
		if strings.Contains(fmt.Sprint(s["members"]), r.ids["a"]) && strings.Contains(fmt.Sprint(s["members"]), r.ids["b"]) {
			t.Fatalf("suggested from shared outputs alone: %v", s)
		}
	}
	// What the devices themselves report is the reason; the shared outputs are the evidence next to it.
	r.reports("a", "Main", r.host("b"))
	r.reports("b", "Backup", r.host("a"))

	body := mustGet(t, mux, "/api/v1/ha-groups/suggestions")
	var sug map[string]any
	for _, s := range items(body) {
		ms := s["members"].([]any)
		ids := map[string]bool{}
		for _, m := range ms {
			ids[m.(map[string]any)["vdcmId"].(string)] = true
		}
		if len(ms) == 2 && ids[r.ids["a"]] && ids[r.ids["b"]] {
			sug = s
		}
	}
	if sug == nil || sug["sharedOutputs"].(float64) != 8 || sug["ofOutputs"].(float64) != 8 || sug["type"] != "pair" || fmt.Sprint(sug["reasons"]) != "[backup_role shared_outputs]" {
		t.Fatalf("suggestion: %v", body)
	}
	// The ambiguous input of x gets that suggestion in the review queue.
	rev := mustGet(t, mux, "/api/v1/correlation/review")
	found := false
	for _, it := range items(rev) {
		if it["input"].(map[string]any)["vdcmId"] == r.ids["x"] {
			found = true
			if it["suggestion"] == nil || it["suggestion"].(map[string]any)["id"] != sug["id"] {
				t.Errorf("review suggestion: %v", it["suggestion"])
			}
		}
	}
	if !found {
		t.Fatalf("no review item for x: %v", rev)
	}
	// Accept: declare the pair. Both candidates become legs and the pair's services are one.
	code, _, _ := call(t, mux, "POST", "/api/v1/ha-groups", map[string]any{"name": "t" + r.tag + "-pair", "type": "pair", "members": []map[string]any{
		{"vdcmId": r.ids["a"], "role": "main"}, {"vdcmId": r.ids["b"], "role": "backup"}}})
	if code != 201 {
		t.Fatalf("create: %d", code)
	}
	r.run()
	got := items(mustGet(t, mux, "/api/v1/correlation/links?vdcmId="+r.ids["x"]))
	if len(got) != 2 {
		t.Fatalf("legs: %v", got)
	}
	for _, l := range got {
		if l["status"] != "auto" || l["resolution"] != "legs" {
			t.Errorf("leg: %v", l)
		}
	}
	for _, s := range items(mustGet(t, mux, "/api/v1/ha-groups/suggestions")) {
		ms := s["members"].([]any)
		if len(ms) == 2 && strings.Contains(fmt.Sprint(ms), r.ids["a"]) && strings.Contains(fmt.Sprint(ms), r.ids["b"]) {
			t.Errorf("the declared pair is still suggested")
		}
	}
	// The twins' services are joined with the downstream one (a and b run
	// the same inputs on 8 services each; twinned by the input key and SID).
	svc := r.activeServices("x")
	if len(svc) != 1 || r.serviceVDCMs(svc[0]) != 3 {
		t.Fatalf("services of x: %v on %d vDCMs", svc, r.serviceVDCMs(svc[0]))
	}
}

func TestDiscoveryStoresHAInfoAndSuggestionFromBackupRole(t *testing.T) {
	r := newRig(t)
	// Addresses are unique to this run so that devices left in the database by
	// other runs cannot be taken for the peer.
	am, ab := fmt.Sprintf("172.%d.%d.1", mustByte(r.tag[:2]), mustByte(r.tag[2:4])), fmt.Sprintf("172.%d.%d.2", mustByte(r.tag[:2]), mustByte(r.tag[2:4]))
	r.device("main", am)
	r.device("back", ab)
	es, ed := pass("a", 1, nil, uk(vdcm.DirOut, r.group(20), am))
	devMu.Lock()
	devInfo[r.ids["main"]].HA = vdcm.HA{Role: "Main", CurrentActivation: "Active", PeerAddrs: []string{ab}}
	devInfo[r.ids["back"]].HA = vdcm.HA{Role: "Backup", CurrentActivation: "Inactive"}
	devMu.Unlock()
	r.apply("main", es, ed)
	es, ed = pass("a", 1, nil, uk(vdcm.DirOut, r.group(21), ab))
	r.apply("back", es, ed)
	var info string
	_ = r.pool.QueryRow(r.ctx, `SELECT ha_info::text FROM vdcm WHERE id::text=$1`, r.ids["main"]).Scan(&info)
	if !strings.Contains(info, `"role": "Main"`) || !strings.Contains(info, ab) {
		t.Fatalf("ha_info %s", info)
	}
	// The activation the device reports is stored until the status loop exists.
	var mainActive, backActive *bool
	_ = r.pool.QueryRow(r.ctx, `SELECT (SELECT node_active FROM vdcm WHERE id::text=$1), (SELECT node_active FROM vdcm WHERE id::text=$2)`, r.ids["main"], r.ids["back"]).Scan(&mainActive, &backActive)
	if mainActive == nil || !*mainActive || backActive == nil || *backActive {
		t.Errorf("node_active main=%v back=%v", mainActive, backActive)
	}
	mux, _ := r.api()
	var found map[string]any
	for _, s := range items(mustGet(t, mux, "/api/v1/ha-groups/suggestions")) {
		if strings.Contains(fmt.Sprint(s["members"]), r.ids["main"]) {
			found = s
		}
	}
	if found == nil || fmt.Sprint(found["reasons"]) != "[backup_role]" {
		t.Fatalf("suggestion: %v", found)
	}
	roles := ""
	for _, m := range found["members"].([]any) {
		roles += m.(map[string]any)["role"].(string) + ","
	}
	if roles != "main,backup," && roles != "backup,main," {
		t.Errorf("roles %s", roles)
	}
	// The same configuration names the partners for the discovery nudge (monitor.PeerRefresher), from either side.
	ha := &HAStore{Pool: r.pool}
	for from, want := range map[string]string{"main": r.ids["back"], "back": r.ids["main"]} {
		got, err := ha.Peers(r.ctx, r.ids[from])
		if err != nil || len(got) != 1 || got[0] != want {
			t.Errorf("Peers(%s) = %v, %v; want [%s]", from, got, err, want)
		}
	}
}

func TestRulesAPIAndRekeying(t *testing.T) {
	r := newRig(t)
	t.Cleanup(func() { _, _ = r.pool.Exec(context.Background(), `DELETE FROM correlation_rule`) })
	r.device("a", "172.16.1.1")
	r.device("b", "172.16.1.2")
	es, ed := pass("one", 1, nil, nil)
	for i := range es {
		if es[i].Kind == vdcm.KindOutputTS {
			es[i].Name = "ABC12_main"
		}
	}
	r.apply("a", es, ed)
	es, ed = pass("two", 1, nil, nil)
	for i := range es {
		if es[i].Kind == vdcm.KindSource {
			es[i].Name = "ABC12 feed"
		}
	}
	r.apply("b", es, ed)
	mux, fa := r.api()

	code, body, hdr := call(t, mux, "GET", "/api/v1/correlation/rules", nil)
	if code != 200 || body["defaults"] != true || hdr.Get("ETag") == "" {
		t.Fatalf("get: %d %v", code, body)
	}
	etag := hdr.Get("ETag")
	custom := append(DefaultRules(), Rule{Priority: 15, KeyType: "channel_id", Enabled: true,
		Normalisation: Normalisation{Case: "fold", Source: "name", Regex: `^([A-Za-z]{3}\d+)`}, Params: RuleParams{Use: UseBoth}})
	for i := range custom {
		custom[i].ID = ""
	}
	put := func(h ...string) (int, map[string]any) {
		code, body, _ := call(t, mux, "PUT", "/api/v1/correlation/rules", map[string]any{"items": custom}, h...)
		return code, body
	}
	if code, _ := put(); code != 428 {
		t.Errorf("no If-Match: %d", code)
	}
	if code, _ := put("If-Match", `"stale"`); code != 412 {
		t.Errorf("stale If-Match: %d", code)
	}
	bad := append([]Rule(nil), custom...)
	bad[0].Normalisation.Regex = "("
	if code, _, _ := call(t, mux, "PUT", "/api/v1/correlation/rules", map[string]any{"items": bad}, "If-Match", etag); code != 422 {
		t.Errorf("invalid regex: %d", code)
	}
	if code, _ := put("If-Match", etag); code != 200 {
		t.Fatalf("put: %d", code)
	}
	// The rule re-keys the two entities that carry the code, and links them.
	res := r.run()
	if res.KeysAdded != 2 || res.KeyEntities != 2 || res.LinksCreated != 1 {
		t.Fatalf("after the new rule: %+v", res)
	}
	if n := r.count(`SELECT count(*) FROM correlation_key WHERE attrs ? 'rule' AND key_value='abc12'`); n < 2 {
		t.Errorf("derived rows: %d", n)
	}
	if res := r.run(); res.Changed() {
		t.Fatalf("stable: %+v", res)
	}
	// A rediscovery that rewrites the entity (its keys are deleted and
	// re-inserted) brings the derived key back, and only that one.
	es, ed = pass("one", 1, nil, nil)
	for i := range es {
		if es[i].Kind == vdcm.KindOutputTS {
			es[i].Name = "ABC12_main"
			es[i].Attrs = map[string]any{"changed": true}
		}
	}
	r.apply("a", es, ed)
	if res := r.run(); res.KeysAdded != 1 || res.KeyEntities != 1 || res.LinksUpdated+res.LinksCreated+res.LinksRemoved != 0 {
		t.Fatalf("after rediscovery: %+v", res)
	}
	// Changing the rule (upper case) re-keys the same two entities.
	custom[len(custom)-1].Normalisation.Case = "upper"
	_, _, hdr = call(t, mux, "GET", "/api/v1/correlation/rules", nil)
	if code, _ := put("If-Match", hdr.Get("ETag")); code != 200 {
		t.Fatalf("put 2: %d", code)
	}
	res = r.run()
	if res.KeysAdded != 2 || res.KeysRemoved != 2 || res.KeyEntities != 2 {
		t.Fatalf("after changing the rule: %+v", res)
	}
	// Removing the rule removes the derived keys and the link.
	custom = DefaultRules()
	for i := range custom {
		custom[i].ID = ""
	}
	_, _, hdr = call(t, mux, "GET", "/api/v1/correlation/rules", nil)
	if code, _ := put("If-Match", hdr.Get("ETag")); code != 200 {
		t.Fatalf("put 3: %d", code)
	}
	res = r.run()
	if res.KeysRemoved != 2 || res.LinksRemoved != 1 {
		t.Fatalf("after removing the rule: %+v", res)
	}
	fa.mu.Lock()
	defer fa.mu.Unlock()
	if len(fa.audit) != 3 {
		t.Errorf("audit trail: %v", fa.audit)
	}
}

func TestUnboundKeys(t *testing.T) {
	r := newRig(t)
	grp := r.group(30)
	r.device("d", "172.16.0.250")
	es, ed := pass("out", 1, nil, uk(vdcm.DirOut, grp, "172.16.0.250"))
	r.apply("d", es, ed)
	for i := 0; i < 9; i++ {
		n := fmt.Sprintf("s%d", i)
		r.device(n, fmt.Sprintf("172.16.%d.1", i))
		es, ed := pass(n, 1, uk(vdcm.DirIn, grp, ""), nil)
		r.apply(n, es, ed)
	}
	r.run()
	mux, _ := r.api()
	body := mustGet(t, mux, "/api/v1/correlation/unbound")
	found := false
	for _, k := range body["nonIdentifyingKeys"].([]any) {
		if k.(map[string]any)["value"] == "udp:"+grp+":50000" && k.(map[string]any)["count"].(float64) == 10 {
			found = true
		}
	}
	if !found {
		t.Fatalf("unbound: %v", body)
	}
	if r.linksOf("d") != 0 {
		t.Errorf("links from a non-identifying key")
	}
}

func TestEngineLoopRunsOnTrigger(t *testing.T) {
	r := newRig(t)
	r.device("g", "172.16.1.1")
	r.device("x", "172.16.2.1")
	grp := r.group(40)
	es, ed := pass("news", 1, nil, uk(vdcm.DirOut, grp, "172.16.1.1"))
	r.apply("g", es, ed)
	es, ed = pass("news hd", 1, uk(vdcm.DirIn, grp, ""), nil)
	r.apply("x", es, ed)
	ctx, cancel := context.WithCancel(r.ctx)
	done := make(chan struct{})
	r.eng.Clock = clock.Real{}
	go func() { r.eng.Run(ctx, time.Hour); close(done) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if r.linksOf("x") == 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if r.linksOf("x") != 1 {
		t.Fatal("the loop did not run at start")
	}
	// New inventory, then a trigger.
	es, ed = pass("news hd", 1, uk(vdcm.DirIn, r.group(41), ""), nil)
	r.apply("x", es, ed)
	r.eng.Trigger()
	deadline = time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		if r.linksOf("x") == 0 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the trigger did not cause a run")
}

// TestLabThroughTheDatabase stores the five captured lab devices with the real
// discovery code and lets the engine correlate them: the links and the
// cross-device services must be those of the in-memory golden test.
func TestLabThroughTheDatabase(t *testing.T) {
	devs := loadLab(t) // skips without reference/captures
	r := newRig(t)
	byIP := map[string]string{}
	for _, d := range devs {
		id := r.device("lab" + strings.ReplaceAll(d.IP, ".", "-"))
		byIP[d.IP] = id
		dev := d.Dev
		devMu.Lock()
		devInfo[id] = &dev
		devMu.Unlock()
		if _, err := r.pool.Exec(r.ctx, `UPDATE vdcm SET mgmt_host=$2 WHERE id::text=$1`, id, d.IP); err != nil {
			t.Skipf("lab address in use by another registered vDCM: %v", err)
		}
		r.apply("lab"+strings.ReplaceAll(d.IP, ".", "-"), d.Inv.Entities, d.Inv.Edges)
	}
	r.run()
	rows, err := r.pool.Query(r.ctx, `SELECT fv.mgmt_host, tv.mgmt_host, l.status, l.confidence, l.rule, count(*)
		FROM link l JOIN entity f ON f.id=l.from_entity JOIN vdcm fv ON fv.id=f.vdcm_id
		JOIN entity t ON t.id=l.to_entity JOIN vdcm tv ON tv.id=t.vdcm_id
		WHERE fv.id::text = ANY($1) GROUP BY 1,2,3,4,5 ORDER BY 1,2`, mapValues(byIP))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	got := map[string]int{}
	for rows.Next() {
		var f, to, st, rule string
		var conf float32
		var n int
		if err := rows.Scan(&f, &to, &st, &conf, &rule, &n); err != nil {
			t.Fatal(err)
		}
		t.Logf("%s -> %s: %d x %s %.2f (%s)", f, to, n, st, conf, rule)
		if st != StatusAuto || conf < 0.95 {
			t.Errorf("%s -> %s: %s %.2f", f, to, st, conf)
		}
		got[f+" -> "+to] += n
	}
	want := map[string]int{"192.0.2.103 -> 192.0.2.101": 2, "192.0.2.103 -> 192.0.2.100": 4, "203.0.113.104 -> 203.0.113.103": 5}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("links %v, want %v", got, want)
	}
	// Cross-device services, by name.
	srows, err := r.pool.Query(r.ctx, `SELECT s.name, count(DISTINCT e.vdcm_id) FROM service s JOIN service_member m ON m.service_id=s.id
		JOIN entity e ON e.id=m.entity_id WHERE s.retired_at IS NULL AND e.vdcm_id::text = ANY($1) GROUP BY s.id, s.name HAVING count(DISTINCT e.vdcm_id) > 1`, mapValues(byIP))
	if err != nil {
		t.Fatal(err)
	}
	defer srows.Close()
	cross := map[string]int{}
	for srows.Next() {
		var name string
		var n int
		_ = srows.Scan(&name, &n)
		cross[name] = n
	}
	for _, name := range []string{"ULTRA Champions League", "ESPORT", "AP-Bot", "WXYZ NET50"} {
		if cross[name] != 2 {
			t.Errorf("service %q spans %d vDCMs; have %v", name, cross[name], cross)
		}
	}
	// Settled: no writes on the next runs, and the Syncers keep it so.
	if res := r.run(); res.Changed() {
		t.Fatalf("second run wrote %+v", res)
	}
	for _, d := range devs {
		if sr, err := r.syn.Sync(r.ctx, byIP[d.IP]); err != nil || sr.Changed() {
			t.Errorf("Sync(%s): %+v %v", d.IP, sr, err)
		}
	}
	if res := r.run(); res.Changed() {
		t.Fatalf("run after the syncers wrote %+v", res)
	}
}

func mapValues(m map[string]string) []string {
	var out []string
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// twoServices is a device with two pass-through services: source Sn -> input service In -> output service On ->
// output TS Tn, for each n in 1..2, with its own key for each stream.
func twoServices(names [2]string, in [2][]vdcm.Key, out [2][]vdcm.Key) ([]vdcm.Entity, []vdcm.Edge) {
	var es []vdcm.Entity
	var ed []vdcm.Edge
	for n := 0; n < 2; n++ {
		id := fmt.Sprint(n + 1)
		src := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S" + id, Name: "in " + names[n], Keys: in[n], Attrs: map[string]any{}}
		isvc := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I" + id, Name: names[n], Attrs: map[string]any{"serviceId": n + 1, "sourceId": "S" + id, "serviceSystemName": names[n]}}
		osvc := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O" + id, Name: names[n], Attrs: map[string]any{"sid": n + 1}}
		ots := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T" + id, Name: "out " + names[n], Keys: out[n], Attrs: map[string]any{}}
		es = append(es, src, isvc, osvc, ots)
		ed = append(ed,
			vdcm.Edge{From: src.Ref(), To: isvc.Ref(), Kind: vdcm.EdgeContains},
			vdcm.Edge{From: ots.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeContains},
			vdcm.Edge{From: isvc.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeRoutes})
	}
	return es, ed
}

// Two services of one device feed one multiplexer on another: the engine joins them into one service that holds
// the members of both. The Syncer of the first device, which runs every few minutes, must leave that service
// alone: it used to split the second service off (a new service each time, merged back by the next run), and
// every cycle wrote two new versions of the path of the joined service.
func TestSyncKeepsTwoServicesOfOneDeviceJoinedDownstream(t *testing.T) {
	r := newRig(t)
	r.device("s", "172.16.1.1")
	r.device("m", "172.16.2.1")
	g1, g2 := r.group(11), r.group(12)
	es, ed := twoServices([2]string{"news", "sport"}, [2][]vdcm.Key{}, [2][]vdcm.Key{uk(vdcm.DirOut, g1, "172.16.1.1"), uk(vdcm.DirOut, g2, "172.16.1.1")})
	r.apply("s", es, ed)

	// The multiplexer: both inputs are routed into one output service.
	mux := func() ([]vdcm.Entity, []vdcm.Edge) {
		s1 := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S1", Name: "in news", Keys: uk(vdcm.DirIn, g1, ""), Attrs: map[string]any{}}
		s2 := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S2", Name: "in sport", Keys: uk(vdcm.DirIn, g2, ""), Attrs: map[string]any{}}
		i1 := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I1", Name: "news", Attrs: map[string]any{"serviceId": 1, "sourceId": "S1", "serviceSystemName": "news"}}
		i2 := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I2", Name: "sport", Attrs: map[string]any{"serviceId": 2, "sourceId": "S2", "serviceSystemName": "sport"}}
		o := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O", Name: "bouquet", Attrs: map[string]any{"sid": 1}}
		t := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T", Name: "out bouquet", Attrs: map[string]any{}}
		return []vdcm.Entity{s1, s2, i1, i2, o, t}, []vdcm.Edge{
			{From: s1.Ref(), To: i1.Ref(), Kind: vdcm.EdgeContains},
			{From: s2.Ref(), To: i2.Ref(), Kind: vdcm.EdgeContains},
			{From: t.Ref(), To: o.Ref(), Kind: vdcm.EdgeContains},
			{From: i1.Ref(), To: o.Ref(), Kind: vdcm.EdgeRoutes},
			{From: i2.Ref(), To: o.Ref(), Kind: vdcm.EdgeRoutes},
		}
	}
	es, ed = mux()
	r.apply("m", es, ed)
	r.run()

	joined := r.activeServices("s")
	if len(joined) != 1 || r.activeServices("m")[0] != joined[0] {
		t.Fatalf("the two services of s and the multiplexer must be one service: s %v m %v", joined, r.activeServices("m"))
	}
	id := joined[0]
	members := func() string {
		var s string
		if err := r.pool.QueryRow(r.ctx, `SELECT string_agg(entity_id::text || ':' || role, ',' ORDER BY entity_id) FROM service_member WHERE service_id::text=$1`, id).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := members()
	retired := r.count(`SELECT count(*) FROM service WHERE retired_at IS NOT NULL AND anchor_key LIKE $1`, r.ids["s"]+":%")

	// The Syncer of s runs again, with the inventory unchanged, as often as the discovery timer fires.
	for i := 0; i < 3; i++ {
		sr, err := r.syn.Sync(r.ctx, r.ids["s"])
		if err != nil {
			t.Fatal(err)
		}
		if sr.Changed() {
			t.Fatalf("sync %d of an unchanged device wrote: %+v", i, sr)
		}
		if res := r.run(); res.Changed() {
			t.Fatalf("run %d after the sync wrote: %+v", i, res)
		}
	}
	if got := members(); got != before {
		t.Fatalf("members of the joined service changed:\n%s\n%s", before, got)
	}
	if got := r.activeServices("s"); len(got) != 1 || got[0] != id {
		t.Fatalf("services of s: %v, want only %s", got, id)
	}
	if n := r.count(`SELECT count(*) FROM service WHERE retired_at IS NOT NULL AND anchor_key LIKE $1`, r.ids["s"]+":%"); n != retired {
		t.Fatalf("a service was created and retired again: %d retired services before, %d after", retired, n)
	}

	// A rediscovery that changes nothing does not either.
	es, ed = twoServices([2]string{"news", "sport"}, [2][]vdcm.Key{}, [2][]vdcm.Key{uk(vdcm.DirOut, g1, "172.16.1.1"), uk(vdcm.DirOut, g2, "172.16.1.1")})
	r.apply("s", es, ed)
	if res := r.run(); res.Changed() {
		t.Fatalf("run after rediscovery: %+v", res)
	}
	if got := members(); got != before {
		t.Fatalf("members changed after rediscovery:\n%s\n%s", before, got)
	}

	// When the link to the multiplexer goes, the two parts separate again, through the engine.
	es, ed = mux()
	es[0].Keys, es[1].Keys = uk(vdcm.DirIn, r.group(98), ""), uk(vdcm.DirIn, r.group(99), "")
	r.apply("m", es, ed)
	if res := r.run(); res.ServicesCreated == 0 {
		t.Fatalf("the split: %+v", res)
	}
	if n := len(r.activeServices("s")); n != 2 {
		t.Fatalf("after the link is gone s has %d services, want 2", n)
	}
}

// Two encoders (main and backup) send one multicast group to a gateway whose inputs are a main and a TS backup. Before
// the gateway reports the TS backup the backup encoder is a service of its own; afterwards (§7.3 step 4a) it is
// stage 1 of the same service, the service it was retired into takes over what the operator attached to it (a mask
// and a maintenance window), the move is audited and a second run changes nothing.
func TestBackupSourceMergesAndForwardsWhatNamesTheRetiredService(t *testing.T) {
	r := newRig(t)
	e1, e2, gw := r.device("e1", "172.17.1.1"), r.device("e2", "172.17.2.1"), r.device("gw", "172.17.3.1")
	_, _, _ = e1, e2, gw
	grp := r.group(7)
	es, ed := pass("sport", 1, nil, uk(vdcm.DirOut, grp, "172.17.1.1"))
	r.apply("e1", es, ed)
	es, ed = pass("sport", 1, nil, uk(vdcm.DirOut, grp, "172.17.2.1"))
	r.apply("e2", es, ed)
	gateway := func(withBackup bool) ([]vdcm.Entity, []vdcm.Edge) {
		a := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "A", Name: "A", Keys: uk(vdcm.DirIn, grp, "172.17.1.1"), Attrs: map[string]any{}}
		b := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "B", Name: "B", Keys: uk(vdcm.DirIn, grp, "172.17.2.1"), Attrs: map[string]any{"backupOf": "A"}}
		inA := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "IA", Name: "sport", Attrs: map[string]any{"serviceId": 1, "sourceId": "A", "serviceSystemName": "sport"}}
		inB := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "IB", Name: "sport", Attrs: map[string]any{"serviceId": 1, "sourceId": "B", "serviceSystemName": "sport"}}
		lt := vdcm.Entity{Kind: vdcm.KindOutputLTTS, NativeID: "L", Name: "SRT :26002", Attrs: map[string]any{}}
		ots := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T", Name: "HTTP :0", Attrs: map[string]any{}}
		osvc := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O", Name: "sport", Attrs: map[string]any{"sid": 1}}
		ed := []vdcm.Edge{
			{From: a.Ref(), To: inA.Ref(), Kind: vdcm.EdgeContains},
			{From: b.Ref(), To: inB.Ref(), Kind: vdcm.EdgeContains},
			{From: a.Ref(), To: lt.Ref(), Kind: vdcm.EdgeTSRoutes},
			{From: ots.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeContains},
			{From: inB.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeRoutes},
		}
		if withBackup {
			ed = append(ed, vdcm.Edge{From: a.Ref(), To: b.Ref(), Kind: vdcm.EdgeTSBackup})
		}
		return []vdcm.Entity{a, b, inA, inB, lt, ots, osvc}, ed
	}
	es, ed = gateway(false)
	r.apply("gw", es, ed)
	r.run()
	before := r.activeServices("e2")
	if len(before) != 1 || r.serviceVDCMs(before[0]) > 2 {
		t.Fatalf("before the TS backup: e2 services %v", before)
	}
	e1Svc := r.activeServices("e1")
	if len(e1Svc) != 1 || e1Svc[0] == before[0] {
		t.Fatalf("before the TS backup the two encoders are services of their own: e1 %v e2 %v", e1Svc, before)
	}
	// What the operator attached to the backup encoder's service.
	var maskID, winID string
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO alarm_mask (scope_kind, service_id, alarm_name, reason, created_by) VALUES ('service', $1::uuid, 'x', 'test', 't') RETURNING id::text`, before[0]).Scan(&maskID); err != nil {
		t.Fatal(err)
	}
	if err := r.pool.QueryRow(r.ctx, `INSERT INTO maintenance_window (scope, starts_at, ends_at, created_by) VALUES (jsonb_build_object('serviceIds', jsonb_build_array($1::text)), now(), now() + interval '1 hour', 't') RETURNING id::text`, before[0]).Scan(&winID); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_, _ = r.pool.Exec(r.ctx, `DELETE FROM alarm_mask WHERE id = $1::uuid`, maskID)
		_, _ = r.pool.Exec(r.ctx, `DELETE FROM maintenance_window WHERE id = $1::uuid`, winID)
		_, _ = r.pool.Exec(r.ctx, `DELETE FROM audit_log WHERE action = 'service.forward' AND target IN ($1,$2)`, "alarm_mask:"+maskID, "maintenance_window:"+winID)
	}()

	es, ed = gateway(true)
	r.apply("gw", es, ed)
	res := r.run()
	if res.ServicesRetired == 0 || res.ForwardsMoved != 2 {
		t.Fatalf("run after the TS backup: %+v, want a retirement and two rows forwarded", res)
	}
	one := r.activeServices("e1")
	if len(one) != 1 || r.serviceVDCMs(one[0]) != 3 {
		t.Fatalf("e1 services %v on %d vDCMs, want one service on e1, e2 and the gateway", one, r.serviceVDCMs(one[0]))
	}
	if two := r.activeServices("e2"); len(two) != 1 || two[0] != one[0] {
		t.Fatalf("e2 services %v, want the same service as e1 (%v)", two, one)
	}
	if got := r.activeServices("gw"); len(got) != 1 || got[0] != one[0] {
		t.Fatalf("gateway services %v, want %v", got, one)
	}
	var svc string
	if err := r.pool.QueryRow(r.ctx, `SELECT service_id::text FROM alarm_mask WHERE id = $1::uuid`, maskID).Scan(&svc); err != nil || svc != one[0] {
		t.Errorf("mask now on %q (%v), want the merged service %s", svc, err, one[0])
	}
	if n := r.count(`SELECT count(*) FROM maintenance_window WHERE id = $1::uuid AND scope->'serviceIds' ? $2`, winID, one[0]); n != 1 {
		t.Errorf("the maintenance window does not name the merged service")
	}
	if n := r.count(`SELECT count(*) FROM audit_log WHERE action = 'service.forward' AND target IN ($1,$2)`, "alarm_mask:"+maskID, "maintenance_window:"+winID); n != 2 {
		t.Errorf("audit entries %d, want 2", n)
	}
	// The retired service resolves to the survivor.
	if to, ok := servicegroupForwardedTo(r, before[0]); !ok || to != one[0] {
		t.Errorf("ForwardedTo(%s) = %s %v, want %s", before[0], to, ok, one[0])
	}
	if res := r.run(); res.Changed() {
		t.Fatalf("second run wrote: %+v", res)
	}
}
