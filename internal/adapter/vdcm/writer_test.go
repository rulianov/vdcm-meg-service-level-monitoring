package vdcm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// writableFake is a vDCM with writable alarm settings and thumbnail switch.
type writableFake struct {
	*fakeVDCM
	mu       sync.Mutex
	families map[string][]map[string]any // by path
	thumb    bool
	restCfg  map[string]any // GET/PATCH /api/RestConfig; nil answers 404
	// restLag is how many reads still show the old RestConfig after a PATCH (the device answers 202).
	restLag     int
	restPending map[string]any
	patches     []string // "PATCH path body"
	// behaviours
	ignoreWrites bool
	patchStatus  int
	rejectFirst  bool // answer the first PATCH with 401
}

func newWritableFake(t *testing.T) *writableFake {
	t.Helper()
	w := &writableFake{fakeVDCM: newFake(t), families: map[string][]map[string]any{}}
	alarm := func(id int, name string, enable, nb bool) map[string]any {
		return map[string]any{"alarmID": id, "alarmName": name, "enable": enable, "enableNorthbound": nb, "severity": "Major",
			"debouncingBegin": 0, "debouncingEnd": 0}
	}
	w.families[pathAlarmSettingsXgress] = []map[string]any{
		alarm(2, "Sync Byte Error", true, true), alarm(9, "PID Error", false, false),
		alarm(34, "PAT Error", true, false), alarm(55, "TS Loss", true, false),
	}
	w.families[pathAlarmSettingsNode] = []map[string]any{alarm(17, "No ECMG Connection Available", true, true)}
	w.families[pathAlarmSettingsVMFP] = []map[string]any{alarm(4, "Link Loss", true, true)}
	w.restCfg = map[string]any{"ComponentHandling": "Manual", "ApiMetricsMode": "Disabled", "IGMP_Mode": "Managed", "GetCallsLogging": "OnlyLogLongOperations"}
	w.fakeVDCM.handler = w.serve
	return w
}

func (w *writableFake) authorized(r *http.Request) bool {
	w.fakeVDCM.mu.Lock()
	defer w.fakeVDCM.mu.Unlock()
	return r.Header.Get("Authorization") == w.fakeVDCM.token
}

func (w *writableFake) serve(rw http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/api/authenticate" || r.URL.Path == "/State" {
		return false
	}
	if !w.authorized(r) {
		rw.WriteHeader(http.StatusUnauthorized)
		return true
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	switch r.Method {
	case http.MethodGet:
		if fam, ok := w.families[r.URL.Path]; ok {
			_ = json.NewEncoder(rw).Encode(map[string]any{"alarms": fam, "alarmSettings": map[string]any{"generateAlarms": "GroomedOnly"}})
			return true
		}
		if r.URL.Path == pathThumbnailCfg {
			_ = json.NewEncoder(rw).Encode(map[string]any{"thumbnail": map[string]any{"enable": w.thumb, "gopSize": 3, "pictureSize": 200}})
			return true
		}
		if r.URL.Path == pathRestConfig && w.restCfg != nil {
			if w.restPending != nil {
				if w.restLag > 0 {
					w.restLag--
				} else {
					for k, v := range w.restPending {
						w.restCfg[k] = v
					}
					w.restPending = nil
				}
			}
			_ = json.NewEncoder(rw).Encode(w.restCfg)
			return true
		}
	case http.MethodPatch:
		b, _ := io.ReadAll(r.Body)
		w.patches = append(w.patches, "PATCH "+r.URL.RequestURI()+" "+string(b))
		if w.rejectFirst {
			w.rejectFirst = false
			rw.WriteHeader(http.StatusUnauthorized)
			return true
		}
		if w.patchStatus != 0 {
			rw.WriteHeader(w.patchStatus)
			return true
		}
		if w.ignoreWrites {
			return false
		}
		if r.URL.Path == pathRestConfig {
			var patch map[string]any
			_ = json.Unmarshal(b, &patch)
			w.restPending = patch
			rw.WriteHeader(http.StatusAccepted)
			return true
		}
		var body struct {
			Alarms    []map[string]any `json:"alarms"`
			Thumbnail *struct {
				Enable bool `json:"enable"`
			} `json:"thumbnail"`
		}
		_ = json.Unmarshal(b, &body)
		if body.Thumbnail != nil && r.URL.Path == pathThumbnailCfg {
			w.thumb = body.Thumbnail.Enable
		}
		for _, patch := range body.Alarms {
			for _, a := range w.families[r.URL.Path] {
				if int(patch["alarmID"].(float64)) == int(a["alarmID"].(int)) {
					for _, k := range []string{"enable", "enableNorthbound"} {
						if v, ok := patch[k]; ok {
							a[k] = v
						}
					}
				}
			}
		}
		_, _ = rw.Write([]byte(`{}`))
		return true
	}
	rw.WriteHeader(http.StatusNotFound)
	return true
}

