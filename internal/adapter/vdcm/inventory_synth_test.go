package vdcm

import (
	"errors"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// A small hand-written device that exercises what the lab captures do not:
// unicast inputs, TS backup, alternates with backups and merges, Zixi and RTMP
// sources, an unknown input type, a stream with two services.
const (
	synthSources = `{"Sources":[
	 {"id":"s1","sw_ref":"1-0-1--","inputType":"XGRESS","xgressSettings":{"interface":"Data1","vlanId":0,"sourceIp":"10.9.9.9","targetIp":"233.1.1.1","targetUdp":5000,"TSID":1,"ONID":2,"channelId":"News","tags":["Folder A"]}},
	 {"id":"s2","sw_ref":"1-0-2--","inputType":"XGRESS","xgressSettings":{"interface":"Data2","targetIp":"0.0.0.0","targetUdp":6000,"sourceIp":"0.0.0.0","sourceIps":["10.8.8.2","10.8.8.1"],"channelId":"content_name"}},
	 {"id":"s3","sw_ref":"1-65532-3--","inputType":"SRT","srtSettings":{"targetUdp":25001,"mode":"Listener","streamId":"","source":{"receptionPort":7000,"interface":"Any","vlanId":0,"sourceIpOverrule":"Interface"},"channelId":"Remote"}},
	 {"id":"s4","sw_ref":"1-65532-4--","inputType":"ZIXI","zixiSettings":{"targetUdp":25002,"streamType":"Pull","source":{"streamName":"z1","sourceIP":"10.5.5.5","sourceUdp":2088,"altSourceIPs":["10.5.5.6"],"interface":"Any"}}},
	 {"id":"s5","sw_ref":"1-65532-5--","inputType":"ABR2TS","abr2tsSettings":{"protocol":"RTMP_ACCEPT","streamKey":"abc123","targetUdp":25003}},
	 {"id":"s6","sw_ref":"1-65532-6--","inputType":"QUANTUM","quantumSettings":{"x":1},"futureField":true}
	],"count":6}`
	synthInputs = `{"InputServices":[
	 {"id":"is1","sw_ref":"1-0-1-1-","source":{"id":"s1","inputType":"XGRESS"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceSystemName":"News One","serviceUserName":"Program 1","syncId":" SYNC-1 "}},
	 {"id":"is2","sw_ref":"1-0-1-2-","source":{"id":"s1","inputType":"XGRESS"},"inputType":"XGRESS","xgressSettings":{"serviceId":2,"serviceSystemName":"News Two","serviceUserName":"Sports"}},
	 {"id":"is3","sw_ref":"1-0-2-1-","source":{"id":"s2","inputType":"XGRESS"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"Backup feed"}},
	 {"id":"is4","sw_ref":"1-65532-3-1-","source":{"id":"s3","inputType":"SRT"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"Remote"}},
	 {"id":"is5","sw_ref":"1-65532-4-1-","source":{"id":"s4","inputType":"ZIXI"},"inputType":"XGRESS","xgressSettings":{"serviceId":1,"serviceUserName":"Zixi svc"}}
	],"count":5}`
	synthOutputTSs = `{"OutputTSs":[
	 {"id":"ots1","sw_ref":"1-0-1--","outputType":"XGRESS","interface":"Data1","targetIp":"239.0.0.1","targetUdp":5000,"TSID":1,"ONID":1,"channelId":"News","sourceIPAddress":"Interface"},
	 {"id":"ots2","sw_ref":"1-0-2--","outputType":"SRT","interface":"Data2","targetUdp":26001,"channelId":"News","srtSettings":{"mode":"Caller","streamId":"abc","target":{"destinationIP":"198.51.100.9","destinationUdp":9000,"receptionPort":0,"interface":"Any"},"dualStreaming":"Enabled","backupStream":{"mode":"Caller","streamId":"abc","target":{"destinationIP":"198.51.100.10","destinationUdp":9000}}}},
	 {"id":"ots3","sw_ref":"1-0-3--","outputType":"RTMP","interface":"Data1","targetUdp":26002,"rtmpSettings":{"destinationUrl":"rtmps://user:pw@live.example.com:443/app","streamKey":"k-1"}},
	 {"id":"ots4","sw_ref":"1-0-4--","outputType":"ZIXI","interface":"Data1","targetUdp":26003,"zixiSettings":{"target":{"streamName":"out1","destination":"10.7.7.7","destinationUdp":2088}}},
	 {"id":"ots5","sw_ref":"1-0-5--","outputType":"SRT","interface":"Data1","targetUdp":26004,"srtSettings":{"mode":"Listener","target":{"receptionPort":8000,"interface":"Any"}}},
	 {"id":"ots6","sw_ref":"1-0-6--","outputType":"HTTP","interface":"TsOverHttp","httpSettings":{"streamName":"tsh","servers":[{"url":"http://127.0.0.1:8091/p/"}]}}
	],"count":6}`
	synthRoutings = `{"OutputServiceRoutings":[
	 {"id":"os1","inputService":{"id":"is1","source":{"id":"s1"}},"descrambledService":{"descrambledServiceId":null},"processedService":{"sourceId":null},
	  "outputService":{"id":"os1","sw_ref":"1-0-1-1-","name":"News One","sid":1,"outputTS":{"id":"ots1","outputType":"XGRESS"}}},
	 {"id":"os2","processedService":{"sourceId":"lt1","sourceUrl":"https://x/api/v2/LinearTranscodeServices/lt1"},
	  "outputService":{"id":"os2","sw_ref":"1-0-2-1-","name":"News HD","sid":1,"outputTS":{"id":"ots2","outputType":"SRT"}}},
	 {"id":"os3","inputService":{"id":"is4"},"outputService":{"id":"os3","name":"Rtmp out","sid":1,"outputTS":{"id":"ots3"}}},
	 {"id":"os4","inputService":{"id":"is5"},"outputService":{"id":"os4","name":"Zixi out","sid":1,"outputTS":{"id":"ots4"}}},
	 {"id":"os5","inputService":{"id":"is3"},"outputService":{"id":"os5","name":"Listener out","sid":1,"outputTS":{"id":"ots5"}}},
	 {"id":"os6","processedService":{"sourceId":"lt1","sourceUrl":"x"},"outputService":{"id":"os6","name":"Http out","sid":1,"outputTS":{"id":"ots6"}}}
	],"count":6}`
	synthLinear = `{"LinearTranscodeServices":[{"id":"lt1","sw_ref":"2-65534-1-1-","name":"Linear #1",
	 "inputService":{"id":"is3","source":{"id":"s2"}},"descrambledService":{"descrambledServiceId":null},
	 "processing":{"id":"lt1","sw_ref":"2-65534-1-1-","processingType":"HD_Transcode","channelId":"News",
	  "serviceSettings":{"userName":"News HD tag"},"serviceBackup":{"serviceBackupMode":"Revertive"},
	  "videoSettings":{"serviceId":"lt1"},"pipSettings":{"serviceId":"pip1"}},"outputs":[]}],"count":1}`
	synthProcAlts = `{"serviceAlternates":[{"processingServiceId":"lt1","processingType":"Transcoding","processingService":{"name":"News HD tag","sid":1},
	 "alternateSources":[
	  {"sourceServiceId":"is3","alternateSourceId":0,"activeState":"Inactive","backupServices":[{"backupServiceId":"is5","activeState":"Active"}]},
	  {"sourceServiceId":"is4","alternateSourceId":1,"activeState":"Active"}]}]}`
	synthOutAlts = `{"serviceAlternates":[{"outputServiceId":"os1","outputService":{"name":"News One","sid":1,"outputTsId":"ots1"},"alternateSources":[
	  {"sourceServiceId":"is1","alternateSourceId":0,"activeState":"Active","backupServices":[{"backupServiceId":"is2","activeState":"Inactive"}],
	   "mergedServices":[{"mergedServiceId":"is4","backupServices":[{"mergedBackupServiceId":"is5","activeState":"Inactive"}]}]},
	  {"sourceServiceId":"is3","alternateSourceId":1,"activeState":"Inactive"}]}]}`
	synthBackup = `{"sourcesBackupSettings":[{"sourceId":"s1","tsBackup":{"tsBackupMode":"Revertive","backupActivationMode":"Always","activeBackupTS":1,"backupTSs":[{"id":"s2"}]}}]}`
)

func synthDevice(t *testing.T) *synth {
	t.Helper()
	s := newSynth(t)
	s.route("/api/v2/Sources", 200, synthSources)
	s.route("/api/v2/InputServices", 200, synthInputs)
	s.route("/api/v2/OutputTSs", 200, synthOutputTSs)
	s.route("/api/v3/OutputServiceRoutings", 200, synthRoutings)
	s.route("/api/v2/LinearTranscodeServices", 200, synthLinear)
	s.route("/api/v2/ProcessingServices/BulkAlternates", 200, synthProcAlts)
	s.route("/api/v2/OutputServices/BulkAlternates", 200, synthOutAlts)
	s.route("/api/v2/Sources/Backup", 200, synthBackup)
	return s
}

func synthInventory(t *testing.T, s *synth, opts ...InventoryOptions) Inventory {
	t.Helper()
	inv, err := s.client(t).Inventory(testCtx(t), opts...)
	if err != nil {
		t.Fatal(err)
	}
	return inv
}

func entityOf(t *testing.T, inv Inventory, k Kind, id string) Entity {
	t.Helper()
	e, ok := inv.Find(k, id)
	if !ok {
		t.Fatalf("no %s %s", k, id)
	}
	return e
}

func ref(k Kind, id string) Ref { return Ref{k, id} }

func edgeOf(t *testing.T, inv Inventory, kind EdgeKind, from, to Ref) Edge {
	t.Helper()
	for _, e := range inv.Edges {
		if e.Kind == kind && e.From == from && e.To == to {
			return e
		}
	}
	t.Fatalf("no %s edge %v -> %v", kind, from, to)
	return Edge{}
}

func TestSynthSourcesAndKeys(t *testing.T) {
	inv := synthInventory(t, synthDevice(t))
	if len(inv.Warnings) != 0 || inv.Partial() {
		t.Fatalf("warnings %v failed %v", inv.Warnings, inv.FailedKinds)
	}
	s1 := entityOf(t, inv, KindSource, "s1")
	want := []string{
		"udp|udp:233.1.1.1:5000|in|sender=10.9.9.9",
		"channel_id|news|in|scope=stream",
		"ts_ident|2:1|in",
	}
	if got := keyStrings(s1.Keys); !reflect.DeepEqual(got, want) {
		t.Errorf("s1 keys:\n got %v\nwant %v", got, want)
	}
	if s1.Attrs["sender"] != "10.9.9.9" || !reflect.DeepEqual(s1.Attrs["tags"], []string{"Folder A"}) {
		t.Errorf("s1 attrs %v", s1.Attrs)
	}

	// Unicast input on Data2: one key per address of the interface; the
	// placeholder channel id gives no channel_id key; senders come from sourceIps.
	s2 := entityOf(t, inv, KindSource, "s2")
	if got := keyStrings(s2.Keys); !reflect.DeepEqual(got, []string{"udp|udp:192.168.2.10:6000|in|sender=10.8.8.1,10.8.8.2,unicast=true"}) {
		t.Errorf("s2 keys %v", got)
	}
	if s2.Attrs["metricTS"] != "0.0.0.0:6000" || s2.Attrs["sender"] != "10.8.8.1,10.8.8.2" {
		t.Errorf("s2 attrs %v", s2.Attrs)
	}

	// SRT listener on Any: every data-interface address.
	s3 := entityOf(t, inv, KindSource, "s3")
	wantSRT := []string{"srt|srt:192.168.1.10:7000|in|mode=listener", "srt|srt:192.168.2.10:7000|in|mode=listener", "channel_id|remote|in|scope=stream"}
	if got := keyStrings(s3.Keys); !reflect.DeepEqual(got, wantSRT) {
		t.Errorf("s3 keys %v", got)
	}
	if s3.Attrs["metricTS"] != ":25001" || s3.Protocol != "SRT" {
		t.Errorf("s3 %v %s", s3.Attrs, s3.Protocol)
	}

	s4 := entityOf(t, inv, KindSource, "s4")
	wantZixi := []string{"zixi|zixi:z1|in", "zixi|zixi:10.5.5.5:2088/z1|in", "zixi|zixi:10.5.5.6:2088/z1|in"}
	if got := keyStrings(s4.Keys); !reflect.DeepEqual(got, wantZixi) {
		t.Errorf("s4 keys %v", got)
	}
	if s4.Name != "z1" || s4.Protocol != "ZIXI" || s4.Attrs["metricTS"] != ":25002" {
		t.Errorf("s4 %q %s %v", s4.Name, s4.Protocol, s4.Attrs)
	}

	s5 := entityOf(t, inv, KindSource, "s5")
	if got := keyStrings(s5.Keys); !reflect.DeepEqual(got, []string{"rtmp|rtmp:abc123|in|form=stream_key"}) || s5.Protocol != "RTMP" {
		t.Errorf("s5 %v %s", got, s5.Protocol)
	}

	// An input type this adapter has never seen is kept, with its own name as
	// the protocol and no keys.
	s6 := entityOf(t, inv, KindSource, "s6")
	if s6.Protocol != "QUANTUM" || s6.Attrs["inputType"] != "QUANTUM" || len(s6.Keys) != 0 || len(s6.Raw) == 0 {
		t.Errorf("s6 %+v", s6)
	}
}

func TestSynthServicesAndKeys(t *testing.T) {
	inv := synthInventory(t, synthDevice(t))
	// s1 carries two services: the channel id is scoped by service id.
	is1 := entityOf(t, inv, KindInputService, "is1")
	want := []string{"sync_id|SYNC-1|in", "svc_ident|sid:1|in", "svc_ident|name:news one|in", "svc_ident|name:program 1|in", "channel_id|news#1|in|scope=service"}
	if got := keyStrings(is1.Keys); !reflect.DeepEqual(got, want) {
		t.Errorf("is1 keys:\n got %v\nwant %v", got, want)
	}
	if is1.Name != "News One" {
		t.Errorf("vDCM's default \"Program 1\" must not be preferred over the announced name: %q", is1.Name)
	}
	if got := entityOf(t, inv, KindInputService, "is2").Name; got != "Sports" {
		t.Errorf("operator name %q", got)
	}
	is3 := entityOf(t, inv, KindInputService, "is3")
	for _, k := range is3.Keys {
		if k.Type == KeyChannelID || k.Type == KeySyncID {
			t.Errorf("is3 must have no channel_id or sync_id key: %+v", k)
		}
	}
	if is4 := entityOf(t, inv, KindInputService, "is4"); is4.Protocol != "SRT" || is4.Attrs["inputType"] != "XGRESS" {
		t.Errorf("an XGRESS input service of an SRT source takes the source's protocol: %+v", is4)
	}
	// The linear transcode service.
	lt := entityOf(t, inv, KindProcessingService, "lt1")
	if lt.Name != "News HD tag" || lt.Attrs["usertag"] != "News HD tag" || lt.Attrs["family"] != "linear_transcode" ||
		lt.Attrs["serviceBackupMode"] != "Revertive" || lt.Attrs["detailUnavailable"] != nil {
		t.Errorf("lt1 %+v", lt)
	}
	if got := keyStrings(lt.Keys); !reflect.DeepEqual(got, []string{"channel_id|news||scope=stream"}) {
		t.Errorf("lt1 keys %v", got)
	}
	// A PIP service id resolves to its linear service.
	e := edgeOf(t, inv, EdgeProcesses, ref(KindInputService, "is3"), ref(KindProcessingService, "lt1"))
	if e.Active == nil || *e.Active {
		t.Errorf("is3 is the configured but inactive leg: %+v", e)
	}
}

func TestSynthOutputKeys(t *testing.T) {
	inv := synthInventory(t, synthDevice(t))
	cases := []struct {
		id   string
		want []string
		meta string
	}{
		{"ots1", []string{"udp|udp:239.0.0.1:5000|out|sender=192.168.1.10", "channel_id|news|out|scope=stream", "ts_ident|1:1|out"}, "239.0.0.1:5000"},
		{"ots2", []string{"srt|srt:198.51.100.9:9000|out|mode=caller,streamId=abc", "srt|srt:198.51.100.10:9000|out|leg=backup,mode=caller,streamId=abc", "channel_id|news|out|scope=stream"}, ":26001"},
		{"ots3", []string{"rtmp|rtmp:live.example.com/app/k-1|out", "rtmp|rtmp:k-1|out|form=stream_key"}, ":26002"},
		{"ots4", []string{"zixi|zixi:out1|out", "zixi|zixi:10.7.7.7:2088/out1|out"}, ":26003"},
		// Listener output on Data1 with target interface Any: it listens on every data address of the device (a caller
		// may dial any of them), not only on the address of the output's own interface.
		{"ots5", []string{"srt|srt:192.168.1.10:8000|out|mode=listener", "srt|srt:192.168.2.10:8000|out|mode=listener"}, ":26004"},
		{"ots6", []string{"http_ts|http_ts:http://127.0.0.1:8091/p/tsh|out", "http_ts|http_ts:http://127.0.0.1:8091/p/tsh.stsp|out"}, ":0"},
	}
	for _, c := range cases {
		t.Run(c.id, func(t *testing.T) {
			e := entityOf(t, inv, KindOutputTS, c.id)
			if got := keyStrings(e.Keys); !reflect.DeepEqual(got, c.want) {
				t.Errorf("keys:\n got %v\nwant %v", got, c.want)
			}
			if e.Attrs["metricTS"] != c.meta {
				t.Errorf("metricTS %v, want %s", e.Attrs["metricTS"], c.meta)
			}
		})
	}
	// Credentials in the RTMP URL never reach the attributes.
	if u := entityOf(t, inv, KindOutputTS, "ots3").Attrs["destinationUrl"]; u != "rtmps://live.example.com/app" {
		t.Errorf("destinationUrl %v", u)
	}
}

func TestSynthGraphRedundancyEdges(t *testing.T) {
	inv := synthInventory(t, synthDevice(t))
	// TS backup: s1 is the main, s2 its backup, and the backup is active.
	e := edgeOf(t, inv, EdgeTSBackup, ref(KindSource, "s1"), ref(KindSource, "s2"))
	if e.Active == nil || !*e.Active || e.Attrs["index"] != 1 || e.Attrs["mode"] != "Revertive" {
		t.Errorf("ts_backup %+v", e)
	}
	s1, s2 := entityOf(t, inv, KindSource, "s1"), entityOf(t, inv, KindSource, "s2")
	if s1.Attrs["activeBackupTS"] != 1 || s1.Attrs["backupCount"] != 1 || s2.Attrs["backupOf"] != "s1" {
		t.Errorf("backup attrs: %v / %v", s1.Attrs, s2.Attrs)
	}
	// Output service os1: routed from is1 (active), alternate is3, backup is2,
	// merged is4 with backup is5.
	os1 := ref(KindOutputService, "os1")
	cases := []struct {
		kind   EdgeKind
		from   string
		active *bool
	}{
		{EdgeRoutes, "is1", boolPtr(true)},
		{EdgeBackup, "is2", boolPtr(false)},
		{EdgeMerge, "is4", nil},
		{EdgeBackup, "is5", boolPtr(false)},
		{EdgeAlternate, "is3", boolPtr(false)},
	}
	for _, c := range cases {
		got := edgeOf(t, inv, c.kind, ref(KindInputService, c.from), os1)
		if !reflect.DeepEqual(got.Active, c.active) {
			t.Errorf("%s %s -> os1: active %v, want %v", c.kind, c.from, got.Active, c.active)
		}
	}
	// Processing service lt1: is3 is the configured input, is4 an alternate
	// that is on air, is5 a backup of is3.
	lt := ref(KindProcessingService, "lt1")
	if e := edgeOf(t, inv, EdgeAlternate, ref(KindInputService, "is4"), lt); e.Active == nil || !*e.Active {
		t.Errorf("alternate %+v", e)
	}
	if e := edgeOf(t, inv, EdgeBackup, ref(KindInputService, "is5"), lt); e.Active == nil || !*e.Active || e.Attrs["of"] != "is3" {
		t.Errorf("backup %+v", e)
	}
	// Structure and chain.
	edgeOf(t, inv, EdgeContains, ref(KindSource, "s1"), ref(KindInputService, "is1"))
	edgeOf(t, inv, EdgeContains, ref(KindOutputTS, "ots1"), os1)
	edgeOf(t, inv, EdgeRoutes, lt, ref(KindOutputService, "os2"))
	edgeOf(t, inv, EdgeRoutes, lt, ref(KindOutputService, "os6"))
	blocks := func(id string) []string {
		b, _ := entityOf(t, inv, KindOutputService, id).Attrs["blocks"].([]string)
		return b
	}
	if !reflect.DeepEqual(blocks("os1"), []string{"passthrough"}) || !reflect.DeepEqual(blocks("os2"), []string{"transcoding"}) {
		t.Errorf("blocks os1 %v os2 %v", blocks("os1"), blocks("os2"))
	}
	if !reflect.DeepEqual(blocks("os3"), []string{"passthrough", "protocol_conversion"}) {
		t.Errorf("an SRT source routed to an RTMP output is a protocol conversion: %v", blocks("os3"))
	}
	// origin is the stable form of upstreamKind.
	for id, want := range map[string]string{"os1": "passthrough", "os2": "processed", "os3": "passthrough"} {
		if got := entityOf(t, inv, KindOutputService, id).Attrs["origin"]; got != want {
			t.Errorf("origin of %s = %v, want %s", id, got, want)
		}
	}
}

func TestOutputOrigin(t *testing.T) {
	for _, c := range []struct {
		kind   string
		blocks []string
		want   string
	}{
		{"input", []string{"passthrough"}, "passthrough"},
		{"descrambled", []string{"descrambling"}, "descrambled"},
		{"processed", []string{"abr"}, "processed"},
		{"processed", []string{"decoding"}, "decoded"},
		{"virtual", nil, "unknown"},
		{"unknown", nil, "unknown"},
		{"", nil, "unknown"},
	} {
		if got := outputOrigin(c.kind, c.blocks); got != c.want {
			t.Errorf("outputOrigin(%q, %v) = %q, want %q", c.kind, c.blocks, got, c.want)
		}
	}
}

func TestSynthPlaceholderOptionIsApplied(t *testing.T) {
	s := synthDevice(t)
	inv := synthInventory(t, s, InventoryOptions{PlaceholderChannelIDs: []string{"News"}})
	for _, e := range inv.Entities {
		for _, k := range e.Keys {
			if k.Type == KeyChannelID && strings.HasPrefix(k.Value, "news") {
				t.Errorf("%v: configured placeholder produced %q", e.Ref(), k.Value)
			}
		}
	}
	// content_name is no longer a placeholder: s2 now keys on it.
	s2 := entityOf(t, inv, KindSource, "s2")
	if _, ok := hasKey(s2, KeyChannelID, "content_name"); !ok {
		t.Errorf("s2 keys %v", s2.Keys)
	}
}

func TestSynthDeviceInfoSuppliedByCaller(t *testing.T) {
	s := synthDevice(t)
	dev := DeviceInfo{Interfaces: []Interface{{Name: "Data1", Kind: InterfaceData, Addrs: []string{"1.1.1.1", "1.1.1.2"}}}}
	inv := synthInventory(t, s, InventoryOptions{Device: &dev, ComponentHandling: "Manual"})
	if s.hit("/api/v2/AppSettings") || s.hit("/api/RestConfig") {
		t.Fatalf("Inventory read the device again although DeviceInfo was supplied: %v", s.requested())
	}
	s3 := entityOf(t, inv, KindSource, "s3")
	if got := keyStrings(s3.Keys); got[0] != "srt|srt:1.1.1.1:7000|in|mode=listener" || got[1] != "srt|srt:1.1.1.2:7000|in|mode=listener" {
		t.Errorf("keys %v", got)
	}
}

func TestSynthResolverAddsAddressKeys(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/Sources", 200, `{"Sources":[{"id":"c1","inputType":"SRT","srtSettings":{"targetUdp":25001,"mode":"Caller","source":{"sourceIP":"relay.example.net","sourceUdp":9000}}}]}`)
	calls := 0
	inv := synthInventory(t, s, InventoryOptions{Resolve: func(h string) []string { calls++; return []string{"198.51.100.7"} }})
	got := keyStrings(entityOf(t, inv, KindSource, "c1").Keys)
	want := []string{"srt|srt:relay.example.net:9000|in|mode=caller", "srt|srt:198.51.100.7:9000|in|mode=caller"}
	if !reflect.DeepEqual(got, want) || calls != 1 {
		t.Errorf("keys %v (resolver calls %d)", got, calls)
	}
}

// ---- failures --------------------------------------------------------------------

func kindsOf(inv Inventory) []string {
	var out []string
	for _, k := range inv.FailedKinds {
		out = append(out, string(k))
	}
	sort.Strings(out)
	return out
}

func TestSynthListFailuresAreWarningsNotErrors(t *testing.T) {
	cases := []struct {
		name     string
		path     string
		status   int
		want     []string // FailedKinds
		families []string
		is       error
	}{
		{"output TSs 500", "/api/v2/OutputTSs", 500, []string{"output_ts"}, nil, ErrEndpointFailed},
		{"sources 403", "/api/v2/Sources", 403, []string{"source"}, nil, ErrForbidden},
		{"packagers 404", "/api/v2/Packagers", 404, []string{"packager", "packager_format"}, nil, ErrNotSupported},
		{"packagers 410", "/api/v2/Packagers", 410, []string{"packager", "packager_format"}, nil, ErrNotSupported},
		{"linear transcode 500", "/api/v2/LinearTranscodeServices", 500, []string{"processing_service"}, []string{"linear_transcode"}, ErrEndpointFailed},
		// processing_service is shared: a list the account may not read only
		// reports its family, not the whole kind.
		{"decode 403", "/api/v2/DecodeServices", 403, []string{"decode_output"}, []string{"decode"}, ErrForbidden},
		{"abr 403 on both generations", "/api/v3/ABRServices|/api/v2/ABRServices", 403, []string{"profile"}, []string{"abr"}, ErrForbidden},
		{"routings 500", "/api/v3/OutputServiceRoutings", 500, []string{"output_service"}, nil, ErrEndpointFailed},
		{"ts routings 500", "/api/v2/OutputTSRoutings", 500, []string{"output_ltts"}, nil, ErrEndpointFailed},
		{"input services 500", "/api/v2/InputServices", 500, []string{"input_service"}, nil, ErrEndpointFailed},
		{"srtSource 404 only costs a warning", "/api/v2/Sources/srtSource", 404, nil, nil, ErrNotSupported},
		{"backup 404 only costs a warning", "/api/v2/Sources/Backup", 404, nil, nil, ErrNotSupported},
		{"bulk alternates 500", "/api/v2/OutputServices/BulkAlternates", 500, nil, nil, ErrEndpointFailed},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := synthDevice(t)
			paths := strings.Split(c.path, "|")
			for _, p := range paths {
				s.route(p, c.status, `{"code":1}`)
			}
			inv := synthInventory(t, s)
			if got := kindsOf(inv); !reflect.DeepEqual(got, orEmpty(c.want)) {
				t.Errorf("FailedKinds %v, want %v", got, c.want)
			}
			if !reflect.DeepEqual(inv.FailedFamilies, c.families) {
				t.Errorf("FailedFamilies %v, want %v", inv.FailedFamilies, c.families)
			}
			last := paths[len(paths)-1]
			if len(inv.Failures) != 1 || !strings.HasPrefix(inv.Failures[0].Path, last) || !errors.Is(inv.Failures[0].Err, c.is) {
				t.Errorf("failures %+v", inv.Failures)
			}
			if len(inv.Warnings) == 0 || !strings.Contains(inv.Warnings[0], last) {
				t.Errorf("warnings %v", inv.Warnings)
			}
			if !inv.Partial() {
				t.Error("Partial() is false")
			}
			// Only a fault of the device is a fault: a list the account or release does not offer is a warning.
			if fault := errors.Is(c.is, ErrEndpointFailed); inv.Degraded() != fault || fault && (len(inv.Faults) != 1 || !strings.Contains(inv.Faults[0], last)) {
				t.Errorf("Degraded() = %v, Faults %v, want a fault: %v", inv.Degraded(), inv.Faults, fault)
			}
			// No dangling edges, whatever failed.
			ids := map[Ref]bool{}
			for _, e := range inv.Entities {
				ids[e.Ref()] = true
			}
			for _, ed := range inv.Edges {
				for _, end := range []Ref{ed.From, ed.To} {
					if !ids[end] && !inv.KindFailed(end.Kind) {
						t.Errorf("edge %s %v -> %v refers to %v which is neither present nor in a failed kind", ed.Kind, ed.From, ed.To, end)
					}
				}
			}
		})
	}
}

