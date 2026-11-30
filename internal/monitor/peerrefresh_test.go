package monitor

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

type trig struct {
	id    string
	delay time.Duration
}

func TestPeerRefresherDiscoversThePartnerTwice(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 11, 9, 5, 0, 0, 0, time.UTC))
	var got []trig
	p := &PeerRefresher{
		Peers: func(_ context.Context, id string) ([]string, error) {
			return map[string][]string{"mux1": {"mux2"}}[id], nil
		},
		Trigger: func(id string, d time.Duration) { got = append(got, trig{id, d}) },
		Clock:   clk,
	}
	p.Changed(context.Background(), "mux1")
	want := []trig{{"mux2", PeerRefreshDelay}, {"mux2", PeerRefreshAgain}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("triggers = %v, want %v", got, want)
	}

	// The partner reports a change in turn. mux1 was never nudged, so it gets one burst; after that the
	// cooldown stops the ping-pong in both directions.
	got = nil
	p.Peers = func(_ context.Context, id string) ([]string, error) {
		return map[string][]string{"mux2": {"mux1"}}[id], nil
	}
	p.Changed(context.Background(), "mux2")
	if len(got) != 2 {
		t.Fatalf("first answer of the partner: %v", got)
	}
	got = nil
	p.Changed(context.Background(), "mux2")
	p.Peers = func(_ context.Context, id string) ([]string, error) {
		return map[string][]string{"mux1": {"mux2"}}[id], nil
	}
	p.Changed(context.Background(), "mux1")
	if len(got) != 0 {
		t.Errorf("within the cooldown nothing is triggered again, got %v", got)
	}

	clk.Advance(PeerRefreshCooldown + time.Second)
	p.Changed(context.Background(), "mux1")
	if len(got) != 2 {
		t.Errorf("after the cooldown the partner is discovered again, got %v", got)
	}
}

func TestPeerRefresherLeavesDevicesWithoutPartnersAlone(t *testing.T) {
	var got []trig
	p := &PeerRefresher{
		Peers:   func(context.Context, string) ([]string, error) { return nil, nil },
		Trigger: func(id string, d time.Duration) { got = append(got, trig{id, d}) },
		Clock:   clock.NewFake(time.Now()),
	}
	p.Changed(context.Background(), "solo")
	if len(got) != 0 {
		t.Errorf("triggers = %v", got)
	}
	p.Peers = func(context.Context, string) ([]string, error) { return nil, errors.New("db down") }
	p.Changed(context.Background(), "solo") // logged, never fatal
	var none PeerRefresher
	none.Changed(context.Background(), "x") // not configured: a no-op
}

func TestPeerRefresherSeveralPartners(t *testing.T) {
	var ids []string
	p := &PeerRefresher{
		Peers:   func(context.Context, string) ([]string, error) { return []string{"b", "c"}, nil },
		Trigger: func(id string, _ time.Duration) { ids = append(ids, id) },
		Clock:   clock.NewFake(time.Now()),
	}
	p.Changed(context.Background(), "a")
	sort.Strings(ids)
	if !reflect.DeepEqual(ids, []string{"b", "b", "c", "c"}) {
		t.Errorf("ids = %v", ids)
	}
}