func (w *writableFake) writer(t *testing.T) *Writer {
	t.Helper()
	cfg := w.fakeVDCM.cfg(t)
	cfg.Login, cfg.Password = "admin", "priv-secret"
	wr, err := NewWriter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(wr.Close)
	return wr
}

func boolp(b bool) *bool { return &b }

func (w *writableFake) patchCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.patches)
}

func (w *writableFake) alarm(path string, id int) map[string]any {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, a := range w.families[path] {
		if a["alarmID"].(int) == id {
			return map[string]any{"enable": a["enable"], "nb": a["enableNorthbound"]}
		}
	}
	return nil
}

func TestPatchAlarmSettingsSwitchesNorthboundOnAndVerifies(t *testing.T) {
	f := newWritableFake(t)
	w := f.writer(t)
	res, err := w.PatchAlarmSettings(context.Background(), ScopeXgress, []AlarmSettingChange{
		{ID: 34, Northbound: boolp(true)},
		{ID: 2, Enabled: boolp(true), Northbound: boolp(true)}, // already so: not sent
		{ID: 9999, Enabled: boolp(true)},                       // not on the device
	})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Verified || len(res.Changed) != 1 || !reflect.DeepEqual(res.Unchanged, []int{2}) || !reflect.DeepEqual(res.NotFound, []int{9999}) {
		t.Fatalf("%+v", res)
	}
	ch := res.Changed[0]
	if ch.ID != 34 || ch.Name != "PAT Error" || ch.Before.Northbound || !ch.After.Northbound || !ch.After.Enabled {
		t.Fatalf("before/after: %+v", ch)
	}
	if got := f.alarm(pathAlarmSettingsXgress, 34); got["nb"] != true {
		t.Fatalf("device state: %v", got)
	}
	// Only the changed entry was sent, with only the changed field.
	if len(f.patches) != 1 || f.patches[0] != `PATCH /api/v2/AlarmSettings/Xgress {"alarms":[{"alarmID":34,"enableNorthbound":true}]}` {
		t.Fatalf("wire: %q", f.patches)
	}
}

func TestPatchAlarmSettingsNothingToDoSendsNothing(t *testing.T) {
	f := newWritableFake(t)
	w := f.writer(t)
	res, err := w.PatchAlarmSettings(context.Background(), ScopeXgress, []AlarmSettingChange{{ID: 2, Northbound: boolp(true)}})
	if err != nil || !res.Verified || len(res.Changed) != 0 || f.patchCount() != 0 {
		t.Fatalf("%+v %v patches=%d", res, err, f.patchCount())
	}
}

func TestPatchAlarmSettingsDetectsAWriteTheDeviceDidNotKeep(t *testing.T) {
	f := newWritableFake(t)
	f.ignoreWrites = true
	w := f.writer(t)
	res, err := w.PatchAlarmSettings(context.Background(), ScopeXgress, []AlarmSettingChange{{ID: 55, Northbound: boolp(true)}})
	if !errors.Is(err, ErrVerifyFailed) || res.Verified {
		t.Fatalf("err %v verified %v", err, res.Verified)
	}
	if len(res.Changed) != 1 || res.Changed[0].After.Northbound {
		t.Fatalf("the result must show what the device holds: %+v", res.Changed)
	}
}

func TestPatchAlarmSettingsFailuresAreTypedAndNotRetried(t *testing.T) {
	for status, want := range map[int]error{403: ErrForbidden, 404: ErrNotSupported, 500: ErrEndpointFailed, 503: ErrBusy} {
		f := newWritableFake(t)
		f.patchStatus = status
		w := f.writer(t)
		_, err := w.PatchAlarmSettings(context.Background(), ScopeXgress, []AlarmSettingChange{{ID: 34, Northbound: boolp(true)}})
		if !errors.Is(err, want) {
			t.Errorf("HTTP %d: err = %v, want %v", status, err, want)
		}
		if n := f.patchCount(); n != 1 {
			t.Errorf("HTTP %d: PATCH sent %d times; a write must not be repeated blindly", status, n)
		}
	}
}

