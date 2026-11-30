//go:build integration

package path

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

// backupEnv stores the lab case of a backup service: device Source sends FIESTA and Jackpot; xCoder 01 takes FIESTA as
// the main input and the Jackpot stream as the TS backup input of it. FIESTA holds the backup input as a source, Jackpot
// as a receiver (the correlation does not join the two, they stay two services). Jackpot's path is the Source gateway and
// a receive-only end stage; FIESTA's is Source and xCoder 01.
type backupEnv struct {
	*sharedEnv
	vSrc, vX        string
	fiesta, jeo     string
	fiestaTS, jeoTS string // output TS of Source
	xSrc, viaB      string // the main input and the backup input of xCoder 01
}

type backupJSON struct {
	ServiceID      string          `json:"serviceId"`
	Omitted        int             `json:"omitted"`
	BackupsOmitted int             `json:"backupsOmitted"`
	Backups        []SharedBackup  `json:"backups"`
	Skipped        []SharedSkipped `json:"skipped"`
	Services       []struct {
		ID string `json:"id"`
	} `json:"services"`
	Stages     []Stage      `json:"stages"`
	Edges      []Edge       `json:"edges"`
	Unresolved []Unresolved `json:"unresolved"`
}

func (e *backupEnv) device(name, host string) string {
	id := e.id(`INSERT INTO vdcm (name, mgmt_host, rest_state, health) VALUES ($1,$2,'up','OK') RETURNING id::text`, name+"-"+e.tag, host)
	e.t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM vdcm WHERE id::text=$1`, id) })
	return id
}

func (e *backupEnv) link(from, to, addr string) {
	e.exec(`INSERT INTO link (from_entity, to_entity, rule, confidence, status, explanation) VALUES ($1::uuid,$2::uuid,'udp',0.99,'auto',$3::jsonb)`,
		from, to, `{"evidence":[{"rule":"udp","key":"udp:`+addr+`","confidence":0.99}],"resolution":"single","candidates":1}`)
}

// gateway adds a pass-through gateway on a device and returns the source, the input service, the output service and the TS.
func (e *backupEnv) gateway(v, tag, addrIn, addrOut string) (src, in, svc, ts string) {
	src = e.ent(v, "source", tag+"-src", "IN", "UDP", `{"metricTS":"`+addrIn+`"}`)
	in = e.ent(v, "input_service", tag+"-in", tag, "", `{}`)
	svc = e.ent(v, "output_service", tag+"-svc", tag, "", `{"blocks":["passthrough"]}`)
	ts = e.ent(v, "output_ts", tag+"-ts", "OUT", "UDP", `{"metricTS":"`+addrOut+`"}`)
	e.edge(src, in, "contains")
	e.edge(in, svc, "routes")
	e.edge(ts, svc, "contains")
	return
}

func (e *backupEnv) member(service, entity, role string) {
	e.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,$3)`, service, entity, role)
}

