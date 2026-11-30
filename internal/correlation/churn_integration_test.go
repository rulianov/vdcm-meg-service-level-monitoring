//go:build integration

package correlation

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// fiestaLab is the FIESTA/Jackpot shape of the lab (2026-11-13) as the discovery stores it. The Source device (src) sends
// the FIESTA chain on 233.30.1.3 and the Jackpot chain on 233.30.1.4. xCoder 01 (xc) takes FIESTA as the main input TS, has
// the TS backup 233.30.1.4 (which carries Jackpot: an input service Jackpot that routes nowhere), loops the main TS
// through to 234.99.1.2 and has an output service, fed by the FIESTA input, on 234.99.1.1. outName is the name the device
// gives that output service: "FIESTA" while the main is on air, "Jackpot" once the backup TS carries (the output
// service follows the carrying leg, guide p.1003).
func fiestaLab(r *rig, outName string) (src, xc labInv) {
	chainInv(&src, "F", "FIESTA", 1, uk(vdcm.DirOut, r.group(3), "172.16.1.1"))
	chainInv(&src, "J", "Jackpot", 1, uk(vdcm.DirOut, r.group(4), "172.16.1.1"))
	in := func(id, name, group string) vdcm.Entity {
		return vdcm.Entity{Kind: vdcm.KindSource, NativeID: "X" + id, Name: name, Protocol: "UDP",
			Keys: []vdcm.Key{{Type: vdcm.KeyUDP, Value: "udp:" + group + ":50000", Direction: vdcm.DirIn}}, Attrs: map[string]any{}}
	}
	is := func(id, name string) vdcm.Entity {
		return vdcm.Entity{Kind: vdcm.KindInputService, NativeID: "XI" + id, Name: name, Attrs: map[string]any{"serviceId": 1, "sourceId": "X" + id, "serviceSystemName": name}}
	}
	x3, x4 := in("F", "UDP 233.30.1.3:50000", r.group(3)), in("J", "UDP 233.30.1.4:50000", r.group(4))
	isF, isJ := is("F", "FIESTA"), is("J", "Jackpot")
	ltts := vdcm.Entity{Kind: vdcm.KindOutputLTTS, NativeID: "LT", Name: "UDP 234.99.1.2:50000", Protocol: "UDP", Attrs: map[string]any{},
		Keys: []vdcm.Key{{Type: vdcm.KeyUDP, Value: "udp:234.99.1.2:50000", Direction: vdcm.DirOut}}}
	oS := vdcm.Entity{Kind: vdcm.KindOutputService, NativeID: "OS", Name: outName, Attrs: map[string]any{"sid": 1}}
	tS := vdcm.Entity{Kind: vdcm.KindOutputTS, NativeID: "TS", Name: "UDP 234.99.1.1:50000", Protocol: "UDP", Attrs: map[string]any{},
		Keys: []vdcm.Key{{Type: vdcm.KeyUDP, Value: "udp:234.99.1.1:50000", Direction: vdcm.DirOut}}}
	xc.es = []vdcm.Entity{x3, x4, isF, isJ, ltts, oS, tS}
	e := func(from, to vdcm.Entity, k vdcm.EdgeKind) vdcm.Edge {
		return vdcm.Edge{From: from.Ref(), To: to.Ref(), Kind: k}
	}
	xc.ed = []vdcm.Edge{e(x3, isF, vdcm.EdgeContains), e(x4, isJ, vdcm.EdgeContains), e(x3, ltts, vdcm.EdgeTSRoutes),
		e(x3, x4, vdcm.EdgeTSBackup), e(tS, oS, vdcm.EdgeContains), e(isF, oS, vdcm.EdgeRoutes)}
	return src, xc
}