func TestPatchLogsInAgainOnceAfter401(t *testing.T) {
	f := newWritableFake(t)
	f.rejectFirst = true
	w := f.writer(t)
	res, err := w.PatchAlarmSettings(context.Background(), ScopeXgress, []AlarmSettingChange{{ID: 34, Northbound: boolp(true)}})
	if err != nil || !res.Verified {
		t.Fatalf("%+v %v", res, err)
	}
	if f.patchCount() != 2 || w.c.LoginCount() != 2 {
		t.Fatalf("patches %d logins %d", f.patchCount(), w.c.LoginCount())
	}
}

func TestPatchAlarmSettingsRejectsBadRequestsBeforeTheWire(t *testing.T) {
	f := newWritableFake(t)
	w := f.writer(t)
	for name, tc := range map[string]struct {
		scope   AlarmScope
		changes []AlarmSettingChange
	}{
		"unknown scope": {"other", []AlarmSettingChange{{ID: 1, Enabled: boolp(true)}}},
		"empty":         {ScopeXgress, nil},
		"no field":      {ScopeXgress, []AlarmSettingChange{{ID: 1}}},
		"duplicate":     {ScopeXgress, []AlarmSettingChange{{ID: 1, Enabled: boolp(true)}, {ID: 1, Northbound: boolp(true)}}},
	} {
		if _, err := w.PatchAlarmSettings(context.Background(), tc.scope, tc.changes); !errors.Is(err, ErrInvalidChange) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if len(f.fakeVDCM.requests) != 0 {
		t.Fatalf("requests reached the device: %v", f.fakeVDCM.requests)
	}
}

func TestSetThumbnailEnabled(t *testing.T) {
	f := newWritableFake(t)
	w := f.writer(t)
	res, err := w.SetThumbnailEnabled(context.Background(), true)
	if err != nil || !res.Verified || res.Thumbnail == nil || res.Thumbnail.Before.Enabled || !res.Thumbnail.After.Enabled || !res.Thumbnail.Changed {
		t.Fatalf("%+v %v", res, err)
	}
	if len(f.patches) != 1 || f.patches[0] != `PATCH /api/v2/AppSettings/Node/Configuration/Thumbnail {"thumbnail":{"enable":true}}` {
		t.Fatalf("wire: %q", f.patches)
	}
	if res, err := w.SetThumbnailEnabled(context.Background(), true); err != nil || res.Thumbnail.Changed || f.patchCount() != 1 {
		t.Fatalf("already enabled must not write: %+v %v", res, err)
	}
	f.ignoreWrites = true
	if _, err := w.SetThumbnailEnabled(context.Background(), false); !errors.Is(err, ErrVerifyFailed) {
		t.Fatalf("err = %v", err)
	}
}

func TestEnableRestMetricsWritesOnlyTheOneFieldAndVerifies(t *testing.T) {
	f := newWritableFake(t)
	f.restLag = 2 // the device answers 202: the first reads still show the old value
	w := f.writer(t)
	w.VerifyDelay = time.Millisecond
	res, err := w.EnableRestMetrics(context.Background(), ApiMetricsDataPreloadAndParse)
	if err != nil || !res.Verified || res.RestMetrics == nil || !res.RestMetrics.Changed ||
		res.RestMetrics.Before != "Disabled" || res.RestMetrics.After != "DataPreloadAndParse" {
		t.Fatalf("%+v %v", res, err)
	}
	if len(f.patches) != 1 || f.patches[0] != `PATCH /api/RestConfig {"ApiMetricsMode":"DataPreloadAndParse"}` {
		t.Fatalf("wire: %q", f.patches)
	}
	for k, want := range map[string]any{"ComponentHandling": "Manual", "IGMP_Mode": "Managed", "GetCallsLogging": "OnlyLogLongOperations"} {
		if f.restCfg[k] != want {
			t.Errorf("%s changed to %v", k, f.restCfg[k])
		}
	}
}

func TestEnableRestMetricsNeverWritesWhenAlreadyExposed(t *testing.T) {
	for _, mode := range []string{"SingleRequest", "DataPreload", "DataPreloadAndParse"} {
		f := newWritableFake(t)
		f.restCfg["ApiMetricsMode"] = mode
		w := f.writer(t)
		res, err := w.EnableRestMetrics(context.Background(), ApiMetricsDataPreloadAndParse)
		if err != nil || !res.Verified || res.RestMetrics.Changed || res.RestMetrics.After != mode || f.patchCount() != 0 {
			t.Fatalf("%s: %+v %v patches=%v", mode, res, err, f.patches)
		}
	}
}

func TestEnableRestMetricsRefusals(t *testing.T) {
	ctx := context.Background()
	f := newWritableFake(t)
	w := f.writer(t)
	w.VerifyDelay = time.Millisecond
	w.VerifyAttempts = 2
	// Never an invalid mode, never "Disabled": nothing reaches the wire.
	before := len(f.fakeVDCM.requests)
	for _, mode := range []string{"", "Disabled", "disabled", "Enabled", "DataPreload ", "SingleRequest\n"} {
		if _, err := w.EnableRestMetrics(ctx, mode); !errors.Is(err, ErrInvalidChange) {
			t.Errorf("mode %q: err = %v", mode, err)
		}
	}
	if len(f.fakeVDCM.requests) != before {
		t.Fatalf("an invalid mode reached the device: %v", f.fakeVDCM.requests[before:])
	}
	// A release without the field: not supported, nothing written.
	delete(f.restCfg, "ApiMetricsMode")
	if _, err := w.EnableRestMetrics(ctx, ApiMetricsSingleRequest); !errors.Is(err, ErrNotSupported) || f.patchCount() != 0 {
		t.Fatalf("err = %v patches=%v", err, f.patches)
	}
	// A device that accepts the PATCH but keeps the old value.
	f.restCfg["ApiMetricsMode"] = "Disabled"
	f.ignoreWrites = true
	f.patchStatus = http.StatusAccepted
	res, err := w.EnableRestMetrics(ctx, ApiMetricsSingleRequest)
	if !errors.Is(err, ErrVerifyFailed) || res.Verified || res.RestMetrics == nil || !res.RestMetrics.Changed || res.RestMetrics.After != "Disabled" {
		t.Fatalf("%+v %v", res, err)
	}
	// RestConfig not readable at all (403): nothing is sent.
	f2 := newWritableFake(t)
	f2.restCfg = nil
	if _, err := f2.writer(t).EnableRestMetrics(ctx, ApiMetricsSingleRequest); !errors.Is(err, ErrNotSupported) || f2.patchCount() != 0 {
		t.Fatalf("err = %v", err)
	}
}

func TestEnableRestMetricsErrorsAreTypedAndNotRetried(t *testing.T) {
	for status, kind := range map[int]error{http.StatusForbidden: ErrForbidden, http.StatusConflict: ErrDecode, http.StatusServiceUnavailable: ErrBusy} {
		f := newWritableFake(t)
		f.patchStatus = status
		_, err := f.writer(t).EnableRestMetrics(context.Background(), ApiMetricsDataPreload)
		if !errors.Is(err, kind) || f.patchCount() != 1 {
			t.Errorf("status %d: err = %v patches=%d", status, err, f.patchCount())
		}
	}
}

func TestNewWriterRefusesAnEmptyCredential(t *testing.T) {
	f := newWritableFake(t)
	for _, mut := range []func(*Config){
		func(c *Config) { c.Login = "" },
		func(c *Config) { c.Password = "" },
	} {
		cfg := f.fakeVDCM.cfg(t)
		cfg.Login, cfg.Password = "admin", "x"
		mut(&cfg)
		if _, err := NewWriter(cfg); !errors.Is(err, ErrNoPrivilegedCredential) {
			t.Errorf("err = %v", err)
		}
	}
}

// The write allow-list holds exactly the documented PATCH resources
// (docs/API_SPEC.md §7.3): nothing else, in any method.
func TestWriteAllowListIsTheThreeDocumentedPatchResources(t *testing.T) {
	if len(WritePathPatterns) != 3 {
		t.Fatalf("documented write resources: %v", WritePathPatterns)
	}
	allowed := map[string]bool{
		"/api/v2/AlarmSettings/Node": true, "/api/v2/AlarmSettings/Xgress": true, "/api/v2/AlarmSettings/vMFP": true,
		"/api/v2/AppSettings/Node/Configuration/Thumbnail": true,
		"/api/RestConfig": true,
	}
	paths := []string{
		"/api/v2/AlarmSettings/Node", "/api/v2/AlarmSettings/Xgress", "/api/v2/AlarmSettings/vMFP",
		"/api/v2/AppSettings/Node/Configuration/Thumbnail", "/api/RestConfig",
		"/api/RestConfig/", "/api/RestConfig?results=true", "/api/restconfig", "/api/RestConfig/../Restart", "/api/v2/RestConfig",
		"/api/v2/AlarmSettings", "/api/v2/AlarmSettings/", "/api/v2/AlarmSettings/xgress", "/api/v2/AlarmSettings/Xgress/",
		"/api/v2/AlarmSettings/Xgress?x=1", "/api/v2/AlarmSettings/Xgress/../Node", "/api/v2/AlarmSettings/Other",
		"/api/v2/AppSettings/Node/Configuration", "/api/v2/AppSettings/Node/Configuration/Backup",
		"/api/v2/Sources", "/api/v2/InputServices/ExternalServiceLoss", "/api/authenticate", "/api/v2/Logs",
		"/api/v2/Bitrates/Reset", "/Reboot", "", "api/v2/AlarmSettings/Xgress",
	}
	for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodHead, "patch", ""} {
		for _, p := range paths {
			want := method == http.MethodPatch && allowed[p]
			if got := writePermitted(method, p); got != want {
				t.Errorf("writePermitted(%q, %q) = %v, want %v", method, p, got, want)
			}
		}
	}
}

