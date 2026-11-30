//go:build integration

package path

import (
	"encoding/json"
	"net/http/httptest"
	"reflect"
	"sort"
	"testing"
)

// sharedEnv stores the lab case on one device: a loop-through gateway and a descrambling decoder service that read
// the same source TS and input service (they are two services with members in common), so they are one merged
// service.
type sharedEnv struct {
	*itEnv
	gw, dec, src, in string
}

func (e *sharedEnv) ent(v, kind, native, name, proto, attrs string) string {
	return e.id(`INSERT INTO entity (vdcm_id, kind, native_id, name, protocol, attrs) VALUES ($1::uuid,$2,$3,$4,$5,$6::jsonb) RETURNING id::text`,
		v, kind, native+"-"+e.tag, name, proto, attrs)
}

func (e *sharedEnv) edge(from, to, kind string) {
	e.exec(`INSERT INTO entity_edge (from_entity, to_entity, kind) VALUES ($1::uuid,$2::uuid,$3)`, from, to, kind)
}

func (e *sharedEnv) service(name, health string, functions string, members ...string) string {
	id := e.id(`INSERT INTO service (name, anchor_key, functions, health) VALUES ($1,$2,$3::text[],$4) RETURNING id::text`, name, "xd:shared-"+e.tag+"-"+name, functions, health)
	for _, m := range members {
		e.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'')`, id, m)
	}
	e.t.Cleanup(func() { _, _ = e.pool.Exec(e.ctx, `DELETE FROM service WHERE id::text=$1`, id) })
	return id
}

func (e *sharedEnv) getShared(id string, out any) int {
	e.t.Helper()
	req := httptest.NewRequest("GET", "/api/v1/services/"+id+"/shared-path", nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if out != nil && rec.Code == 200 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			e.t.Fatalf("%v\n%s", err, rec.Body)
		}
	}
	return rec.Code
}

func (e *sharedEnv) rawShared(id string) string {
	e.t.Helper()
	req := httptest.NewRequest("GET", "/api/v1/services/"+id+"/shared-path", nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		e.t.Fatalf("%s: %d", id, rec.Code)
	}
	return rec.Body.String()
}

func setupShared(t *testing.T) *sharedEnv {
	e := &sharedEnv{itEnv: setupIT(t)}
	v := e.vdcmA
	e.src = e.ent(v, "source", "hm-src", "HTTP host/halcyon.stsp", "HTTP", `{"metricTS":":25000"}`)
	in := e.ent(v, "input_service", "hm-in", "Halcyon Channel", "HTTP", `{}`)
	e.in = in
	e.edge(e.src, in, "contains")
	// The gateway: the source straight to an output TS.
	lt := e.ent(v, "output_ltts", "hm-lt", "UDP 224.223.222.2:2000", "UDP", `{"metricTS":"224.223.222.2:2000"}`)
	e.edge(e.src, lt, "ts_routes")
	e.gw = e.service("Halcyon Channel", "OK", "{passthrough,protocol_conversion}", e.src, in, lt)
	// The decoder service: a descrambled UDP output and a decoder to SDI.
	ts := e.ent(v, "output_ts", "hm-ts", "UDP 224.223.222.1:2000", "UDP", `{"metricTS":"224.223.222.1:2000"}`)
	svc := e.ent(v, "output_service", "hm-os", "Halcyon Channel", "", `{"upstreamKind":"descrambled","blocks":["descrambling"]}`)
	proc := e.ent(v, "processing_service", "hm-proc", "Halcyon Channel", "", `{"family":"decode","processingType":"Decode","blocks":["decoding"]}`)
	sdi := e.ent(v, "decode_output", "hm-sdi", "SDI3", "SDI", `{}`)
	e.edge(ts, svc, "contains")
	e.edge(in, svc, "routes")
	e.edge(in, proc, "processes")
	e.edge(proc, sdi, "processes")
	e.dec = e.service("Halcyon Channel", "OK", "{decode,protocol_conversion}", e.src, in, ts, svc, proc, sdi)
	return e
}

type sharedJSON struct {
	ServiceID string `json:"serviceId"`
	Label     string `json:"label"`
	Branches  int    `json:"branches"`
	Omitted   int    `json:"omitted"`
	Services  []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Health string `json:"health"`
	} `json:"services"`
	Skipped []SharedSkipped `json:"skipped"`
	Stages  []Stage         `json:"stages"`
	Edges   []Edge          `json:"edges"`
}

func TestSharedPathMergesServicesOfOneInput(t *testing.T) {
	e := setupShared(t)
	// The own path of each service, before.
	own := func(id string) string {
		st, err := e.store.Current(e.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return st.Hash
	}
	gwHash, decHash := own(e.gw), own(e.dec)

	var s sharedJSON
	if code := e.getShared(e.dec, &s); code != 200 {
		t.Fatalf("%d", code)
	}
	// The canonical id is the smallest member id, whichever member was asked for.
	canon := e.dec
	if e.gw < canon {
		canon = e.gw
	}
	got := []string{}
	for _, x := range s.Services {
		got = append(got, x.ID)
	}
	sort.Strings(got)
	want := []string{e.dec, e.gw}
	sort.Strings(want)
	if s.ServiceID != canon || !reflect.DeepEqual(got, want) {
		t.Fatalf("services: %+v, canonical id %s", s.Services, s.ServiceID)
	}
	if s.Label != "Halcyon Channel" || s.Omitted != 0 || len(s.Skipped) != 0 {
		t.Fatalf("label %q omitted %d skipped %+v", s.Label, s.Omitted, s.Skipped)
	}
	if len(s.Stages) != 1 || len(s.Stages[0].Hops) != 1 {
		t.Fatalf("stages: %+v", s.Stages)
	}
	h := s.Stages[0].Hops[0]
	kinds := []string{}
	for _, l := range h.Lanes {
		kinds = append(kinds, l.Kind)
	}
	if len(kinds) != 3 || kinds[0] != OriginPassthrough || kinds[1] != OriginDescrambled || kinds[2] != OriginDecoded || s.Branches != 3 {
		t.Fatalf("lanes %v, branches %d", kinds, s.Branches)
	}
	if len(h.Inputs) != 1 || len(h.Inputs[0].Services) != 2 {
		t.Errorf("the shared source is one input owned by both services: %+v", h.Inputs)
	}
	// The same from the other member's side: the same picture, byte for byte.
	if a, b := e.rawShared(e.dec), e.rawShared(e.gw); a == "" || a != b {
		t.Fatalf("both ids must give one picture\n%s\n%s", a, b)
	}
	// The services' own paths did not change, and nothing was stored for the view.
	if own(e.gw) != gwHash || own(e.dec) != decHash {
		t.Error("the whole-input view must not touch a service's own path")
	}
	if n := e.count(`SELECT count(*) FROM service_path WHERE service_id::text IN ($1,$2)`, e.gw, e.dec); n != 2 {
		t.Errorf("one stored version per service, got %d rows", n)
	}

	// Errors.
	if code := e.getShared("00000000-0000-0000-0000-000000000000", nil); code != 404 {
		t.Errorf("unknown: %d", code)
	}
	if code := e.getShared("nope", nil); code != 404 {
		t.Errorf("malformed: %d", code)
	}
	req := httptest.NewRequest("GET", "/api/v1/services/"+e.dec+"/shared-path", nil)
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 401 {
		t.Errorf("no session: %d", rec.Code)
	}

	// A retired sibling drops out of the view.
	e.exec(`UPDATE service SET retired_at=now() WHERE id::text=$1`, e.gw)
	var alone sharedJSON
	if code := e.getShared(e.dec, &alone); code != 200 || len(alone.Services) != 1 || alone.Branches != 2 || alone.ServiceID != e.dec {
		t.Fatalf("alone: %d %+v", code, alone)
	}
	if code := e.getShared(e.gw, nil); code != 404 {
		t.Errorf("a retired service has no view: %d", code)
	}
}

func TestSharedPathCapKeepsTheAlarmingServices(t *testing.T) {
	e := setupShared(t)
	// Ten more gateways on the same source; the last one is in alarm.
	for i := 0; i < 10; i++ {
		n := itoa(i)
		lt := e.ent(e.vdcmA, "output_ltts", "x-lt"+n, "UDP 224.9.9."+n+":2000", "UDP", `{"metricTS":"224.9.9.`+n+`:2000"}`)
		e.edge(e.src, lt, "ts_routes")
		health := "OK"
		if i == 9 {
			health = "ALARM"
		}
		e.service("Extra "+n, health, "{passthrough}", e.src, e.in, lt)
	}
	var s sharedJSON
	if code := e.getShared(e.dec, &s); code != 200 {
		t.Fatalf("%d", code)
	}
	if len(s.Services) != MaxSharedServices || s.Omitted != 12-MaxSharedServices {
		t.Fatalf("%d services, %d omitted", len(s.Services), s.Omitted)
	}
	found := false
	for _, x := range s.Services {
		if x.Name == "Extra 9" && x.Health == "ALARM" {
			found = true
		}
	}
	if !found {
		t.Errorf("the alarming service must be in the picture: %+v", s.Services)
	}
}
