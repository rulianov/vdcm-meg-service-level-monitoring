package thumb

import (
	"context"
	"errors"
	"sort"

	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/servicegroup"
)

// Grouper tells which services are one merged service (internal/servicegroup.Resolver).
type Grouper = servicegroup.Grouper

// positions lists the positions of the merged service: those of every member, each entity once (the shared input is
// on every member's path), by stage, inputs before outputs. The members that cannot be listed are left out unless
// none can.
func (h *Handlers) positions(ctx context.Context, id string) (Listing, error) {
	if h.Groups == nil {
		return h.Service.Positions(ctx, id)
	}
	members := h.Groups.Members(ctx, id)
	if len(members) < 2 {
		return h.Service.Positions(ctx, id)
	}
	var out Listing
	var firstErr error
	seen := map[string]bool{}
	got := false
	for _, m := range members {
		l, err := h.Service.Positions(ctx, m)
		if err != nil {
			if firstErr == nil && !errors.Is(err, path.ErrNoService) {
				firstErr = err
			}
			continue
		}
		if !got {
			out = Listing{Enabled: l.Enabled, RefreshSeconds: l.RefreshSeconds, PathVersion: l.PathVersion, Positions: []Position{}}
			got = true
		}
		if l.PathVersion > out.PathVersion {
			out.PathVersion = l.PathVersion
		}
		for _, p := range l.Positions {
			if !seen[p.ID] {
				seen[p.ID] = true
				out.Positions = append(out.Positions, p)
			}
		}
	}
	if !got {
		if firstErr != nil {
			return Listing{}, firstErr
		}
		return Listing{}, path.ErrNoService
	}
	out.ServiceID = h.Groups.Canonical(ctx, id)
	sort.SliceStable(out.Positions, func(i, j int) bool {
		a, b := out.Positions[i], out.Positions[j]
		if a.Stage != b.Stage {
			return a.Stage < b.Stage
		}
		return a.Side == SideInput && b.Side != SideInput
	})
	return out, nil
}

// imageOf serves the picture of a position of the merged service: the first member that has the position.
func (h *Handlers) imageOf(ctx context.Context, id, position string, fresh bool) (Frame, error) {
	members := []string{id}
	if h.Groups != nil {
		members = h.Groups.Members(ctx, id)
	}
	var lastErr error
	for _, m := range members {
		f, err := h.Service.Image(ctx, m, position, fresh)
		if err == nil {
			return f, nil
		}
		if !errors.Is(err, ErrNoPosition) && !errors.Is(err, path.ErrNoService) {
			return Frame{}, err
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = ErrNoPosition
	}
	return Frame{}, lastErr
}
