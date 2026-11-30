package health

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/scrape"
)

func keysOf(cs []alarm.Condition) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Key)
	}
	sort.Strings(out)
	return out
}

func hasKey(cs []alarm.Condition, key string) bool {
	for _, c := range cs {
		if c.Key == key {
			return true
		}
	}
	return false
}

func find(t *testing.T, cs []alarm.Condition, key string) alarm.Condition {
	t.Helper()
	for _, c := range cs {
		if c.Key == key {
			return c
		}
	}
	t.Fatalf("no condition %q in %v", key, keysOf(cs))
	return alarm.Condition{}
}

func hasPrefix(keep []string, key string) bool {
	for _, k := range keep {
		if k == key {
			return true
		}
	}
	return false
}

// labInput builds the input of a lab device from its recorded host scrape, its
// recorded service scrape (the packager flags) and its recorded REST status,
// as the Recorder would have them right after a scrape.
func labInput(t testing.TB, ip string) Input {
	t.Helper()
	snap := labSnapshot(t, ip)
	app, slow := labREST(t, ip, t0)
	body, err := os.ReadFile(filepath.Join(capturesDir, ip, "metrics-9123.prom"))
	if err != nil {
		t.Skipf("capture not available: %v", err)
	}
	fams, _, err := scrape.Parse(body)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range scrape.ExtractService(&scrape.Snapshot{Source: scrape.SourceService, Families: fams}) {
		if p, ok := f.(scrape.PackagerState); ok {
			setPackager(&app, p.GroupID, p.Alarmed, false)
		}
	}
	return Input{Now: t0, Snapshot: &snap, App: &app, Slow: &slow}
}

// What the default thresholds make of the five lab devices as recorded. The
// state-based rules are evaluated exactly; the rules on rates (interface
// errors) and on the clock skew need more than one scrape or the live skew
// and are covered below and in the report.
func TestLabDevicesAlarmsFromTheCaptures(t *testing.T) {
	want := map[string][]string{
		"192.0.2.100":   nil,
		"192.0.2.101":   nil,
		"192.0.2.103":   nil,
		"203.0.113.103": {"ca_proxy_disconnected|ECMg|00000000-0000-0000-0000-000000000000", "ca_proxy_disconnected|ECMg|00000000-0000-0000-0000-000000000001", "packager_alarmed|AP-Bot"},
		"203.0.113.104": {"ca_proxy_disconnected|EMMg|00000000-0000-0000-0000-000000000000"},
	}
	total := 0
	for _, ip := range labDevices {
		in := labInput(t, ip)
		desired, keep := Conditions(in, DefaultThresholds())
		got := keysOf(desired)
		total += len(got)
		if strings.Join(got, ",") != strings.Join(want[ip], ",") {
			t.Errorf("%s: alarms %v, want %v", ip, got, want[ip])
		}
		// Skew is not known from a capture, so its alarm is left alone.
		if !hasPrefix(keep, KeyClockSkew) {
			t.Errorf("%s: clock_skew must be kept while no skew has been measured", ip)
		}
	}
	t.Logf("alarms the five lab devices would raise from the captures: %d", total)
	if total != 4 {
		t.Errorf("total = %d, want 4 (three CA proxies that never connected, and the packager flag AP-Bot set at capture time)", total)
	}
}

func TestBondDegradedAndInterfaceDown(t *testing.T) {
	in := labInput(t, referenceHost)
	// SYNTHETIC: bond0 loses enp10s0.
	b := &in.Snapshot.Interfaces.Bonds[0]
	b.Active, b.Degraded, b.MembersDown = 1, true, []string{"enp10s0"}
	desired, _ := Conditions(in, DefaultThresholds())
	c := find(t, desired, KeyBondDegraded+"bond0")
	if c.Severity != alarm.SevWarning || c.Category != alarm.CatRedundancy || !strings.Contains(c.Subject, "1 of 2") || !strings.Contains(c.Subject, "enp10s0") {
		t.Errorf("bond alarm = %+v", c)
	}
	// An unused port that is down is not an alarm; the bond going down is.
	if hasKey(desired, KeyInterfaceDown+"enp1s0f1") {
		t.Error("a down port outside any bond raised an alarm")
	}
	for i := range in.Snapshot.Interfaces.Interfaces {
		if in.Snapshot.Interfaces.Interfaces[i].Name == "bond0" {
			in.Snapshot.Interfaces.Interfaces[i].State = "down"
		}
	}
	desired, _ = Conditions(in, DefaultThresholds())
	if c := find(t, desired, KeyInterfaceDown+"bond0"); c.Severity != alarm.SevMajor || c.Category != alarm.CatEquipment {
		t.Errorf("bond down = %+v", c)
	}
}

