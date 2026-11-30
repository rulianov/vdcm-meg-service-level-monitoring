package health

import (
	"math"
	"testing"
	"time"

	"vdcm-monitor/internal/scrape"
)

// These tests read real scrapes of the lab devices (reference/captures). A
// figure that comes from the capture is asserted as such; where a test needs
// two scrapes (rates), the second one is synthetic and says so.

func ifaceByName(t *testing.T, v InterfacesView, name string) InterfaceView {
	t.Helper()
	for _, i := range v.Interfaces {
		if i.Name == name {
			return i
		}
	}
	t.Fatalf("interface %q not in %v", name, v.Interfaces)
	return InterfaceView{}
}

func procByName(t *testing.T, v ProcessesView, name string) ProcessRow {
	t.Helper()
	for _, p := range v.Processes {
		if p.Name == name {
			return p
		}
	}
	t.Fatalf("process %q not in the table", name)
	return ProcessRow{}
}

// TestReferenceHostGolden is the acceptance test of M3-03: the reference host
// has bond0 with two active members, enp1s0f1 down and 26 process groups.
func TestReferenceHostGolden(t *testing.T) {
	s := labSnapshot(t, referenceHost)

	// Interfaces and bond.
	if len(s.Interfaces.Bonds) != 1 {
		t.Fatalf("bonds = %+v", s.Interfaces.Bonds)
	}
	b := s.Interfaces.Bonds[0]
	if b.Name != "bond0" || b.Active != 2 || b.Configured != 2 || b.Degraded {
		t.Errorf("bond = %+v, want bond0 with 2 of 2 members active", b)
	}
	if got := b.Members; len(got) != 2 || got[0] != "enp10s0" || got[1] != "enp9s0" {
		t.Errorf("bond members = %v, want enp10s0 and enp9s0", got)
	}
	if len(b.MembersDown) != 0 {
		t.Errorf("members down = %v", b.MembersDown)
	}
	names := []string{}
	for _, i := range s.Interfaces.Interfaces {
		names = append(names, i.Name)
	}
	want := []string{"bond0", "enp10s0", "enp1s0f0", "enp1s0f1", "enp9s0"}
	if len(names) != len(want) {
		t.Fatalf("interfaces = %v (loopback must be left out), want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Fatalf("interfaces = %v, want %v", names, want)
		}
	}
	down := ifaceByName(t, s.Interfaces, "enp1s0f1")
	if down.State != "down" || down.Role != "standalone" || down.SpeedMbps != nil || down.RxBps != nil {
		t.Errorf("enp1s0f1 = %+v, want down, standalone, no speed", down)
	}
	bond := ifaceByName(t, s.Interfaces, "bond0")
	if bond.State != "up" || bond.Kind != "bond" || bond.Role != "master" || bond.SpeedMbps == nil || *bond.SpeedMbps != 10000 {
		t.Errorf("bond0 = %+v, want an up bond of 10000 Mb/s", bond)
	}
	m := ifaceByName(t, s.Interfaces, "enp9s0")
	if m.Role != "member" || m.Bond != "bond0" || m.CarrierChanges != 3 {
		t.Errorf("enp9s0 = %+v", m)
	}
	one := ifaceByName(t, s.Interfaces, "enp1s0f0")
	if one.SpeedMbps == nil || *one.SpeedMbps != 1000 || one.RxDrops != 2 || one.Role != "standalone" {
		t.Errorf("enp1s0f0 = %+v, want 1000 Mb/s, 2 rx drops", one)
	}

	// 26 process groups.
	if n := len(s.Processes.Processes); n != 26 {
		t.Errorf("process groups = %d, want 26", n)
	}
	x := procByName(t, s.Processes, "DCM_IO xgress")
	if x.Count != 1 || x.Threads != 375 || !x.Running || !x.Core || x.RSSBytes != 6172557312 {
		t.Errorf("DCM_IO xgress = %+v", x)
	}
	if ng := procByName(t, s.Processes, "DCM_Nginx"); ng.Count != 91 {
		t.Errorf("DCM_Nginx count = %d, want 91", ng.Count)
	}
	if w := procByName(t, s.Processes, "proc_cdc0"); w.Core {
		t.Errorf("proc_cdc0 is a worker, not a core process")
	}
	if g := procByName(t, s.Processes, "Diagnostics Grafana"); g.Core {
		t.Errorf("Diagnostics Grafana is not part of the vDCM application")
	}
	// CPU time is user + system as exposed: 6.734035e7 + 9.057062e7.
	if want := 6.734035e7 + 9.057062e7; math.Abs(x.CPUSeconds-want) > 1 {
		t.Errorf("DCM_IO xgress cpu = %v, want %v", x.CPUSeconds, want)
	}

	// Host figures of the same scrape.
	h := s.Host
	if h.OS != "Rocky Linux 9.8 (Blue Onyx)" || h.Hostname != "costa-mesa-vdcm-bm-03" || h.Kernel != "5.14.0-687.49.1.el9_8.x86_64" {
		t.Errorf("os = %q host = %q kernel = %q", h.OS, h.Hostname, h.Kernel)
	}
	if h.UptimeSeconds == nil || *h.UptimeSeconds != 954194 || h.BootTime == nil || h.BootTime.Unix() != 1792989588 {
		t.Errorf("uptime = %v boot = %v", h.UptimeSeconds, h.BootTime)
	}
	// The reducer stored the exact count of logical CPUs (scrape.FamilyCPUCount): 88, not an estimate.
	if h.CPU.Cores != 88 || h.CPU.CoresEstimated || h.CPU.BusyPercent != nil {
		t.Errorf("cpu = %+v: 88 cores (exact), no percentages from one scrape", h.CPU)
	}
	if h.Load.Load1 != 81.68 || h.Load.Load5 != 73.96 || h.Load.Load15 != 73.39 {
		t.Errorf("load = %+v", h.Load)
	}
	if h.Load.PerCore == nil || math.Abs(*h.Load.PerCore-81.68/88) > 1e-9 {
		t.Errorf("load per core = %v", h.Load.PerCore)
	}
	if h.Memory.TotalBytes != 66952204288 || h.Memory.AvailableBytes != 38685315072 || h.Memory.UsedPercent != 42.2 {
		t.Errorf("memory = %+v", h.Memory)
	}
	if len(h.Disks) != 4 {
		t.Fatalf("disks = %+v, want /, /boot, /data and /video (tmpfs left out)", h.Disks)
	}
	if d := h.Disks[0]; d.Mountpoint != "/" || d.Fstype != "ext4" || d.UsedPercent != 41.8 || d.SizeBytes != 103755554816 {
		t.Errorf("root disk = %+v", d)
	}
	if h.Temperatures.Sensors != 47 || h.Temperatures.Hottest == nil || h.Temperatures.Hottest.Celsius != 65 ||
		h.Temperatures.Hottest.Label != "Package id 0" || h.Temperatures.Hottest.CritC == nil || *h.Temperatures.Hottest.CritC != 93 {
		t.Errorf("temperatures = %+v", h.Temperatures)
	}
	if len(h.Temperatures.Top) != TopTemps {
		t.Errorf("top temperatures = %d", len(h.Temperatures.Top))
	}
	if c := h.Temperatures.CPU; c == nil || c.ChipName != "coretemp" || c.Celsius > h.Temperatures.Hottest.Celsius || !IsCPUChip(c.Chip, c.ChipName) {
		t.Errorf("cpu temperature = %+v, want a coretemp sensor no hotter than the hottest sensor", c)
	}
	ts := h.TimeSync
	if ts.Synced == nil || !*ts.Synced || ts.ChronyOffsetSeconds == nil || *ts.ChronyOffsetSeconds != -1.6e-05 ||
		len(ts.Sources) != 1 || ts.Sources[0].RemoteIP != "192.0.2.26" {
		t.Errorf("time sync = %+v", ts)
	}
	if h.MemoryErrors == nil || h.MemoryErrors.Uncorrectable != 0 {
		t.Errorf("memory errors = %+v", h.MemoryErrors)
	}
}

