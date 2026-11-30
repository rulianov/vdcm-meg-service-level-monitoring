package correlation

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// The lab captures (reference/captures/<ip>) are replayed through the real
// adapter so that the correlation golden test works on exactly what discovery
// would store. Tests that use them skip when the directory is missing.

// labDevices are the five lab vDCMs in a fixed order.
var labDevices = []string{"192.0.2.103", "203.0.113.104", "192.0.2.101", "203.0.113.103", "192.0.2.100"}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9-]+`)

func captureBase(path, rawQuery string) string {
	s := path
	if rawQuery != "" {
		s += "?" + rawQuery
	}
	return strings.Trim(nonAlnum.ReplaceAllString(s, "_"), "_")
}

func capturesDir(t testing.TB, ip string) string {
	t.Helper()
	p := filepath.Join("..", "..", "reference", "captures", ip)
	if _, err := os.Stat(p); err != nil {
		t.Skipf("lab capture not available: %s", p)
	}
	return p
}

// replayServer serves one capture directory like a vDCM would.
func replayServer(t testing.TB, dir string) *httptest.Server {
	t.Helper()
	read := func(base string) (int, []byte, bool) {
		body, err := os.ReadFile(filepath.Join(dir, base+".json"))
		if err != nil {
			return 0, nil, false
		}
		status := 200
		if h, err := os.ReadFile(filepath.Join(dir, base+".headers")); err == nil {
			line, _, _ := strings.Cut(string(h), "\n")
			if f := strings.Fields(line); len(f) >= 2 {
				if n, err := strconv.Atoi(f[1]); err == nil {
					status = n
				}
			}
		}
		return status, body, true
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/authenticate":
			_, _ = w.Write([]byte(`{"token":"Bearer lab","user":"guest","group":"Rest guest"}`))
			return
		case r.URL.Path == "/State":
			_, _ = w.Write([]byte(`{"appState":"Ready"}`))
			return
		}
		if r.Header.Get("Authorization") != "Bearer lab" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var status int
		var body []byte
		ok := false
		for _, base := range []string{captureBase(r.URL.Path, r.URL.RawQuery), captureBase(r.URL.Path, "")} {
			if status, body, ok = read(base); ok {
				break
			}
		}
		if !ok {
			matches, _ := filepath.Glob(filepath.Join(dir, captureBase(r.URL.Path, "")+"_*.json"))
			if len(matches) > 0 {
				status, body, ok = read(strings.TrimSuffix(filepath.Base(matches[0]), ".json"))
			}
		}
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write(body)
	}))
	srv.TLS = &tls.Config{}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv
}

// labDevice is one replayed device.
type labDevice struct {
	IP  string
	Dev vdcm.DeviceInfo
	Inv vdcm.Inventory
}

// loadLab reads the inventory of every lab device through the adapter.
func loadLab(t testing.TB) []labDevice {
	t.Helper()
	var out []labDevice
	for _, ip := range labDevices {
		dir := capturesDir(t, ip)
		srv := replayServer(t, dir)
		u, _ := url.Parse(srv.URL)
		host, port, _ := net.SplitHostPort(u.Host)
		p, _ := strconv.Atoi(port)
		c, err := vdcm.NewClient(vdcm.Config{Host: host, Port: p, Login: "guest", Password: "guest", TLS: vdcm.TLSInsecure,
			Backoff: time.Millisecond, RatePerSec: 10000, Burst: 10000})
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		dev, err := c.DeviceInfo(ctx)
		if err != nil {
			cancel()
			t.Fatalf("%s: DeviceInfo: %v", ip, err)
		}
		inv, err := c.Inventory(ctx, vdcm.InventoryOptions{Device: &dev})
		cancel()
		c.Close()
		if err != nil {
			t.Fatalf("%s: Inventory: %v", ip, err)
		}
		out = append(out, labDevice{IP: ip, Dev: dev, Inv: inv})
	}
	return out
}

// snapshotOf turns replayed inventories into the stored form: entity IDs are
// "<ip>/<kind>/<native id>", device IDs are the management IPs.
func snapshotOf(devs []labDevice) (Snapshot, map[string]string) {
	var s Snapshot
	names := map[string]string{} // entity id -> "<ip> <kind> <name>"
	for _, d := range devs {
		dev := Device{ID: d.IP, Name: d.Dev.Name}
		for _, i := range d.Dev.Interfaces {
			dev.Addrs = append(dev.Addrs, i.Addrs...)
		}
		dev.Addrs = canonAddrs(append(dev.Addrs, d.IP))
		s.Devices = append(s.Devices, dev)
		id := func(r vdcm.Ref) string { return d.IP + "/" + string(r.Kind) + "/" + r.NativeID }
		for _, e := range d.Inv.Entities {
			ent := Entity{ID: id(e.Ref()), VDCMID: d.IP, Kind: e.Kind, NativeID: e.NativeID, SwRef: e.SwRef, Name: e.Name, Protocol: e.Protocol, Attrs: roundTrip(e.Attrs)}
			for _, k := range e.Keys {
				ent.Keys = append(ent.Keys, Key{Type: string(k.Type), Value: k.Value, Direction: string(k.Direction), Attrs: k.Attrs})
			}
			s.Entities = append(s.Entities, ent)
			names[ent.ID] = d.IP + " " + string(e.Kind) + " " + e.Name
		}
		for _, e := range d.Inv.Edges {
			s.Edges = append(s.Edges, Edge{From: id(e.From), To: id(e.To), Kind: e.Kind})
		}
	}
	return s, names
}

// roundTrip gives attributes the types they have after a trip through jsonb
// (numbers become float64).
func roundTrip(m map[string]any) map[string]any {
	b, _ := json.Marshal(m)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}