func TestDiskMemoryTemperatureAndMemoryErrors(t *testing.T) {
	in := labInput(t, referenceHost)
	h := &in.Snapshot.Host
	// SYNTHETIC values on a real structure.
	h.Disks[0].UsedPercent = 91
	h.Disks[1].UsedPercent = 96
	h.Disks[2].UsedPercent, h.Disks[2].ReadOnly = 99, true
	h.Memory.AvailableBytes = h.Memory.TotalBytes / 40 // 2.5 % available
	crit := 90.0
	h.Temperatures.Top[0].Celsius, h.Temperatures.Top[0].CritC = 89, &crit // within 2 degrees of the limit
	h.MemoryErrors.Uncorrectable = 2
	desired, _ := Conditions(in, DefaultThresholds())

	if c := find(t, desired, KeyDiskFull+"/"); c.Severity != alarm.SevWarning || c.Category != alarm.CatOther {
		t.Errorf("91 %% full = %+v", c)
	}
	if c := find(t, desired, KeyDiskFull+"/boot"); c.Severity != alarm.SevMajor || c.Category != alarm.CatEquipment {
		t.Errorf("96 %% full = %+v", c)
	}
	if hasKey(desired, KeyDiskFull+"/data") {
		t.Error("a read-only filesystem raised disk_full")
	}
	if !hasKey(desired, KeyMemoryLow) || !hasKey(desired, KeyTemperature) || !hasKey(desired, KeyMemoryErrors) {
		t.Errorf("alarms = %v", keysOf(desired))
	}
	// Two degrees cooler is fine.
	h.Temperatures.Top[0].Celsius = 87
	desired, _ = Conditions(in, DefaultThresholds())
	if hasKey(desired, KeyTemperature) {
		t.Error("87 of 90 degrees raised temperature_high")
	}
}

func TestClockAlarms(t *testing.T) {
	in := labInput(t, referenceHost)
	ms := func(d time.Duration) *time.Duration { return &d }
	for _, c := range []struct {
		skew *time.Duration
		want alarm.Severity
	}{
		{ms(800 * time.Millisecond), ""}, {ms(-6 * time.Second), alarm.SevWarning}, {ms(2 * time.Minute), alarm.SevMajor},
	} {
		in.Skew = c.skew
		desired, keep := Conditions(in, DefaultThresholds())
		if c.want == "" {
			if hasKey(desired, KeyClockSkew) || hasPrefix(keep, KeyClockSkew) {
				t.Errorf("skew %v: %v", *c.skew, keysOf(desired))
			}
			continue
		}
		if got := find(t, desired, KeyClockSkew); got.Severity != c.want || got.Category != alarm.CatTiming {
			t.Errorf("skew %v: %+v, want %s", *c.skew, got, c.want)
		}
	}

	in.Skew = nil
	f := false
	in.Snapshot.Host.TimeSync.Synced = &f
	up := int64(600)
	in.Snapshot.Host.UptimeSeconds = &up
	if desired, _ := Conditions(in, DefaultThresholds()); hasKey(desired, KeyTimeUnsynced) {
		t.Error("an unsynchronised clock ten minutes after boot is expected")
	}
	up = 3600
	if desired, _ := Conditions(in, DefaultThresholds()); !hasKey(desired, KeyTimeUnsynced) {
		t.Error("an unsynchronised clock an hour after boot raised nothing")
	}
}