func TestWriterRefusesEverythingOutsideTheAllowListWithoutTouchingTheDevice(t *testing.T) {
	f := newWritableFake(t)
	w := f.writer(t)
	ctx := context.Background()
	for _, tc := range []struct{ method, path string }{
		{http.MethodPut, "/api/v2/AlarmSettings/Xgress"},
		{http.MethodPost, "/api/v2/AlarmSettings/Xgress"},
		{http.MethodDelete, "/api/v2/AlarmSettings/Xgress"},
		{http.MethodPatch, "/api/v2/Sources"},
		{http.MethodPatch, "/api/v2/AlarmSettings/Xgress/../Node"},
		{http.MethodPatch, "/api/v2/AppSettings/Node/Configuration"},
		{http.MethodPut, "/api/RestConfig"},
		{http.MethodPost, "/api/RestConfig"},
		{http.MethodDelete, "/api/RestConfig"},
		{http.MethodPatch, "/api/RestConfig?results=true"},
		{http.MethodPost, "/api/v2/Logs"},
		{http.MethodPatch, "/api/authenticate"},
	} {
		if err := w.c.write(ctx, tc.method, tc.path, map[string]any{}); !errors.Is(err, ErrMethodNotAllowed) {
			t.Errorf("%s %s: err = %v, want ErrMethodNotAllowed", tc.method, tc.path, err)
		}
	}
	if len(f.fakeVDCM.requests) != 0 {
		t.Fatalf("forbidden requests reached the device: %v", f.fakeVDCM.requests)
	}
	// The read client keeps its own, stricter list.
	if _, err := w.c.do(ctx, http.MethodPatch, "/api/v2/AlarmSettings/Xgress", true); !errors.Is(err, ErrMethodNotAllowed) {
		t.Fatalf("the shared GET path must still refuse PATCH: %v", err)
	}
}

