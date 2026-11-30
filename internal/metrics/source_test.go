package metrics

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"vdcm-monitor/internal/tsdb"
)

// A service that passes through two vDCMs: every series of the response says
// which vDCM and which block it comes from, so a chart can label its sources.
func TestSeriesCarryTheirSource(t *testing.T) {
	ents := []Entity{
		{ID: entSrc1, VDCMID: vdcmA, VDCMName: "gw-1", Kind: "source", Label: "UDP 233.1.1.1:5000", MetricTS: "233.1.1.1:5000"},
		{ID: entOut, VDCMID: vdcmB, VDCMName: "enc-2", Kind: "output_ts", Label: "UDP out", MetricTS: "235.1.1.1:50000"},
	}
	inv := &fakeInv{ents: ents, svcID: svc1}
	st := &fakeStore{rng: func(q string) ([]tsdb.Series, error) {
		switch {
		case strings.Contains(q, `vdcm_id="`+vdcmA+`"`):
			return []tsdb.Series{ser(map[string]string{"TS": "233.1.1.1:5000"}, 1e7)}, nil
		case strings.Contains(q, `vdcm_id="`+vdcmB+`"`):
			return []tsdb.Series{ser(map[string]string{"TS": "235.1.1.1:50000"}, 2e7)}, nil
		}
		return nil, nil
	}, instant: func(string) ([]tsdb.Sample, error) { return nil, nil }}
	s := newSvc(st, inv)

	resp, err := s.Query(context.Background(), Request{Subject: Subject{ServiceID: svc1}, Metrics: []string{"input.ts_bitrate", "output.ts_bitrate"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(resp)
	if err != nil {
		t.Fatal(err)
	}
	var wire struct {
		Series []struct {
			Metric string `json:"metric"`
			Entity struct {
				EntityID string `json:"entityId"`
				VDCMID   string `json:"vdcmId"`
				VDCMName string `json:"vdcmName"`
				Kind     string `json:"kind"`
				Label    string `json:"label"`
			} `json:"entity"`
		} `json:"series"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		t.Fatal(err)
	}
	got := map[string][4]string{}
	for _, se := range wire.Series {
		got[se.Metric] = [4]string{se.Entity.VDCMID, se.Entity.VDCMName, se.Entity.Kind, se.Entity.Label}
	}
	if got["input.ts_bitrate"] != [4]string{vdcmA, "gw-1", "source", "UDP 233.1.1.1:5000"} {
		t.Fatalf("input series: %v\n%s", got, raw)
	}
	if got["output.ts_bitrate"] != [4]string{vdcmB, "enc-2", "output_ts", "UDP out"} {
		t.Fatalf("output series: %v\n%s", got, raw)
	}

	// The catalogue names the vDCM of every hop too.
	cat, err := s.ServiceCatalogue(context.Background(), svc1)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	for _, h := range cat.Hops {
		names[h.Entity.ID] = h.Entity.VDCMID + "/" + h.Entity.VDCMName
	}
	if names[entSrc1] != vdcmA+"/gw-1" || names[entOut] != vdcmB+"/enc-2" {
		t.Fatalf("hops: %v", names)
	}
}

// vDCM metrics have no block: the series says which vDCM it is about.
func TestVDCMSeriesCarryTheVDCM(t *testing.T) {
	inv := &fakeInv{ents: testEnts(), svcID: svc1}
	st := &fakeStore{rng: func(string) ([]tsdb.Series, error) { return []tsdb.Series{ser(map[string]string{}, 0.5)}, nil }}
	resp, err := newSvc(st, inv).Query(context.Background(), Request{Subject: Subject{VDCMID: vdcmA}, Metrics: []string{"host.cpu"}})
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(resp.Series)
	if !strings.Contains(string(raw), `"vdcm":{"vdcmId":"`+vdcmA+`","vdcmName":"gw-1"}`) || strings.Contains(string(raw), `"entity"`) {
		t.Fatalf("%s", raw)
	}
}