func orEmpty(s []string) []string {
	if s == nil {
		return nil
	}
	return s
}

func TestSynthOutputTSListFailureKeepsOutputServices(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/OutputTSs", 500, `{}`)
	inv := synthInventory(t, s)
	if len(inv.ByKind(KindOutputService)) != 6 {
		t.Fatalf("%d output services", len(inv.ByKind(KindOutputService)))
	}
	// The output TSs are rebuilt from the copies embedded in the routings and
	// marked as such.
	ts := entityOf(t, inv, KindOutputTS, "ots1")
	if ts.Attrs["detailUnavailable"] != true {
		t.Errorf("ots1 %v", ts.Attrs)
	}
}

func TestSynthInputServiceListFailureKeepsGraph(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/InputServices", 500, `{}`)
	inv := synthInventory(t, s)
	is1 := entityOf(t, inv, KindInputService, "is1")
	if is1.Attrs["detailUnavailable"] != true || is1.Protocol != "UDP" {
		t.Errorf("is1 %+v", is1)
	}
	edgeOf(t, inv, EdgeRoutes, ref(KindInputService, "is1"), ref(KindOutputService, "os1"))
}

func TestSynthProcessingListFailureRebuildsFromBulkAlternatesAndRoutings(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/LinearTranscodeServices", 500, `{}`)
	inv := synthInventory(t, s)
	lt := entityOf(t, inv, KindProcessingService, "lt1")
	if lt.Attrs["detailUnavailable"] != true || lt.Name != "News HD tag" || lt.Attrs["family"] != "linear_transcode" {
		t.Errorf("lt1 %+v", lt)
	}
	edgeOf(t, inv, EdgeRoutes, ref(KindProcessingService, "lt1"), ref(KindOutputService, "os2"))
	edgeOf(t, inv, EdgeProcesses, ref(KindInputService, "is3"), ref(KindProcessingService, "lt1"))

	// Without BulkAlternates the routing's sourceUrl still names a linear service.
	s.route("/api/v2/ProcessingServices/BulkAlternates", 500, `{}`)
	inv = synthInventory(t, s)
	lt = entityOf(t, inv, KindProcessingService, "lt1")
	if lt.Attrs["detailUnavailable"] != true || lt.Attrs["family"] != "linear_transcode" {
		t.Errorf("lt1 from routing only: %+v", lt)
	}
	edgeOf(t, inv, EdgeRoutes, ref(KindProcessingService, "lt1"), ref(KindOutputService, "os2"))
}

