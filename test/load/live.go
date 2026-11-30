//go:build load

package load

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/platform/clock"
)

// SeedLive opens n alarms through the real Ingestor.ReconcileOpen (the open-set poll), grouped by vDCM like the
// collector's alarm_open loop does. No soak, so they are open at once.
func SeedLive(ctx context.Context, pool *pgxpool.Pool, top *Topology, subjects []Subject, n int, seed int64, logf Logf) (time.Duration, error) {
	st := NewStream(seed+99, subjects)
	occ := st.Day(time.Now().Add(-time.Hour), n*2)
	byDev := map[int][]vdcm.RawAlarm{}
	count := 0
	for _, o := range occ {
		if o.Storm || count >= n {
			continue
		}
		byDev[o.Subject.Dev.Index] = append(byDev[o.Subject.Dev.Index], o.Raw)
		count++
	}
	ing := &alarm.Ingestor{Pool: pool, Clock: clock.Real{}, Params: alarm.NoSoak{}}
	t0 := time.Now()
	for _, d := range top.Devices {
		if len(byDev[d.Index]) == 0 {
			continue
		}
		if _, err := ing.ReconcileOpen(ctx, d.ID, byDev[d.Index]); err != nil {
			return 0, fmt.Errorf("%s: %w", d.Name, err)
		}
	}
	took := time.Since(t0)
	logf("seeded %d live alarms on %d vDCMs through ReconcileOpen: %v", count, len(byDev), took.Round(time.Millisecond))
	return took, nil
}

// IngestResult is the measurement of IngestBench.
type IngestResult struct {
	Calls, Messages int
	Wall            time.Duration
	P50, P95, P99   time.Duration
	Max             time.Duration
	PerSecond       float64 // messages per second sustained, one writer
	StormCall       time.Duration
	StormMessages   int
}

// IngestBench replays `hours` of background traffic (the configured alarm rate) through ApplyHistory, in the
// groups the collector would deliver (one call per vDCM per 5 s poll that had messages), as fast as the
// database takes it, then one alarm storm of `storm` raises on a single vDCM in one page.
func IngestBench(ctx context.Context, pool *pgxpool.Pool, top *Topology, subjects []Subject, hours float64, storm int, seed int64, params alarm.ParamSource) (IngestResult, error) {
	var res IngestResult
	st := NewStream(seed+123, subjects)
	end := time.Now().Add(-time.Minute)
	from := end.Add(-time.Duration(hours * float64(time.Hour)))
	_ = hours
	occ := st.Day(from, top.Cfg.AlarmsPerDay) // spread over 24 h from `from`: the part inside the window is the rate times hours
	type msg struct {
		at  time.Time
		dev int
		a   vdcm.RawAlarm
	}
	var msgs []msg
	for _, o := range occ {
		if o.Storm || !o.Open.Before(end) {
			continue
		}
		msgs = append(msgs, msg{o.Open, o.Subject.Dev.Index, o.Raw})
		if c := o.Open.Add(o.Duration); c.Before(end) {
			msgs = append(msgs, msg{c, o.Subject.Dev.Index, o.Clear()})
		}
	}
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].at.Before(msgs[j].at) })
	type call struct {
		dev  int
		msgs []vdcm.RawAlarm
	}
	var calls []call
	slot := map[int]int{} // vDCM -> index in calls, within the current 5 s poll
	var bucketStart time.Time
	for _, m := range msgs {
		if m.at.Sub(bucketStart) >= 5*time.Second {
			slot, bucketStart = map[int]int{}, m.at
		}
		i, ok := slot[m.dev]
		if !ok {
			calls = append(calls, call{dev: m.dev})
			i = len(calls) - 1
			slot[m.dev] = i
		}
		calls[i].msgs = append(calls[i].msgs, m.a)
	}
	ing := &alarm.Ingestor{Pool: pool, Clock: clock.Real{}, Params: params}
	var d []time.Duration
	t0 := time.Now()
	for _, c := range calls {
		t1 := time.Now()
		if _, err := ing.ApplyHistory(ctx, top.Devices[c.dev].ID, c.msgs); err != nil {
			return res, err
		}
		d = append(d, time.Since(t1))
		res.Messages += len(c.msgs)
	}
	res.Wall, res.Calls = time.Since(t0), len(calls)
	res.P50, res.P95, res.P99, res.Max = Quantile(d, 0.5), Quantile(d, 0.95), Quantile(d, 0.99), Quantile(d, 1)
	if res.Wall > 0 {
		res.PerSecond = float64(res.Messages) / res.Wall.Seconds()
	}
	if storm > 0 {
		dev := top.Devices[len(top.Devices)/2]
		var pool2 []Subject
		for _, s := range subjects {
			if s.Dev == dev {
				pool2 = append(pool2, s)
			}
		}
		// A storm: PID errors (type 9) on the TS and service entities of one vDCM, one per PID, so every identity is distinct.
		stm := NewStream(seed+321, pool2)
		var raws []vdcm.RawAlarm
		pidErr := alarmType{id: 9, name: "PID Error", weight: 1}
		for i := 0; i < storm; i++ {
			sj := stm.subjects[i%len(stm.subjects)]
			a := stm.raw(sj, pidErr, time.Now())
			a.Sub2 = 32 + i // the PID: a distinct alarm identity each
			a.Detail = map[string][]string{"TS": {"0.0.0.0" + sj.B.MetricTS}, "PID": {fmt.Sprint(a.Sub2)}}
			raws = append(raws, a)
		}
		t1 := time.Now()
		if _, err := ing.ApplyHistory(ctx, dev.ID, raws); err != nil {
			return res, err
		}
		res.StormCall, res.StormMessages = time.Since(t1), len(raws)
	}
	return res, nil
}
