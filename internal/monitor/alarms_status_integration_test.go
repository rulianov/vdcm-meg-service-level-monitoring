//go:build integration

package monitor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/store"
)

// WP11 end to end: the real 30 s status loop (package health) and the real alarm loops share one client, a fake REST
// device serves the lab capture of 203.0.113.103 (12 open alarms, 21 on its Status pages).

const labDir = "../../reference/captures/203.0.113.103"

type fakeDevice struct {
	*httptest.Server
	mu         sync.Mutex
	uris       []string
	failStatus map[string]int // path -> HTTP status
	onlyOpen   bool           // the Status pages list only what the open set lists (the nine are gone)
	openKeys   map[string]bool
}

func readCapture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(labDir, name+".json"))
	if err != nil {
		t.Skipf("lab capture not available: %v", err)
	}
	return b
}

func idKey(app string, m map[string]any) string {
	i, _ := m["identification"].(map[string]any)
	return fmt.Sprintf("%s|%v|%v|%v|%v|%v|%v", app, i["typeID"], i["boardNr"], i["portNr"], i["tsRef"], i["subID1"], i["subID2"])
}

func newFakeDevice(t *testing.T) *fakeDevice {
	t.Helper()
	open := readCapture(t, "api_v2_AlarmHistory_type_open")
	statuses := map[string][]byte{
		"/api/v2/Xgress/Status":  readCapture(t, "api_v2_Xgress_Status_openAlarms_FromLevel"),
		"/api/v2/vMFP/Status":    readCapture(t, "api_v2_vMFP_Status_openAlarms_FromLevel"),
		"/api/v2/Node/Status":    readCapture(t, "api_v2_Node_Status_openAlarms_FromLevel"),
		"/api/v2/Proxies/Status": readCapture(t, "api_v2_Proxies_Status"),
	}
	apps := map[string]string{"/api/v2/Xgress/Status": "XGRESS", "/api/v2/vMFP/Status": "VMFP", "/api/v2/Node/Status": "Node"}
	d := &fakeDevice{failStatus: map[string]int{}, openKeys: map[string]bool{}}
	var h struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(open, &h); err != nil {
		t.Fatal(err)
	}
	for _, m := range h.Messages {
		d.openKeys[idKey(m["app"].(string), m)] = true
	}
	d.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/authenticate" {
			_, _ = w.Write([]byte(`{"token":"Bearer t","user":"u","group":"Rest user"}`))
			return
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		d.uris = append(d.uris, r.URL.RequestURI())
		if r.URL.Path == "/api/v2/AlarmHistory" && r.URL.Query().Get("type") == "open" {
			_, _ = w.Write(open)
			return
		}
		body, ok := statuses[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if st := d.failStatus[r.URL.Path]; st != 0 {
			w.WriteHeader(st)
			return
		}
		if app, ok := apps[r.URL.Path]; ok && d.onlyOpen && r.URL.Query().Get("openAlarms") != "" {
			var m map[string]any
			_ = json.Unmarshal(body, &m)
			var keep []any
			for _, a := range m["alarms"].([]any) {
				if d.openKeys[idKey(app, a.(map[string]any))] {
					keep = append(keep, a)
				}
			}
			m["alarms"] = keep
			body, _ = json.Marshal(m)
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(d.Close)
	return d
}

// statusCalls returns the Status URIs requested since mark.
func (d *fakeDevice) since(mark int) []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.uris[mark:]...)
}

func (d *fakeDevice) mark() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.uris)
}

type fakeStore struct {
	registry.Store
	v *registry.VDCM
}

func (f fakeStore) Get(context.Context, string) (*registry.VDCM, error) { return f.v, nil }

type statusRig struct {
	t      *testing.T
	ctx    context.Context
	pool   *pgxpool.Pool
	dev    *fakeDevice
	id     string
	on     bool
	status collector.Loop
	open   collector.Loop
	client *vdcm.Client
}

