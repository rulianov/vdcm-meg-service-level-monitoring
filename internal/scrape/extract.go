package scrape

import (
	"math"
	"strings"
	"time"
)

// Family names read by the extractors (docs/API_SPEC.md §8.2).
const (
	famTSStatus      = "vdcm_ts_status_gauge"
	famServiceStatus = "vdcm_service_status_gauge"
	famAlarmsActive  = "alarms_active_gauge"
	famAlarmHistory  = "alarm_history_total"
	famHeartbeat     = "vdcm_heartbeat"
	famProduct       = "vn_product_info"
	famServiceCount  = "vdcm_service_count_gauge"
	famPackager      = "vdcm_packager_status_gauge"

	famNodeTime      = "node_time_seconds"
	famNodeZone      = "node_time_zone_offset_seconds"
	famNodeBoot      = "node_boot_time_seconds"
	famNetworkUp     = "node_network_up"
	famBondingActive = "node_bonding_active"
	famBondingSlaves = "node_bonding_slaves"
	famProcesses     = "node_vn_processes_num_processes"
)

// linkFamilies maps the connection gauges to their protocol.
var linkFamilies = []struct{ family, protocol string }{
	{"vdcm_srt_connected_gauge", LinkSRT},
	{"vdcm_rist_connected_gauge", LinkRIST},
	{"vdcm_zixi_connection_up_status_gauge", LinkZixi},
	{"vdcm_rtmp_connection_up_gauge", LinkRTMP},
}

// Extract returns the facts of a snapshot according to its source.
func Extract(snap *Snapshot) []Fact {
	if snap.Source == SourceHost {
		return ExtractHost(snap)
	}
	return ExtractService(snap)
}

// ExtractService returns the typed observations of a service (:9123)
// snapshot. The order is by family and then exposition order; callers that
// need a stable order sort by (Kind, Key).
func ExtractService(snap *Snapshot) []Fact {
	var out []Fact
	out = appendTSStatus(out, snap)
	out = appendServiceStatus(out, snap)
	out = appendActiveAlarms(out, snap)
	out = appendAlarmHistory(out, snap)
	out = appendLinks(out, snap)
	out = appendHeartbeat(out, snap)
	out = appendProduct(out, snap)
	out = appendServiceCount(out, snap)
	return appendPackagers(out, snap)
}

// ExtractHost returns the typed observations of a host (:9103) snapshot.
func ExtractHost(snap *Snapshot) []Fact {
	var out []Fact
	if ht, ok := hostTime(snap); ok {
		out = append(out, ht)
	}
	out = appendInterfaces(out, snap)
	out = appendBonds(out, snap)
	return appendProcesses(out, snap)
}

func appendTSStatus(out []Fact, snap *Snapshot) []Fact {
	for _, s := range snap.Samples(famTSStatus) {
		out = append(out, TSStatus{
			TS: s.Label("TS"), Direction: s.Label("direction"), Port: s.Label("port"),
			ChannelID: s.Label("channel_id"), Type: s.Label("type"), Board: s.Label("board"),
			Value: s.Value,
		})
	}
	return out
}

func appendServiceStatus(out []Fact, snap *Snapshot) []Fact {
	for _, s := range snap.Samples(famServiceStatus) {
		out = append(out, ServiceStatus{
			TS: s.Label("TS"), ServiceID: s.Label("service_id"), SvcName: s.Label("SvcName"),
			Direction: s.Label("direction"), Type: s.Label("type"), Board: s.Label("board"),
			Port: s.Label("port"), ChannelID: s.Label("channel_id"), Value: s.Value,
		})
	}
	return out
}

func appendActiveAlarms(out []Fact, snap *Snapshot) []Fact {
	for _, s := range snap.Samples(famAlarmsActive) {
		out = append(out, ActiveAlarm{AlarmLabels: alarmLabels(s.Labels), Active: flagSet(s.Value)})
	}
	return out
}

func appendAlarmHistory(out []Fact, snap *Snapshot) []Fact {
	for _, s := range snap.Samples(famAlarmHistory) {
		out = append(out, AlarmHistoryEntry{
			AlarmLabels: alarmLabels(s.Labels), Raised: flagSet(s.Value), TimestampMs: s.TimestampMs,
		})
	}
	return out
}

func appendLinks(out []Fact, snap *Snapshot) []Fact {
	for _, lf := range linkFamilies {
		for _, s := range snap.Samples(lf.family) {
			out = append(out, LinkState{
				Protocol: lf.protocol, TS: s.Label("TS"), Direction: s.Label("direction"),
				Config: configLabel(s), ClientID: s.Label("client_id"), Peer: peerLabel(s),
				Up: flagSet(s.Value),
			})
		}
	}
	return out
}