// All five lab hosts build: process groups per host and the bond only where
// the capture has one.
func TestLabHostsBuild(t *testing.T) {
	groups := map[string]int{"192.0.2.100": 22, "192.0.2.101": 26, "192.0.2.103": 19, "203.0.113.103": 26, "203.0.113.104": 20}
	cores := map[string]int{"192.0.2.100": 88, "192.0.2.101": 88, "192.0.2.103": 32, "203.0.113.103": 72, "203.0.113.104": 72}
	estimated := map[string]int{"192.0.2.100": 88, "192.0.2.101": 88, "192.0.2.103": 32, "203.0.113.103": 72, "203.0.113.104": 73}
	bonds := map[string]int{"192.0.2.100": 1, "192.0.2.101": 1}
	for _, ip := range labDevices {
		s := labSnapshot(t, ip)
		if got := len(s.Processes.Processes); got != groups[ip] {
			t.Errorf("%s: %d process groups, want %d", ip, got, groups[ip])
		}
		if got := len(s.Interfaces.Bonds); got != bonds[ip] {
			t.Errorf("%s: %d bonds, want %d", ip, got, bonds[ip])
		}
		if s.Host.CPU.Cores != cores[ip] || s.Host.CPU.CoresEstimated {
			t.Errorf("%s: %d cores (estimated %v), want %d exact", ip, s.Host.CPU.Cores, s.Host.CPU.CoresEstimated, cores[ip])
		}
		// Without the reducer's count (samples stored by an older monitor) the count is estimated from the CPU time since
		// boot: 203.0.113.104 has 72 CPUs and the estimate is off by one there, which CoresEstimated discloses.
		old, _, ok := BuildHost(withoutCPUCount(labSamples(t, ip)), t0, nil)
		if !ok || old.Host.CPU.Cores != estimated[ip] || !old.Host.CPU.CoresEstimated {
			t.Errorf("%s: without the count gauge %+v, want %d estimated", ip, old.Host.CPU, estimated[ip])
		}
		for _, i := range s.Interfaces.Interfaces {
			if i.Name == "lo" {
				t.Errorf("%s: loopback listed", ip)
			}
		}
		if s.Host.TimeSync.Synced == nil || !*s.Host.TimeSync.Synced {
			t.Errorf("%s: clock not synced in the capture", ip)
		}
	}
	// 192.0.2.100 is the host with the decoder: its bond has no degraded member either.
	if s := labSnapshot(t, "192.0.2.100"); s.Interfaces.Bonds[0].Degraded {
		t.Errorf("192.0.2.100: bond degraded: %+v", s.Interfaces.Bonds[0])
	}
}

