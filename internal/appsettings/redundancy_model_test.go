package appsettings

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/auth"
)

func TestRedundancyModelValidateAndDefault(t *testing.T) {
	d := DefaultRedundancyModel()
	if d.Model != ModelGroups || d.FastLoopSeconds != 30 || d.Validate() != nil {
		t.Fatalf("the default is groups, 30 s: %+v", d)
	}
	for _, ok := range []RedundancyModel{
		{Model: ModelLegacy}, {Model: ModelShadow, FastLoopSeconds: 10}, {Model: ModelGroups, FastLoopSeconds: 300}, {Model: ModelGroups, FastLoopSeconds: 0},
	} {
		if err := ok.Validate(); err != nil {
			t.Fatalf("%+v: %v", ok, err)
		}
	}
	for _, bad := range []RedundancyModel{
		{}, {Model: "Legacy"}, {Model: "both"}, {Model: ModelLegacy, FastLoopSeconds: 9}, {Model: ModelLegacy, FastLoopSeconds: 301}, {Model: ModelLegacy, FastLoopSeconds: -1},
	} {
		if bad.Validate() == nil {
			t.Fatalf("%+v must not validate", bad)
		}
	}
}

func TestRedundancyModelFastEvery(t *testing.T) {
	for in, want := range map[int]time.Duration{0: 30 * time.Second, 10: 10 * time.Second, 45: 45 * time.Second, 300: 300 * time.Second} {
		if got := (RedundancyModel{FastLoopSeconds: in}).FastEvery(); got != want {
			t.Fatalf("%d: got %v want %v", in, got, want)
		}
	}
}

func TestNilRedundancyModelCacheIsTheDefault(t *testing.T) {
	var c *RedundancyModelCache
	if got := c.Model(context.Background()); got != ModelGroups {
		t.Fatalf("got %q", got)
	}
	if got := c.Get(context.Background()); got != DefaultRedundancyModel() {
		t.Fatalf("got %+v", got)
	}
	c.Invalidate() // must not panic
	if got := (&RedundancyModelCache{}).Model(context.Background()); got != ModelGroups {
		t.Fatalf("a cache without a store answers with the default, got %q", got)
	}
}

func TestRedundancyModelRoutesNeedTheRightRolesAndRejectBadInput(t *testing.T) {
	g := guard{min: map[string]auth.Role{}}
	mux := http.NewServeMux()
	(&Handlers{Auth: g, Store: &Store{}}).Register(mux)
	for _, body := range []string{`{"model":"sometimes"}`, `{"model":"groups","fastLoopSeconds":5}`, `{}`} {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/settings/redundancy-model", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("%s: a setting that does not validate is 422, got %d: %s", body, rec.Code, rec.Body)
		}
	}
	if g.min[http.MethodPut] != auth.RoleAdmin {
		t.Fatalf("changing the model is for administrators, got %v", g.min[http.MethodPut])
	}
}

func TestRedundancyModelGetNeedsAnEngineer(t *testing.T) {
	g := guard{min: map[string]auth.Role{}}
	mux := http.NewServeMux()
	(&Handlers{Auth: g, Store: &Store{}}).Register(mux)
	defer func() { _ = recover() }() // the handler reads the store; only the role passed to Require matters here
	req := httptest.NewRequest(http.MethodGet, "/api/v1/settings/redundancy-model", nil)
	mux.ServeHTTP(httptest.NewRecorder(), req)
	if g.min[http.MethodGet] != auth.RoleEngineer {
		t.Fatalf("reading the model is for engineers, got %v", g.min[http.MethodGet])
	}
}

// The kill switch of the pair name join reads "off": a stored value without the key (every value stored before the
// switch existed) leaves the join on, and so does the default.
func TestPairNameJoinKillSwitchDefaultsToOn(t *testing.T) {
	if DefaultRedundancyModel().PairNameJoinOff {
		t.Fatal("the default must leave the pair name join on")
	}
	v := DefaultRedundancyModel()
	if err := json.Unmarshal([]byte(`{"model":"groups","fastLoopSeconds":30}`), &v); err != nil || v.PairNameJoinOff {
		t.Fatalf("a stored value without the key: %+v %v", v, err)
	}
	if err := json.Unmarshal([]byte(`{"model":"groups","pairNameJoinOff":true}`), &v); err != nil || !v.PairNameJoinOff || v.Validate() != nil {
		t.Fatalf("switched off: %+v %v", v, err)
	}
}

func TestFixedRedundancyModelAnswersItsValue(t *testing.T) {
	c := FixedRedundancyModel(RedundancyModel{Model: ModelLegacy, FastLoopSeconds: 20})
	if got := c.Get(context.Background()); got.Model != ModelLegacy || got.FastLoopSeconds != 20 {
		t.Fatalf("got %+v", got)
	}
	c.Invalidate()
	if c.Model(context.Background()) != ModelLegacy {
		t.Fatal("Invalidate must not drop a fixed value")
	}
}