func TestSynthRoutingListFailureFallsBackToProcessingOutputs(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/LinearTranscodeServices", 200, `{"LinearTranscodeServices":[{"id":"lt1","name":"L","inputService":{"id":"is3"},
	 "processing":{"id":"lt1","processingType":"HD_Transcode","videoSettings":{"serviceId":"lt1"},"pipSettings":{"serviceId":"pip1"}},
	 "outputs":[{"processingServiceId":"Main","outputService":{"id":"osx","name":"X","sid":1,"outputTS":{"id":"ots1"}}},
	            {"processingServiceId":"pip1","outputService":{"id":"osp","name":"P","sid":2,"outputTS":{"id":"ots2"}}}]}]}`)
	s.route("/api/v3/OutputServiceRoutings", 403, `{}`)
	s.route("/api/v2/OutputServiceRoutings", 403, `{}`)
	s.route("/api/v2/OutputServices/BulkAlternates", 500, `{}`)
	inv := synthInventory(t, s)
	if !inv.KindFailed(KindOutputService) {
		t.Fatalf("failed kinds %v", inv.FailedKinds)
	}
	x := entityOf(t, inv, KindOutputService, "osx")
	if x.Attrs["detailUnavailable"] != true {
		t.Errorf("osx %+v", x.Attrs)
	}
	edgeOf(t, inv, EdgeRoutes, ref(KindProcessingService, "lt1"), ref(KindOutputService, "osx"))
	e := edgeOf(t, inv, EdgeRoutes, ref(KindProcessingService, "lt1"), ref(KindOutputService, "osp"))
	if e.Attrs["via"] != "processed" {
		t.Errorf("edge %+v", e)
	}
}

func TestSynthHardErrorsFailTheSnapshot(t *testing.T) {
	t.Run("unreachable", func(t *testing.T) {
		s := synthDevice(t)
		c := s.client(t)
		s.Close()
		if _, err := c.Inventory(testCtx(t)); !errors.Is(err, ErrUnreachable) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("busy", func(t *testing.T) {
		s := synthDevice(t)
		s.route("/api/v2/InputServices", 503, `{}`)
		if _, err := s.client(t).Inventory(testCtx(t), InventoryOptions{Device: &DeviceInfo{}}); !errors.Is(err, ErrBusy) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("authentication", func(t *testing.T) {
		s := synthDevice(t)
		s.route("/api/v2/Packagers", 401, `{}`)
		if _, err := s.client(t).Inventory(testCtx(t), InventoryOptions{Device: &DeviceInfo{}}); !errors.Is(err, ErrAuth) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("cancelled", func(t *testing.T) {
		s := synthDevice(t)
		ctx, cancel := contextWithCancel(t)
		cancel()
		if _, err := s.client(t).Inventory(ctx); err == nil {
			t.Fatal("cancelled context did not fail")
		}
	})
}

func TestSynthDeviceInfoFailureIsAWarning(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/AppSettings/Node/Configuration", 500, `{}`)
	inv := synthInventory(t, s)
	if len(inv.Warnings) == 0 || !strings.Contains(inv.Warnings[0], "device info unavailable") {
		t.Fatalf("warnings %v", inv.Warnings)
	}
	// Without interfaces a listener has no address to be keyed by; the rest is intact.
	if got := entityOf(t, inv, KindSource, "s3").Keys; len(got) != 1 || got[0].Type != KeyChannelID {
		t.Errorf("s3 keys %+v", got)
	}
	if len(inv.ByKind(KindSource)) != 6 {
		t.Errorf("%d sources", len(inv.ByKind(KindSource)))
	}
}

func TestSynthManagedComponentHandlingUsesV2(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/RestConfig", 200, `{"ComponentHandling":"Managed"}`)
	s.route("/api/v2/OutputServiceRoutings", 200, synthRoutings)
	inv := synthInventory(t, s)
	if s.hit("/api/v3/") {
		t.Fatalf("v3 endpoints requested for a Managed device: %v", s.requested())
	}
	if !s.hit("/api/v2/OutputServiceRoutings") || !s.hit("/api/v2/ABRServices") || !s.hit("/api/v2/ABREncodeServices") {
		t.Fatalf("v2 endpoints not used: %v", s.requested())
	}
	if len(inv.ByKind(KindOutputService)) != 6 {
		t.Errorf("%d output services", len(inv.ByKind(KindOutputService)))
	}
}

func TestSynthForbiddenV3RetriesOnV2(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v3/OutputServiceRoutings", 403, `{}`)
	s.route("/api/v2/OutputServiceRoutings", 200, synthRoutings)
	s.route("/api/v3/ABRServices", 404, `{}`)
	inv := synthInventory(t, s)
	if inv.Partial() || len(inv.ByKind(KindOutputService)) != 6 {
		t.Fatalf("failures %+v, %d output services", inv.Failures, len(inv.ByKind(KindOutputService)))
	}
	if !s.hit("/api/v3/OutputServiceRoutings") || !s.hit("/api/v2/OutputServiceRoutings") || !s.hit("/api/v2/ABRServices") {
		t.Fatalf("requests %v", s.requested())
	}
	// Both versions refused: one failure, naming the last path tried.
	s.route("/api/v2/OutputServiceRoutings", 403, `{}`)
	inv = synthInventory(t, s)
	if !inv.KindFailed(KindOutputService) || len(inv.Failures) != 1 {
		t.Fatalf("failed %v failures %+v", inv.FailedKinds, inv.Failures)
	}
}

func TestSynthDescrambledRoutingResolvesToInputService(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/DescramblingRoutings", 200, `{"DescramblingRoutings":[{"id":"d1","inputService":{"id":"is1"},"descrambling":{"descramblingType":"CAM"},
	  "outputs":[{"outputId":"o1","descrambledServiceId":"ds-1","outputService":{"id":"os1"}}]}]}`)
	s.route("/api/v3/OutputServiceRoutings", 200, `{"OutputServiceRoutings":[{"id":"r","descrambledService":{"descrambledServiceId":"ds-1"},
	  "outputService":{"id":"osd","name":"Descrambled","sid":1,"outputTS":{"id":"ots1"}}}]}`)
	inv := synthInventory(t, s)
	e := edgeOf(t, inv, EdgeRoutes, ref(KindInputService, "is1"), ref(KindOutputService, "osd"))
	if e.Attrs["via"] != "descrambled" || e.Attrs["descrambled"] != true {
		t.Errorf("edge %+v", e)
	}
	if b, _ := entityOf(t, inv, KindOutputService, "osd").Attrs["blocks"].([]string); !reflect.DeepEqual(b, []string{"descrambling"}) {
		t.Errorf("blocks %v", b)
	}
	if got := entityOf(t, inv, KindOutputService, "osd").Attrs["origin"]; got != "descrambled" {
		t.Errorf("origin %v", got)
	}
}

func TestSynthDecodeChainAndUnicastOutputKeys(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/DecodeServices", 200, `{"DecodeServices":[{"id":"dec1","sw_ref":"2-65534-0-1-","name":"Decode #0","inputService":{"id":"is1"},
	  "processing":{"id":"dec1","processingType":"Decode","serviceId":"dec1","channelId":"News","serviceSettings":{"userName":"ESPORT"}},
	  "outputs":[{"id":"do1","sw_ref":"2-0-1--","interface":"SDI1","outputType":"SDI","userName":null},
	             {"id":"do2","interface":"SDIoIP1","outputType":"SDI_2110","userName":"Studio A","channelId":"News"}]}]}`)
	s.route("/api/v2/OutputTSs", 200, `{"OutputTSs":[{"id":"ots1","outputType":"XGRESS","interface":"Data1","targetIp":"172.16.0.9","targetUdp":34001}]}`)
	inv := synthInventory(t, s)
	do1, do2 := entityOf(t, inv, KindDecodeOutput, "do1"), entityOf(t, inv, KindDecodeOutput, "do2")
	if do1.Protocol != "SDI" || do1.Name != "SDI1" || do2.Protocol != "ST2110" || do2.Name != "Studio A" {
		t.Errorf("decode outputs %+v / %+v", do1, do2)
	}
	if got := keyStrings(do2.Keys); !reflect.DeepEqual(got, []string{"channel_id|news|out|scope=stream"}) {
		t.Errorf("do2 keys %v", got)
	}
	edgeOf(t, inv, EdgeProcesses, ref(KindProcessingService, "dec1"), ref(KindDecodeOutput, "do1"))
	edgeOf(t, inv, EdgeProcesses, ref(KindInputService, "is1"), ref(KindProcessingService, "dec1"))
	if len(inv.ByKind(KindOutputService)) != 6 {
		t.Errorf("the decode chain must not add output services")
	}
	ots := entityOf(t, inv, KindOutputTS, "ots1")
	if got := keyStrings(ots.Keys); !reflect.DeepEqual(got, []string{"udp|udp:172.16.0.9:34001|out|sender=192.168.1.10"}) {
		t.Errorf("unicast target keys %v", got)
	}
}

func TestSynthPackagerResolvesInputByNameWhenIDIsMissing(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/Packagers", 200, `{"Packagers":[{"id":"pk1","sw_ref":"1-0--1-","name":"Pkg","interface":"Data1",
	 "ats":[{"id":"a1","outputTSId":"00000000-0000-0000-0000-000000000000","outputTSName":"named"},{"id":"a2","outputTSId":"ots1","name":"in2"},{"id":"a3","outputTSId":"","outputTSName":""}],
	 "formats":[{"id":"f1","type":"HLS","publish":"Auto_Paused","hls":{"servers":[{"storageURL":"http://u:p@origin/x","publishingURL":"https://cdn.example.com/hls/"}],"presentations":[{"name":"master"}]}},
	            {"id":"f2","type":"CMAF","publish":"Newmode","cmaf":{"servers":[{"publishingURL":"https://cdn.example.com/cmaf"}],"dash_presentations":[{"name":"d"}],"hls_presentations":[{"name":"h"}]}}]}]}`)
	s.route("/api/v2/OutputTSs", 200, `{"OutputTSs":[{"id":"ots1","outputType":"XGRESS","interface":"Data1","targetIp":"239.0.0.1","targetUdp":5000},{"id":"ots9","name":"named","outputType":"SRT","targetUdp":26009}]}`)
	inv := synthInventory(t, s)
	pk := ref(KindPackager, "pk1")
	edgeOf(t, inv, EdgePackages, pk, ref(KindOutputTS, "ots1"))
	edgeOf(t, inv, EdgePackages, pk, ref(KindOutputTS, "ots9"))
	if n := len(inv.EdgesOf(EdgePackages)); n != 2 {
		t.Errorf("%d packages edges (an input stream without an SPTS gets none)", n)
	}
	f1 := entityOf(t, inv, KindPackagerFormat, "f1")
	wantKeys := []string{"abr_url|abr_url:https://cdn.example.com/hls/master|out", "abr_url|abr_url:https://cdn.example.com/hls/master.m3u8|out"}
	if got := keyStrings(f1.Keys); !reflect.DeepEqual(got, wantKeys) || f1.Protocol != "HLS" || f1.Attrs["publishState"] != "auto_paused" {
		t.Errorf("f1 %v %s %v", got, f1.Protocol, f1.Attrs)
	}
	if !reflect.DeepEqual(f1.Attrs["storageUrls"], []string{"http://origin/x"}) {
		t.Errorf("credentials must be stripped from URLs: %v", f1.Attrs["storageUrls"])
	}
	f2 := entityOf(t, inv, KindPackagerFormat, "f2")
	if f2.Attrs["publishState"] != "newmode" || len(f2.Keys) != 4 || f2.Protocol != "CMAF" {
		t.Errorf("f2 %+v", f2)
	}
	edgeOf(t, inv, EdgeContains, pk, ref(KindPackagerFormat, "f1"))
	if b, _ := entityOf(t, inv, KindOutputService, "os1").Attrs["blocks"].([]string); !reflect.DeepEqual(b, []string{"passthrough", "packaging"}) {
		t.Errorf("os1 blocks %v", b)
	}
}

// Only GET (and the login POST) ever reach the device, and only the endpoints
// of docs/API_SPEC.md section 7.3.
func TestSynthRequestsStayOnTheAllowList(t *testing.T) {
	s := synthDevice(t)
	c := s.client(t)
	ctx := testCtx(t)
	if _, err := c.Inventory(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DeviceInfo(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.NodeStatus(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.AppStatus(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.SlowFacts(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Capabilities(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Redundancy(ctx); err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{}
	for p := range synthDefaults {
		allowed[p] = true
	}
	for _, line := range s.fakeVDCM.requests {
		method, uri, _ := strings.Cut(line, " ")
		path, _, _ := strings.Cut(uri, "?")
		switch {
		case method == "POST" && path == "/api/authenticate":
		case method == "GET" && allowed[path]:
		default:
			t.Errorf("request outside the allow-list: %s", line)
		}
		for _, banned := range []string{"/Bitrates/Reset", "/Logs", "/Activate", "/BulkActivate", "ExternalServiceLoss", "/Reboot", "/Restart", "ForcedSettingSync"} {
			if strings.Contains(path, banned) {
				t.Errorf("forbidden endpoint requested: %s", line)
			}
		}
	}
}

// The census is the set of processingServiceId that BulkAlternates listed, only when that list was read in full and was not
// empty. It is there even when the processing list itself failed, which is the point: it licenses absence.
func TestSynthProcessingCensus(t *testing.T) {
	one := map[string]bool{"lt1": true}
	cases := []struct {
		name   string
		setup  func(s *synth)
		want   map[string]bool
		failed bool // processing_service in FailedKinds
	}{
		{"list read", func(s *synth) {}, one, false},
		{"linear list 500, census still there", func(s *synth) { s.route("/api/v2/LinearTranscodeServices", 500, `{}`) }, one, true},
		{"census lists a service nobody else lists", func(s *synth) {
			s.route("/api/v2/LinearTranscodeServices", 500, `{}`)
			s.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[
			 {"processingServiceId":" lt1 ","processingType":"Transcoding","alternateSources":[{"sourceServiceId":"is3","alternateSourceId":0}]},
			 {"processingServiceId":"lt2","processingType":"Transcoding"},{"processingType":"Transcoding"}]}`)
		}, map[string]bool{"lt1": true, "lt2": true}, true},
		{"bulk alternates 500", func(s *synth) { s.route("/api/v2/ProcessingServices/BulkAlternates", 500, `{}`) }, nil, false},
		{"bulk alternates 403", func(s *synth) { s.route("/api/v2/ProcessingServices/BulkAlternates", 403, `{}`) }, nil, false},
		{"a skipped item", func(s *synth) {
			s.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[{"processingServiceId":"lt1","processingType":"Transcoding"},7]}`)
		}, nil, false},
		{"empty list", func(s *synth) { s.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[]}`) }, nil, false},
		{"only items without an id", func(s *synth) {
			s.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[{"processingType":"Transcoding"}]}`)
		}, nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := synthDevice(t)
			c.setup(s)
			inv := synthInventory(t, s)
			if !reflect.DeepEqual(inv.ProcessingCensus, c.want) {
				t.Errorf("ProcessingCensus %v, want %v", inv.ProcessingCensus, c.want)
			}
			if inv.KindFailed(KindProcessingService) != c.failed {
				t.Errorf("FailedKinds %v", inv.FailedKinds)
			}
			// Absence is concluded only with a census, and never for a service the census lists.
			if inv.ProcessingAbsent("gone") != (c.want != nil) || inv.ProcessingAbsent("lt1") != (c.want != nil && !c.want["lt1"]) {
				t.Errorf("ProcessingAbsent: gone %v, lt1 %v", inv.ProcessingAbsent("gone"), inv.ProcessingAbsent("lt1"))
			}
		})
	}
}

// CensusFamily names the families whose absence from the census may age a processing service out.
func TestCensusFamily(t *testing.T) {
	for fam, want := range map[string]bool{
		"linear_transcode": true, "linear_encode": true, "abr": true,
		"decode": false, "abr_encode": false, "": false, "other": false,
	} {
		if got := CensusFamily(fam); got != want {
			t.Errorf("CensusFamily(%q) = %v, want %v", fam, got, want)
		}
	}
}