func TestEveryWriterRequestOnTheWireIsAllowListed(t *testing.T) {
	f := newWritableFake(t)
	w := f.writer(t)
	ctx := context.Background()
	_, _ = w.PatchAlarmSettings(ctx, ScopeXgress, []AlarmSettingChange{{ID: 34, Northbound: boolp(true)}, {ID: 9, Enabled: boolp(true), Northbound: boolp(true)}})
	_, _ = w.PatchAlarmSettings(ctx, ScopeNode, []AlarmSettingChange{{ID: 17, Enabled: boolp(false)}})
	_, _ = w.PatchAlarmSettings(ctx, ScopeVMFP, []AlarmSettingChange{{ID: 4, Enabled: boolp(false)}})
	_, _ = w.SetThumbnailEnabled(ctx, true)
	w.VerifyDelay = time.Millisecond
	_, _ = w.EnableRestMetrics(ctx, ApiMetricsDataPreloadAndParse)
	f.fakeVDCM.mu.Lock()
	defer f.fakeVDCM.mu.Unlock()
	var patches int
	for _, r := range f.fakeVDCM.requests {
		method, rest, _ := strings.Cut(r, " ")
		switch {
		case method == "GET", r == "POST /api/authenticate":
		case method == "PATCH" && writePermitted(method, rest):
			patches++
		default:
			t.Errorf("unexpected request on the wire: %s", r)
		}
	}
	if patches != 5 {
		t.Errorf("patches on the wire = %d, want 5", patches)
	}
}
