package thumb

import (
	"context"
	"errors"
	"testing"

	"vdcm-monitor/internal/path"
)

type fakeSource struct {
	by map[string]Listing
}

func (f fakeSource) Positions(_ context.Context, id string) (Listing, error) {
	l, ok := f.by[id]
	if !ok {
		return Listing{}, path.ErrNoService
	}
	return l, nil
}

func (f fakeSource) Image(_ context.Context, id, pos string, _ bool) (Frame, error) {
	l, ok := f.by[id]
	if !ok {
		return Frame{}, path.ErrNoService
	}
	for _, p := range l.Positions {
		if p.ID == pos {
			return Frame{ContentType: "image/jpeg", Data: []byte(id)}, nil
		}
	}
	return Frame{}, ErrNoPosition
}

type fakeGroups map[string][]string

func (g fakeGroups) Members(_ context.Context, id string) []string {
	if m, ok := g[id]; ok {
		return m
	}
	return []string{id}
}
func (g fakeGroups) Canonical(ctx context.Context, id string) string { return g.Members(ctx, id)[0] }

func TestMergedServiceListsEachPositionOnceAndServesAnyMembersPicture(t *testing.T) {
	src := fakeSource{by: map[string]Listing{
		"a": {ServiceID: "a", Enabled: true, RefreshSeconds: 5, PathVersion: 2, Positions: []Position{
			{ID: "in", Stage: 1, Side: SideInput}, {ID: "outA", Stage: 1, Side: SideOutput}}},
		"b": {ServiceID: "b", Enabled: true, RefreshSeconds: 5, PathVersion: 3, Positions: []Position{
			{ID: "in", Stage: 1, Side: SideInput}, {ID: "outB", Stage: 1, Side: SideOutput}}},
	}}
	h := &Handlers{Service: src, Groups: fakeGroups{"a": {"a", "b"}, "b": {"a", "b"}}}
	for _, ask := range []string{"a", "b"} {
		l, err := h.positions(context.Background(), ask)
		if err != nil {
			t.Fatal(err)
		}
		if l.ServiceID != "a" || l.PathVersion != 3 || len(l.Positions) != 3 {
			t.Fatalf("asked %s: %+v", ask, l)
		}
		if l.Positions[0].ID != "in" || l.Positions[0].Side != SideInput {
			t.Errorf("inputs come before outputs of a stage: %+v", l.Positions)
		}
	}
	// A position of the other member is served whichever id the page used.
	f, err := h.imageOf(context.Background(), "a", "outB", false)
	if err != nil || string(f.Data) != "b" {
		t.Fatalf("%v %q", err, f.Data)
	}
	if _, err := h.imageOf(context.Background(), "a", "nope", false); !errors.Is(err, ErrNoPosition) {
		t.Fatalf("%v", err)
	}
	// Without groups the handler behaves as before.
	plain := &Handlers{Service: src}
	if l, _ := plain.positions(context.Background(), "a"); len(l.Positions) != 2 {
		t.Fatalf("%+v", l)
	}
}