func TestEmptyAndForeignScrapes(t *testing.T) {
	if _, _, ok := BuildHost(nil, t0, nil); ok {
		t.Error("an empty scrape built a snapshot")
	}
	svc := []scrape.Sample{{Name: "vdcm_heartbeat", Labels: map[string]string{scrape.LabelSource: "svc"}, Value: 1}}
	if _, _, ok := BuildHost(svc, t0, nil); ok {
		t.Error("service samples built a host snapshot")
	}
}

// withoutCPUCount drops the reducer's CPU count gauge: what an older monitor stored.
func withoutCPUCount(samples []scrape.Sample) []scrape.Sample {
	var out []scrape.Sample
	for _, s := range samples {
		if s.Name != scrape.FamilyCPUCount {
			out = append(out, s)
		}
	}
	return out
}

// scaledNext builds a SYNTHETIC second scrape of a real capture: every counter
// grows by a fixed amount per second over dt, so the expected rates are known.
// Gauges are left as captured.
func scaledNext(samples []scrape.Sample, dt time.Duration, perSecond func(s scrape.Sample) float64) []scrape.Sample {
	out := make([]scrape.Sample, len(samples))
	for i, s := range samples {
		out[i] = s
		out[i].Value = s.Value + perSecond(s)*dt.Seconds()
	}
	return out
}

