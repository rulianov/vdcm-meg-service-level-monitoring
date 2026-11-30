package monitor

import (
	"context"
	"net"
	"strconv"
	"sync"

	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/registry"
)

// RegistrySource adapts the registry to collector.Registry.
type RegistrySource struct {
	Store registry.Store

	once    sync.Once
	changes chan struct{}
}

func (s *RegistrySource) init() { s.once.Do(func() { s.changes = make(chan struct{}, 1) }) }

// List returns every registered vDCM as a collector target.
func (s *RegistrySource) List(ctx context.Context) ([]collector.Target, error) {
	vs, err := s.Store.List(ctx, registry.Filter{})
	if err != nil {
		return nil, err
	}
	out := make([]collector.Target, 0, len(vs))
	for _, v := range vs {
		name := v.Name
		if name == "" {
			name = v.DeviceName
		}
		if name == "" {
			name = v.MgmtHost
		}
		out = append(out, collector.Target{
			ID: v.ID, Name: name, Enabled: v.Enabled,
			Address:        net.JoinHostPort(v.MgmtHost, strconv.Itoa(v.RESTPort)),
			Revision:       v.UpdatedAt.UnixNano(),
			MetricsSvcPort: v.MetricsSvcPort, MetricsHostPort: v.MetricsHostPort,
		})
	}
	return out, nil
}

// Changes fires when the registry changed.
func (s *RegistrySource) Changes() <-chan struct{} { s.init(); return s.changes }

// Notify signals a change. It never blocks: pending signals coalesce.
func (s *RegistrySource) Notify() {
	s.init()
	select {
	case s.changes <- struct{}{}:
	default:
	}
}