// cycle is one inventory of both devices and the correlation run that follows, as the monitor does it: the Syncer of
// each device writes, then the engine joins. It returns what they created and retired.
func (r *rig) cycle(src, xc labInv) (created, retired int) {
	r.t.Helper()
	for _, d := range []struct {
		name string
		inv  labInv
	}{{"src", src}, {"xc", xc}} {
		r.clk.Advance(60e9)
		devMu.Lock()
		dev := devInfo[r.ids[d.name]]
		devMu.Unlock()
		if _, err := r.app.Apply(r.ctx, r.ids[d.name], vdcm.Inventory{Entities: d.inv.es, Edges: d.inv.ed}, dev); err != nil {
			r.t.Fatal(err)
		}
		res, err := r.syn.Sync(r.ctx, r.ids[d.name])
		if err != nil {
			r.t.Fatal(err)
		}
		created, retired = created+res.Created, retired+res.Retired
	}
	res := r.run()
	return created + res.ServicesCreated, retired + res.ServicesRetired
}

// liveServices lists the live services of the two devices: id -> name, and name -> member kinds and names for a message.
func (r *rig) liveServices() map[string]string {
	r.t.Helper()
	rows, err := r.pool.Query(r.ctx, `SELECT s.id::text, s.name FROM service s WHERE s.retired_at IS NULL AND s.id IN (
		SELECT m.service_id FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE e.vdcm_id::text = ANY($1))`, []string{r.ids["src"], r.ids["xc"]})
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, name string
		_ = rows.Scan(&id, &name)
		out[id] = name
	}
	return out
}

// holder is the live service that holds the entity of a device, found by native id.
func (r *rig) holder(dev, native string) (id string) {
	r.t.Helper()
	_ = r.pool.QueryRow(r.ctx, `SELECT s.id::text FROM service s JOIN service_member m ON m.service_id=s.id JOIN entity e ON e.id=m.entity_id
		WHERE s.retired_at IS NULL AND e.vdcm_id::text=$1 AND e.native_id=$2 AND m.role <> $3 ORDER BY s.created_at LIMIT 1`, r.ids[dev], native, service.RoleReceiver).Scan(&id)
	return id
}

func (r *rig) roleOf(svc, dev, native string) (role string) {
	_ = r.pool.QueryRow(r.ctx, `SELECT m.role FROM service_member m JOIN entity e ON e.id=m.entity_id WHERE m.service_id::text=$1 AND e.vdcm_id::text=$2 AND e.native_id=$3`,
		svc, r.ids[dev], native).Scan(&role)
	return
}

func (r *rig) groupsRig() *rig {
	r.device("src", "172.16.1.1")
	r.device("xc", "172.16.2.1")
	r.setModel("groups")
	return r
}

// Regression (lab, 2026-11-13): the owner switched xCoder 01 to the TS backup (Jackpot). The device renamed the output
// service of FIESTA to "Jackpot"; the leg join took that name for the programme of the owner, merged the Jackpot chain
// of the Source device into FIESTA's service (named Jackpot by the correlation), and from then on every inventory made
// the Syncer split that service (a new service for the component that lost the delivery vote) and the correlation
// merge it back: a new service id, health UNKNOWN and a path of version 1 for 15 seconds, every 5 minutes.
func TestSwitchToTheBackupTSKeepsTheServicesApart(t *testing.T) {
	r := newRig(t).groupsRig()
	src, xc := fiestaLab(r, "FIESTA")
	r.cycle(src, xc)
	r.cycle(src, xc)
	before := r.liveServices()
	fiesta, jeo := r.holder("src", "OF"), r.holder("src", "OJ")
	if len(before) != 2 || fiesta == "" || jeo == "" || fiesta == jeo {
		t.Fatalf("before the switch: %v", before)
	}
	if r.holder("xc", "LT") != fiesta || r.holder("xc", "OS") != fiesta {
		t.Fatalf("FIESTA's service does not hold the xCoder side: %v", before)
	}

	// The switch: the device renames the output service to the programme that is on air.
	src, xc = fiestaLab(r, "Jackpot")
	for i := 0; i < 4; i++ {
		created, retired := r.cycle(src, xc)
		if created != 0 || retired != 0 {
			t.Fatalf("cycle %d after the switch created %d and retired %d services", i, created, retired)
		}
		if got := r.liveServices(); !reflect.DeepEqual(got, before) {
			t.Fatalf("cycle %d: services %v, were %v", i, got, before)
		}
	}
	if r.holder("src", "OJ") == fiesta || r.roleOf(fiesta, "src", "OJ") != "" || r.roleOf(fiesta, "src", "IJ") != "" {
		t.Errorf("the Jackpot chain is a member of FIESTA's service")
	}
	if got := before[fiesta]; got != "FIESTA" {
		t.Errorf("FIESTA's service is named %q", got)
	}
	if r.roleOf(fiesta, "xc", "OS") != service.RoleOutput || r.roleOf(fiesta, "xc", "XJ") != service.RoleLeg {
		t.Errorf("xCoder members of FIESTA: output %q, backup TS %q", r.roleOf(fiesta, "xc", "OS"), r.roleOf(fiesta, "xc", "XJ"))
	}
	if r.roleOf(jeo, "xc", "XJ") != service.RoleReceiver || r.roleOf(jeo, "xc", "XIJ") != service.RoleReceiver {
		t.Errorf("Jackpot's receivers on the xCoder: TS %q, input service %q", r.roleOf(jeo, "xc", "XJ"), r.roleOf(jeo, "xc", "XIJ"))
	}
}

