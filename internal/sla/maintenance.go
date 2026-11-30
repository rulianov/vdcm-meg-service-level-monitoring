package sla

import (
	"context"
	"fmt"

	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/servicegroup"
)

// MaintenanceSource gives, per subject, the time spans in which planned work
// covered it.
type MaintenanceSource interface {
	// Spans returns the spans that overlap w, keyed by subject ID. A subject
	// without any is simply absent.
	Spans(ctx context.Context, kind string, subs []Subject, w Span) (map[string][]Span, error)
}

// PGMaintenance reads the windows of internal/maintenance (the notifications
// task owns them, including recurrence) and decides which subjects each covers
// with the same scope rules the notifier uses.
type PGMaintenance struct{ Store *maintenance.Store }

// Spans implements MaintenanceSource.
func (m PGMaintenance) Spans(ctx context.Context, kind string, subs []Subject, w Span) (map[string][]Span, error) {
	wins, err := m.Store.List(ctx)
	if err != nil {
		return nil, err
	}
	// A listed service covers the whole merged service it belongs to, as it does for the notifier.
	groups, err := servicegroup.Load(ctx, m.Store.Pool)
	if err != nil {
		return nil, fmt.Errorf("merged services: %w", err)
	}
	out := map[string][]Span{}
	for _, win := range wins {
		if win.Scope.Empty() {
			continue
		}
		win.Scope = win.Scope.Expanded(groups)
		occ := win.Occurrences(w.From, w.To)
		if len(occ) == 0 {
			continue
		}
		for _, sub := range subs {
			if !Covers(win.Scope, kind, sub) {
				continue
			}
			for _, o := range occ {
				out[sub.ID] = append(out[sub.ID], Span{o.Start, o.End})
			}
		}
	}
	for id, spans := range out {
		out[id] = Normalize(spans)
	}
	return out, nil
}

// Covers applies the scope rules of internal/maintenance: a service is
// covered when it is listed, carries a listed tag, or runs only on covered
// vDCMs; a vDCM when it or its HA group is listed.
func Covers(sc maintenance.Scope, kind string, sub Subject) bool {
	if kind == KindVDCM {
		return len(sub.VDCMs) == 1 && sc.CoversVDCM(sub.VDCMs[0].ID, sub.VDCMs[0].HAGroupID)
	}
	if sc.CoversService(sub.ID, sub.Tags) {
		return true
	}
	if len(sub.VDCMs) == 0 {
		return false
	}
	for _, v := range sub.VDCMs {
		if !sc.CoversVDCM(v.ID, v.HAGroupID) {
			return false
		}
	}
	return true
}
