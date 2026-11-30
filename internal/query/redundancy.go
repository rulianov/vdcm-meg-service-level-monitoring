package query

import (
	"context"
	"errors"
	"log/slog"

	"vdcm-monitor/internal/path"
)

// ProtectionSource gives the protection view of services (path.Store.Protections). Handlers.Paths may be nil: no row
// then carries a `redundancy` field.
type ProtectionSource interface {
	Protections(ctx context.Context, ids []string) (map[string]*path.ProtectionView, error)
}

// withProtection fills Redundancy of the member summaries: the protection view of each service, from its live path (no
// call to a device). A failure leaves the rows without it, the list is right without it.
func (h *Handlers) withProtection(ctx context.Context, items []serviceSummary) {
	if h.Paths == nil || len(items) == 0 {
		return
	}
	ids := make([]string, 0, len(items))
	for _, s := range items {
		ids = append(ids, s.ID)
	}
	views, err := h.Paths.Protections(ctx, ids)
	if err != nil {
		level := slog.LevelWarn
		if errors.Is(ctx.Err(), context.Canceled) {
			level = slog.LevelDebug // the browser left the page: not a failure
		}
		slog.Log(ctx, level, "reading the protection of the services", "error", err.Error())
		return
	}
	for i := range items {
		items[i].Redundancy = views[items[i].ID]
	}
}