// The stored service of the lab already holds both chains (the merge above happened before the fix) and is named
// Jackpot. It is split once, the oldest row stays with FIESTA (it holds most of FIESTA's delivery), the Jackpot chain
// gets a row of its own, the name is FIESTA again and nothing is created or retired by the cycles that follow.
func TestTheStoredLumpOfTheLabSettlesOnceAndKeepsFIESTA(t *testing.T) {
	r := newRig(t).groupsRig()
	src, xc := fiestaLab(r, "Jackpot")
	r.cycle(src, xc)
	r.cycle(src, xc)
	fiesta := r.holder("src", "OF")
	// Put the Jackpot chain and the xCoder's receivers into FIESTA's row, as the lab has it, and name it after the backup.
	r.exec(`INSERT INTO service_member (service_id, entity_id, role) SELECT $1::uuid, m.entity_id, m.role FROM service_member m JOIN service s ON s.id=m.service_id
		WHERE s.retired_at IS NULL AND s.id <> $1::uuid AND m.service_id IN (SELECT service_id FROM service_member sm JOIN entity e ON e.id=sm.entity_id WHERE e.vdcm_id::text = ANY($2))
		ON CONFLICT DO NOTHING`, fiesta, []string{r.ids["src"], r.ids["xc"]})
	r.exec(`UPDATE service SET retired_at=now(), forwarded_to=$1::uuid WHERE retired_at IS NULL AND id <> $1::uuid AND id IN (SELECT service_id FROM service_member sm JOIN entity e ON e.id=sm.entity_id WHERE e.vdcm_id::text = ANY($2))`, fiesta, []string{r.ids["src"], r.ids["xc"]})
	r.exec(`UPDATE service SET name='Jackpot' WHERE id=$1::uuid`, fiesta)
	if got := r.liveServices(); len(got) != 1 || r.roleOf(fiesta, "src", "OJ") != service.RoleOutput {
		t.Fatalf("the lump is not there: %v", got)
	}

	var settled map[string]string
	for i := 0; i < 5; i++ {
		created, retired := r.cycle(src, xc)
		t.Logf("cycle %d: created %d retired %d", i, created, retired)
		if i == 2 {
			settled = r.liveServices()
		}
		if i > 2 && (created != 0 || retired != 0) {
			t.Fatalf("cycle %d still created %d and retired %d services", i, created, retired)
		}
		if i > 2 && !reflect.DeepEqual(r.liveServices(), settled) {
			t.Fatalf("cycle %d changed the services: %v", i, r.liveServices())
		}
	}
	got := r.liveServices()
	if len(got) != 2 || got[fiesta] != "FIESTA" {
		t.Fatalf("services %v, want FIESTA on the stored row %s and Jackpot", got, fiesta)
	}
	jeo := r.holder("src", "OJ")
	if jeo == fiesta || got[jeo] != "Jackpot" || r.roleOf(fiesta, "src", "OJ") != "" {
		t.Errorf("Jackpot chain: service %s %q", jeo, got[jeo])
	}
	// Nothing was retired for good without a trace: every retired row of the two devices points to a live service.
	if n := r.count(`SELECT count(*) FROM service s WHERE s.retired_at IS NOT NULL AND s.forwarded_to IS NULL AND s.anchor_key LIKE ANY($1)`,
		[]string{r.ids["src"] + ":%", r.ids["xc"] + ":%"}); n != 0 {
		t.Errorf("%d retired services have no forward", n)
	}
}