// backup adds a backup service on top of the case: a gateway on Source that sends addr, a backup input of xCoder 01
// that FIESTA holds as a source and the new service as a receiver, the ts_backup edge with the given index and flag.
func (e *backupEnv) backup(tag, addr string, index int, active bool) (svc string) {
	src, in, osvc, ts := e.gateway(e.vSrc, tag, "233.31.0."+itoa(index)+":50000", addr)
	b := e.ent(e.vX, "source", tag+"-b", "IN", "UDP", `{"metricTS":"`+addr+`"}`)
	bin := e.ent(e.vX, "input_service", tag+"-bin", tag, "", `{}`)
	e.edge(b, bin, "contains")
	e.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind, active, attrs) VALUES ($1::uuid,$2::uuid,'ts_backup',$3,$4::jsonb)`,
		e.xSrc, b, active, `{"index":`+itoa(index)+`}`)
	e.link(ts, b, addr)
	svc = e.service(tag, "OK", "{passthrough}", src, in, osvc, ts)
	e.member(svc, b, "receiver")
	e.member(svc, bin, "receiver")
	e.member(e.fiesta, b, "source")
	return svc
}

func setupBackup(t *testing.T, active bool) *backupEnv {
	e := &backupEnv{sharedEnv: &sharedEnv{itEnv: setupIT(t)}}
	e.vSrc = e.device("bk-source", "10.250.1."+itoa(1+len(e.tag)))
	e.vX = e.device("bk-xcoder", "10.250.2."+itoa(1+len(e.tag)))
	fSrc, fIn, fSvc, fTS := e.gateway(e.vSrc, "f", "233.31.0.1:50000", "233.30.1.3:50000")
	jSrc, jIn, jSvc, jTS := e.gateway(e.vSrc, "j", "233.31.0.2:50000", "233.30.1.4:50000")
	e.fiestaTS, e.jeoTS = fTS, jTS
	xSrc, xIn, xSvc, xTS := e.gateway(e.vX, "x", "233.30.1.3:50000", "235.1.1.1:50000")
	e.xSrc = xSrc
	e.link(fTS, xSrc, "233.30.1.3:50000")
	e.fiesta = e.service("FIESTA", "OK", "{passthrough}", fSrc, fIn, fSvc, fTS, xSrc, xIn, xSvc, xTS)
	e.jeo = e.service("Jackpot", "OK", "{passthrough}", jSrc, jIn, jSvc, jTS)
	// The backup input B: a source of xCoder 01, taken as the TS backup of the main input.
	e.viaB = e.ent(e.vX, "source", "xb", "IN", "UDP", `{"metricTS":"233.30.1.4:50000"}`)
	bIn := e.ent(e.vX, "input_service", "xb-in", "Jackpot", "", `{}`)
	e.edge(e.viaB, bIn, "contains")
	e.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind, active, attrs) VALUES ($1::uuid,$2::uuid,'ts_backup',$3,'{"index":1}'::jsonb)`, xSrc, e.viaB, active)
	e.link(jTS, e.viaB, "233.30.1.4:50000")
	e.member(e.fiesta, e.viaB, "source")
	e.member(e.jeo, e.viaB, "receiver")
	e.member(e.jeo, bIn, "receiver")
	return e
}

func (e *backupEnv) shared(id string) (backupJSON, string) {
	e.t.Helper()
	var s backupJSON
	if code := e.getShared(id, &s); code != 200 {
		e.t.Fatalf("shared %s: %d", id, code)
	}
	return s, e.rawShared(id)
}

func (e *backupEnv) hash(id string) string {
	e.t.Helper()
	st, err := e.store.Current(e.ctx, id)
	if err != nil {
		e.t.Fatal(err)
	}
	return st.Hash
}

// drawsOutput reports whether a hop of the path JSON has the entity as an output (a marker may name it as a candidate).
func drawsOutput(t *testing.T, raw, entity string) bool {
	t.Helper()
	var p struct {
		Stages []Stage `json:"stages"`
	}
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		t.Fatal(err)
	}
	for _, st := range p.Stages {
		for _, h := range st.Hops {
			for _, n := range h.Outputs {
				if n.Entity.EntityID == entity {
					return true
				}
			}
		}
	}
	return false
}

func (s backupJSON) hop(t *testing.T, stage int, vdcm string) Hop {
	t.Helper()
	for _, st := range s.Stages {
		if st.Index != stage {
			continue
		}
		for _, h := range st.Hops {
			if strings.HasPrefix(h.VDCM.Name, vdcm) {
				return h
			}
		}
	}
	t.Fatalf("no hop %s at stage %d", vdcm, stage)
	return Hop{}
}

func (s backupJSON) output(h Hop, entity string) Node {
	for _, n := range h.Outputs {
		if n.Entity.EntityID == entity {
			return n
		}
	}
	return Node{}
}

