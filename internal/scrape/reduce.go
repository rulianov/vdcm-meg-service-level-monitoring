package scrape

import (
	"sort"
	"strings"
)

// Label names added to every stored series.
const (
	LabelVDCMID = "vdcm_id"
	LabelSource = "source"
)

const familyCPUSeconds = "node_cpu_seconds_total"

// FamilyCPUCount is the monitor's own gauge of the number of logical CPUs of a host: the number of distinct cpu
// labels of node_cpu_seconds_total, counted before that family is summed over cpu (the stored series have no cpu
// label, so the count cannot be taken from the store afterwards). One series per host, labels vdcm_id and source.
// The name is not a device family and matches no dropPrefixes entry; the metric catalogue reads it as host.cpu_cores.
const FamilyCPUCount = "vdcm_host_cpu_count"

// dropPrefixes are the families that are not stored (docs/TECH_DECISIONS.md
// §5): noise, process internals and per-CPU detail nobody charts. A prefix
// ending in '_' or a full name matches by prefix on the sample name.
var dropPrefixes = []string{
	"python_",
	"process_",
	"go_",
	"promhttp_",
	"vdcm_performance_total",
	"vdcm_diagnose_time",
	"vdcm_local_origin_stats",
	"vdcm_license_count",
	"vdcm_throttle_internal_",
	"node_cooling_",
	"node_softnet_",
	"node_schedstat_",
	"node_cpu_scaling_",
	"node_cpu_frequency_",
	"node_cpu_guest_",
	"node_nfs_",
	"node_fibrechannel_",
	"node_hwmon_power_",
}

// keepExceptions are families that match a drop prefix but are kept.
var keepExceptions = map[string]bool{
	"vdcm_throttle_internal_usage": true,
}

// DropRule returns the drop-list entry a series name matches, or "" when Reduce stores it.
func DropRule(name string) string {
	if keepExceptions[name] {
		return ""
	}
	for _, p := range dropPrefixes {
		if strings.HasPrefix(name, p) {
			return p
		}
	}
	return ""
}

// Dropped reports whether a series name is removed by Reduce.
func Dropped(name string) bool { return DropRule(name) != "" }

// Reduce returns the samples of a snapshot that are worth storing, with the
// labels vdcm_id and source added (they replace same-named labels of the
// device). Dropped families are listed in dropPrefixes. node_cpu_seconds_total
// is summed over cpu into one series per mode, and FamilyCPUCount (the number of CPUs summed) is stored beside it. Sample timestamps are kept; an
// aggregated series takes the newest timestamp of its members. The snapshot is
// not modified, and the order is by sample name, then exposition order.
func Reduce(snap *Snapshot, vdcmID string) []Sample { return ReduceKeeping(snap, vdcmID, nil) }

// ReduceKeeping is Reduce with one exception to the drop list: a family for which keep returns true is stored although
// the list drops it (the families a custom metric reads, internal/metrics/custom.go). A nil keep keeps nothing extra.
func ReduceKeeping(snap *Snapshot, vdcmID string, keep func(family string) bool) []Sample {
	names := make([]string, 0, len(snap.Families))
	for n := range snap.Families {
		names = append(names, n)
	}
	sort.Strings(names)

	out := make([]Sample, 0, snap.SampleCount())
	for _, n := range names {
		fam := snap.Families[n]
		if n == familyCPUSeconds {
			out = append(out, aggregateCPU(fam.Samples, vdcmID, snap.Source)...)
			continue
		}
		for _, s := range fam.Samples {
			if Dropped(s.Name) && (keep == nil || !keep(s.Name)) {
				continue
			}
			out = append(out, withIdentity(s, s.Labels, vdcmID, snap.Source))
		}
	}
	return out
}

func withIdentity(s Sample, labels map[string]string, vdcmID string, src Source) Sample {
	lm := make(map[string]string, len(labels)+2)
	for k, v := range labels {
		lm[k] = v
	}
	lm[LabelVDCMID], lm[LabelSource] = vdcmID, string(src)
	return Sample{Name: s.Name, Labels: lm, Value: s.Value, TimestampMs: s.TimestampMs}
}

// aggregateCPU sums node_cpu_seconds_total over the cpu label per mode and adds the FamilyCPUCount gauge: the number of
// distinct cpu labels, with the newest timestamp of the family. A family without any cpu label gets no count (the store
// then has none, which the charts read as "unknown", never as one core).
func aggregateCPU(samples []Sample, vdcmID string, src Source) []Sample {
	type acc struct {
		sum float64
		ts  int64
	}
	byMode := map[string]*acc{}
	var modes []string
	cpus := map[string]bool{}
	var newest int64
	for _, s := range samples {
		if cpu := s.Label("cpu"); cpu != "" {
			cpus[cpu] = true
		}
		newest = max(newest, s.TimestampMs)
		mode := s.Label("mode")
		a := byMode[mode]
		if a == nil {
			a = &acc{}
			byMode[mode] = a
			modes = append(modes, mode)
		}
		a.sum += s.Value
		if s.TimestampMs > a.ts {
			a.ts = s.TimestampMs
		}
	}
	sort.Strings(modes)
	out := make([]Sample, 0, len(modes))
	for _, m := range modes {
		a := byMode[m]
		out = append(out, withIdentity(
			Sample{Name: familyCPUSeconds, Value: a.sum, TimestampMs: a.ts},
			map[string]string{"mode": m}, vdcmID, src))
	}
	if len(cpus) > 0 {
		out = append(out, withIdentity(Sample{Name: FamilyCPUCount, Value: float64(len(cpus)), TimestampMs: newest}, nil, vdcmID, src))
	}
	return out
}
