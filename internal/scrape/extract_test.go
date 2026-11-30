package scrape

import (
	"testing"
	"time"
)

// serviceGolden holds counts taken from the capture files with grep, not from
// the extractor ("grep -c '^family[{ ]'").
var serviceGolden = map[string]struct {
	ts, svc, active, hist, srt, rist, zixi, rtmp, pkg int
}{
	"192.0.2.100":   {16, 8, 2, 2, 0, 0, 0, 0, 0},
	"192.0.2.101":   {35, 25, 6, 1, 6, 1, 0, 0, 0},
	"192.0.2.103":   {179, 355, 0, 4, 4, 0, 0, 0, 0},
	"203.0.113.103": {80, 118, 28, 10, 4, 0, 0, 0, 3},
	"203.0.113.104": {343, 623, 37, 5, 14, 0, 1, 0, 0},
}

func TestExtractServiceCountsMatchRawFiles(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			snap := snapshotOf(t, ip, "9123", SourceService)
			raw := rawParse(t, loadCapture(t, ip, "9123"))
			facts := ExtractService(snap)
			g := serviceGolden[ip]
			checks := []struct {
				name      string
				kind      Kind
				got, want int
			}{
				{"ts", KindTSStatus, countKind(facts, KindTSStatus), g.ts},
				{"svc", KindServiceState, countKind(facts, KindServiceState), g.svc},
				{"active", KindActiveAlarm, countKind(facts, KindActiveAlarm), g.active},
				{"history", KindAlarmHistory, countKind(facts, KindAlarmHistory), g.hist},
				{"links", KindLinkState, countKind(facts, KindLinkState), g.srt + g.rist + g.zixi + g.rtmp},
				{"packager", KindPackager, countKind(facts, KindPackager), g.pkg},
				{"heartbeat", KindHeartbeat, countKind(facts, KindHeartbeat), 1},
				{"product", KindProduct, countKind(facts, KindProduct), 1},
				{"count", KindServiceCount, countKind(facts, KindServiceCount), 1},
			}
			for _, c := range checks {
				if c.got != c.want {
					t.Errorf("%s: %d facts, want %d", c.name, c.got, c.want)
				}
			}
			// Cross-check the golden table itself with the raw parser.
			if n := countRaw(raw, "alarms_active_gauge"); n != g.active {
				t.Errorf("golden table: raw alarms_active_gauge = %d, table %d", n, g.active)
			}
			assertUniqueKeys(t, facts)
		})
	}
}

func assertUniqueKeys(t *testing.T, facts []Fact) {
	t.Helper()
	seen := map[string]Fact{}
	for _, f := range facts {
		id := string(f.Kind()) + "\x00" + f.Key()
		if prev, dup := seen[id]; dup {
			t.Errorf("identity collision for %s %q: %+v and %+v", f.Kind(), f.Key(), prev, f)
		}
		seen[id] = f
	}
}

func TestExtractStatusValuesMatchRaw(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			snap := snapshotOf(t, ip, "9123", SourceService)
			raw := rawParse(t, loadCapture(t, ip, "9123"))
			facts := ExtractService(snap)

			byType := map[string]int{}   // facts with a raised flag, per type
			wantType := map[string]int{} // same, counted from the raw lines
			for _, f := range facts {
				switch v := f.(type) {
				case TSStatus:
					if v.Set() {
						byType[v.Type]++
					}
				case ServiceStatus:
					if v.Set() {
						byType[v.Type]++
					}
				}
			}
			for _, r := range raw {
				if (r.name == "vdcm_ts_status_gauge" || r.name == "vdcm_service_status_gauge") && r.value != 0 {
					wantType[r.labels["type"]]++
				}
			}
			if len(byType) != len(wantType) {
				t.Errorf("raised flags by type: got %v want %v", byType, wantType)
			}
			for k, v := range wantType {
				if byType[k] != v {
					t.Errorf("type %s: %d raised, want %d", k, byType[k], v)
				}
			}
		})
	}
}