func TestSharedBackupOnStandbyIsDrawnInactiveWithItsHealth(t *testing.T) {
	e := setupBackup(t, false)
	e.exec(`UPDATE service SET health='ALARM' WHERE id::text=$1`, e.jeo)
	e.exec(`INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, state)
		VALUES ($1::uuid,'vdcm',$2,'TS Loss','critical','loss',$3::uuid,$4,'open')`, e.vSrc, "bk-j-"+e.tag, e.jeoTS, e.clk.Now())
	fiestaHash, jeoHash := e.hash(e.fiesta), e.hash(e.jeo)

	// FIESTA has no merged group; the endpoint answers for a single service all the same.
	s, raw := e.shared(e.fiesta)
	if s.ServiceID != e.fiesta || len(s.Services) != 1 || s.Services[0].ID != e.fiesta {
		t.Fatalf("services %+v", s.Services)
	}
	if len(s.Backups) != 1 || s.Backups[0] != (SharedBackup{ServiceID: e.jeo, Name: "Jackpot", Health: "ALARM", Active: false, ViaEntityID: e.viaB}) {
		t.Fatalf("backups %+v", s.Backups)
	}
	if len(s.Skipped) != 0 || s.BackupsOmitted != 0 || strings.Contains(raw, "backupsOmitted") {
		t.Fatalf("skipped %+v omitted %d", s.Skipped, s.BackupsOmitted)
	}
	if len(s.Stages) != 2 {
		t.Fatalf("stages %d", len(s.Stages))
	}
	src := s.hop(t, 1, "bk-source")
	if len(src.Services) != 2 {
		t.Errorf("Source is one card owned by both: %v", src.Services)
	}
	out := s.output(src, e.jeoTS)
	if len(out.Services) != 1 || out.Services[0] != e.jeo || out.Active || out.Health != HealthAlarm || !out.RootCause || out.AlarmCount != 1 {
		t.Errorf("the chain's output on standby keeps its alarm and is not active: %+v", out)
	}
	if f := s.output(src, e.fiestaTS); !f.Active || f.Health != HealthOK || len(f.Services) != 1 || f.Services[0] != e.fiesta {
		t.Errorf("FIESTA's own output: %+v", f)
	}
	x := s.hop(t, 2, "bk-xcoder")
	if x.Health != HealthOK || len(x.Services) != 1 || x.Services[0] != e.fiesta {
		t.Errorf("a problem of the standby chain is not a fault of FIESTA's card: %+v", x)
	}
	var wire *Edge
	for i, ed := range s.Edges {
		if ed.ToEntity == e.viaB {
			wire = &s.Edges[i]
		}
	}
	if wire == nil || wire.FromEntity != e.jeoTS || wire.Active || len(wire.Services) != 1 || wire.Services[0] != e.jeo {
		t.Errorf("wire into the backup input: %+v", wire)
	}
	for _, u := range s.Unresolved {
		if u.Entity == e.viaB && u.Reason == ReasonUnmatched {
			t.Errorf("the backup input is fed by the chain, not by something unknown: %+v", u)
		}
	}

	// Nothing is stored for the view: both services' own paths are what they were, FIESTA's plain path has no chain.
	if e.hash(e.fiesta) != fiestaHash || e.hash(e.jeo) != jeoHash {
		t.Error("the composition must not store anything")
	}
	if plain := e.plainPath(e.fiesta); strings.Contains(plain, `"services"`) || drawsOutput(t, plain, e.jeoTS) {
		t.Error("the plain path of FIESTA must not carry the chain")
	}
	// Asked from the other side, the backup service's picture is its own (it is nobody's main).
	js, jraw := e.shared(e.jeo)
	if len(js.Backups) != 0 || strings.Contains(jraw, `"backups"`) {
		t.Errorf("a backup service has no backup of its own here: %+v", js.Backups)
	}
}

func (e *backupEnv) plainPath(id string) string {
	e.t.Helper()
	req := httptest.NewRequest("GET", "/api/v1/services/"+id+"/path", nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		e.t.Fatalf("path %s: %d", id, rec.Code)
	}
	return rec.Body.String()
}

func TestSharedBackupOnAirKeepsItsOwnActivity(t *testing.T) {
	e := setupBackup(t, true)
	s, _ := e.shared(e.fiesta)
	if len(s.Backups) != 1 || !s.Backups[0].Active || s.Backups[0].ViaEntityID != e.viaB {
		t.Fatalf("backups %+v", s.Backups)
	}
	src := s.hop(t, 1, "bk-source")
	if out := s.output(src, e.jeoTS); !out.Active || len(out.Services) != 1 || out.Services[0] != e.jeo {
		t.Errorf("a chain on air is drawn with its own activity: %+v", out)
	}
	for _, ed := range s.Edges {
		if ed.ToEntity == e.viaB && !ed.Active {
			t.Errorf("wire of a chain on air: %+v", ed)
		}
	}
}