// configLabel finds the endpoint configuration label (srt_config,
// rist_config, ...), whatever the protocol calls it. When several labels end
// in _config the alphabetically first wins, so the key is deterministic.
func configLabel(s Sample) string {
	best := ""
	for name := range s.Labels {
		if strings.HasSuffix(name, "_config") && (best == "" || name < best) {
			best = name
		}
	}
	return s.Labels[best]
}

func peerLabel(s Sample) string {
	for _, name := range []string{"client_ip", "client_name", "Addr"} {
		if v := s.Label(name); v != "" {
			return v
		}
	}
	return ""
}

func appendHeartbeat(out []Fact, snap *Snapshot) []Fact {
	for _, s := range snap.Samples(famHeartbeat) {
		if t := s.Label("type"); t != "" && t != "running" {
			continue
		}
		return append(out, Heartbeat{Running: flagSet(s.Value), MgmtIP: s.Label("mgmtip")})
	}
	return out
}

func appendProduct(out []Fact, snap *Snapshot) []Fact {
	for _, s := range snap.Samples(famProduct) {
		return append(out, Product{Product: s.Label("product"), Version: s.Label("version")})
	}
	return out
}

func appendServiceCount(out []Fact, snap *Snapshot) []Fact {
	for _, s := range snap.Samples(famServiceCount) {
		if math.IsNaN(s.Value) || math.IsInf(s.Value, 0) {
			continue
		}
		out = append(out, ServiceCount{Type: s.Label("type"), Count: int(math.Round(s.Value))})
	}
	return out
}

func appendPackagers(out []Fact, snap *Snapshot) []Fact {
	for _, s := range snap.Samples(famPackager) {
		if s.Label("type") != "Pkg_Alarmed" {
			continue
		}
		out = append(out, PackagerState{
			GroupID: s.Label("group_id"), ChannelID: s.Label("channel_id"),
			Board: s.Label("board"), Port: s.Label("port"), Alarmed: flagSet(s.Value),
		})
	}
	return out
}

// hostTime builds the HostTime fact from the three time families. Clock skew
// is the device clock minus the monitor's ScrapedAt, so a positive value
// means the device runs ahead.
func hostTime(snap *Snapshot) (HostTime, bool) {
	var ht HostTime
	found := false
	if s, ok := first(snap, famNodeTime); ok && finite(s.Value) {
		ht.NodeTime = unixSeconds(s.Value)
		ht.Skew = ht.NodeTime.Sub(snap.ScrapedAt)
		found = true
	}
	if s, ok := first(snap, famNodeZone); ok && finite(s.Value) {
		ht.ZoneName, ht.ZoneOffset, ht.HasZone = s.Label("time_zone"), int(math.Round(s.Value)), true
		found = true
	}
	if s, ok := first(snap, famNodeBoot); ok && finite(s.Value) {
		ht.BootTime = unixSeconds(s.Value)
		found = true
	}
	return ht, found
}

func first(snap *Snapshot, family string) (Sample, bool) {
	if ss := snap.Samples(family); len(ss) > 0 {
		return ss[0], true
	}
	return Sample{}, false
}

func finite(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) }

func unixSeconds(v float64) time.Time {
	sec, frac := math.Modf(v)
	return time.Unix(int64(sec), int64(frac*1e9)).UTC()
}

func appendInterfaces(out []Fact, snap *Snapshot) []Fact {
	for _, s := range snap.Samples(famNetworkUp) {
		out = append(out, InterfaceState{Device: s.Label("device"), Up: flagSet(s.Value)})
	}
	return out
}

func appendBonds(out []Fact, snap *Snapshot) []Fact {
	type bond struct {
		active, slaves       int
		hasActive, hasSlaves bool
	}
	bonds := map[string]*bond{}
	var order []string
	get := func(master string) *bond {
		b := bonds[master]
		if b == nil {
			b = &bond{}
			bonds[master] = b
			order = append(order, master)
		}
		return b
	}
	for _, s := range snap.Samples(famBondingActive) {
		if b := get(s.Label("master")); finite(s.Value) {
			b.active, b.hasActive = int(math.Round(s.Value)), true
		}
	}
	for _, s := range snap.Samples(famBondingSlaves) {
		if b := get(s.Label("master")); finite(s.Value) {
			b.slaves, b.hasSlaves = int(math.Round(s.Value)), true
		}
	}
	for _, m := range order {
		b := bonds[m]
		out = append(out, BondState{
			Master: m, Active: b.active, Slaves: b.slaves,
			Degraded: b.hasActive && b.hasSlaves && b.active < b.slaves,
		})
	}
	return out
}

func appendProcesses(out []Fact, snap *Snapshot) []Fact {
	for _, s := range snap.Samples(famProcesses) {
		if !finite(s.Value) {
			continue
		}
		out = append(out, ProcessState{Name: s.Label("process_name"), Count: int(math.Round(s.Value))})
	}
	return out
}
