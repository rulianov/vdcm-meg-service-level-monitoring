//go:build integration

package query

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/netendpoint"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

const netSentinel = "SENTINEL-DO-NOT-SHOW"

// setupNet is a device with two services: an SRT caller input routed to a RIST listener output, and a UDP pass-through.
// The attributes are the ones the adapter writes (netendpoint.Set). The SRT source also carries the sentinel in the
// attributes that held a secret before this feature (streamId); the new field must not carry it.
func setupNet(t *testing.T) *env {
	t.Helper()
	d := os.Getenv("VDCM_TEST_DATABASE_URL")
	if d == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	tag := hex.EncodeToString(b)
	clk := clock.NewFake(time.Now())
	var vid string
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, health) VALUES ($1,$2,8443,'up','OK') RETURNING id::text`,
		"qn-"+tag, fmt.Sprintf("10.253.%d.%d", b[0], b[1])).Scan(&vid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM service WHERE anchor_key LIKE $1`, vid+":%")
		_, _ = pool.Exec(ctx, `DELETE FROM event WHERE vdcm_id::text=$1`, vid)
		_, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, vid)
	})

	ent := func(k vdcm.Kind, id, name, proto string, attrs map[string]any) vdcm.Entity {
		return vdcm.Entity{Kind: k, NativeID: id, Name: name, Protocol: proto, SwRef: "1-0-" + id + "--", Attrs: attrs}
	}
	src := map[string]any{"metricTS": ":25005", "mode": "Caller", "sourceIp": "192.0.2.16", "sourceUdp": 34001, "streamId": netSentinel}
	netendpoint.Set(src, netendpoint.Stored{Leg: netendpoint.Leg{Mode: "caller", Host: "192.0.2.16", Port: 34001}})
	out := map[string]any{"metricTS": ":26000", "mode": "Listener", "receptionPort": 34004}
	netendpoint.Set(out, netendpoint.Stored{Leg: netendpoint.Leg{Mode: "listener", Port: 34004, Bind: "192.0.2.101", Iface: "Data2"}, Profile: "Main"})
	es := []vdcm.Entity{
		ent(vdcm.KindSource, "s1", "SRT caller 192.0.2.16:34001", "SRT", src),
		ent(vdcm.KindInputService, "i1", "News", "SRT", nil),
		ent(vdcm.KindOutputTS, "t1", "RIST :26000", "RIST", out),
		ent(vdcm.KindOutputService, "o1", "News", "RIST", nil),
		ent(vdcm.KindSource, "s2", "", "UDP", map[string]any{"metricTS": "233.1.1.2:50000"}),
		ent(vdcm.KindInputService, "i2", "Plain", "", nil),
		ent(vdcm.KindOutputTS, "t2", "", "UDP", nil),
		ent(vdcm.KindOutputService, "o2", "Plain", "", nil),
	}
	ref := func(k vdcm.Kind, id string) vdcm.Ref { return vdcm.Ref{Kind: k, NativeID: id} }
	var ed []vdcm.Edge
	for _, n := range []string{"1", "2"} {
		ed = append(ed,
			vdcm.Edge{From: ref(vdcm.KindSource, "s"+n), To: ref(vdcm.KindInputService, "i"+n), Kind: vdcm.EdgeContains},
			vdcm.Edge{From: ref(vdcm.KindOutputTS, "t"+n), To: ref(vdcm.KindOutputService, "o"+n), Kind: vdcm.EdgeContains},
			vdcm.Edge{From: ref(vdcm.KindInputService, "i"+n), To: ref(vdcm.KindOutputService, "o"+n), Kind: vdcm.EdgeRoutes})
	}
	if _, err := (&discovery.Applier{Pool: pool, Clock: clk}).Apply(ctx, vid, vdcm.Inventory{Entities: es, Edges: ed}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := (&service.Syncer{Pool: pool, Clock: clk}).Sync(ctx, vid); err != nil {
		t.Fatal(err)
	}
	// A TS loss on the SRT source, bound by its TS label.
	a := vdcm.RawAlarm{App: "XGRESS", Text: "TS Loss", TypeID: 55, Board: 1, TSRef: 4294967295, Sub1: 65535, Sub2: 65535,
		Severity: "Major", Status: "Open", Subject: "subject TS Loss", Detail: map[string][]string{"TS": {":25005"}}}
	ing := &alarm.Ingestor{Pool: pool, Clock: clk, Params: alarm.NoSoak{}}
	if res, err := ing.ReconcileOpen(ctx, vid, []vdcm.RawAlarm{a}); err != nil || res.Raised != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := (&service.HealthUpdater{Pool: pool, Clock: clk}).Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	(&Handlers{Pool: pool, Auth: fakeGuard{}, Clock: clk}).Register(mux)
	return &env{t: t, pool: pool, mux: mux, id: vid, tag: tag}
}