func TestRatesFromTwoScrapes(t *testing.T) {
	first := labSamples(t, referenceHost)
	prev0, counters, ok := BuildHost(first, t0, nil)
	if !ok {
		t.Fatal("no snapshot")
	}
	_ = prev0
	dt := 30 * time.Second
	// SYNTHETIC: 10 MB/s received on enp1s0f0, 5 errors/s on it, 12 CPU-seconds
	// per second in total of which 9 idle and 1 iowait (so 25 % busy, everything but idle), and the
	// CPU time of DCM_MFP growing by 3.5 units per second.
	second := scaledNext(first, dt, func(s scrape.Sample) float64 {
		dev := s.Labels["device"]
		switch s.Name {
		case "node_network_receive_bytes_total":
			if dev == "enp1s0f0" {
				return 10e6
			}
		case "node_network_receive_errs_total":
			if dev == "enp1s0f0" {
				return 5
			}
		case "node_cpu_seconds_total":
			switch s.Labels["mode"] {
			case "idle":
				return 9
			case "iowait":
				return 1
			case "user":
				return 1.5
			case "system":
				return 0.5
			}
		case "node_vn_processes_cpu_usertime":
			if s.Labels["process_name"] == "DCM_MFP" {
				return 3.5
			}
		}
		return 0
	})
	snap, _, ok := BuildHost(second, t0.Add(dt), counters)
	if !ok {
		t.Fatal("no second snapshot")
	}

	i := ifaceByName(t, snap.Interfaces, "enp1s0f0")
	if i.RxBps == nil || math.Abs(*i.RxBps-80e6) > 1 {
		t.Errorf("rx = %v bit/s, want 80e6", i.RxBps)
	}
	if i.TxBps == nil || *i.TxBps != 0 {
		t.Errorf("tx = %v, want 0", i.TxBps)
	}
	if i.RxErrorsPerS == nil || math.Abs(*i.RxErrorsPerS-5) > 1e-9 {
		t.Errorf("rx errors/s = %v, want 5", i.RxErrorsPerS)
	}
	// A down interface shows no rates at all.
	if d := ifaceByName(t, snap.Interfaces, "enp1s0f1"); d.RxBps != nil || d.TxBps != nil {
		t.Errorf("down interface has rates: %+v", d)
	}
	c := snap.Host.CPU
	// Busy is not idle (Grafana: 100 - idle): iowait 1 + user 1.5 + system 0.5 of 12 CPU-seconds, 3 cores.
	if c.BusyPercent == nil || *c.BusyPercent != 25 {
		t.Errorf("busy = %v, want 25", c.BusyPercent)
	}
	if c.BusyCores == nil || *c.BusyCores != 3 {
		t.Errorf("busy cores = %v, want 3", c.BusyCores)
	}
	if c.Modes["idle"] != 75 || c.Modes["iowait"] != 8.3 || c.Modes["user"] != 12.5 || c.Modes["system"] != 4.2 {
		t.Errorf("modes = %v", c.Modes)
	}
	// The exact count of the capture wins over what the synthetic rates add up to (12 CPU-seconds per second).
	if c.Cores != 88 || c.CoresEstimated {
		t.Errorf("cores = %d (estimated %v): the stored count of the reference host is 88", c.Cores, c.CoresEstimated)
	}
	// Without it the rates say 12 cores.
	_, c0, _ := BuildHost(withoutCPUCount(first), t0, nil)
	snap2, _, ok2 := BuildHost(withoutCPUCount(second), t0.Add(dt), c0)
	if !ok2 || snap2.Host.CPU.Cores != 12 || snap2.Host.CPU.CoresEstimated {
		t.Errorf("without the count: %+v, want 12 cores from the rates", snap2.Host.CPU)
	}
	if p := procByName(t, snap.Processes, "DCM_MFP"); p.CPURate == nil || math.Abs(*p.CPURate-3.5) > 1e-9 {
		t.Errorf("DCM_MFP cpu rate = %v, want 3.5", p.CPURate)
	}
	if p := procByName(t, snap.Processes, "DCM_GUI"); p.CPURate == nil || *p.CPURate != 0 {
		t.Errorf("DCM_GUI cpu rate = %v, want 0", p.CPURate)
	}
}