func newStatusRig(t *testing.T) *statusRig {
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
	dev := newFakeDevice(t)
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	r := &statusRig{t: t, ctx: ctx, pool: pool, dev: dev}
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ($1,$2,8443) RETURNING id::text`,
		"st-"+hex.EncodeToString(b), fmt.Sprintf("10.250.%d.%d", b[0], b[1])).Scan(&r.id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM vdcm WHERE id::text=$1`, r.id) })

	u, _ := url.Parse(dev.URL)
	host, port, _ := net.SplitHostPort(u.Host)
	p, _ := strconv.Atoi(port)
	c, err := vdcm.NewClient(vdcm.Config{Host: host, Port: p, Login: "u", Password: "p", TLS: vdcm.TLSInsecure,
		Backoff: time.Millisecond, RatePerSec: 1000, Burst: 1000})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	r.client = c
	v := &registry.VDCM{ID: r.id, MgmtHost: host, RESTPort: p, MetricsHostPort: 1, UpdatedAt: time.Now()}
	clients := &ClientPool{Store: fakeStore{v: v}, clients: map[string]pooled{r.id: {client: c, version: v.UpdatedAt}}}

	// The loops as production builds them.
	ing := &alarm.Ingestor{Pool: pool, Clock: clock.Real{}, Params: alarm.NoSoak{}}
	al := &AlarmLoops{Pool: clients, Store: fakeStore{v: v}, DB: pool, Ingestor: ing,
		StatusAlarms: func(context.Context) bool { return r.on }}
	_, hl := NewHealth(pool, clients, nil, slog.Default())
	target := collector.Target{ID: r.id}
	for _, l := range al.Factory()(target) {
		if l.Name == "alarm_open" {
			r.open = l
		}
	}
	for _, l := range hl.Factory()(target) {
		if l.Name == "health_status" {
			r.status = l
		}
	}
	if r.open.Run == nil || r.status.Run == nil {
		t.Fatal("loops not found")
	}
	return r
}