func TestSharedBackupsAreCappedAtFive(t *testing.T) {
	e := setupBackup(t, false)
	var extra []string
	for i := 2; i <= 6; i++ {
		extra = append(extra, e.backup("bk"+itoa(i), "233.30.2."+itoa(i)+":50000", i, false))
	}
	s, _ := e.shared(e.fiesta)
	if len(s.Backups) != MaxBackupChains || s.BackupsOmitted != 1 {
		t.Fatalf("%d backups, %d omitted: %+v", len(s.Backups), s.BackupsOmitted, s.Backups)
	}
	// The order is the backup index: Jackpot (1) and the first four extras; the last one is counted.
	want := []string{e.jeo, extra[0], extra[1], extra[2], extra[3]}
	for i, b := range s.Backups {
		if b.ServiceID != want[i] {
			t.Errorf("backup %d is %s, want %s", i, b.ServiceID, want[i])
		}
	}
	for _, id := range []string{extra[4]} {
		if strings.Contains(e.rawShared(e.fiesta), id) {
			t.Errorf("the omitted backup %s is in the answer", id)
		}
	}
	if len(s.Skipped) != 0 {
		t.Errorf("skipped %+v", s.Skipped)
	}
}

func TestSharedRetiredBackupIsNotDrawn(t *testing.T) {
	e := setupBackup(t, false)
	plain := func() string {
		_, raw := e.shared(e.fiesta)
		return raw
	}
	if raw := plain(); !strings.Contains(raw, `"backups"`) {
		t.Fatal("the backup is drawn before it is retired")
	}
	e.exec(`UPDATE service SET retired_at=now() WHERE id::text=$1`, e.jeo)
	s, raw := e.shared(e.fiesta)
	if len(s.Backups) != 0 || strings.Contains(raw, `"backups"`) || drawsOutput(t, raw, e.jeoTS) || len(s.Skipped) != 0 {
		t.Errorf("a retired backup service is not drawn: %+v %+v", s.Backups, s.Skipped)
	}
	// FIESTA is what it is without any relation: Source and xCoder, the marker for the input nobody feeds.
	if len(s.Stages) != 2 || len(s.hop(t, 1, "bk-source").Services) != 1 {
		t.Errorf("stages %+v", s.Stages)
	}
}

// A service with neither a group nor a relation gets exactly the composition of its own stored path; a same-programme
// backup (both inputs in the service itself) is no relation.
func TestSharedWithoutRelationIsTheServicesOwnPath(t *testing.T) {
	e := setupBackup(t, false)
	v := e.device("bk-same", "10.250.3."+itoa(1+len(e.tag)))
	src, in, svc, ts := e.gateway(v, "s", "233.32.0.1:50000", "233.32.0.9:50000")
	srcB := e.ent(v, "source", "s-b", "IN", "UDP", `{"metricTS":"233.32.0.2:50000"}`)
	e.edge(src, srcB, "ts_backup")
	same := e.service("Same", "OK", "{passthrough}", src, in, svc, ts, srcB)
	for _, id := range []string{same, e.jeo} {
		s, raw := e.shared(id)
		if strings.Contains(raw, `"backups"`) || strings.Contains(raw, "backupsOmitted") || s.Backups != nil {
			t.Fatalf("%s: no relation, no envelope field", id)
		}
		st, err := e.store.Current(e.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := Union([]sharedPart{{ID: id, Graph: st.Graph}})
		got := Graph{Stages: s.Stages, Edges: s.Edges, Unresolved: s.Unresolved}
		a, _ := json.Marshal(want)
		b, _ := json.Marshal(got)
		if string(a) != string(b) {
			t.Errorf("%s: the picture is the service's own path\n%s\n%s", id, a, b)
		}
	}
}
