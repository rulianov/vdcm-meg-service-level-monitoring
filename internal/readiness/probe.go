package readiness

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/clock"
)

// ConfigReader reads RestConfig with the read credential (*vdcm.Client).
type ConfigReader interface {
	RestConfig(ctx context.Context) (vdcm.RestConfig, error)
}

// ConfigReaderSource opens (or reuses) the read session of a vDCM.
type ConfigReaderSource func(ctx context.Context, vdcmID string) (ConfigReader, error)

// MetricsProbe reads RestConfig.ApiMetricsMode with the read credential and
// stores what it found. It is a plain GET; it cannot write.
type MetricsProbe struct {
	Store  Store
	Reader ConfigReaderSource
	Clock  clock.Clock
	Log    *slog.Logger
}

func (p *MetricsProbe) now() time.Time {
	if p.Clock != nil {
		return p.Clock.Now()
	}
	return time.Now()
}

// Read reads RestConfig now and stores the outcome. The returned error is the
// read error (the fact then has Readable false); a failure to store is logged.
func (p *MetricsProbe) Read(ctx context.Context, vdcmID string) (MetricsFact, error) {
	f := MetricsFact{CheckedAt: p.now()}
	rd, err := p.Reader(ctx, vdcmID)
	var rc vdcm.RestConfig
	if err == nil {
		rc, err = rd.RestConfig(ctx)
	}
	if err != nil {
		f.Error = readError(err)
		p.save(ctx, vdcmID, f)
		return f, err
	}
	f.Readable, f.Mode = true, rc.APIMetricsMode
	p.save(ctx, vdcmID, f)
	return f, nil
}

// AfterAudit is the hook of auditcfg.Service.AfterRun: it keeps the stored fact as fresh as the
// hourly alarm-settings audit, with one more GET per vDCM.
func (p *MetricsProbe) AfterAudit(ctx context.Context, vdcmID string) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	_, _ = p.Read(ctx, vdcmID)
}

func (p *MetricsProbe) save(ctx context.Context, vdcmID string, f MetricsFact) {
	if p.Store == nil {
		return
	}
	if err := p.Store.SaveMetrics(ctx, vdcmID, f); err != nil && p.Log != nil {
		p.Log.Warn("storing the metrics exposure of a vDCM", "vdcm", vdcmID, "error", err.Error())
	}
}

// readError describes a failed read without anything secret.
func readError(err error) string {
	switch {
	case errors.Is(err, vdcm.ErrForbidden):
		return "the read account is not allowed to read RestConfig (HTTP 403)"
	case errors.Is(err, vdcm.ErrAuth):
		return "the device rejected the read account"
	case errors.Is(err, vdcm.ErrUnreachable), errors.Is(err, vdcm.ErrTLS):
		return "the device cannot be reached"
	case errors.Is(err, vdcm.ErrNotSupported):
		return "this vDCM release has no /api/RestConfig"
	case errors.Is(err, context.DeadlineExceeded):
		return "the device did not answer in time"
	}
	s := err.Error()
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}
