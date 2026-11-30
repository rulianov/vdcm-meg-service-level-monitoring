package monitor

import (
	"context"
	"net"
	"time"

	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/scrape"
)

// scrapeTimeout bounds one run of a scrape loop: the scraper's own 10 s plus
// the time the sink needs to write.
const scrapeTimeout = 15 * time.Second

// ScrapeLoops registers the two metrics loops of every vDCM: the service
// metrics on :9123 every 15 s and the host metrics on :9103 every 30 s
// (docs/ARCHITECTURE.md §5.2). Both endpoints are plain HTTP without
// credentials. One Scraper and one Differ serve the whole process.
type ScrapeLoops struct {
	Scraper *scrape.Scraper
	Differ  *scrape.Differ
	// Sink receives the observations and the series of every scrape.
	Sink scrape.Sink
	// Observed learns when each endpoint last answered (for metrics_stale).
	Observed *Observed
	// AfterService, if set, runs after every successful service scrape and
	// after the Sink has seen it; it evaluates the status-derived alarms.
	AfterService func(ctx context.Context, vdcmID string)
	// Keep, if set, names the families the scrape reducer keeps although its drop list removes them (the families a
	// custom metric reads, internal/metrics/custom.go).
	Keep func(family string) bool
}

// Factory returns the collector.LoopFactory. Building the loops of a vDCM
// resets what is remembered of it: the supervisor calls the factory when a
// vDCM starts being supervised again (new, re-enabled or edited), and its
// first scrape must then be a full snapshot.
func (l *ScrapeLoops) Factory() collector.LoopFactory {
	return func(t collector.Target) []collector.Loop {
		l.Differ.Forget(t.ID)
		l.Observed.Start(t.ID)
		if r, ok := l.Sink.(interface{ Reset(vdcmID string) }); ok {
			r.Reset(t.ID)
		}
		host := t.Address
		if h, _, err := net.SplitHostPort(t.Address); err == nil {
			host = h
		}
		loop := scrape.NewLoop(scrape.LoopConfig{
			VDCMID: t.ID, Host: host, ServicePort: t.MetricsSvcPort, HostPort: t.MetricsHostPort,
			Scraper: l.Scraper, Differ: l.Differ, Sink: l.Sink, Keep: l.Keep,
		})
		svc, hostRun := loop.ServiceRun(), loop.HostRun()
		return []collector.Loop{
			{
				Name: "svc_metrics", Class: collector.ClassSvcMetrics, Interval: scrape.ServiceInterval, Timeout: scrapeTimeout,
				Run: func(ctx context.Context) error {
					err := svc(ctx)
					if err != nil {
						l.Observed.ScrapeResult(t.ID, scrape.SourceService, err)
						return err
					}
					l.Observed.ScrapeResult(t.ID, scrape.SourceService, nil)
					if l.AfterService != nil {
						l.AfterService(ctx, t.ID)
					}
					return nil
				},
			},
			{
				Name: "host_metrics", Class: collector.ClassHostMetrics, Interval: scrape.HostInterval, Timeout: scrapeTimeout,
				Run: func(ctx context.Context) error {
					err := hostRun(ctx)
					l.Observed.ScrapeResult(t.ID, scrape.SourceHost, err)
					return err
				},
			},
		}
	}
}
