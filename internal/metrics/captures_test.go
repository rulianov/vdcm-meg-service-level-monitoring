package metrics

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/scrape"
)

// TestCatalogueFamiliesAgainstTheLabCaptures checks every family of the
// catalogue against the five scrapes in reference/captures. Families the lab
// does not produce (RTMP, Zixi on most devices, VQM, FEC on some) are listed
// in the log, not failed; the families the service Metrics tab depends on must
// exist, with the join labels the catalogue assumes.
func TestCatalogueFamiliesAgainstTheLabCaptures(t *testing.T) {
	files, _ := filepath.Glob("../../reference/captures/*/metrics-91*.prom")
	if len(files) == 0 {
		t.Skip("no captures")
	}
	seen := map[string]map[string]bool{} // family -> label names seen
	nameRE := regexp.MustCompile(`^([A-Za-z_:][A-Za-z0-9_:]*)(\{(.*)\})?\s`)
	labelRE := regexp.MustCompile(`([A-Za-z_][A-Za-z0-9_]*)="`)
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for _, line := range strings.Split(string(b), "\n") {
			if line == "" || line[0] == '#' {
				continue
			}
			m := nameRE.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			if seen[m[1]] == nil {
				seen[m[1]] = map[string]bool{}
			}
			for _, l := range labelRE.FindAllStringSubmatch(m[3], -1) {
				seen[m[1]][l[1]] = true
			}
		}
	}
	required := map[string]bool{
		"input.ts_bitrate": true, "input.svc_bitrate": true, "input.cc_errors": true, "input.errored_seconds": true,
		"output.ts_bitrate": true, "output.svc_bitrate": true, "status.ts": true, "status.svc": true,
		"srt.rtt": true, "srt.bitrate": true, "srt.retransmit_rate": true, "rist.rtt": true,
		"processing.throttle": true, "packager.alarmed": true, "packager.frames": true,
		"host.cpu": true, "host.cpu_util": true, "host.cpu_busy": true, "host.cpu_active": true, "host.load1": true, "host.mem_available": true, "host.net_rx": true, "process.count": true,
		// Added with the Grafana-faithful panels: families the lab produces, so their names and labels are checked.
		"srt.packets": true, "srt.fec": true, "srt.dropped_err_secs": true, "srt.uptime": true, "srt.lost": true, "srt.loss_rate": true,
		"zixi.arq_packets": true, "zixi.up_time": true, "rist.packets": true, "packager.pcr_delta_min": true,
		"process.vms": true, "host.net_tx_errors": true, "host.log_rate": true, "tsohttp.bitrate": true, "scramble.ecmg_status": true,
		"scramble.emmg_status": true, "abr2ts.rtt_min": true, "abr2ts.download_rate_low": true, "input.dejitter_beta": true,
		"output.scrambled": true, "app.xgress_load_avg": true, "app.packager_encryption_start_delay": true,
	}
	var absent []string
	for _, m := range Default().Metrics() {
		if m.Family == scrape.FamilyCPUCount {
			// The monitor's own gauge, written by the scrape reducer: not in a device's exposition. The reducer's output
			// is checked in cpu_captures_test.go.
			continue
		}
		labels, ok := seen[m.Family]
		if !ok {
			if required[m.Key] {
				t.Errorf("%s: family %s is not in the lab captures", m.Key, m.Family)
			}
			absent = append(absent, m.Key)
			continue
		}
		if m.Kind == KindRatio && seen[m.Denominator] == nil {
			t.Errorf("%s: denominator %s is not in the captures", m.Key, m.Denominator)
		}
		var want []string
		switch m.Join {
		case JoinTS:
			want = []string{labelTS}
		case JoinTSService:
			want = []string{labelTS, labelService}
		case JoinUsertag:
			want = []string{labelUsertag}
		case JoinGroup:
			want = []string{labelGroup}
		}
		want = append(want, m.Labels...)
		for k := range m.Match {
			want = append(want, k)
		}
		for _, l := range want {
			if !labels[l] {
				// A label that is absent on some series (type on one FEC family) is fine
				// when no series carries it; report it so the catalogue can be corrected.
				t.Errorf("%s: no series of %s has the label %q (seen: %v)", m.Key, m.Family, l, keys(labels))
			}
		}
	}
	sort.Strings(absent)
	t.Logf("not in lab data (%d): %s", len(absent), strings.Join(absent, ", "))
}

func keys(m map[string]bool) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
