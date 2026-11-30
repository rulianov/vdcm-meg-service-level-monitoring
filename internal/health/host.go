package health

import (
	"math"
	"sort"
	"strings"
	"time"

	"vdcm-monitor/internal/scrape"
)

// Counters are the cumulative values of one host scrape that rates are taken
// from. A Recorder keeps the previous ones per vDCM.
type Counters struct {
	At   time.Time
	Vals map[string]float64
}

func (c *Counters) set(key string, v float64) {
	if finite(v) {
		c.Vals[key] = v
	}
}

// rate is the increase per second between two scrapes; nil when there is no
// earlier scrape, the clock did not advance, or the counter went backwards
// (a reset, for example after a reboot).
func rate(prev, cur *Counters, key string) *float64 {
	if prev == nil || cur == nil {
		return nil
	}
	dt := cur.At.Sub(prev.At).Seconds()
	p, ok1 := prev.Vals[key]
	c, ok2 := cur.Vals[key]
	if !ok1 || !ok2 || dt <= 0 || c < p {
		return nil
	}
	r := (c - p) / dt
	return &r
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

// Names of the families the host view is built from (docs/API_SPEC.md §8.1).
const (
	famCPU        = "node_cpu_seconds_total"
	famLoad1      = "node_load1"
	famLoad5      = "node_load5"
	famLoad15     = "node_load15"
	famMemTotal   = "node_memory_MemTotal_bytes"
	famMemAvail   = "node_memory_MemAvailable_bytes"
	famSwapTotal  = "node_memory_SwapTotal_bytes"
	famSwapFree   = "node_memory_SwapFree_bytes"
	famFsSize     = "node_filesystem_size_bytes"
	famFsAvail    = "node_filesystem_avail_bytes"
	famFsFree     = "node_filesystem_free_bytes"
	famFsReadonly = "node_filesystem_readonly"
	famTemp       = "node_hwmon_temp_celsius"
	famTempCrit   = "node_hwmon_temp_crit_celsius"
	famTempMax    = "node_hwmon_temp_max_celsius"
	famTempAlarm  = "node_hwmon_temp_crit_alarm_celsius"
	famTempLabel  = "node_hwmon_sensor_label"
	famChipNames  = "node_hwmon_chip_names"
	famSyncStatus = "node_timex_sync_status"
	famEstError   = "node_timex_estimated_error_seconds"
	famMaxError   = "node_timex_maxerror_seconds"
	famChrony     = "node_vn_chrony_offset_seconds"
	famEdacCorr   = "node_edac_correctable_errors_total"
	famEdacUncorr = "node_edac_uncorrectable_errors_total"
	famBootTime   = "node_boot_time_seconds"
	famNodeTime   = "node_time_seconds"
	famOSInfo     = "node_os_info"
	famUname      = "node_uname_info"

	famNetUp      = "node_network_up"
	famNetInfo    = "node_network_info"
	famNetSpeed   = "node_network_speed_bytes"
	famNetCarrier = "node_network_carrier"
	famNetCarChg  = "node_network_carrier_changes_total"
	famNetFlags   = "node_network_flags"
	famNetMTU     = "node_network_mtu_bytes"
	famNetRxBytes = "node_network_receive_bytes_total"
	famNetTxBytes = "node_network_transmit_bytes_total"
	famNetRxErrs  = "node_network_receive_errs_total"
	famNetTxErrs  = "node_network_transmit_errs_total"
	famNetRxDrop  = "node_network_receive_drop_total"
	famNetTxDrop  = "node_network_transmit_drop_total"
	famBondActive = "node_bonding_active"
	famBondSlaves = "node_bonding_slaves"

	famProcCount   = "node_vn_processes_num_processes"
	famProcThreads = "node_vn_processes_num_threads"
	famProcRSS     = "node_vn_processes_mem_rss"
	famProcVMS     = "node_vn_processes_mem_vms"
	famProcUser    = "node_vn_processes_cpu_usertime"
	famProcSystem  = "node_vn_processes_cpu_systemtime"
)

// Linux interface flags (include/uapi/linux/if.h) as exposed in
// node_network_flags.
const (
	ifLoopback = 0x8
	ifMaster   = 0x400
	ifSlave    = 0x800
)

// dataFilesystems are the filesystem types that hold data worth watching;
// tmpfs, overlay, squashfs and the like are left out.
var dataFilesystems = map[string]bool{
	"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "zfs": true,
	"nfs": true, "nfs4": true, "cifs": true, "vfat": true, "f2fs": true,
}

// virtualPrefixes are the names of interfaces that are not hardware.
var virtualPrefixes = []string{"veth", "docker", "virbr", "br-", "vnet", "tun", "tap", "cni", "flannel", "cali", "kube", "lxc", "dummy"}

// index groups the samples of the families the builder reads by family name.
type index map[string][]scrape.Sample

func buildIndex(samples []scrape.Sample) index {
	ix := index{}
	for _, s := range samples {
		if src := s.Labels[scrape.LabelSource]; src != "" && src != string(scrape.SourceHost) {
			continue
		}
		ix[s.Name] = append(ix[s.Name], s)
	}
	return ix
}

func (ix index) first(name string) (float64, bool) {
	for _, s := range ix[name] {
		if finite(s.Value) {
			return s.Value, true
		}
	}
	return 0, false
}

func ptr[T any](v T) *T { return &v }

// BuildHost turns the samples of one host scrape (the output of
// scrape.Reduce, whose per-CPU time is already summed per mode) into the
// current state. prev holds the counters of the scrape before, nil for the
// first one; the new counters are returned for the next call. at is the
// monitor-clock time of the scrape.
//
// It reports ok=false when the samples hold no host metrics at all (an empty
// or foreign scrape), so a caller can leave its state alone.
func BuildHost(samples []scrape.Sample, at time.Time, prev *Counters) (snap Snapshot, cur *Counters, ok bool) {
	ix := buildIndex(samples)
	if len(ix) == 0 {
		return Snapshot{}, nil, false
	}
	cur = &Counters{At: at, Vals: map[string]float64{}}

	snap.Host = hostView(ix, at, prev, cur)
	snap.Interfaces = interfacesView(ix, at, prev, cur)
	snap.Processes = processesView(ix, at, prev, cur)
	return snap, cur, true
}

func hostView(ix index, at time.Time, prev, cur *Counters) HostView {
	h := HostView{ObservedAt: at, Disks: []DiskView{}}

	var boot time.Time
	if v, ok := ix.first(famBootTime); ok {
		boot = time.Unix(int64(v), 0).UTC()
		h.BootTime = &boot
		if v2, ok := ix.first(famNodeTime); ok && v2 >= v {
			up := int64(v2 - v)
			h.UptimeSeconds = &up
		}
	}
	for _, s := range ix[famOSInfo] {
		h.OS = firstNonEmpty(s.Labels["pretty_name"], s.Labels["name"])
	}
	for _, s := range ix[famUname] {
		h.Kernel, h.Hostname = s.Labels["release"], s.Labels["nodename"]
	}

	h.CPU = cpuView(ix, h.UptimeSeconds, prev, cur)

	h.Load.Load1, _ = ix.first(famLoad1)
	h.Load.Load5, _ = ix.first(famLoad5)
	h.Load.Load15, _ = ix.first(famLoad15)
	if h.CPU.Cores > 0 {
		h.Load.PerCore = ptr(h.Load.Load1 / float64(h.CPU.Cores))
	}

	h.Memory = memoryView(ix)
	h.Disks = disksView(ix)
	h.Temperatures = tempView(ix)
	h.TimeSync = timeSyncView(ix)

	var me MemoryErrors
	found := false
	for _, s := range ix[famEdacCorr] {
		me.Correctable += s.Value
		found = true
	}
	for _, s := range ix[famEdacUncorr] {
		me.Uncorrectable += s.Value
		found = true
	}
	if found {
		h.MemoryErrors = &me
	}
	return h
}

func cpuView(ix index, uptime *int64, prev, cur *Counters) CPUView {
	var v CPUView
	// The scrape reducer stores the exact number of logical CPUs (scrape.FamilyCPUCount) before it sums the CPU
	// counters over cpu; the host samples this view gets are those reduced ones. Without it (a capture, an older
	// monitor) the count is estimated from the CPU time as before.
	exact := 0
	if n, ok := ix.first(scrape.FamilyCPUCount); ok && finite(n) && n >= 1 {
		exact = int(n)
		v.Cores = exact
	}
	var total float64
	modes := []string{}
	for _, s := range ix[famCPU] {
		m := s.Labels["mode"]
		cur.set("cpu|"+m, s.Value)
		total += s.Value
		modes = append(modes, m)
	}
	if len(modes) == 0 {
		return v
	}
	// All modes of all CPUs add up to one CPU-second per second of uptime. The
	// accounting is not exact over days (72 CPUs come out as 72.5), so this is
	// an estimate until a rate over one scrape interval replaces it.
	if exact == 0 && uptime != nil && *uptime > 60 {
		if n := int(math.Round(total / float64(*uptime))); n > 0 {
			v.Cores, v.CoresEstimated = n, true
		}
	}
	rates := map[string]float64{}
	var sum float64
	for _, m := range modes {
		r := rate(prev, cur, "cpu|"+m)
		if r == nil {
			return v // a counter without a rate: report no percentages at all
		}
		rates[m] = *r
		sum += *r
	}
	if sum <= 0 {
		return v
	}
	v.Modes = map[string]float64{}
	for m, r := range rates {
		v.Modes[m] = round1(100 * r / sum)
	}
	// Busy is everything but idle, as the Grafana CPU Load (100 - idle) and the CPU charts of the Metrics tab count it:
	// waiting for the disk (iowait) is busy time, and Modes tells how much of it there is.
	busy := 100 - v.Modes["idle"]
	if busy < 0 {
		busy = 0
	}
	v.BusyPercent = ptr(round1(busy))
	v.BusyCores = ptr(round1(max(sum-rates["idle"], 0)))
	if n := int(math.Round(sum)); n > 0 && exact == 0 {
		v.Cores, v.CoresEstimated = n, false
	}
	return v
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func memoryView(ix index) MemoryView {
	var m MemoryView
	m.TotalBytes, _ = ix.first(famMemTotal)
	m.AvailableBytes, _ = ix.first(famMemAvail)
	if m.TotalBytes > 0 {
		m.UsedPercent = round1(100 * (m.TotalBytes - m.AvailableBytes) / m.TotalBytes)
	}
	if v, ok := ix.first(famSwapTotal); ok {
		m.SwapTotalBytes = ptr(v)
	}
	if v, ok := ix.first(famSwapFree); ok {
		m.SwapFreeBytes = ptr(v)
	}
	return m
}

// fsKey identifies a filesystem sample.
func fsKey(l map[string]string) string { return l["mountpoint"] + "\x00" + l["device"] }

func disksView(ix index) []DiskView {
	type fs struct {
		size, avail, free float64
		hasFree, ro       bool
		l                 map[string]string
	}
	byKey := map[string]*fs{}
	var order []string
	get := func(l map[string]string) *fs {
		k := fsKey(l)
		f := byKey[k]
		if f == nil {
			f = &fs{l: l}
			byKey[k] = f
			order = append(order, k)
		}
		return f
	}
	for _, s := range ix[famFsSize] {
		get(s.Labels).size = s.Value
	}
	for _, s := range ix[famFsAvail] {
		get(s.Labels).avail = s.Value
	}
	for _, s := range ix[famFsFree] {
		f := get(s.Labels)
		f.free, f.hasFree = s.Value, true
	}
	for _, s := range ix[famFsReadonly] {
		get(s.Labels).ro = s.Value != 0
	}
	out := []DiskView{}
	for _, k := range order {
		f := byKey[k]
		if !dataFilesystems[f.l["fstype"]] || f.size <= 0 || f.l["device_error"] != "" {
			continue
		}
		free := f.avail
		if f.hasFree {
			free = f.free
		}
		used := f.size - free
		pct := 100 * used / (used + f.avail)
		if used+f.avail <= 0 || !finite(pct) {
			pct = 0
		}
		out = append(out, DiskView{
			Mountpoint: f.l["mountpoint"], Device: f.l["device"], Fstype: f.l["fstype"],
			SizeBytes: f.size, AvailBytes: f.avail, UsedPercent: round1(pct), ReadOnly: f.ro,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mountpoint < out[j].Mountpoint })
	return out
}

// cpuChipMarks are the parts of a hwmon chip id or chip name that identify a CPU temperature chip: Intel coretemp,
// AMD k10temp and zenpower, the ARM cpu_thermal zone. A NIC (i350bb), a power meter or supply and the PCH are not.
var cpuChipMarks = []string{"coretemp", "k10temp", "zenpower", "cpu_thermal"}

// IsCPUChip reports whether a hwmon chip (its id, and its name when the host gives one) is a CPU chip.
func IsCPUChip(chip, chipName string) bool {
	for _, text := range []string{chip, chipName} {
		text = strings.ToLower(text)
		for _, m := range cpuChipMarks {
			if strings.Contains(text, m) {
				return true
			}
		}
	}
	return false
}

func tempView(ix index) TempView {
	type sk struct{ chip, sensor string }
	chipName := map[string]string{}
	for _, s := range ix[famChipNames] {
		chipName[s.Labels["chip"]] = s.Labels["chip_name"]
	}
	label := map[sk]string{}
	for _, s := range ix[famTempLabel] {
		label[sk{s.Labels["chip"], s.Labels["sensor"]}] = s.Labels["label"]
	}
	crit := map[sk]float64{}
	for _, s := range ix[famTempCrit] {
		if finite(s.Value) && s.Value > 0 {
			crit[sk{s.Labels["chip"], s.Labels["sensor"]}] = s.Value
		}
	}
	maxT := map[sk]float64{}
	for _, s := range ix[famTempMax] {
		if finite(s.Value) && s.Value > 0 {
			maxT[sk{s.Labels["chip"], s.Labels["sensor"]}] = s.Value
		}
	}
	alarm := map[sk]bool{}
	for _, s := range ix[famTempAlarm] {
		alarm[sk{s.Labels["chip"], s.Labels["sensor"]}] = s.Value != 0
	}
	var all []TempReading
	for _, s := range ix[famTemp] {
		if !finite(s.Value) {
			continue
		}
		k := sk{s.Labels["chip"], s.Labels["sensor"]}
		r := TempReading{Chip: k.chip, ChipName: chipName[k.chip], Sensor: k.sensor, Label: label[k], Celsius: s.Value, CritFlag: alarm[k]}
		if c, ok := crit[k]; ok {
			r.CritC = ptr(c)
		}
		if m, ok := maxT[k]; ok {
			r.MaxC = ptr(m)
		}
		all = append(all, r)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].Celsius != all[j].Celsius {
			return all[i].Celsius > all[j].Celsius
		}
		return all[i].Chip+all[i].Sensor < all[j].Chip+all[j].Sensor
	})
	v := TempView{Sensors: len(all)}
	if len(all) > 0 {
		h := all[0]
		v.Hottest = &h
		n := len(all)
		if n > TopTemps {
			n = TopTemps
		}
		v.Top = append([]TempReading(nil), all[:n]...)
		for i := range all { // sorted hottest first
			if IsCPUChip(all[i].Chip, all[i].ChipName) {
				c := all[i]
				v.CPU = &c
				break
			}
		}
	}
	return v
}

func timeSyncView(ix index) TimeSyncView {
	var v TimeSyncView
	if x, ok := ix.first(famSyncStatus); ok {
		v.Synced = ptr(x != 0)
	}
	if x, ok := ix.first(famEstError); ok {
		v.EstimatedErrorSeconds = ptr(x)
	}
	if x, ok := ix.first(famMaxError); ok {
		v.MaxErrorSeconds = ptr(x)
	}
	for _, s := range ix[famChrony] {
		if !finite(s.Value) {
			continue
		}
		v.Sources = append(v.Sources, TimeSource{RemoteIP: s.Labels["remote_ip"], OffsetSeconds: s.Value})
		if v.ChronyOffsetSeconds == nil || math.Abs(s.Value) > math.Abs(*v.ChronyOffsetSeconds) {
			v.ChronyOffsetSeconds = ptr(s.Value)
		}
	}
	sort.Slice(v.Sources, func(i, j int) bool { return v.Sources[i].RemoteIP < v.Sources[j].RemoteIP })
	return v
}

// ---- interfaces ----------------------------------------------------------------

func interfacesView(ix index, at time.Time, prev, cur *Counters) InterfacesView {
	v := InterfacesView{ObservedAt: at, Interfaces: []InterfaceView{}, Bonds: []BondView{}}
	devs := map[string]*InterfaceView{}
	var names []string
	dev := func(name string) *InterfaceView {
		d := devs[name]
		if d == nil {
			d = &InterfaceView{Name: name, State: "unknown", Kind: "physical", Role: "standalone"}
			devs[name] = d
			names = append(names, name)
		}
		return d
	}
	flags := map[string]int{}
	oper := map[string]string{}
	up := map[string]bool{}

	for _, s := range ix[famNetUp] {
		d := s.Labels["device"]
		dev(d)
		up[d] = s.Value != 0
	}
	for _, s := range ix[famNetInfo] {
		d := dev(s.Labels["device"])
		oper[d.Name] = s.Labels["operstate"]
		d.MAC, d.Duplex = s.Labels["address"], s.Labels["duplex"]
	}
	for _, s := range ix[famNetFlags] {
		if finite(s.Value) {
			flags[s.Labels["device"]] = int(s.Value)
			dev(s.Labels["device"])
		}
	}
	for _, s := range ix[famNetSpeed] {
		if finite(s.Value) && s.Value > 0 {
			mbps := int(math.Round(s.Value * 8 / 1e6))
			dev(s.Labels["device"]).SpeedMbps = &mbps
		}
	}
	for _, s := range ix[famNetCarrier] {
		dev(s.Labels["device"]).Carrier = ptr(s.Value != 0)
	}
	for _, s := range ix[famNetMTU] {
		if finite(s.Value) {
			dev(s.Labels["device"]).MTU = ptr(int(s.Value))
		}
	}
	counter := func(fam, tag string, set func(d *InterfaceView, v float64)) {
		for _, s := range ix[fam] {
			if !finite(s.Value) {
				continue
			}
			d := dev(s.Labels["device"])
			set(d, s.Value)
			cur.set(tag+"|"+d.Name, s.Value)
		}
	}
	counter(famNetCarChg, "carrier", func(d *InterfaceView, v float64) { d.CarrierChanges = v })
	counter(famNetRxBytes, "rxbytes", func(d *InterfaceView, v float64) { d.RxBytes = v })
	counter(famNetTxBytes, "txbytes", func(d *InterfaceView, v float64) { d.TxBytes = v })
	counter(famNetRxErrs, "rxerrs", func(d *InterfaceView, v float64) { d.RxErrors = v })
	counter(famNetTxErrs, "txerrs", func(d *InterfaceView, v float64) { d.TxErrors = v })
	counter(famNetRxDrop, "rxdrop", func(d *InterfaceView, v float64) { d.RxDrops = v })
	counter(famNetTxDrop, "txdrop", func(d *InterfaceView, v float64) { d.TxDrops = v })

	// Bonds first, so that members can be attached to them.
	bonds := map[string]*BondView{}
	var bondOrder []string
	bond := func(name string) *BondView {
		b := bonds[name]
		if b == nil {
			b = &BondView{Name: name}
			bonds[name] = b
			bondOrder = append(bondOrder, name)
		}
		return b
	}
	for _, s := range ix[famBondActive] {
		if finite(s.Value) {
			bond(s.Labels["master"]).Active = int(math.Round(s.Value))
		}
	}
	for _, s := range ix[famBondSlaves] {
		if finite(s.Value) {
			bond(s.Labels["master"]).Configured = int(math.Round(s.Value))
		}
	}
	for n, f := range flags {
		if f&ifMaster != 0 {
			bond(n)
		}
	}
	sort.Strings(bondOrder)

	for _, n := range names {
		d := devs[n]
		d.State = ifaceState(oper[n], up, n)
		f := flags[n]
		switch {
		case bonds[n] != nil || f&ifMaster != 0:
			d.Kind, d.Role = "bond", "master"
		case isVirtual(n):
			d.Kind = "virtual"
		}
		if f&ifSlave != 0 {
			d.Role = "member"
		}
	}
	// The host exposes which devices are enslaved (IFF_SLAVE) but not to which
	// bond; with one bond the answer is clear.
	if len(bondOrder) == 1 {
		b := bonds[bondOrder[0]]
		for _, n := range names {
			if devs[n].Role == "member" {
				devs[n].Bond = b.Name
				b.Members = append(b.Members, n)
				if devs[n].State != "up" {
					b.MembersDown = append(b.MembersDown, n)
				}
			}
		}
	}
	for _, bn := range bondOrder {
		b := bonds[bn]
		b.Degraded = b.Configured > 0 && b.Active < b.Configured
		v.Bonds = append(v.Bonds, *b)
	}

	for _, n := range names {
		d := devs[n]
		if n == "lo" || flags[n]&ifLoopback != 0 {
			continue // loopback is not an interface of interest
		}
		if d.State == "up" {
			d.RxBps = scaled(rate(prev, cur, "rxbytes|"+n), 8)
			d.TxBps = scaled(rate(prev, cur, "txbytes|"+n), 8)
		}
		d.RxErrorsPerS = rate(prev, cur, "rxerrs|"+n)
		d.TxErrorsPerS = rate(prev, cur, "txerrs|"+n)
		d.RxDropsPerS = rate(prev, cur, "rxdrop|"+n)
		d.TxDropsPerS = rate(prev, cur, "txdrop|"+n)
		d.CarrierPerMin = scaled(rate(prev, cur, "carrier|"+n), 60)
		v.Interfaces = append(v.Interfaces, *d)
	}
	sort.SliceStable(v.Interfaces, func(i, j int) bool {
		a, b := v.Interfaces[i], v.Interfaces[j]
		if (a.Kind == "bond") != (b.Kind == "bond") {
			return a.Kind == "bond"
		}
		return a.Name < b.Name
	})
	return v
}

func scaled(r *float64, k float64) *float64 {
	if r == nil {
		return nil
	}
	return ptr(*r * k)
}

// ifaceState maps the kernel's operstate to up, down or unknown, and falls
// back to node_network_up when the host exposes no node_network_info.
func ifaceState(oper string, up map[string]bool, name string) string {
	switch strings.ToLower(oper) {
	case "up":
		return "up"
	case "down", "lowerlayerdown", "notpresent":
		return "down"
	case "":
		if u, ok := up[name]; ok {
			if u {
				return "up"
			}
			return "down"
		}
	}
	return "unknown"
}

func isVirtual(name string) bool {
	for _, p := range virtualPrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// ---- processes -----------------------------------------------------------------

// CoreProcess reports whether a process group belongs to the vDCM application
// itself ("DCM_GUI", "DCM_IO xgress", ...). Worker processes (proc_*) come and
// go with the services, and the diagnostics stack is not part of the service.
func CoreProcess(name string) bool { return strings.HasPrefix(name, "DCM_") }

func processesView(ix index, at time.Time, prev, cur *Counters) ProcessesView {
	rows := map[string]*ProcessRow{}
	var names []string
	row := func(name string) *ProcessRow {
		r := rows[name]
		if r == nil {
			r = &ProcessRow{Name: name, Running: true, Core: CoreProcess(name)}
			rows[name] = r
			names = append(names, name)
		}
		return r
	}
	for _, s := range ix[famProcCount] {
		if finite(s.Value) {
			row(s.Labels["process_name"]).Count = int(math.Round(s.Value))
		}
	}
	for _, s := range ix[famProcThreads] {
		if finite(s.Value) {
			row(s.Labels["process_name"]).Threads = int(math.Round(s.Value))
		}
	}
	for _, s := range ix[famProcRSS] {
		if finite(s.Value) {
			row(s.Labels["process_name"]).RSSBytes = s.Value
		}
	}
	for _, s := range ix[famProcVMS] {
		if finite(s.Value) {
			row(s.Labels["process_name"]).VMSBytes = s.Value
		}
	}
	for _, fam := range []string{famProcUser, famProcSystem} {
		for _, s := range ix[fam] {
			if finite(s.Value) {
				row(s.Labels["process_name"]).CPUSeconds += s.Value
			}
		}
	}
	sort.Strings(names)
	v := ProcessesView{ObservedAt: at, Processes: []ProcessRow{}}
	for _, n := range names {
		r := rows[n]
		r.Running = r.Count > 0
		cur.set("proccpu|"+n, r.CPUSeconds)
		r.CPURate = rate(prev, cur, "proccpu|"+n)
		v.Processes = append(v.Processes, *r)
	}
	return v
}

func firstNonEmpty(ss ...string) string {
	for _, s := range ss {
		if s != "" {
			return s
		}
	}
	return ""
}

func sortRows(rows []ProcessRow) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].Name < rows[j].Name })
}
