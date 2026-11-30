package metrics

import (
	"context"
	"slices"
	"strings"
	"testing"

	"vdcm-monitor/internal/tsdb"
)

// A status flag row is told from the others by what the server names: the flag (type), the side (direction) and
// the stream and service it is about (TS, service_id). Without TS and service_id the rows of two services of one
// block, or of an input and an output service that carry the same name, cannot be told apart.
func TestStatusFlagSeriesNameTheirStreamAndService(t *testing.T) {
	if got, want := metric(t, "status.ts").Labels, []string{"type", "direction", "TS"}; !slices.Equal(got, want) {
		t.Errorf("status.ts labels %v, want %v", got, want)
	}
	if got, want := metric(t, "status.svc").Labels, []string{"type", "direction", "TS", "service_id"}; !slices.Equal(got, want) {
		t.Errorf("status.svc labels %v, want %v", got, want)
	}
	inv := &fakeInv{ents: testEnts(), svcID: svc1}
	st := &fakeStore{rng: func(q string) ([]tsdb.Series, error) {
		switch {
		case strings.Contains(q, "vdcm_service_status_gauge"):
			return []tsdb.Series{
				ser(map[string]string{"TS": "235.1.1.1:50000", "service_id": "1", "type": "Output_Svc_Loss", "direction": "out", "SvcName": "Channel 1", "host_id": "gw-1"}, 0, 1),
				ser(map[string]string{"TS": "235.1.1.1:50000", "service_id": "1", "type": "Output_Svc_Scrambled", "direction": "out"}, 0, 0),
			}, nil
		case strings.Contains(q, "vdcm_ts_status_gauge"):
			return []tsdb.Series{ser(map[string]string{"TS": ":25005", "type": "Input_TSStatus", "direction": "in", "channel_id": "content_name"}, 0, 3)}, nil
		}
		return nil, nil
	}}
	resp, err := newSvc(st, inv).Query(context.Background(), Request{Subject: Subject{ServiceID: svc1}, Metrics: []string{"status.ts", "status.svc"}})
	if err != nil || resp.Partial {
		t.Fatalf("%+v %v", resp, err)
	}
	if len(resp.Series) != 3 {
		t.Fatalf("%d series: %+v", len(resp.Series), resp.Series)
	}
	got := map[string]string{}
	for _, s := range resp.Series {
		if s.Labels["SvcName"] != "" || s.Labels["host_id"] != "" || s.Labels["channel_id"] != "" {
			t.Errorf("labels the catalogue does not name leaked: %v", s.Labels)
		}
		got[s.Labels["type"]] = s.Labels["direction"] + "|" + s.Labels["TS"] + "|" + s.Labels["service_id"]
	}
	want := map[string]string{"Output_Svc_Loss": "out|235.1.1.1:50000|1", "Output_Svc_Scrambled": "out|235.1.1.1:50000|1", "Input_TSStatus": "in|:25005|"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}
}

// The two flag cards say what they show in one line and do not share a title with their section.
func TestStatusFlagPanelsExplainThemselves(t *testing.T) {
	ps := DefaultPanels()
	for _, id := range []string{"status-ts-flags", "status-svc-flags"} {
		var found bool
		for _, p := range ps.Panels {
			if p.ID != id {
				continue
			}
			found = true
			if p.Description == "" || strings.Contains(p.Description, "\n") || len(p.Description) > 220 {
				t.Errorf("%s: description should be one short line, got %q", id, p.Description)
			}
			if sec, ok := ps.Section(p.Section); !ok || strings.EqualFold(sec.Title, p.Title) {
				t.Errorf("%s: the card %q repeats its section's title %q", id, p.Title, sec.Title)
			}
		}
		if !found {
			t.Errorf("panel %s is gone", id)
		}
	}
}
