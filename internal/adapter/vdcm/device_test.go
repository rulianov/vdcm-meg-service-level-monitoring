package vdcm

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func testCtx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// captureJSON decodes a capture file into v.
func captureJSON(t *testing.T, ip, file string, v any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(capturePath(t, ip), file+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

func TestRealDeviceInfo(t *testing.T) {
	type want struct {
		name, uuid, version, os string
		mgmt                    []string
		ifaces                  map[string][]string // data interface -> addresses
		osName                  map[string]string
	}
	cases := map[string]want{
		"192.0.2.101": {"CX vDCM-xCoder-03", "2d2fc799-2709-4bdc-b447-870f7f6ebcb2", "V26.01.02", "Rocky Linux 9.8",
			[]string{"192.0.2.101"},
			map[string][]string{"Data1": {"198.51.100.12", "fe80::200:5eff:fee8:98c"}, "Data2": {"192.0.2.101"}},
			map[string]string{"Data1": "bond0", "Data2": "enp1s0f0"}},
		"203.0.113.103": {"xCoder 01", "6e8ce9d3-0211-40af-85f6-a80c5ac77279", "V26.01.01", "Rocky Linux 9.8",
			[]string{"203.0.113.103"},
			map[string][]string{"Data1": {"198.51.100.101"}, "Data2": {"198.51.100.105", "fe80::200:5eff:fe00:16e"},
				"Data3": {"203.0.113.103", "2001:db8:0:4012:200:5eff:fe00:18e", "fe80::200:5eff:fe00:18e"}},
			map[string]string{"Data1": "ens2f1", "Data2": "enp103s0f0", "Data3": "ens2f0"}},
		"192.0.2.103": {"vDCM-Source-01", "7e1f59df-240b-40c2-89bc-eaceec6bbe44", "V26.01.01", "Rocky Linux 9.8",
			[]string{"192.0.2.103"}, map[string][]string{"Data1": {"203.0.113.109"}}, map[string]string{"Data1": "enp11s0"}},
	}
	for ip, w := range cases {
		t.Run(ip, func(t *testing.T) {
			r := newReplay(t, ip)
			d, err := r.client(t).DeviceInfo(testCtx(t))
			if err != nil {
				t.Fatal(err)
			}
			if d.Name != w.name || d.NodeUUID != w.uuid || d.Version != w.version || d.OS != w.os {
				t.Errorf("identity: %+v", d)
			}
			if !reflect.DeepEqual(d.MgmtAddrs, w.mgmt) {
				t.Errorf("mgmt addrs %v", d.MgmtAddrs)
			}
			got := map[string][]string{}
			gotOS := map[string]string{}
			for _, ifc := range d.Interfaces {
				if ifc.Kind == InterfaceData && ifc.VLAN == 0 {
					got[ifc.Name], gotOS[ifc.Name] = ifc.Addrs, ifc.OSName
				}
			}
			if !reflect.DeepEqual(got, w.ifaces) || !reflect.DeepEqual(gotOS, w.osName) {
				t.Errorf("data interfaces:\n got %v %v\nwant %v %v", got, gotOS, w.ifaces, w.osName)
			}
			if d.HA.Role != "StandAlone" || d.HA.CurrentActivation != "Active" || d.HA.SettingsSync.Mode != "Off" ||
				d.HA.SettingsSync.Status != "SyncDisabled" || len(d.HA.PeerAddrs) != 0 {
				t.Errorf("HA: %+v", d.HA)
			}
			if d.IPStreamMode != "IP_UDP" || d.ComponentHandling != "Manual" || len(d.Warnings) != 0 {
				t.Errorf("mode %q handling %q warnings %v", d.IPStreamMode, d.ComponentHandling, d.Warnings)
			}
		})
	}
}

func TestRealNodeAndAppStatus(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			r := newReplay(t, ip)
			c := r.client(t)
			ns, err := c.NodeStatus(testCtx(t))
			if err != nil {
				t.Fatal(err)
			}
			var raw struct {
				ActiveStateTime int64 `json:"activeStateTime"`
			}
			captureJSON(t, ip, "api_v2_Node_Status_openAlarms_FromLevel", &raw)
			if !ns.Active || ns.ActiveState != "Active" || ns.ActiveForSeconds != raw.ActiveStateTime || ns.OperationalFailure {
				t.Errorf("node status %+v (raw activeStateTime %d)", ns, raw.ActiveStateTime)
			}
			as, err := c.AppStatus(testCtx(t))
			if err != nil {
				t.Fatal(err)
			}
			if as.Xgress == nil || as.VMFP == nil || len(as.Warnings) != 0 {
				t.Fatalf("app status %+v", as)
			}
			var xs struct {
				PortState []json.RawMessage `json:"portState"`
			}
			captureJSON(t, ip, "api_v2_Xgress_Status_openAlarms_FromLevel", &xs)
			if len(as.Xgress.Ports) != len(xs.PortState) || len(as.Xgress.Ports) == 0 {
				t.Errorf("%d ports, raw has %d", len(as.Xgress.Ports), len(xs.PortState))
			}
			for _, p := range as.Xgress.Ports {
				if p.Interface == "" || p.Streaming == "" {
					t.Errorf("port %+v", p)
				}
			}
			var px map[string][]json.RawMessage
			captureJSON(t, ip, "api_v2_Proxies_Status", &px)
			wantProxies := 0
			for _, kind := range []string{"CWG", "ECMg", "EMMg", "EIS", "PSIG"} {
				wantProxies += len(px[kind])
			}
			if len(as.Proxies) != wantProxies {
				t.Errorf("%d proxies, raw has %d", len(as.Proxies), wantProxies)
			}
			for _, p := range as.Proxies {
				if p.Kind == "" || p.Name == "" || len(p.Connections) == 0 {
					t.Errorf("proxy %+v", p)
				}
			}
		})
	}
}

