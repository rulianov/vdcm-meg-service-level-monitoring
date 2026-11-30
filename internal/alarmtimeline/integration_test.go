//go:build integration

package alarmtimeline

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/auditcfg"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/store"
)

// TestIntegrationIntervals checks the SQL on a real database: overlap at the
// borders, open alarms, cleared ones, a service across two vDCMs, node alarms
// on the vDCM scope, retired subjects and the cut to the limit.
func TestIntegrationIntervals(t *testing.T) {
	url := os.Getenv("VDCM_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	b := make([]byte, 3)
	_, _ = rand.Read(b)
	tag := hex.EncodeToString(b)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	one := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}

	vdcmA := one(`INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, "tl-a-"+tag, fmt.Sprintf("10.253.%d.1", b[0]))
	vdcmB := one(`INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, "tl-b-"+tag, fmt.Sprintf("10.253.%d.2", b[0]))
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE anchor_key=$1`, "tl-"+tag)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text = ANY($1)`, []string{vdcmA, vdcmB})
	})
	entity := func(vdcm, kind, native, name string) string {
		return one(`INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid,$2,$3,$4) RETURNING id::text`, vdcm, kind, native, name)
	}
	inA := entity(vdcmA, "source", "s1", "Input A")
	outB := entity(vdcmB, "output_ts", "t1", "Output B")
	other := entity(vdcmA, "source", "s2", "Unrelated")

	svc := one(`INSERT INTO service (name, anchor_key) VALUES ($1,$2) RETURNING id::text`, "Timeline "+tag, "tl-"+tag)
	exec(`INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid), ($1::uuid,$3::uuid)`, svc, inA, outB)

	base := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	m := func(min int) time.Time { return base.Add(time.Duration(min) * time.Minute) }
	var seq int
	alarmRow := func(vdcm string, entity *string, name string, typeID *int, category, state string, start time.Time, end *time.Time, flaps int) string {
		seq++
		return one(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, type_id, severity, category, entity_id, opened_at, cleared_at, state, flap_count)
			VALUES ($1::uuid,'vdcm',$2,$3,$4,'major',$5,$6::uuid,$7,$8,$9,$10) RETURNING id::text`,
			vdcm, fmt.Sprintf("%s-%d", tag, seq), name, typeID, category, entity, start, end, state, flaps)
	}
	id := func(n int) *int { return &n }
	tp := func(min int) *time.Time { t := m(min); return &t }

	inside := alarmRow(vdcmA, &inA, "CC Error", id(3), "etr290_p1", "cleared", m(10), tp(20), 0)
	border := alarmRow(vdcmB, &outB, "PTS Error", id(933), "etr290_p2", "cleared", m(-30), tp(0), 0) // ended exactly at from: out
	early := alarmRow(vdcmB, &outB, "PTS Error", id(933), "etr290_p2", "cleared", m(-30), tp(1), 0)  // ended one minute into the range
	open := alarmRow(vdcmA, &inA, "TS Loss", id(55), "loss", "open", m(40), nil, 0)
	flap := alarmRow(vdcmA, &inA, "PAT Error", id(34), "etr290_p1", "flapping", m(5), nil, 7)
	late := alarmRow(vdcmB, &outB, "Late", nil, "other", "open", m(60), nil, 0) // starts exactly at to: out
	stranger := alarmRow(vdcmA, &other, "Stranger", id(3), "etr290_p1", "open", m(5), nil, 0)
	node := alarmRow(vdcmA, nil, "Licensing Warning", id(847), "licence", "open", m(2), nil, 0)
	_ = []string{border, late, stranger}

	s := &Service{Store: PGStore{Pool: pool}, Clock: clock.NewFake(m(50))}
	req := func(kind ScopeKind, id string, from, to time.Time, limit int) *Response {
		t.Helper()
		resp, err := s.Timeline(ctx, Request{Kind: kind, ID: id, From: from, To: to, Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	ids := func(r *Response) map[string]Interval {
		out := map[string]Interval{}
		for _, it := range r.Intervals {
			out[it.AlarmID] = it
		}
		return out
	}

	r := req(ScopeService, svc, m(0), m(60), 0)
	got := ids(r)
	for _, want := range []string{inside, early, open, flap} {
		if _, ok := got[want]; !ok {
			t.Errorf("service timeline lacks %s: %v", want, r.Intervals)
		}
	}
	if len(got) != 4 || r.Total != 4 {
		t.Fatalf("service timeline has %d (total %d): border/late/stranger/node must be out", len(got), r.Total)
	}
	// Ordered by start.
	for i := 1; i < len(r.Intervals); i++ {
		if r.Intervals[i].Start.Before(r.Intervals[i-1].Start) {
			t.Fatalf("not in start order: %v", r.Intervals)
		}
	}
	// The alarms come from both vDCMs, with their names and entity labels.
	if x := got[early]; x.VDCMID != vdcmB || x.VDCMName != "tl-b-"+tag || x.EntityLabel != "Output B" || x.EntityKind != "output_ts" {
		t.Fatalf("early: %+v", x)
	}
	if x := got[inside]; x.VDCMID != vdcmA || x.VDCMName != "tl-a-"+tag || x.EntityLabel != "Input A" {
		t.Fatalf("inside: %+v", x)
	}
	// Open alarms have no end; the flapping one carries its flaps; priorities come from the classification.
	if x := got[open]; x.End != nil || x.State != "open" || x.Priority != "p1" || x.ActiveSeconds != 10*60 {
		t.Fatalf("open: %+v", x)
	}
	if x := got[flap]; x.State != "flapping" || x.FlapCount != 7 || x.Priority != "p1" {
		t.Fatalf("flap: %+v", x)
	}
	if x := got[early]; x.ActiveSeconds != 60 || x.Priority != "p2" { // clipped to [0, 1] minute
		t.Fatalf("early: %+v", x)
	}
	if len(r.Audit.VDCMs) != 0 {
		t.Fatalf("no audit source is configured: %+v", r.Audit)
	}

	// A narrower range drops what does not overlap it.
	r = req(ScopeService, svc, m(25), m(30), 0)
	if g := ids(r); len(g) != 1 || g[flap].AlarmID == "" {
		t.Fatalf("range 25..30: %v", r.Intervals)
	}

	// The vDCM scope has the node alarm and the unbound-to-service alarm of that vDCM, and nothing of the other vDCM.
	r = req(ScopeVDCM, vdcmA, m(0), m(60), 0)
	g := ids(r)
	if len(g) != 5 { // inside, open, flap, stranger, node
		t.Fatalf("vdcm A has %d: %v", len(g), r.Intervals)
	}
	if x := g[node]; x.EntityID != "" || x.EntityLabel != "tl-a-"+tag {
		t.Fatalf("node alarm should be labelled with the vDCM: %+v", x)
	}
	if r.Scope.Name != "tl-a-"+tag {
		t.Fatalf("scope: %+v", r.Scope)
	}

	// The cut keeps open alarms, reports the total and says so.
	r = req(ScopeService, svc, m(0), m(60), 2)
	if len(r.Intervals) != 2 || r.Total != 4 || !r.Truncated {
		t.Fatalf("cut: %d %d %v", len(r.Intervals), r.Total, r.Truncated)
	}
	for _, it := range r.Intervals {
		if it.End != nil {
			t.Fatalf("a cleared alarm survived the cut before an open one: %+v", r.Intervals)
		}
	}

	// Unknown, malformed and retired subjects are not found.
	for _, c := range []struct {
		kind ScopeKind
		id   string
	}{{ScopeService, "00000000-0000-0000-0000-000000000000"}, {ScopeVDCM, "not-a-uuid"}, {ScopeService, "x' OR '1'='1"}} {
		if _, err := s.Timeline(ctx, Request{Kind: c.kind, ID: c.id, From: m(0), To: m(60)}); err == nil {
			t.Errorf("%v %q: no error", c.kind, c.id)
		}
	}
	exec(`UPDATE service SET retired_at=now() WHERE id=$1::uuid`, svc)
	if _, err := s.Timeline(ctx, Request{Kind: ScopeService, ID: svc, From: m(0), To: m(60)}); err == nil {
		t.Error("a retired service must not be found")
	}
	exec(`UPDATE service SET retired_at=NULL WHERE id=$1::uuid`, svc)

	// The audit of the vDCMs of the service: A never audited, B with TS Loss not northbound.
	profile, err := auditcfg.NewPGStore(pool).Profile(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	ast := auditcfg.NewPGStore(pool)
	res := auditcfg.Result{ProfileID: profile.ID, ProfileName: profile.Name, Required: 1, Drifted: 1, Findings: []auditcfg.Finding{
		{Scope: auditcfg.ScopeXgress, AlarmID: 55, Name: "TS Loss", Status: auditcfg.StatusNorthboundOff, Problems: []string{"northbound_off"},
			Actual: &auditcfg.Setting{}},
	}}
	if err := ast.SaveResult(ctx, vdcmB, res, auditcfg.RunOK, "api", m(0)); err != nil {
		t.Fatal(err)
	}
	s.Audit = ast
	r = req(ScopeService, svc, m(0), m(60), 0)
	if !r.Audit.Available || len(r.Audit.VDCMs) != 2 {
		t.Fatalf("audit: %+v", r.Audit)
	}
	for _, v := range r.Audit.VDCMs {
		switch v.VDCMID {
		case vdcmA:
			if v.Status != "never" || len(v.Notes) != 0 {
				t.Errorf("A: %+v", v)
			}
		case vdcmB:
			if v.Status != "ok" || len(v.Notes) != 1 || v.Notes[0].AlarmID != 55 || v.Notes[0].Priority != "p1" || v.Notes[0].Status != "northbound_off" {
				t.Errorf("B: %+v", v)
			}
		}
	}
}

// TestIntegrationPIDsAndApplicability checks the PID extraction through the SQL (both detail shapes and the
// subject fallback, NULL-free columns, junk) and the entity facts behind the applicability of PTS Discontinuity
// for a transcoded service, a pass-through one and a mixed one.
func TestIntegrationPIDsAndApplicability(t *testing.T) {
	url := os.Getenv("VDCM_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	b := make([]byte, 3)
	_, _ = rand.Read(b)
	tag := hex.EncodeToString(b)
	one := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}
	vd := one(`INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, "pid-"+tag, fmt.Sprintf("10.252.%d.1", b[0]))
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE anchor_key LIKE $1`, "pid-"+tag+"%")
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id=$1::uuid`, vd)
	})
	entity := func(kind, native, name, attrs string) string {
		return one(`INSERT INTO entity (vdcm_id, kind, native_id, name, attrs) VALUES ($1::uuid,$2,$3,$4,$5::jsonb) RETURNING id::text`, vd, kind, native, name, attrs)
	}
	service := func(name string, members ...string) string {
		id := one(`INSERT INTO service (name, anchor_key) VALUES ($1,$2) RETURNING id::text`, name, "pid-"+tag+"-"+name)
		for _, m := range members {
			if _, err := pool.Exec(ctx, `INSERT INTO service_member (service_id, entity_id) VALUES ($1::uuid,$2::uuid)`, id, m); err != nil {
				t.Fatal(err)
			}
		}
		return id
	}
	in := entity("input_service", "i1", "Feed", `{}`)
	proc := entity("processing_service", "p1", "novax ABR", `{}`)
	outProc := entity("output_service", "o1", "novax HLS", `{"upstreamKind":"processed"}`)
	outPass := entity("output_service", "o2", "novax direct", `{"upstreamKind":"input"}`)
	outFlag := entity("output_service", "o3", "flagged", `{"upstreamKind":"processed","origin":"passthrough"}`)
	transcoded := service("transcoded", in, proc, outProc)
	passthrough := service("passthrough", in, outPass)
	mixed := service("mixed", in, proc, outProc, outPass)
	flagged := service("flagged", in, proc, outFlag)

	base := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	m := func(min int) time.Time { return base.Add(time.Duration(min) * time.Minute) }
	var seq int
	alarmRow := func(entity, name string, typeID int, subject, detail string) string {
		seq++
		return one(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, type_id, severity, category, entity_id, subject, detail, opened_at, state)
			VALUES ($1::uuid,'vdcm',$2,$3,$4,'minor','etr290_p2',$5::uuid,$6,$7::jsonb,$8,'open') RETURNING id::text`,
			vd, fmt.Sprintf("%s-%d", tag, seq), name, typeID, entity, subject, detail, m(1))
	}
	xgress := alarmRow(in, "PID Error", 9, "Board 1, Port 65533, TS 0.0.0.0:25007", `{"measureDetail":{"PID":["481","482"],"TS":["0.0.0.0:25007"]}}`)
	vmfp := alarmRow(proc, "PTS Discontinuity", 800, "Board 2, UserTag novax, Service 153, PID 503", `{"measureDetail":{"PID":["503"]}}`)
	subjectOnly := alarmRow(proc, "PTS Discontinuity", 800, "Board 2, UserTag novax, Service 1, PID 202", `{"measureDetail":{}}`)
	none := alarmRow(in, "CC Error", 3, "Board 1, Port 65533, TS 0.0.0.0:25000", `{}`)
	junk := alarmRow(in, "PID Error", 9, "no number here", `{"measureDetail":{"PID":["<b>x</b>","99999999"]}}`)
	noDetail := alarmRow(in, "PAT Error", 34, "", `null`)

	s := &Service{Store: PGStore{Pool: pool}, Clock: clock.NewFake(m(50))}
	timeline := func(kind ScopeKind, id string) *Response {
		t.Helper()
		r, err := s.Timeline(ctx, Request{Kind: kind, ID: id, From: m(0), To: m(60)})
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := timeline(ScopeService, mixed)
	pids := map[string][]string{}
	for _, it := range r.Intervals {
		pids[it.AlarmID] = it.PIDs
	}
	for id, want := range map[string]string{xgress: "481,482", vmfp: "503", subjectOnly: "202", none: "", junk: "", noDetail: ""} {
		if got := strings.Join(pids[id], ","); got != want {
			t.Errorf("alarm %s pids = %q, want %q", id, got, want)
		}
	}

	for _, c := range []struct {
		name, id, applies string
		blocks            int
	}{
		{"transcoded", transcoded, AppliesYes, 1},
		{"passthrough", passthrough, AppliesNone, 1},
		{"mixed", mixed, AppliesPartial, 2},
		{"flagged", flagged, AppliesPartial, 2}, // attrs.origin beats upstreamKind
	} {
		a := timeline(ScopeService, c.id).Applicability
		if len(a) != 1 || a[0].AlarmID != 800 || a[0].Applies != c.applies || len(a[0].Blocks) != c.blocks {
			t.Errorf("%s: %+v", c.name, a)
		}
	}
	mixedA := timeline(ScopeService, mixed).Applicability[0]
	if mixedA.Blocks[0].Label != "novax ABR" || mixedA.Blocks[0].Origin != OriginProcessed || mixedA.Blocks[1].Label != "novax direct" || mixedA.Blocks[1].Origin != OriginPassThrough ||
		mixedA.Blocks[1].VDCMName != "pid-"+tag {
		t.Errorf("mixed blocks: %+v", mixedA.Blocks)
	}
	if a := timeline(ScopeVDCM, vd).Applicability; len(a) != 1 || a[0].Applies != AppliesUnknown {
		t.Errorf("vdcm: %+v", a)
	}
}

// A raise and a clear one second apart that ended inside the raise soak (a blip) is one interval of one second
// on the graph, marked suppressed, never two items.
func TestIntegrationBlipIsOneInterval(t *testing.T) {
	url := os.Getenv("VDCM_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, url); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	var vid, alarmID string
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host) VALUES ($1,$2) RETURNING id::text`, "tlb-"+hex.EncodeToString(b), fmt.Sprintf("10.253.%d.9", b[0])).Scan(&vid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, vid) })
	at := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	if err := pool.QueryRow(ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, type_id, severity, category, opened_at, cleared_at, state, suppressed, detail)
		VALUES ($1::uuid,'vdcm','XGRESS|933|1|0|1|65535|65535','PTS Error',933,'minor','etr290_p2',$2,$3,'cleared',true,'{"measureDetail":{"PID":["481"]}}') RETURNING id::text`,
		vid, at, at.Add(time.Second)).Scan(&alarmID); err != nil {
		t.Fatal(err)
	}
	s := &Service{Store: PGStore{Pool: pool}, Clock: clock.NewFake(at.Add(time.Hour))}
	resp, err := s.Timeline(ctx, Request{Kind: ScopeVDCM, ID: vid, From: at.Add(-time.Minute), To: at.Add(time.Minute)})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.Intervals) != 1 || resp.Total != 1 {
		t.Fatalf("one alarm is one interval: %+v", resp.Intervals)
	}
	it := resp.Intervals[0]
	if it.AlarmID != alarmID || !it.Suppressed || it.End == nil || it.End.Sub(it.Start) != time.Second || it.ActiveSeconds != 1 || len(it.PIDs) != 1 || it.PIDs[0] != "481" {
		t.Fatalf("%+v", it)
	}
}
