//go:build integration

package path

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// TestUnchangedInventoryWritesNoPathVersion runs the periodic cycle of a lab (discovery of an unchanged inventory,
// the Syncer, the correlation engine, the path refresh before and after it) over a service that joins two services of one device
// downstream, and requires that it writes no new path version. The Syncer used to split the second service off
// on every cycle and the engine to merge it back, which wrote two versions of the joined service's path each time.
func TestUnchangedInventoryWritesNoPathVersion(t *testing.T) {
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
	tag := hex.EncodeToString(b)
	clk := clock.NewFake(time.Date(2026, 11, 9, 6, 0, 0, 0, time.UTC))
	app := &discovery.Applier{Pool: pool, Clock: clk}
	syn := &service.Syncer{Pool: pool, Clock: clk}
	eng := &correlation.Engine{Pool: pool, Clock: clk}
	st := &Store{Pool: pool, Clock: clk}

	ids := map[string]string{}
	t.Cleanup(func() {
		for _, id := range ids {
			for _, q := range []string{
				`DELETE FROM service WHERE id IN (SELECT m.service_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE e.vdcm_id::text=$1) OR anchor_key LIKE $1||':%' OR anchor_key LIKE 'xd:'||$1||':%'`,
				`DELETE FROM event WHERE vdcm_id::text=$1`,
				`DELETE FROM vdcm WHERE id::text=$1`,
			} {
				if _, err := pool.Exec(context.Background(), q, id); err != nil {
					t.Logf("cleanup: %v", err)
				}
			}
		}
	})
	device := func(name, host string) {
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, svc_metrics_state) VALUES ($1,$2,8443,'up','up') RETURNING id::text`,
			name+"-"+tag, fmt.Sprintf("10.%d.%d.%d", 210+len(ids), b[0], b[1])).Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids[name] = id
	}
	device("s", "")
	device("m", "")
	addr := map[string]string{"s": "172.16.1.1", "m": "172.16.2.1"}
	cycle := func(name string, es []vdcm.Entity, ed []vdcm.Edge) {
		t.Helper()
		clk.Advance(5 * time.Minute)
		info := &vdcm.DeviceInfo{Name: name, Interfaces: []vdcm.Interface{{Name: "Data1", Addrs: []string{addr[name]}, Kind: vdcm.InterfaceData}}}
		if _, err := app.Apply(ctx, ids[name], vdcm.Inventory{Entities: es, Edges: ed}, info); err != nil {
			t.Fatal(err)
		}
		if _, err := syn.Sync(ctx, ids[name]); err != nil {
			t.Fatal(err)
		}
		// The path engine runs on its own timer: it sees the services between the Syncer and the correlation
		// engine as well as after it.
		if _, err := st.Refresh(ctx, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := eng.RunOnce(ctx, true); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Refresh(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}

	g1 := fmt.Sprintf("233.%d.%d.1", b[0], b[1])
	g2 := fmt.Sprintf("233.%d.%d.2", b[0], b[1])
	key := func(dir vdcm.Direction, group, sender string) []vdcm.Key {
		k := vdcm.Key{Type: vdcm.KeyUDP, Value: "udp:" + group + ":50000", Direction: dir}
		if sender != "" {
			k.Attrs = map[string]string{"sender": sender}
		}
		return []vdcm.Key{k}
	}
	// Device s: two pass-through services; device m: one multiplexer fed by both.
	source := func() ([]vdcm.Entity, []vdcm.Edge) {
		var es []vdcm.Entity
		var ed []vdcm.Edge
		for n, name := range []string{"news", "sport"} {
			id := fmt.Sprint(n + 1)
			group := []string{g1, g2}[n]
			src := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S" + id, Name: "in " + name, Attrs: map[string]any{}}
			isvc := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I" + id, Name: name, Attrs: map[string]any{"serviceId": n + 1, "sourceId": "S" + id, "serviceSystemName": name}}
			osvc := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O" + id, Name: name, Attrs: map[string]any{"sid": n + 1}}
			ots := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T" + id, Name: "out " + name, Keys: key(vdcm.DirOut, group, addr["s"]), Attrs: map[string]any{}}
			es = append(es, src, isvc, osvc, ots)
			ed = append(ed,
				vdcm.Edge{From: src.Ref(), To: isvc.Ref(), Kind: vdcm.EdgeContains},
				vdcm.Edge{From: ots.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeContains},
				vdcm.Edge{From: isvc.Ref(), To: osvc.Ref(), Kind: vdcm.EdgeRoutes})
		}
		return es, ed
	}
	mux := func() ([]vdcm.Entity, []vdcm.Edge) {
		s1 := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S1", Name: "in news", Keys: key(vdcm.DirIn, g1, ""), Attrs: map[string]any{}}
		s2 := vdcm.Entity{Kind: vdcm.KindSource, NativeID: "S2", Name: "in sport", Keys: key(vdcm.DirIn, g2, ""), Attrs: map[string]any{}}
		i1 := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I1", Name: "news", Attrs: map[string]any{"serviceId": 1, "sourceId": "S1", "serviceSystemName": "news"}}
		i2 := vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "I2", Name: "sport", Attrs: map[string]any{"serviceId": 2, "sourceId": "S2", "serviceSystemName": "sport"}}
		o := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "O", Name: "bouquet", Attrs: map[string]any{"sid": 1}}
		ts := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "T", Name: "out bouquet", Attrs: map[string]any{}}
		return []vdcm.Entity{s1, s2, i1, i2, o, ts}, []vdcm.Edge{
			{From: s1.Ref(), To: i1.Ref(), Kind: vdcm.EdgeContains},
			{From: s2.Ref(), To: i2.Ref(), Kind: vdcm.EdgeContains},
			{From: ts.Ref(), To: o.Ref(), Kind: vdcm.EdgeContains},
			{From: i1.Ref(), To: o.Ref(), Kind: vdcm.EdgeRoutes},
			{From: i2.Ref(), To: o.Ref(), Kind: vdcm.EdgeRoutes},
		}
	}

	es, ed := source()
	cycle("s", es, ed)
	es, ed = mux()
	cycle("m", es, ed)
	es, ed = source()
	cycle("s", es, ed) // settle: links and the joined service exist

	var serviceID string
	if err := pool.QueryRow(ctx, `SELECT s.id::text FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id::text=$1 GROUP BY s.id HAVING count(DISTINCT e.vdcm_id) >= 1 ORDER BY s.created_at LIMIT 1`, ids["s"]).Scan(&serviceID); err != nil {
		t.Fatal(err)
	}
	versions := func() (n int) {
		_ = pool.QueryRow(ctx, `SELECT count(*) FROM service_path p JOIN service s ON s.id=p.service_id WHERE s.id::text=$1 OR s.forwarded_to::text=$1`, serviceID).Scan(&n)
		return
	}
	var active int
	_ = pool.QueryRow(ctx, `SELECT count(DISTINCT s.id) FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id::text = ANY($1)`, []string{ids["s"], ids["m"]}).Scan(&active)
	if active != 1 {
		t.Fatalf("the two services of s and the multiplexer must be one service, found %d", active)
	}
	before := versions()
	if before == 0 {
		t.Fatal("the joined service has no path")
	}
	// What is stored: device s plays two inputs to two outputs, each output from its own input: two parallel
	// pass-through lanes, not one that joins both. Device m has both inputs behind one output service: one lane.
	cur, err := st.Get(ctx, serviceID, Selector{})
	if err != nil {
		t.Fatal(err)
	}
	hopsOf := map[string]Hop{}
	for _, stg := range cur.Stages {
		for _, h := range stg.Hops {
			hopsOf[h.VDCM.ID] = h
		}
	}
	hs, hm := hopsOf[ids["s"]], hopsOf[ids["m"]]
	if len(hs.Lanes) != 2 || len(hs.Inputs) != 2 || len(hs.Outputs) != 2 {
		t.Fatalf("device s: want 2 lanes, 2 inputs and 2 outputs, got %+v", hs.Lanes)
	}
	for _, l := range hs.Lanes {
		if !isPassthroughLane(l.ID) || len(l.Inputs) != 1 || len(l.Outputs) != 1 {
			t.Errorf("device s: a lane pairs one input with one output: %+v", l)
		}
	}
	if len(hm.Lanes) != 1 || len(hm.Lanes[0].Inputs) != 2 || len(hm.Lanes[0].Outputs) != 1 {
		t.Fatalf("device m: want one lane with 2 inputs and 1 output, got %+v", hm.Lanes)
	}
	for i := 0; i < 4; i++ {
		es, ed = source()
		cycle("s", es, ed)
		es, ed = mux()
		cycle("m", es, ed)
	}
	if after := versions(); after != before {
		t.Fatalf("an unchanged inventory wrote %d new path versions", after-before)
	}
}
