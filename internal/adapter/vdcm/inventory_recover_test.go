package vdcm

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// linearFixture is 192.0.2.103: 18 linear transcode services that its list serves fine. The tests make the list fail and serve
// each service from GET .../LinearTranscodeServices/{id}, the way the vendor's single-service read does.
const linearFixture = "192.0.2.103"

func linearItems(t *testing.T) map[string]json.RawMessage {
	t.Helper()
	out := map[string]json.RawMessage{}
	for _, raw := range rawList(t, linearFixture, "api_v2_LinearTranscodeServices", "LinearTranscodeServices") {
		out[jsonField(raw, "id")] = raw
	}
	if len(out) < 3 {
		t.Fatalf("fixture has %d linear services", len(out))
	}
	return out
}

func readWith(t *testing.T, setup func(r *replay, items map[string]json.RawMessage)) (Inventory, *replay) {
	t.Helper()
	r := newReplay(t, linearFixture)
	setup(r, linearItems(t))
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	inv, err := r.client(t).Inventory(ctx)
	if err != nil {
		t.Fatalf("Inventory: %v", err)
	}
	return inv, r
}

func marshal(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestLinearListFailsServicesReadOneByOne: the list answers 500, every service answers on its own. The inventory must be
// exactly the one read from the list: same entities, same edges, complete groups, no fault (so no discovery_partial alarm).
func TestLinearListFailsServicesReadOneByOne(t *testing.T) {
	base, _ := readInventory(t, linearFixture)
	inv, r := readWith(t, func(r *replay, items map[string]json.RawMessage) {
		r.setStatus("/api/v2/LinearTranscodeServices", 500)
		for id, raw := range items {
			r.setBody("/api/v2/LinearTranscodeServices/"+id, string(raw))
		}
	})
	// The fixture's guest account gets 403 on DecodeServices: that stays a failure of its own (a warning, no fault).
	if inv.Degraded() || len(inv.Faults) != 0 || marshal(t, inv.FailedFamilies) != marshal(t, base.FailedFamilies) ||
		len(inv.Failures) != len(base.Failures) {
		t.Fatalf("degraded=%v faults=%q failures=%v families=%v, baseline failures=%v families=%v",
			inv.Degraded(), inv.Faults, inv.Failures, inv.FailedFamilies, base.Failures, base.FailedFamilies)
	}
	if !inv.GroupsComplete {
		t.Error("groups are not complete although every service was read")
	}
	if got, want := marshal(t, inv.Entities), marshal(t, base.Entities); got != want {
		t.Error("entities differ from the inventory read from the list")
	}
	if got, want := marshal(t, inv.Edges), marshal(t, base.Edges); got != want {
		t.Error("edges differ from the inventory read from the list")
	}
	if got, want := marshal(t, inv.Groups), marshal(t, base.Groups); got != want {
		t.Error("groups differ from the inventory read from the list")
	}
	for _, e := range inv.ByKind(KindProcessingService) {
		if e.Attrs["detailUnavailable"] == true {
			t.Errorf("%s is marked detailUnavailable", e.Name)
		}
	}
	if len(inv.Warnings) != len(base.Warnings)+1 || !strings.Contains(inv.Warnings[0], "read one by one") {
		t.Errorf("warnings %q, want the baseline's plus one naming the one-by-one read", inv.Warnings)
	}
	singles := 0
	for _, p := range r.requested() {
		if strings.HasPrefix(p, "/api/v2/LinearTranscodeServices/") {
			singles++
		}
	}
	if singles != len(linearItems(t)) {
		t.Errorf("%d single reads, want %d (one per service)", singles, len(linearItems(t)))
	}
}

// TestLinearOneServiceFailsStaysDegraded: the one service the device cannot serialise is named in the fault; the others are
// read in full; the inventory stays degraded, so the alarm is still raised for a real loss.
func TestLinearOneServiceFailsStaysDegraded(t *testing.T) {
	var bad string
	inv, _ := readWith(t, func(r *replay, items map[string]json.RawMessage) {
		r.setStatus("/api/v2/LinearTranscodeServices", 500)
		for id, raw := range items {
			if bad == "" {
				bad = id
				r.setStatus("/api/v2/LinearTranscodeServices/"+id, 500)
				continue
			}
			r.setBody("/api/v2/LinearTranscodeServices/"+id, string(raw))
		}
	})
	if !inv.Degraded() || len(inv.Faults) != 1 {
		t.Fatalf("degraded=%v faults=%q", inv.Degraded(), inv.Faults)
	}
	f := inv.Faults[0]
	if !strings.Contains(f, "/api/v2/LinearTranscodeServices") || !strings.Contains(f, "HTTP 500") || !strings.Contains(f, bad) ||
		!strings.Contains(f, "17 of 18 answered") {
		t.Errorf("fault %q does not name the service that failed", f)
	}
	if inv.GroupsComplete {
		t.Error("groups complete although a service was not read")
	}
	full, rebuilt := 0, 0
	for _, e := range inv.ByKind(KindProcessingService) {
		if e.Attrs["family"] != famLinearTr {
			continue
		}
		if e.Attrs["detailUnavailable"] == true {
			rebuilt++
			if e.NativeID != bad {
				t.Errorf("%s was rebuilt although it was read", e.NativeID)
			}
		} else {
			full++
		}
	}
	if full != 17 || rebuilt != 1 {
		t.Errorf("%d read in full and %d rebuilt, want 17 and 1", full, rebuilt)
	}
}

// TestLinearNoServiceAnswersKeepsTheVerdict: nothing changes for a device whose single reads fail too (the lab capture of
// 192.0.2.101 has none): the same fault, plus the note of what was tried.
func TestLinearNoServiceAnswersKeepsTheVerdict(t *testing.T) {
	inv, _ := readWith(t, func(r *replay, items map[string]json.RawMessage) {
		r.setStatus("/api/v2/LinearTranscodeServices", 500)
		for id := range items {
			r.setStatus("/api/v2/LinearTranscodeServices/"+id, 500)
		}
	})
	if !inv.Degraded() || len(inv.Faults) != 1 || !strings.Contains(inv.Faults[0], "0 of 18 answered") {
		t.Fatalf("faults %q", inv.Faults)
	}
	if !inv.KindFailed(KindProcessingService) || !strings.Contains(strings.Join(inv.FailedFamilies, ","), famLinearTr) {
		t.Errorf("kinds %v families %v", inv.FailedKinds, inv.FailedFamilies)
	}
}

// TestLinearForbiddenListIsNotRetriedPerItem: a 403 or 404 on the list means the account or release has no such list; no
// single read is made.
func TestLinearForbiddenListIsNotRetriedPerItem(t *testing.T) {
	for _, status := range []int{403, 404, 410} {
		_, r := readWith(t, func(r *replay, items map[string]json.RawMessage) {
			r.setStatus("/api/v2/LinearTranscodeServices", status)
		})
		for _, p := range r.requested() {
			if strings.HasPrefix(p, "/api/v2/LinearTranscodeServices/") {
				t.Errorf("status %d: single read %s", status, p)
			}
		}
	}
}

// TestLinearNoCensusNoGuessing: when ProcessingServices/BulkAlternates is unavailable there is no list of ids to read.
func TestLinearNoCensusNoGuessing(t *testing.T) {
	inv, r := readWith(t, func(r *replay, items map[string]json.RawMessage) {
		r.setStatus("/api/v2/LinearTranscodeServices", 500)
		r.setStatus("/api/v2/ProcessingServices/BulkAlternates", 500)
	})
	for _, p := range r.requested() {
		if strings.HasPrefix(p, "/api/v2/LinearTranscodeServices/") {
			t.Errorf("single read %s without a census", p)
		}
	}
	if !inv.Degraded() {
		t.Error("not degraded")
	}
}

// TestDecodeSingleService covers the shapes of a single-service answer.
func TestDecodeSingleService(t *testing.T) {
	obj := `{"id":"a1","name":"X"}`
	for name, tc := range map[string]struct {
		body string
		ok   bool
	}{
		"object":            {obj, true},
		"object without id": {`{"name":"X"}`, true},
		"wrapped, one":      {`{"LinearTranscodeServices":[` + obj + `],"count":1}`, true},
		"wrapped, two":      {`{"LinearTranscodeServices":[` + obj + `,` + obj + `]}`, false},
		"wrapped, none":     {`{"LinearTranscodeServices":[],"count":0}`, false},
		"another service":   {`{"id":"b2","name":"Y"}`, false},
		"not json":          {`<html>`, false},
		"a bare array":      {`[` + obj + `]`, false},
	} {
		t.Run(name, func(t *testing.T) {
			it, err := decodeSingleService([]byte(tc.body), "a1")
			if (err == nil) != tc.ok {
				t.Fatalf("err=%v, want ok=%v", err, tc.ok)
			}
			if err == nil && it.v.ID.trimmed() != "a1" {
				t.Errorf("id %q", it.v.ID)
			}
		})
	}
}