func (r *statusRig) runStatus() {
	r.t.Helper()
	if err := r.status.Run(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

func (r *statusRig) runOpen() {
	r.t.Helper()
	if err := r.open.Run(r.ctx); err != nil {
		r.t.Fatal(err)
	}
}

func (r *statusRig) count(q string, args ...any) (n int) {
	r.t.Helper()
	if err := r.pool.QueryRow(r.ctx, q, append([]any{r.id}, args...)...).Scan(&n); err != nil {
		r.t.Fatal(err)
	}
	return
}

func (r *statusRig) live() int {
	return r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND origin='vdcm' AND state<>'cleared'`)
}

func (r *statusRig) liveStatusOnly() int {
	return r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND origin='vdcm' AND state<>'cleared' AND detail->>'alarmSource'='status'`)
}

var plainStatusURIs = []string{"/api/v2/Node/Status", "/api/v2/Xgress/Status", "/api/v2/vMFP/Status", "/api/v2/Proxies/Status"}
var queryStatusURIs = []string{"/api/v2/Node/Status?openAlarms=FromLevel", "/api/v2/Xgress/Status?openAlarms=FromLevel",
	"/api/v2/vMFP/Status?openAlarms=FromLevel", "/api/v2/Proxies/Status"}

func TestStatusAlarmsOffChangesNothing(t *testing.T) {
	r := newStatusRig(t)
	m := r.dev.mark()
	r.runStatus()
	if got := r.dev.since(m); !reflect.DeepEqual(got, plainStatusURIs) {
		t.Fatalf("status loop with the setting off: %v, want %v", got, plainStatusURIs)
	}
	m = r.dev.mark()
	r.runOpen()
	if got := r.dev.since(m); !reflect.DeepEqual(got, []string{"/api/v2/AlarmHistory?type=open"}) {
		t.Fatalf("alarm_open with the setting off: %v", got)
	}
	r.runStatus()
	r.runOpen()
	r.runOpen()
	if r.live() != 12 || r.liveStatusOnly() != 0 {
		t.Fatalf("%d alarms (%d from status), want the 12 of the open set and none from the Status pages", r.live(), r.liveStatusOnly())
	}
}

func TestStatusAlarmsOnAddsNoCallAndMergesTheSets(t *testing.T) {
	r := newStatusRig(t)
	r.on = true

	// Before the status loop has read anything the open set alone is reconciled.
	r.runOpen()
	if r.live() != 12 {
		t.Fatalf("%d alarms before any status read", r.live())
	}
	// The same four calls as with the setting off, three of them with the parameter. Nothing else is called.
	m := r.dev.mark()
	r.runStatus()
	if got := r.dev.since(m); !reflect.DeepEqual(got, queryStatusURIs) {
		t.Fatalf("status loop with the setting on: %v, want %v", got, queryStatusURIs)
	}
	m = r.dev.mark()
	r.runOpen()
	if got := r.dev.since(m); !reflect.DeepEqual(got, []string{"/api/v2/AlarmHistory?type=open"}) {
		t.Fatalf("the alarm loop made calls for the Status alarms: %v", got)
	}
	if r.live() != 21 || r.liveStatusOnly() != 9 {
		t.Fatalf("%d alarms (%d from status), want 21 and 9", r.live(), r.liveStatusOnly())
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND name='TS Loss'`); n != 1 {
		t.Errorf("TS Loss: %d", n)
	}
	if n := r.count(`SELECT count(*) FROM alarm WHERE vdcm_id::text=$1 AND name='Destination IP Not Reachable Through ICMP'`); n != 8 {
		t.Errorf("unreachable destinations: %d", n)
	}
	// Idempotent: tick after tick nothing is written.
	ev := r.count(`SELECT count(*) FROM alarm_event e JOIN alarm a ON a.id=e.alarm_id WHERE a.vdcm_id::text=$1`)
	for i := 0; i < 3; i++ {
		r.runStatus()
		r.runOpen()
	}
	if r.live() != 21 || r.count(`SELECT count(*) FROM alarm_event e JOIN alarm a ON a.id=e.alarm_id WHERE a.vdcm_id::text=$1`) != ev {
		t.Fatal("repeating the same observation changed something")
	}
}

func TestStatusAlarmsFailedStatusCallNeverClears(t *testing.T) {
	r := newStatusRig(t)
	r.on = true
	r.runOpen() // the alarm loops switch the shared client on (every 5 s in production), the status loop reads, they reconcile
	r.runStatus()
	r.runOpen()
	if r.live() != 21 {
		t.Fatalf("setup: %d", r.live())
	}
	// Xgress/Status fails and the nine disappear from what it would list. The failed read is no statement.
	r.dev.mu.Lock()
	r.dev.failStatus["/api/v2/Xgress/Status"] = 500
	r.dev.onlyOpen = true
	r.dev.mu.Unlock()
	for i := 0; i < 4; i++ {
		r.runStatus()
		r.runOpen()
	}
	if r.live() != 21 {
		t.Fatalf("a failed Status call cleared alarms: %d live", r.live())
	}
	// It recovers and now really lists less: nothing for one read, the nine go on the second.
	r.dev.mu.Lock()
	delete(r.dev.failStatus, "/api/v2/Xgress/Status")
	r.dev.mu.Unlock()
	r.runStatus()
	r.runOpen()
	if r.live() != 21 {
		t.Fatalf("one read without them cleared: %d", r.live())
	}
	r.runStatus()
	r.runOpen()
	if r.live() != 12 {
		t.Fatalf("two reads without them: %d live, want the 12 of the open set", r.live())
	}
}

func TestStatusAlarmsSettingBackOffReturnsToThePlainCalls(t *testing.T) {
	r := newStatusRig(t)
	r.on = true
	r.runOpen() // the alarm loops switch the shared client on (every 5 s in production), the status loop reads, they reconcile
	r.runStatus()
	r.runOpen()
	if r.live() != 21 {
		t.Fatalf("setup: %d", r.live())
	}
	r.on = false
	r.runOpen() // the loop notices the setting and the client goes back to plain calls
	m := r.dev.mark()
	r.runStatus()
	if got := r.dev.since(m); !reflect.DeepEqual(got, plainStatusURIs) {
		t.Fatalf("after the setting went off: %v", got)
	}
	r.runOpen()
	if r.live() != 12 || r.liveStatusOnly() != 0 {
		t.Fatalf("%d alarms, %d from status: what only the Status pages listed ends by the ordinary rule", r.live(), r.liveStatusOnly())
	}
}