func TestExtractAlarms128(t *testing.T) {
	snap := snapshotOf(t, "203.0.113.104", "9123", SourceService)
	raw := rawParse(t, loadCapture(t, "203.0.113.104", "9123"))
	facts := ExtractService(snap)

	if got := countRaw(raw, "alarms_active_gauge"); got != 37 {
		t.Fatalf("raw alarms_active_gauge = %d, want 37", got)
	}
	pidActive := 0
	active := 0
	for _, f := range facts {
		a, ok := f.(ActiveAlarm)
		if !ok {
			continue
		}
		if a.Active {
			active++
			if a.Name == "PID Error" {
				pidActive++
			}
		}
	}
	wantPid := countRawWhere(raw, "alarms_active_gauge", func(r rawSample) bool {
		return r.labels["alarm_name"] == "PID Error" && r.value == 1
	})
	wantActive := countRawWhere(raw, "alarms_active_gauge", func(r rawSample) bool { return r.value == 1 })
	if pidActive != 17 || pidActive != wantPid {
		t.Errorf("active PID Error = %d (raw %d), want 17", pidActive, wantPid)
	}
	if active != wantActive {
		t.Errorf("active alarms = %d, raw %d", active, wantActive)
	}
}

func TestExtractAlarmLabelsAndPlaceholders(t *testing.T) {
	snap := snapshotOf(t, "203.0.113.104", "9123", SourceService)
	var ca, pid *ActiveAlarm
	for _, f := range ExtractService(snap) {
		a, ok := f.(ActiveAlarm)
		if !ok {
			continue
		}
		switch {
		case a.Name == "Connection with CA System lost":
			ca = &a
		case a.Name == "PID Error" && a.TS == ":25017":
			pid = &a
		}
	}
	if ca == nil || pid == nil {
		t.Fatalf("alarms not found: ca=%v pid=%v", ca, pid)
	}
	if ca.Subject != "EMMG: test" || ca.TS != "" || ca.Board != "" || ca.PID != "" ||
		ca.Severity != "Minor" || ca.ClearanceType != "auto_clearing" || !ca.Active {
		t.Errorf("CA alarm = %+v", *ca)
	}
	if pid.Subject != "Board 1, Port 65533, TS 0.0.0.0:25017" || pid.Board != "1" ||
		pid.Port != "local" || pid.ChannelID != "Passion" || pid.ServiceID != "" {
		t.Errorf("PID alarm = %+v", *pid)
	}
}

func TestExtractAlarmHistoryKeepsMillisecondTimestamp(t *testing.T) {
	snap := snapshotOf(t, "203.0.113.104", "9123", SourceService)
	raw := rawParse(t, loadCapture(t, "203.0.113.104", "9123"))
	var want []int64
	for _, r := range raw {
		if r.name == "alarm_history_total" {
			want = append(want, r.ts)
		}
	}
	var got []int64
	for _, f := range ExtractService(snap) {
		if h, ok := f.(AlarmHistoryEntry); ok {
			got = append(got, h.TimestampMs)
			if h.DeviceTime().UnixMilli() != h.TimestampMs {
				t.Errorf("DeviceTime = %v", h.DeviceTime())
			}
			if h.Raised != (h.Severity != "Cleared") {
				t.Errorf("raise/clear mismatch: %+v", h)
			}
		}
	}
	if len(got) != len(want) || len(want) != 5 {
		t.Fatalf("history: got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("history[%d] = %d, want %d", i, got[i], want[i])
		}
	}
}

func TestExtractLinks(t *testing.T) {
	snap := snapshotOf(t, "192.0.2.101", "9123", SourceService)
	raw := rawParse(t, loadCapture(t, "192.0.2.101", "9123"))
	up := 0
	for _, r := range raw {
		if (r.name == "vdcm_srt_connected_gauge" || r.name == "vdcm_rist_connected_gauge") && r.value == 1 {
			up++
		}
	}
	gotUp, protos := 0, map[string]int{}
	for _, f := range ExtractService(snap) {
		if l, ok := f.(LinkState); ok {
			protos[l.Protocol]++
			if l.Up {
				gotUp++
			}
			if l.Protocol == LinkSRT && l.Config == "" {
				t.Errorf("SRT link without config: %+v", l)
			}
		}
	}
	if gotUp != up || protos[LinkSRT] != 6 || protos[LinkRIST] != 1 {
		t.Errorf("links up=%d (raw %d) protos=%v", gotUp, up, protos)
	}

	// Zixi on the big gateway, and an RTMP line the captures do not contain.
	z := parseText(t, `vdcm_zixi_connection_up_status_gauge{TS=":26008",direction="feeder"} 0.0
vdcm_rtmp_connection_up_gauge{TS=":26100",direction="output",rtmp_config="push rtmp://x/y",client_id="2"} 1
`)
	var links []LinkState
	for _, f := range ExtractService(z) {
		links = append(links, f.(LinkState))
	}
	if len(links) != 2 || links[0].Protocol != LinkZixi || links[0].Up ||
		links[1].Protocol != LinkRTMP || !links[1].Up || links[1].Config != "push rtmp://x/y" || links[1].ClientID != "2" {
		t.Errorf("zixi/rtmp = %+v", links)
	}
}