// raw is the body of a GET, for the checks that look at the whole answer.
func (e *env) raw(path string) string {
	e.t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("X-Test-Role", "viewer")
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != 200 {
		e.t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
	}
	return rec.Body.String()
}

func TestEntityRefsCarryTheNetworkEndpoint(t *testing.T) {
	e := setupNet(t)
	var list struct {
		Items []struct {
			ID, Name   string
			WorstIssue *struct {
				Where struct {
					Label    string
					Endpoint *netendpoint.Endpoint
				}
			}
		}
	}
	e.get("/api/v1/services?vdcmId="+e.id, &list)
	var newsID string
	for _, s := range list.Items {
		if s.Name == "News" {
			newsID = s.ID
			if s.WorstIssue == nil || s.WorstIssue.Where.Endpoint == nil || s.WorstIssue.Where.Endpoint.Text != "← 192.0.2.16:34001" ||
				s.WorstIssue.Where.Label != "SRT caller 192.0.2.16:34001" {
				t.Errorf("worst issue where: %+v", s.WorstIssue)
			}
		}
		if s.Name == "Plain" && s.WorstIssue != nil {
			t.Errorf("the UDP service has an issue: %+v", s.WorstIssue)
		}
	}
	if newsID == "" {
		t.Fatalf("no News service: %+v", list.Items)
	}

	// Members: the endpoint beside the label, for SRT and RIST; none for the other members; the label is the name.
	var detail struct {
		Members []struct {
			Kind, Label, Protocol string
			Endpoint              *netendpoint.Endpoint
			Attrs                 map[string]any
		}
	}
	e.get("/api/v1/services/"+newsID, &detail)
	seen := 0
	for _, m := range detail.Members {
		switch m.Kind {
		case "source":
			seen++
			if m.Endpoint == nil || m.Endpoint.Text != "← 192.0.2.16:34001" || m.Endpoint.Mode != "caller" || m.Endpoint.Host != "192.0.2.16" || m.Label != "SRT caller 192.0.2.16:34001" {
				t.Errorf("source member: %+v", m)
			}
			if m.Attrs["netAddress"] != "192.0.2.16:34001" {
				t.Errorf("attrs.netAddress = %v", m.Attrs["netAddress"])
			}
		case "output_ts":
			seen++
			if m.Endpoint == nil || m.Endpoint.Text != "192.0.2.101:34004" || m.Endpoint.Profile != "Main" || m.Label != "RIST :26000" {
				t.Errorf("output member: %+v", m)
			}
		default:
			if m.Endpoint != nil {
				t.Errorf("%s member has an endpoint: %+v", m.Kind, m.Endpoint)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("members: %+v", detail.Members)
	}
	var plain struct {
		Members []struct{ Endpoint *netendpoint.Endpoint }
	}
	for _, s := range list.Items {
		if s.Name == "Plain" {
			e.get("/api/v1/services/"+s.ID, &plain)
		}
	}
	for _, m := range plain.Members {
		if m.Endpoint != nil {
			t.Errorf("a UDP member has an endpoint: %+v", m.Endpoint)
		}
	}

	// The alarm subject, in the list and in the detail.
	var alarms struct {
		Items []struct {
			ID      string
			Subject struct {
				Label    string
				Endpoint *netendpoint.Endpoint
			}
		}
	}
	e.get("/api/v1/alarms?vdcmId="+e.id, &alarms)
	if len(alarms.Items) != 1 || alarms.Items[0].Subject.Endpoint == nil || alarms.Items[0].Subject.Endpoint.Text != "← 192.0.2.16:34001" {
		t.Fatalf("alarm subject: %+v", alarms.Items)
	}
	var one struct {
		Alarm struct {
			Subject struct{ Endpoint *netendpoint.Endpoint }
		}
	}
	e.get("/api/v1/alarms/"+alarms.Items[0].ID, &one)
	if one.Alarm.Subject.Endpoint == nil || one.Alarm.Subject.Endpoint.Detail != "SRT caller: pulls from 192.0.2.16, UDP port 34001." {
		t.Errorf("alarm detail subject: %+v", one.Alarm.Subject)
	}

	// The root of an incident.
	runEngine(t)
	var inc struct {
		Items []struct {
			Root struct {
				Subject struct{ Endpoint *netendpoint.Endpoint }
			}
		}
	}
	e.get("/api/v1/incidents?vdcmId="+e.id, &inc)
	if len(inc.Items) == 0 || inc.Items[0].Root.Subject.Endpoint == nil || inc.Items[0].Root.Subject.Endpoint.Text != "← 192.0.2.16:34001" {
		t.Errorf("incident root: %+v", inc.Items)
	}
}

// The text filters of the lists find the real port and address.
func TestListFiltersFindTheNetworkAddress(t *testing.T) {
	e := setupNet(t)
	for q, want := range map[string]int{"34004": 1, ":34004": 1, "192.0.2.16:34001": 1, ":26000": 1, "99999": 0} {
		var l svcList
		e.get("/api/v1/services?vdcmId="+e.id+"&q="+strings.ReplaceAll(q, ":", "%3A"), &l)
		if l.Total != want {
			t.Errorf("services q=%s: %d, want %d", q, l.Total, want)
		}
	}
	// The alarm is on the SRT source: its address finds it, the listener's port does not.
	for q, want := range map[string]int{"34001": 1, "192.0.2.16:34001": 1, "34004": 0} {
		var l struct{ Total int }
		e.get("/api/v1/alarms?vdcmId="+e.id+"&q="+strings.ReplaceAll(q, ":", "%3A"), &l)
		if l.Total != want {
			t.Errorf("alarms q=%s: %d, want %d", q, l.Total, want)
		}
	}
}

// The sentinel sits in the attribute that held a secret before the feature (streamId of the source). No answer other
// than the full attrs of a member carries it, and no endpoint does.
func TestNoSecretInTheAPIAnswers(t *testing.T) {
	e := setupNet(t)
	runEngine(t)
	var list svcList
	e.get("/api/v1/services?vdcmId="+e.id, &list)
	for _, p := range []string{"/api/v1/services?vdcmId=" + e.id, "/api/v1/alarms?vdcmId=" + e.id, "/api/v1/incidents?vdcmId=" + e.id,
		"/api/v1/services/" + list.Items[0].ID + "/issues", "/api/v1/overview"} {
		if body := e.raw(p); strings.Contains(body, netSentinel) {
			t.Errorf("%s carries the sentinel: %s", p, body)
		}
	}
	for _, s := range list.Items {
		var members struct{ Members []map[string]json.RawMessage }
		e.get("/api/v1/services/"+s.ID, &members)
		for _, m := range members.Members {
			if ep, ok := m["endpoint"]; ok && strings.Contains(string(ep), netSentinel) {
				t.Errorf("an endpoint carries the sentinel: %s", ep)
			}
		}
	}
}