func TestProcessAlarms(t *testing.T) {
	in := labInput(t, referenceHost)
	th := DefaultThresholds()
	in.Restarts = map[string][]time.Time{
		"DCM_MFP":     {t0.Add(-2 * time.Minute)},
		"proc_cdc0":   {t0.Add(-time.Minute)}, // a worker: recorded, never an alarm
		"DCM_GUI":     {t0.Add(-30 * time.Minute)},
		"DCM_IO vmfp": {t0.Add(-50 * time.Minute), t0.Add(-20 * time.Minute), t0.Add(-time.Minute)},
	}
	desired, _ := Conditions(in, th)
	if c := find(t, desired, KeyProcessRestart+"DCM_MFP"); c.Severity != alarm.SevWarning {
		t.Errorf("one restart = %+v", c)
	}
	if hasKey(desired, KeyProcessRestart+"proc_cdc0") {
		t.Error("a worker restart raised an alarm")
	}
	if hasKey(desired, KeyProcessRestart+"DCM_GUI") {
		t.Error("a restart half an hour ago still raised an alarm")
	}
	if c := find(t, desired, KeyProcessRestart+"DCM_IO vmfp"); c.Severity != alarm.SevMajor {
		t.Errorf("three restarts in an hour (a crash loop) = %+v", c)
	}

	// A core process that is gone raises process_down for an hour, then is taken as removed.
	stopped := t0.Add(-5 * time.Minute)
	for i := range in.Snapshot.Processes.Processes {
		if in.Snapshot.Processes.Processes[i].Name == "DCM_MB" {
			in.Snapshot.Processes.Processes[i].Running, in.Snapshot.Processes.Processes[i].StoppedAt = false, &stopped
		}
		if in.Snapshot.Processes.Processes[i].Name == "proc_cdc3" {
			in.Snapshot.Processes.Processes[i].Running, in.Snapshot.Processes.Processes[i].StoppedAt = false, &stopped
		}
	}
	desired, _ = Conditions(in, th)
	if c := find(t, desired, KeyProcessDown+"DCM_MB"); c.Severity != alarm.SevMajor || c.Category != alarm.CatEquipment {
		t.Errorf("process down = %+v", c)
	}
	if hasKey(desired, KeyProcessDown+"proc_cdc3") {
		t.Error("a stopped worker raised process_down")
	}
	in.Now = t0.Add(2 * time.Hour)
	in.Snapshot.Host.ObservedAt = in.Now
	if desired, _ = Conditions(in, th); hasKey(desired, KeyProcessDown+"DCM_MB") {
		t.Error("process_down must end once the process has been gone for over an hour")
	}
}

func TestStaleDataLeavesAlarmsAlone(t *testing.T) {
	in := labInput(t, referenceHost)
	in.Now = t0.Add(10 * time.Minute) // the host summary is 10 minutes old
	desired, keep := Conditions(in, DefaultThresholds())
	if len(desired) != 0 {
		t.Errorf("stale data produced %v", keysOf(desired))
	}
	for _, k := range []string{KeyBondDegraded, KeyDiskFull, KeyProcessRestart, KeyProcessDown, KeyNodeFailure, KeyCAProxy} {
		if !hasPrefix(keep, k) {
			t.Errorf("%q must be kept while the data is stale; keep = %v", k, keep)
		}
	}
	// The licence facts are read hourly and stay good for a day.
	in = labInput(t, referenceHost)
	in.Now = t0.Add(2 * time.Hour)
	in.Snapshot.Host.ObservedAt, in.App.ObservedAt = in.Now, in.Now
	if _, keep := Conditions(in, DefaultThresholds()); hasPrefix(keep, KeyLicenceExpiry) {
		t.Error("licence facts from two hours ago must still be evaluated")
	}
	in.Snapshot = nil
	if _, keep := Conditions(in, DefaultThresholds()); !hasPrefix(keep, KeyDiskFull) {
		t.Error("no host summary yet: leave the host alarms alone")
	}
}

func TestApplicationAlarms(t *testing.T) {
	in := labInput(t, "192.0.2.101")
	// SYNTHETIC failures on a real structure.
	in.App.Node.OperationalFailure = true
	in.App.Xgress.OperationalFailure = true
	in.App.VMFP.OperationalFailure = true
	in.App.Ports[0].LinkLoss = true
	in.App.Packagers = []PackagerAlarm{{Name: "AP-Bot", Alarmed: true, EntityID: "e1"}, {Name: "warden"}}
	desired, _ := Conditions(in, DefaultThresholds())
	for _, k := range []string{KeyNodeFailure, KeyAppFailure + "xgress", KeyAppFailure + "vmfp", KeyPortLinkLoss + "Data1|0", KeyPackager + "AP-Bot"} {
		c := find(t, desired, k)
		if (k == KeyPackager+"AP-Bot") != (c.EntityID == "e1") {
			t.Errorf("%s: entity %q", k, c.EntityID)
		}
	}
	if hasKey(desired, KeyPackager+"warden") {
		t.Error("an unalarmed packager raised an alarm")
	}
}