func TestExtractHeartbeatProductCountPackager(t *testing.T) {
	snap := snapshotOf(t, "203.0.113.103", "9123", SourceService)
	var hb Heartbeat
	var prod Product
	var cnt ServiceCount
	pk := map[string]bool{}
	for _, f := range ExtractService(snap) {
		switch v := f.(type) {
		case Heartbeat:
			hb = v
		case Product:
			prod = v
		case ServiceCount:
			cnt = v
		case PackagerState:
			pk[v.GroupID] = v.Alarmed
		}
	}
	if !hb.Running || hb.MgmtIP != "203.0.113.103" {
		t.Errorf("heartbeat = %+v", hb)
	}
	if prod.Product != "vDCM" || prod.Version != "26.1.1-90" {
		t.Errorf("product = %+v", prod)
	}
	raw := rawParse(t, loadCapture(t, "203.0.113.103", "9123"))
	wantCount := 0
	for _, r := range raw {
		if r.name == "vdcm_service_count_gauge" {
			wantCount = int(r.value)
		}
	}
	if cnt.Count != wantCount || cnt.Count == 0 || cnt.Type != "output" {
		t.Errorf("service count = %+v, raw %d", cnt, wantCount)
	}
	// AP-Bot alarmed (1.0), warden and hbx+ not.
	if len(pk) != 3 || !pk["AP-Bot"] || pk["warden"] || pk["hbx+"] {
		t.Errorf("packagers = %v", pk)
	}
}

var hostGolden = map[string]struct{ net, bonds, proc int }{
	"192.0.2.100":   {6, 1, 22},
	"192.0.2.101":   {6, 1, 26},
	"192.0.2.103":   {3, 0, 19},
	"203.0.113.103": {4, 0, 26},
	"203.0.113.104": {4, 0, 20},
}

func TestExtractHostCountsMatchRawFiles(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			snap := snapshotOf(t, ip, "9103", SourceHost)
			snap.ScrapedAt = time.Unix(1_793_900_000, 0).UTC()
			facts := ExtractHost(snap)
			g := hostGolden[ip]
			if n := countKind(facts, KindInterface); n != g.net {
				t.Errorf("interfaces = %d, want %d", n, g.net)
			}
			if n := countKind(facts, KindBond); n != g.bonds {
				t.Errorf("bonds = %d, want %d", n, g.bonds)
			}
			if n := countKind(facts, KindProcess); n != g.proc {
				t.Errorf("processes = %d, want %d", n, g.proc)
			}
			if n := countKind(facts, KindHostTime); n != 1 {
				t.Errorf("host_time facts = %d", n)
			}
			assertUniqueKeys(t, facts)
		})
	}
}

func TestExtractHostTimeAndSkew(t *testing.T) {
	snap := snapshotOf(t, "203.0.113.104", "9103", SourceHost)
	raw := rawParse(t, loadCapture(t, "203.0.113.104", "9103"))
	var nodeTime, boot, zone float64
	var zoneName string
	for _, r := range raw {
		switch r.name {
		case "node_time_seconds":
			nodeTime = r.value
		case "node_boot_time_seconds":
			boot = r.value
		case "node_time_zone_offset_seconds":
			zone, zoneName = r.value, r.labels["time_zone"]
		}
	}
	// The monitor clock is 2.5 s behind the device clock.
	snap.ScrapedAt = unixSeconds(nodeTime).Add(-2500 * time.Millisecond)
	var ht HostTime
	for _, f := range ExtractHost(snap) {
		if v, ok := f.(HostTime); ok {
			ht = v
		}
	}
	if ht.ZoneName != "EST" || zoneName != "EST" || !ht.HasZone || ht.ZoneOffset != int(zone) || ht.ZoneOffset != -18000 {
		t.Errorf("zone = %q %d (raw %q %v)", ht.ZoneName, ht.ZoneOffset, zoneName, zone)
	}
	if ht.BootTime.Unix() != int64(boot) || ht.NodeTime.Unix() != int64(nodeTime) {
		t.Errorf("boot=%v node=%v", ht.BootTime, ht.NodeTime)
	}
	if d := ht.Skew - 2500*time.Millisecond; d < -time.Millisecond || d > time.Millisecond {
		t.Errorf("skew = %v, want 2.5s", ht.Skew)
	}
	if !ht.DeviceTime().Equal(ht.NodeTime) {
		t.Errorf("DeviceTime = %v", ht.DeviceTime())
	}
}