func TestRealSlowFacts(t *testing.T) {
	r := newReplay(t, "192.0.2.101")
	sf, err := r.client(t).SlowFacts(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(sf.Warnings) != 0 || sf.Licence == nil || sf.TimeSync == nil || sf.Thumbnail == nil {
		t.Fatalf("slow facts %+v", sf)
	}
	l := sf.Licence
	if l.Mode != "managed" || l.State != "authorized" || l.Type != "timeLimited" || l.HostID != "0000FCH2216V1QL" ||
		l.ServerVersion != "18.01.00" || len(l.Functions) != 10 {
		t.Errorf("licence %+v", l)
	}
	if l.OOCSecondsLeft != nil {
		t.Errorf("oocTimeLeft is the 0x7FFF sentinel and must decode to nil, got %v", *l.OOCSecondsLeft)
	}
	if l.ExpiresInSeconds == nil || *l.ExpiresInSeconds != 92268263 || l.EvalSecondsLeft == nil || *l.EvalSecondsLeft != 1296000 {
		t.Errorf("licence times %+v", l)
	}
	if l.Functions[0].Name != "ATMOS encoding per audio" || l.Functions[0].InUse != 1 || l.Functions[0].Entitled != 1 {
		t.Errorf("function %+v", l.Functions[0])
	}
	ts := sf.TimeSync
	if ts.Type != "via chronyd" || len(ts.Servers) != 1 {
		t.Fatalf("time sync %+v", ts)
	}
	s := ts.Servers[0]
	if s.Server != "192.0.2.26" || !s.Selected || s.Stratum != "5" || s.Reach != "377" || s.Offset != "-67ns" ||
		s.OffsetSeconds == nil || *s.OffsetSeconds > -66e-9 || *s.OffsetSeconds < -68e-9 {
		t.Errorf("time server %+v", s)
	}
	if sf.Thumbnail.Enabled || sf.Thumbnail.GOPSize != 3 || sf.Thumbnail.PictureSize != 200 {
		t.Errorf("thumbnail %+v", sf.Thumbnail)
	}
	r2 := newReplay(t, "192.0.2.103")
	sf2, _ := r2.client(t).SlowFacts(testCtx(t))
	if sf2.Thumbnail == nil || !sf2.Thumbnail.Enabled {
		t.Errorf("thumbnails are enabled on the gateway: %+v", sf2.Thumbnail)
	}
}

func TestRealCapabilities(t *testing.T) {
	cases := []struct {
		ip      string
		role    AccountRole
		metrics RestMetricsMode
		thumbs  bool
	}{
		{"192.0.2.101", RoleGuest, RestMetricsDisabled, false}, // DecodeServices answers 403
		{"192.0.2.100", RoleUser, RestMetricsDisabled, false},  // the decoder was captured with a Rest user
		{"203.0.113.103", RoleGuest, RestMetricsAvailable, false},
		{"192.0.2.103", RoleGuest, RestMetricsDisabled, true},
	}
	for _, c := range cases {
		t.Run(c.ip, func(t *testing.T) {
			r := newReplay(t, c.ip)
			caps, err := r.client(t).Capabilities(testCtx(t))
			if err != nil {
				t.Fatal(err)
			}
			if !caps.HasV3Routings || !caps.HasBulkAlternates || !caps.HasSourcesBackup || !caps.HasPidsBulk || !caps.HasStatusIncludeServices {
				t.Errorf("a 26.x device supports everything: %+v", caps)
			}
			if caps.Role != c.role || caps.RestMetrics != c.metrics || caps.ThumbnailsEnabled != c.thumbs || caps.ComponentHandling != "Manual" {
				t.Errorf("caps %+v", caps)
			}
			if caps.APIVersion == "" {
				t.Error("version missing")
			}
		})
	}
}

func TestCapabilitiesFromOlderRelease(t *testing.T) {
	s := newSynth(t)
	s.route("/api/RestConfig", 200, `{"ComponentHandling":"Managed","ApiMetricsMode":"SingleRequest"}`)
	s.route("/api/v2/AppSettings/Node/Configuration", 200, `{"appName":"old","versions":{"packageVersion":"V23.01.00"},"thumbnail":{"enable":true}}`)
	s.route("/api/v2/DecodeServices", 200, `{"DecodeServices":[]}`)
	caps, err := s.client(t).Capabilities(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if caps.HasV3Routings || !caps.HasSourcesBackup || caps.HasBulkAlternates || caps.HasStatusIncludeServices || caps.HasPidsBulk {
		t.Errorf("V23.01.00 capabilities: %+v", caps)
	}
	if caps.RestMetrics != RestMetricsAvailable || !caps.ThumbnailsEnabled || caps.Role != RoleUser {
		t.Errorf("caps %+v", caps)
	}
}

func TestRealRedundancyNoBackupConfigured(t *testing.T) {
	r := newReplay(t, "192.0.2.101")
	st, err := r.client(t).Redundancy(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(st.TSBackup) != 0 {
		t.Errorf("no TS backup is configured in the lab: %v", st.TSBackup)
	}
	if len(st.ServiceAlternates) != 6 { // 3 output services + 3 processing services
		t.Fatalf("%d service alternate sets", len(st.ServiceAlternates))
	}
	for _, sa := range st.ServiceAlternates {
		if len(sa.Legs) != 1 || sa.Legs[0].Role != LegAlternate || !sa.Legs[0].Active || sa.Legs[0].State != "Active" {
			t.Errorf("%v legs %+v", sa.Owner, sa.Legs)
		}
	}
	if !st.NodeKnown || !st.Node.Active || len(st.Warnings) != 0 {
		t.Errorf("node %+v known=%v warnings %v", st.Node, st.NodeKnown, st.Warnings)
	}
}

func TestRedundancyWithBackupsAndMerges(t *testing.T) {
	s := newSynth(t)
	s.route("/api/v2/Sources/Backup", 200, `{"sourcesBackupSettings":[
	  {"sourceId":"m1","tsBackup":{"tsBackupMode":"Revertive","backupActivationMode":"Auto","activeBackupTS":2,"backupTSs":[{"id":"b1"},{"id":"b2"}]}},
	  {"sourceId":"m2","tsBackup":{"tsBackupMode":"NonRevertive","activeBackupTS":0,"backupTSs":[]}}]}`)
	s.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[{"outputServiceId":"os1","alternateSources":[
	  {"sourceServiceId":"a","alternateSourceId":0,"activeState":"Inactive","backupServices":[{"backupServiceId":"a-bk","activeState":"Active"}],
	   "mergedServices":[{"mergedServiceId":"mg","backupServices":[{"mergedBackupServiceId":"mg-bk","activeState":"Future"}]}]},
	  {"sourceServiceId":"b","alternateSourceId":1,"activeState":"Active"}]}]}`)
	s.route("/api/v2/Node/Status", 200, `{"nodeActiveState":"Inactive","activeStateTime":7,"nodeOperationalFailure":true}`)
	st, err := s.client(t).Redundancy(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	wantTS := []TSBackupState{{MainSource: "m1", Active: 2, Mode: "Revertive", Activation: "Auto", Backups: []string{"b1", "b2"}}}
	if !reflect.DeepEqual(st.TSBackup, wantTS) {
		t.Errorf("TS backup %+v", st.TSBackup)
	}
	var os1 ServiceAlternates
	for _, sa := range st.ServiceAlternates {
		if sa.Owner == (Ref{KindOutputService, "os1"}) {
			os1 = sa
		}
	}
	want := []ServiceLeg{
		{Source: "a", Role: LegAlternate, Index: 0, State: "Inactive"},
		{Source: "a-bk", Role: LegBackup, Parent: "a", Index: 0, State: "Active", Active: true},
		{Source: "mg", Role: LegMerge, Index: 0},
		{Source: "mg-bk", Role: LegMergeBackup, Parent: "mg", Index: 0, State: "Future"},
		{Source: "b", Role: LegAlternate, Index: 1, State: "Active", Active: true},
	}
	if !reflect.DeepEqual(os1.Legs, want) {
		t.Errorf("legs:\n got %+v\nwant %+v", os1.Legs, want)
	}
	if st.Node.Active || st.Node.ActiveState != "Inactive" || st.Node.ActiveForSeconds != 7 || !st.Node.OperationalFailure || !st.NodeKnown {
		t.Errorf("node %+v", st.Node)
	}
}

func TestDeviceInfoHAAndVLAN(t *testing.T) {
	s := newSynth(t)
	s.route("/api/v2/AppSettings/Node/Configuration", 200, `{"appName":"vDCM-B","nodeUUID":"u-1","versions":{"packageVersion":"V26.01.01","OSName":"Rocky Linux","OSVersion":"9.8"},
	 "mgtPorts":[{"interfaceName":"eno1","IP_Adress":"10.0.0.5"},{"interfaceName":"eno2","IP_Adress":null}],
	 "backup":{"role":"Backup_N_Over_1","currentActivation":"Inactive","powerUpActivation":"ConditionalActive","revertiveMode":"NonRevertive",
	  "heartbeat":{"peerIP":"10.0.0.6","heartbeatUDP":5012},
	  "heartbeatConnections":[{"peerIP":"10.0.0.6","heartbeatUDP":5012,"isMainPeer":true},{"peerIP":"10.0.0.7","heartbeatUDP":5012,"isMainPeer":false}]},
	 "settingsSync":{"syncMode":"Auto","peerIP":"10.0.0.6","syncStatus":"SyncSuccess","statusDetail":"ok"}}`)
	s.route("/api/v2/AppSettings/Xgress/Configuration", 200, `{"serviceBackupSync":"Enabled","videoPorts":[
	 {"interface":"Data1","interfaceName":"ens1","IP_Adress":"192.168.1.10","aliases":["192.168.1.10/24"]}]}`)
	s.route("/api/v2/AppSettings/Xgress/Configuration/Aliases", 200, `{"Aliases":[
	 {"interface":"Data1","vlanId":0,"ipAddress":"192.168.1.10"},{"interface":"Data1","vlanId":0,"ipAddress":"192.168.1.11"},
	 {"interface":"Data1","vlanId":12,"ipAddress":"10.12.0.2"}]}`)
	s.route("/api/v2/AppSettings/Xgress/vlan", 200, `{"vlan":[{"interface":"Data1","interfaceName":"ens1.12","vlanId":12,"ipAddress":"10.12.0.3"}]}`)
	s.route("/api/v2/AppSettings/Xgress/Configuration/IpStreamCreationMode", 200, `{"ipStreamCreationMode":"SourceIP_IP_UDP"}`)
	d, err := s.client(t).DeviceInfo(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(d.MgmtAddrs, []string{"10.0.0.5"}) {
		t.Errorf("mgmt %v", d.MgmtAddrs)
	}
	wantHA := HA{Role: "Backup_N_Over_1", CurrentActivation: "Inactive", PowerUpActivation: "ConditionalActive", RevertiveMode: "NonRevertive",
		PeerAddrs:    []string{"10.0.0.6", "10.0.0.7"},
		Peers:        []HeartbeatPeer{{"10.0.0.6", 5012, true}, {"10.0.0.7", 5012, false}},
		SettingsSync: SettingsSync{Mode: "Auto", Peer: "10.0.0.6", Status: "SyncSuccess", Detail: "ok"}, ServiceBackupSync: "Enabled"}
	if !reflect.DeepEqual(d.HA, wantHA) {
		t.Errorf("HA:\n got %+v\nwant %+v", d.HA, wantHA)
	}
	ifs := InterfaceTable(d.Interfaces)
	if got := ifs.IPs("Data1", 0); !reflect.DeepEqual(got, []string{"192.168.1.10", "192.168.1.11"}) {
		t.Errorf("Data1 addresses %v (the deprecated aliases list must be ignored when /Aliases works)", got)
	}
	if got := ifs.IPs("Data1", 12); !reflect.DeepEqual(got, []string{"10.12.0.2", "10.12.0.3"}) {
		t.Errorf("vlan 12 addresses %v", got)
	}
	if d.IPStreamMode != "SourceIP_IP_UDP" || d.ComponentHandling != "Manual" {
		t.Errorf("mode %q handling %q", d.IPStreamMode, d.ComponentHandling)
	}
}

func TestDeviceInfoDegradesWhenOptionalCallsFail(t *testing.T) {
	s := newSynth(t)
	s.route("/api/v2/AppSettings/Xgress/Configuration/Aliases", 404, `{}`)
	s.route("/api/v2/AppSettings/Xgress/vlan", 500, `{}`)
	s.route("/api/RestConfig", 403, `{}`)
	d, err := s.client(t).DeviceInfo(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Warnings) != 3 {
		t.Errorf("warnings %v", d.Warnings)
	}
	ifs := InterfaceTable(d.Interfaces)
	if got := ifs.IPs("Data1", 0); !reflect.DeepEqual(got, []string{"192.168.1.10"}) {
		t.Errorf("fallback to the deprecated aliases list: %v", got)
	}
	// The node configuration is required.
	s.route("/api/v2/AppSettings/Node/Configuration", 500, `{}`)
	if _, err := s.client(t).DeviceInfo(testCtx(t)); !errors.Is(err, ErrEndpointFailed) {
		t.Errorf("err = %v", err)
	}
}

func TestAppStatusWithProxies(t *testing.T) {
	s := newSynth(t)
	s.route("/api/v2/Proxies/Status", 200, `{"CWG":[{"id":"10","name":"CWG Proxy","type":"Pylon","connections":[{"ipAddress":"10.1.1.1","port":100,"status":"channelConnected"}]}],
	  "EMMg":[{"id":"3","name":"EMM","port":8000,"status":"waitingSocketConnection"}],"Newfangled":[{"id":"x"}]}`)
	s.route("/api/v2/vMFP/Status", 404, `{}`)
	as, err := s.client(t).AppStatus(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	if as.VMFP != nil || len(as.Warnings) != 1 || as.Xgress == nil {
		t.Errorf("status %+v", as)
	}
	want := []ProxyStatus{
		{Kind: "CWG", ID: "10", Name: "CWG Proxy", Type: "Pylon", Connections: []ProxyConnection{{"10.1.1.1:100", "channelConnected"}}},
		{Kind: "EMMg", ID: "3", Name: "EMM", State: "waitingSocketConnection", Connections: []ProxyConnection{{":8000", "waitingSocketConnection"}}},
	}
	if !reflect.DeepEqual(as.Proxies, want) {
		t.Errorf("proxies:\n got %+v\nwant %+v", as.Proxies, want)
	}
}