// A counter that goes backwards (a reboot) gives no rate instead of a huge or
// negative one (docs/TEST_PLAN.md MET-06).
func TestCounterResetGivesNoRate(t *testing.T) {
	first := labSamples(t, referenceHost)
	_, counters, _ := BuildHost(first, t0, nil)
	reset := scaledNext(first, 0, func(scrape.Sample) float64 { return 0 })
	for i := range reset {
		if reset[i].Name == "node_network_receive_bytes_total" {
			reset[i].Value = 10
		}
	}
	snap, _, _ := BuildHost(reset, t0.Add(30*time.Second), counters)
	if i := ifaceByName(t, snap.Interfaces, "bond0"); i.RxBps != nil {
		t.Errorf("rx after a counter reset = %v, want none", *i.RxBps)
	}
}

func tempSamples(readings ...struct {
	chip, name, sensor, label string
	celsius                   float64
}) []scrape.Sample {
	var out []scrape.Sample
	named := map[string]bool{}
	for _, r := range readings {
		if r.name != "" && !named[r.chip] {
			named[r.chip] = true
			out = append(out, scrape.Sample{Name: famChipNames, Labels: map[string]string{"chip": r.chip, "chip_name": r.name}, Value: 1})
		}
		out = append(out,
			scrape.Sample{Name: famTemp, Labels: map[string]string{"chip": r.chip, "sensor": r.sensor}, Value: r.celsius},
			scrape.Sample{Name: famTempLabel, Labels: map[string]string{"chip": r.chip, "sensor": r.sensor, "label": r.label}, Value: 1})
	}
	return out
}

func TestIsCPUChip(t *testing.T) {
	for _, c := range []struct {
		chip, name string
		want       bool
	}{
		{"platform_coretemp_0", "coretemp", true},
		{"platform_coretemp_1", "", true}, // no chip name given: the chip id says it
		{"pci0000:00_0000:00:18_3", "k10temp", true},
		{"0000:00:18_3", "zenpower", true},
		{"thermal_thermal_zone0", "cpu_thermal", true},
		{"0000:00:01_0_0000:01:00_0", "i350bb", false}, // an Intel NIC
		{"lnxsybus:00_acpi000d:00", "power_meter", false},
		{"power_supply_p111", "p111", false},
		{"thermal_thermal_zone0", "pch_lewisburg", false},
	} {
		if got := IsCPUChip(c.chip, c.name); got != c.want {
			t.Errorf("IsCPUChip(%q, %q) = %v, want %v", c.chip, c.name, got, c.want)
		}
	}
}

// A NIC hotter than the CPU stays the hottest sensor (the overheat condition judges it) but is not the CPU temperature.
func TestTempViewCPUIsTheHottestCPUSensor(t *testing.T) {
	type r = struct {
		chip, name, sensor, label string
		celsius                   float64
	}
	v := tempView(buildIndex(tempSamples(
		r{"0000:00:01_0_0000:01:00_0", "i350bb", "temp1", "", 71},
		r{"platform_coretemp_0", "coretemp", "temp1", "Package id 0", 58},
		r{"platform_coretemp_0", "coretemp", "temp8", "Core 7", 63},
		r{"platform_coretemp_1", "coretemp", "temp2", "Core 0", 49},
		r{"lnxsybus:00_acpi000d:00", "power_meter", "temp1", "", 40},
	)))
	if v.Hottest == nil || v.Hottest.ChipName != "i350bb" || v.Hottest.Celsius != 71 {
		t.Fatalf("hottest = %+v, want the NIC at 71", v.Hottest)
	}
	if v.CPU == nil || v.CPU.Label != "Core 7" || v.CPU.Celsius != 63 || v.CPU.ChipName != "coretemp" || v.Sensors != 5 {
		t.Fatalf("cpu = %+v, want Core 7 at 63 of %d sensors", v.CPU, v.Sensors)
	}

	// No CPU chip: nothing is guessed.
	v = tempView(buildIndex(tempSamples(r{"0000:00:01_0_0000:01:00_0", "i350bb", "temp1", "", 71})))
	if v.CPU != nil || v.Hottest == nil {
		t.Fatalf("cpu = %+v, hottest = %+v", v.CPU, v.Hottest)
	}
	// No sensors at all.
	if v = tempView(buildIndex(nil)); v.CPU != nil || v.Hottest != nil {
		t.Fatalf("%+v", v)
	}
}