func TestExtractHostBondProcessesInterfaces(t *testing.T) {
	snap := snapshotOf(t, "192.0.2.101", "9103", SourceHost)
	var bond BondState
	procs := map[string]int{}
	up := map[string]bool{}
	for _, f := range ExtractHost(snap) {
		switch v := f.(type) {
		case BondState:
			bond = v
		case ProcessState:
			procs[v.Name] = v.Count
		case InterfaceState:
			up[v.Device] = v.Up
		}
	}
	if bond.Master != "bond0" || bond.Active != 2 || bond.Slaves != 2 || bond.Degraded {
		t.Errorf("bond = %+v", bond)
	}
	if up["lo"] || len(up) != 6 {
		t.Errorf("interfaces = %v", up)
	}
	raw := rawParse(t, loadCapture(t, "192.0.2.101", "9103"))
	for _, r := range raw {
		if r.name == "node_vn_processes_num_processes" && procs[r.labels["process_name"]] != int(r.value) {
			t.Errorf("process %q = %d, raw %v", r.labels["process_name"], procs[r.labels["process_name"]], r.value)
		}
	}
	if _, ok := procs["DCM_IO xgress"]; !ok { // a process name with a space
		t.Errorf("processes = %v", procs)
	}
}

func TestExtractDegradedBond(t *testing.T) {
	snap := parseText(t, "node_bonding_active{master=\"bond0\"} 1\nnode_bonding_slaves{master=\"bond0\"} 2\nnode_bonding_slaves{master=\"bond1\"} 2\n")
	var bonds []BondState
	for _, f := range ExtractHost(snap) {
		bonds = append(bonds, f.(BondState))
	}
	if len(bonds) != 2 || !bonds[0].Degraded || bonds[1].Degraded {
		t.Errorf("bonds = %+v", bonds)
	}
}

func TestExtractNaNValuesAreTolerated(t *testing.T) {
	snap := parseText(t, `vdcm_ts_status_gauge{TS=":1",direction="in",port="1",channel_id="c",type="Input_TSLoss"} NaN
vdcm_service_count_gauge{type="output"} NaN
node_time_seconds NaN
`)
	snap.Source = SourceService
	facts := ExtractService(snap)
	if len(facts) != 1 {
		t.Fatalf("facts = %+v", facts)
	}
	if ts := facts[0].(TSStatus); ts.Set() {
		t.Error("NaN flag must not count as raised")
	}
	snap.Source = SourceHost
	if got := Extract(snap); len(got) != 0 {
		t.Errorf("host facts for NaN time = %+v", got)
	}
}

func TestKeysEscapeSeparators(t *testing.T) {
	a := TSStatus{TS: "a|b", Direction: "c"}
	b := TSStatus{TS: "a", Direction: "b|c"}
	if a.Key() == b.Key() {
		t.Fatalf("keys collide: %q", a.Key())
	}
}

func TestKeysWithSpacesQuotesAndBraces(t *testing.T) {
	snap := parseText(t, `vdcm_service_status_gauge{SvcName="Skiff \"HD\" } News",TS=":25000",direction="in",port="local",service_id="8",type="Input_Svc_Present"} 1
`)
	facts := ExtractService(snap)
	if len(facts) != 1 {
		t.Fatalf("facts = %v", facts)
	}
	if got := facts[0].(ServiceStatus).SvcName; got != `Skiff "HD" } News` {
		t.Errorf("SvcName = %q", got)
	}
}