// A service that the engine merges into another is forwarded to it even when the survivor still carries a stale
// derived name: the old id of a transient or merged row redirects to the survivor instead of opening a dead row.
// (The lab: the survivor was named Jackpot, the rows merged into it FIESTA; they were retired with no forward.)
func TestAMergedRowIsForwardedWhateverTheSurvivorIsCalled(t *testing.T) {
	r := newRig(t).groupsRig()
	src, xc := fiestaLab(r, "FIESTA")
	r.applyInv("src", src) // one row per device service, the engine has not joined them yet
	r.applyInv("xc", xc)
	keeper := r.holder("src", "OF") // the older row of FIESTA's two stays
	r.exec(`UPDATE service SET name='Jackpot' WHERE id=$1::uuid`, keeper)
	r.run()
	var forwarded int
	_ = r.pool.QueryRow(r.ctx, `SELECT count(*) FROM service WHERE retired_at IS NOT NULL AND forwarded_to=$1::uuid`, keeper).Scan(&forwarded)
	if forwarded == 0 || r.count(`SELECT count(*) FROM service s WHERE s.retired_at IS NOT NULL AND s.forwarded_to IS NULL AND s.anchor_key LIKE ANY($1)`,
		[]string{r.ids["src"] + ":%", r.ids["xc"] + ":%"}) != 0 {
		t.Errorf("rows forwarded to the survivor: %d; retired without a forward: see trace\n%s", forwarded, r.trace())
	}
	if got := r.liveServices()[keeper]; got != "FIESTA" {
		t.Errorf("the survivor is named %q, want the computed name FIESTA", got)
	}
}

func (r *rig) exec(q string, args ...any) {
	r.t.Helper()
	if _, err := r.pool.Exec(r.ctx, q, args...); err != nil {
		r.t.Fatal(err)
	}
}

// trace is a readable dump of the live services of the two devices, for a failing test.
func (r *rig) trace() string {
	rows, err := r.pool.Query(r.ctx, `SELECT s.id::text, s.name, s.anchor_key,
		(SELECT string_agg(v.name || ':' || e.kind || ':' || e.name || ':' || m.role, ' | ' ORDER BY v.name, e.kind, e.name)
		   FROM service_member m JOIN entity e ON e.id=m.entity_id JOIN vdcm v ON v.id=e.vdcm_id WHERE m.service_id=s.id)
		FROM service s WHERE s.retired_at IS NULL AND s.id IN (SELECT m2.service_id FROM service_member m2 JOIN entity e2 ON e2.id=m2.entity_id WHERE e2.vdcm_id::text = ANY($1))
		ORDER BY s.name, s.id`, []string{r.ids["src"], r.ids["xc"]})
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	var sb strings.Builder
	for rows.Next() {
		var id, name, anchor, mem string
		_ = rows.Scan(&id, &name, &anchor, &mem)
		fmt.Fprintf(&sb, "  %s %q\n     %s\n", id[:8], name, strings.ReplaceAll(mem, r.tag, ""))
	}
	return sb.String()
}
