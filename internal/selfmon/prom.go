package selfmon

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// promWriter builds the Prometheus text exposition format (version 0.0.4).
// Samples of one metric must be contiguous in that format, so they are grouped
// by name and written in the order the names first appeared.
type promWriter struct {
	order []string
	fams  map[string]*family
}

type family struct {
	typ, help string
	lines     []string
}

var labelEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func (p *promWriter) sample(name, typ, help string, value float64, labels ...string) {
	if p.fams == nil {
		p.fams = map[string]*family{}
	}
	f := p.fams[name]
	if f == nil {
		f = &family{typ: typ, help: help}
		p.fams[name] = f
		p.order = append(p.order, name)
	}
	var b strings.Builder
	b.WriteString(name)
	if len(labels) > 0 {
		b.WriteByte('{')
		for i := 0; i+1 < len(labels); i += 2 {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `%s="%s"`, labels[i], labelEscaper.Replace(labels[i+1]))
		}
		b.WriteByte('}')
	}
	b.WriteByte(' ')
	b.WriteString(strconv.FormatFloat(value, 'f', -1, 64))
	f.lines = append(f.lines, b.String())
}

func (p *promWriter) String() string {
	var b strings.Builder
	for _, name := range p.order {
		f := p.fams[name]
		fmt.Fprintf(&b, "# HELP %s %s\n# TYPE %s %s\n", name, f.help, name, f.typ)
		for _, l := range f.lines {
			b.WriteString(l)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// Prometheus renders the current report as Prometheus text. The values are the
// same ones the Admin page shows (they come from the same, briefly cached, Report).
func (s *Service) Prometheus(ctx context.Context) string {
	r := s.Report(ctx)
	var p promWriter
	p.sample("vdcm_monitor_build_info", "gauge", "Build information; the value is always 1.", 1,
		"version", r.Version, "build_tag", r.BuildTag, "go_version", r.GoVersion)
	p.sample("vdcm_monitor_start_time_seconds", "gauge", "Start time of the process, in Unix seconds.", float64(r.StartedAt.Unix()))
	p.sample("vdcm_monitor_uptime_seconds", "gauge", "Seconds since the process started.", r.UptimeSeconds)
	p.sample("vdcm_monitor_status", "gauge", "Overall health: 0 ok, 1 degraded, 2 critical.", map[string]float64{StatusOK: 0, StatusDegraded: 1, StatusCritical: 2}[r.Status])
	p.sample("vdcm_monitor_database_up", "gauge", "1 when the last database probe succeeded.", b2f(r.Database.OK))
	p.sample("vdcm_monitor_database_latency_seconds", "gauge", "Duration of the last database probe.", r.Database.LatencyMs/1000)
	if r.TSDB.Configured {
		p.sample("vdcm_monitor_tsdb_up", "gauge", "1 when the last metrics-store probe succeeded.", b2f(r.TSDB.OK))
		p.sample("vdcm_monitor_tsdb_latency_seconds", "gauge", "Duration of the last metrics-store probe.", r.TSDB.LatencyMs/1000)
	}
	if w := r.TSDB.Writer; w != nil {
		p.sample("vdcm_monitor_tsdb_buffer_bytes", "gauge", "Encoded samples waiting to be sent to the metrics store.", float64(w.QueuedBytes))
		p.sample("vdcm_monitor_tsdb_buffer_chunks", "gauge", "Chunks waiting to be sent to the metrics store.", float64(w.QueuedChunks))
		p.sample("vdcm_monitor_tsdb_samples_sent_total", "counter", "Samples acknowledged by the metrics store.", float64(w.SamplesSent))
		p.sample("vdcm_monitor_tsdb_samples_dropped_total", "counter", "Samples dropped because the buffer overflowed or aged out.", float64(w.SamplesDropped))
		p.sample("vdcm_monitor_tsdb_samples_rejected_total", "counter", "Samples the metrics store refused.", float64(w.SamplesRejected))
		p.sample("vdcm_monitor_tsdb_write_failures_total", "counter", "Failed write requests (retried).", float64(w.Failures))
		p.sample("vdcm_monitor_tsdb_consecutive_failures", "gauge", "Failed write requests in a row, worst target.", float64(w.ConsecutiveFailures))
	}
	for _, l := range r.Loops {
		p.sample("vdcm_monitor_loop_runs_total", "counter", "Finished runs of a loop (all vDCMs together for collector loops).", float64(l.Runs), "loop", l.Name)
		p.sample("vdcm_monitor_loop_errors_total", "counter", "Runs of a loop that returned an error.", float64(l.Errors), "loop", l.Name)
		if l.LastRunAt != nil {
			p.sample("vdcm_monitor_loop_last_run_timestamp_seconds", "gauge", "When a loop last finished a run, in Unix seconds.", float64(l.LastRunAt.Unix()), "loop", l.Name)
		}
		if l.LastSuccessAt != nil {
			p.sample("vdcm_monitor_loop_last_success_timestamp_seconds", "gauge", "When a loop last finished a successful run, in Unix seconds.", float64(l.LastSuccessAt.Unix()), "loop", l.Name)
		}
		p.sample("vdcm_monitor_loop_last_duration_seconds", "gauge", "Duration of the last run of a loop.", l.LastDurationMs/1000, "loop", l.Name)
		p.sample("vdcm_monitor_loop_lag_seconds", "gauge", "Seconds since a loop last finished a run.", l.LagSeconds, "loop", l.Name)
		p.sample("vdcm_monitor_loop_stale", "gauge", "1 when a loop has not run for three of its intervals.", b2f(l.Status == LoopStale), "loop", l.Name)
	}
	for _, v := range r.VDCMs {
		name := v.Name
		if name == "" {
			name = v.ID
		}
		p.sample("vdcm_monitor_vdcm_poll_error_ratio", "gauge", "Share of failed runs over the last results of all loops of a vDCM.", v.ErrorRate, "vdcm_id", v.ID, "vdcm", name)
		loops := make([]string, 0, len(v.Polls))
		for l := range v.Polls {
			loops = append(loops, l)
		}
		sort.Strings(loops)
		for _, l := range loops {
			ps := v.Polls[l]
			p.sample("vdcm_monitor_vdcm_poll_duration_seconds", "gauge", "Duration of the last poll of a vDCM (liveness probe or metrics scrape).", ps.LastMs/1000, "vdcm_id", v.ID, "vdcm", name, "loop", l)
		}
	}
	if r.Alarms != nil {
		sevs := make([]string, 0, len(*r.Alarms))
		for k := range *r.Alarms {
			sevs = append(sevs, k)
		}
		sort.Strings(sevs)
		for _, k := range sevs {
			p.sample("vdcm_monitor_alarms_open", "gauge", "Open alarms by severity.", float64((*r.Alarms)[k]), "severity", k)
		}
	}
	if r.Notifications.Available && r.Notifications.Queue != nil {
		p.sample("vdcm_monitor_notification_queue_depth", "gauge", "Notifications waiting to be delivered or retried.", float64(r.Notifications.Queue.Depth))
		p.sample("vdcm_monitor_notification_oldest_age_seconds", "gauge", "Age of the oldest waiting notification.", r.Notifications.Queue.OldestAgeSeconds)
	}
	return p.String()
}