func TestProcessingStatusAlarms(t *testing.T) {
	yes, no := true, false
	in := labInput(t, "203.0.113.103")
	in.App.Processing = []ProcessingStatus{
		{EntityID: "p1", Name: "Warden", Family: "abr", InputPresent: &no, ProcessingActive: &yes, ServiceLoss: &no},
		{EntityID: "p2", Name: "HBX", Family: "linear_transcode", InputPresent: &yes, ProcessingActive: &no, ServiceLoss: &yes},
		{EntityID: "p3", Name: "ok", Family: "abr", InputPresent: &yes, ProcessingActive: &yes, ServiceLoss: &no},
		{EntityID: "pk", Name: "ru", Family: "packager", Publish: []FormatPublish{{Format: "DASH_ISO", Publish: "Enabled"}, {Format: "HLS", Publish: "Disabled"}}},
		{EntityID: "p4", Name: "unreadable", Family: "decode", Error: "403"},
	}
	desired, _ := Conditions(in, DefaultThresholds())
	var got []string
	for _, c := range desired {
		if strings.HasPrefix(c.Key, KeyProcessingLoss) {
			got = append(got, c.Name+"@"+c.EntityID)
		}
	}
	sort.Strings(got)
	want := []string{"packager_publish_off@pk", "processing_inactive@p2", "processing_input_missing@p1", "processing_service_loss@p2"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("processing alarms = %v, want %v", got, want)
	}
}

func TestLicenceAlarms(t *testing.T) {
	in := labInput(t, referenceHost)
	l := in.Slow.Licence
	left := func(d time.Duration) { e := t0.Add(d); l.ExpiresAt = &e }

	left(20 * 24 * time.Hour)
	desired, _ := Conditions(in, DefaultThresholds())
	if c := find(t, desired, KeyLicenceExpiry); c.Severity != alarm.SevWarning || c.Category != alarm.CatLicence {
		t.Errorf("20 days = %+v", c)
	}
	left(3 * 24 * time.Hour)
	desired, _ = Conditions(in, DefaultThresholds())
	if c := find(t, desired, KeyLicenceExpiry); c.Severity != alarm.SevMajor {
		t.Errorf("3 days = %+v", c)
	}
	left(-time.Hour)
	desired, _ = Conditions(in, DefaultThresholds())
	if c := find(t, desired, KeyLicenceExpiry); !strings.Contains(c.Subject, "ended") {
		t.Errorf("expired = %+v", c)
	}
	left(400 * 24 * time.Hour)
	l.State = "outOfCompliance"
	desired, _ = Conditions(in, DefaultThresholds())
	if hasKey(desired, KeyLicenceExpiry) {
		t.Error("400 days left raised licence_expiring")
	}
	if c := find(t, desired, KeyLicenceState); c.Severity != alarm.SevMajor {
		t.Errorf("out of compliance = %+v", c)
	}
	l.State = "authorized"
	e := int64(36 * 3600)
	l.EvalSecondsLeft = &e
	desired, _ = Conditions(in, DefaultThresholds())
	if !hasKey(desired, KeyLicenceLease) {
		t.Error("36 hours of authorization left raised nothing")
	}
}

// A status call that failed on its own says nothing: its alarms stay as they are.
func TestUnreadStatusKeepsItsAlarms(t *testing.T) {
	in := labInput(t, "192.0.2.101")
	in.App.Node, in.App.Xgress, in.App.VMFP, in.App.Ports = nil, nil, nil, nil
	in.App.Warnings = []string{"GET /api/v2/Proxies/Status: 403"}
	desired, keep := Conditions(in, DefaultThresholds())
	for _, k := range []string{KeyNodeFailure, KeyAppFailure + "xgress", KeyAppFailure + "vmfp", KeyPortLinkLoss, KeyCAProxy} {
		if !hasPrefix(keep, k) {
			t.Errorf("%q must be kept when its status could not be read; keep = %v", k, keep)
		}
	}
	if len(desired) != 0 {
		t.Errorf("alarms from nothing: %v", keysOf(desired))
	}
	// Everything read: nothing of the application is kept.
	in = labInput(t, "192.0.2.101")
	if _, keep = Conditions(in, DefaultThresholds()); hasPrefix(keep, KeyNodeFailure) || hasPrefix(keep, KeyCAProxy) {
		t.Errorf("keep = %v with a complete reading", keep)
	}
}
