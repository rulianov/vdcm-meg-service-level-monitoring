package vdcm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	outSvc  = "00010000-0000-0000-0000-000100000001"
	procSvc = "60e7a083-b5d5-4d8f-8427-e433756bd498"
	srcMain = "11111111-0000-0000-0000-000000000001"
	srcBk1  = "11111111-0000-0000-0000-000000000002"
	srcBk2  = "11111111-0000-0000-0000-000000000003"
	inA     = "22222222-0000-0000-0000-000000000001"
	inABk   = "22222222-0000-0000-0000-000000000002"
	inB     = "22222222-0000-0000-0000-000000000003"
)

// actionFake is a vDCM with redundancy state that the Activate and Backup
// writes change.
type actionFake struct {
	*fakeVDCM
	mu sync.Mutex
	// out and proc: active leg source per owner; alternates: A (id 0, backup inABk), B (id 1).
	outActive, procActive string
	tsActive              int
	tsMode                string
	writes                []string // "METHOD path body"
	// behaviours
	status              int  // status for writes (default 202)
	ignore              bool // accept but do not apply
	applyAfter          int  // apply the write only after this many reads
	reads               int
	pending             func()
	failReads           bool
	failReadsAfterWrite bool
}

func newActionFake(t *testing.T) *actionFake {
	t.Helper()
	a := &actionFake{fakeVDCM: newFake(t), outActive: inABk, procActive: inA, tsActive: 0, tsMode: "NonRevertive"}
	a.fakeVDCM.handler = a.serve
	return a
}

func state(active, src string) string {
	if active == src {
		return "Active"
	}
	return "Inactive"
}

func (a *actionFake) alternates(active string) []map[string]any {
	return []map[string]any{
		{"sourceServiceId": inA, "alternateSourceId": 0, "activeState": state(active, inA),
			"backupServices": []any{map[string]any{"backupServiceId": inABk, "activeState": state(active, inABk)}}},
		{"sourceServiceId": inB, "alternateSourceId": 1, "activeState": state(active, inB), "backupServices": []any{}},
	}
}

func (a *actionFake) serve(rw http.ResponseWriter, r *http.Request) bool {
	if r.URL.Path == "/api/authenticate" || r.URL.Path == "/State" {
		return false
	}
	a.fakeVDCM.mu.Lock()
	ok := r.Header.Get("Authorization") == a.fakeVDCM.token
	a.fakeVDCM.mu.Unlock()
	if !ok {
		rw.WriteHeader(http.StatusUnauthorized)
		return true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	switch r.Method {
	case http.MethodGet:
		a.reads++
		if a.pending != nil && a.reads > a.applyAfter {
			a.pending()
			a.pending = nil
		}
		if a.failReads {
			rw.WriteHeader(http.StatusInternalServerError)
			return true
		}
		switch r.URL.Path {
		case "/api/v2/OutputServices/BulkAlternates":
			_ = json.NewEncoder(rw).Encode(map[string]any{"serviceAlternates": []any{
				map[string]any{"outputServiceId": outSvc, "alternateSources": a.alternates(a.outActive)}}})
		case "/api/v2/ProcessingServices/BulkAlternates":
			_ = json.NewEncoder(rw).Encode(map[string]any{"serviceAlternates": []any{
				map[string]any{"processingServiceId": procSvc, "processingType": "Transcoding", "alternateSources": a.alternates(a.procActive)}}})
		case "/api/v2/Sources/Backup":
			_ = json.NewEncoder(rw).Encode(map[string]any{"sourcesBackupSettings": []any{map[string]any{
				"sourceId": srcMain, "tsBackup": map[string]any{"tsBackupMode": a.tsMode, "activeBackupTS": a.tsActive,
					"backupActivationMode": "Always", "backupTSs": []any{map[string]any{"id": srcBk1}, map[string]any{"id": srcBk2}}}}}})
		default:
			rw.WriteHeader(http.StatusNotFound)
		}
		return true
	case http.MethodPut, http.MethodPatch:
		b, _ := io.ReadAll(r.Body)
		a.writes = append(a.writes, r.Method+" "+r.URL.RequestURI()+" "+string(b))
		if a.status != 0 {
			rw.WriteHeader(a.status)
			_, _ = rw.Write([]byte(`{"validation_issue":"nope"}`))
			return true
		}
		if a.failReadsAfterWrite {
			a.failReads = true
		}
		apply := func() { a.apply(r.URL.Path, b) }
		switch {
		case a.ignore:
		case a.applyAfter > 0:
			a.pending = apply
		default:
			apply()
		}
		rw.WriteHeader(http.StatusAccepted)
		return true
	}
	rw.WriteHeader(http.StatusNotFound)
	return true
}

func (a *actionFake) apply(path string, body []byte) {
	var m struct {
		Alt  *int   `json:"activeAlternateId"`
		BIdx *int   `json:"activeBackupIndex"`
		BID  string `json:"activeBackupId"`
		SA   []struct {
			Alt  *int   `json:"activeAlternateId"`
			BIdx *int   `json:"activeBackupIndex"`
			BID  string `json:"activeBackupId"`
		} `json:"serviceAlternates"`
		SBS []struct {
			TS struct {
				Active int `json:"activeBackupTS"`
			} `json:"tsBackup"`
		} `json:"sourcesBackupSettings"`
	}
	_ = json.Unmarshal(body, &m)
	pick := func(alt *int, bid string) string {
		switch {
		case bid != "":
			return bid
		case alt != nil && *alt == 0:
			return inA
		case alt != nil && *alt == 1:
			return inB
		}
		return ""
	}
	switch {
	case strings.HasSuffix(path, "/Activate"):
		a.outActive = pick(m.Alt, m.BID)
	case path == pathProcessingBulkActivate && len(m.SA) == 1:
		a.procActive = pick(m.SA[0].Alt, m.SA[0].BID)
	case path == pathSourcesBackupWrite && len(m.SBS) == 1:
		a.tsActive = m.SBS[0].TS.Active
	}
}

func (a *actionFake) writer(t *testing.T) *Writer {
	t.Helper()
	cfg := a.fakeVDCM.cfg(t)
	cfg.Login, cfg.Password = "admin", "priv-secret"
	w, err := NewWriter(cfg)
	if err != nil {
		t.Fatal(err)
	}
	w.VerifyAttempts, w.VerifyDelay = 4, time.Millisecond
	t.Cleanup(w.Close)
	return w
}

func (a *actionFake) wrote() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.writes...)
}

func TestSwitchServiceLegOutputBackupToMain(t *testing.T) {
	f := newActionFake(t)
	w := f.writer(t)
	res, err := w.SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inA})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Sent || !res.Verified || res.AlreadyActive {
		t.Fatalf("%+v", res)
	}
	if res.From.Source != inABk || res.From.Role != LegBackup || res.To.Source != inA || res.To.Role != LegAlternate {
		t.Fatalf("from/to: %+v / %+v", res.From, res.To)
	}
	if len(res.Before) != 3 || activeOf(res.Before).Source != inABk || activeOf(res.After).Source != inA {
		t.Fatalf("before/after: %+v / %+v", res.Before, res.After)
	}
	want := `PUT /api/v2/OutputServices/` + outSvc + `/Activate {"activeAlternateId":0,"activeBackupIndex":0}`
	if got := f.wrote(); len(got) != 1 || got[0] != want {
		t.Fatalf("wire: %q", got)
	}
	// The write was authorised with the token of the privileged login.
	f.fakeVDCM.mu.Lock()
	defer f.fakeVDCM.mu.Unlock()
	for i, r := range f.fakeVDCM.requests {
		if strings.HasPrefix(r, "PUT ") && f.fakeVDCM.authHeaders[i] != f.fakeVDCM.token {
			t.Errorf("PUT sent with %q, want the session token", f.fakeVDCM.authHeaders[i])
		}
	}
}

func TestSwitchServiceLegOutputMainToBackupUsesTheBackupID(t *testing.T) {
	f := newActionFake(t)
	f.outActive = inA
	w := f.writer(t)
	res, err := w.SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inABk})
	if err != nil || !res.Verified {
		t.Fatalf("%+v %v", res, err)
	}
	want := `PUT /api/v2/OutputServices/` + outSvc + `/Activate {"activeAlternateId":0,"activeBackupId":"` + inABk + `"}`
	if got := f.wrote(); len(got) != 1 || got[0] != want {
		t.Fatalf("wire: %q", got)
	}
}

func TestSwitchServiceLegSecondAlternate(t *testing.T) {
	f := newActionFake(t)
	w := f.writer(t)
	res, err := w.SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inB})
	if err != nil || !res.Verified || res.To.AltID != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if got := f.wrote(); len(got) != 1 || !strings.HasSuffix(got[0], `{"activeAlternateId":1,"activeBackupIndex":0}`) {
		t.Fatalf("wire: %q", got)
	}
}

func TestSwitchServiceLegProcessing(t *testing.T) {
	f := newActionFake(t)
	w := f.writer(t)
	res, err := w.SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindProcessingService, procSvc}, Target: inABk})
	if err != nil || !res.Verified || f.procActive != inABk {
		t.Fatalf("%+v %v active=%s", res, err, f.procActive)
	}
	want := `PUT /api/v2/ProcessingServices/BulkActivate {"serviceAlternates":[{"activeAlternateId":0,"activeBackupId":"` + inABk + `","processingServiceId":"` + procSvc + `"}]}`
	if got := f.wrote(); len(got) != 1 || got[0] != want {
		t.Fatalf("wire: %q", got)
	}
}

func TestSwitchServiceLegIsIdempotent(t *testing.T) {
	f := newActionFake(t)
	w := f.writer(t)
	res, err := w.SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inABk})
	if err != nil || !res.AlreadyActive || res.Sent || !res.Verified || len(f.wrote()) != 0 {
		t.Fatalf("%+v %v writes=%q", res, err, f.wrote())
	}
}

func TestSwitchServiceLegDryRunSendsNothing(t *testing.T) {
	f := newActionFake(t)
	w := f.writer(t)
	res, err := w.SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inA, DryRun: true})
	if err != nil || res.Sent || res.Verified || res.Payload == "" || len(f.wrote()) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	if f.outActive != inABk {
		t.Fatal("the device changed")
	}
}

func TestSwitchServiceLegWaitsForTheDeviceToApply(t *testing.T) {
	f := newActionFake(t)
	f.applyAfter = 2 // the device applies the 202 after two more reads
	w := f.writer(t)
	res, err := w.SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inA})
	if err != nil || !res.Verified {
		t.Fatalf("%+v %v", res, err)
	}
	if len(f.wrote()) != 1 {
		t.Fatalf("the write must be sent once: %q", f.wrote())
	}
}

func TestSwitchServiceLegUnverifiedWhenTheDeviceDoesNotApply(t *testing.T) {
	f := newActionFake(t)
	f.ignore = true
	w := f.writer(t)
	res, err := w.SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inA})
	if !errors.Is(err, ErrVerifyFailed) || res.Verified || !res.Sent {
		t.Fatalf("%+v %v", res, err)
	}
	if activeOf(res.After).Source != inABk {
		t.Fatalf("the result must show what the device holds: %+v", res.After)
	}
	if len(f.wrote()) != 1 {
		t.Fatalf("a write must not be repeated: %q", f.wrote())
	}
}

func TestSwitchServiceLegReadBackFailureIsUnverifiedNotFailed(t *testing.T) {
	f := newActionFake(t)
	f.failReadsAfterWrite = true
	w := f.writer(t)
	res, err := w.SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inA})
	if !errors.Is(err, ErrVerifyFailed) || !res.Sent || res.Verified {
		t.Fatalf("%+v %v", res, err)
	}
	if len(f.wrote()) != 1 {
		t.Fatalf("a write must not be repeated: %q", f.wrote())
	}
}

func TestSwitchServiceLegErrorsAreTypedAndNotRetried(t *testing.T) {
	for status, want := range map[int]error{403: ErrForbidden, 404: ErrNotSupported, 409: ErrDecode, 500: ErrEndpointFailed, 503: ErrBusy} {
		f := newActionFake(t)
		f.status = status
		w := f.writer(t)
		res, err := w.SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inA})
		if !errors.Is(err, want) || res.Sent {
			t.Errorf("HTTP %d: err = %v sent=%v, want %v", status, err, res.Sent, want)
		}
		if n := len(f.wrote()); n != 1 {
			t.Errorf("HTTP %d: PUT sent %d times", status, n)
		}
	}
	// The device's validation text reaches the caller.
	f := newActionFake(t)
	f.status = 409
	_, err := f.writer(t).SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inA})
	var se *StatusError
	if !errors.As(err, &se) || !strings.Contains(se.Body, "nope") {
		t.Fatalf("%v", err)
	}
}

func TestSwitchServiceLegLogsInAgainOnce(t *testing.T) {
	f := newActionFake(t)
	w := f.writer(t)
	f.fakeVDCM.mu.Lock()
	f.fakeVDCM.token = "stale" // the cached token is rejected once
	f.fakeVDCM.mu.Unlock()
	res, err := w.SwitchServiceLeg(context.Background(), LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inA})
	if err != nil || !res.Verified {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestSwitchServiceLegRefusesBeforeTheWire(t *testing.T) {
	f := newActionFake(t)
	w := f.writer(t)
	ctx := context.Background()
	for name, req := range map[string]LegSwitchRequest{
		"wrong kind":     {Owner: Ref{KindSource, outSvc}, Target: inA},
		"bad owner id":   {Owner: Ref{KindOutputService, "../../Reboot"}, Target: inA},
		"bad target id":  {Owner: Ref{KindOutputService, outSvc}, Target: "x"},
		"empty target":   {Owner: Ref{KindOutputService, outSvc}},
		"output as proc": {Owner: Ref{KindProcessingService, outSvc}, Target: inA},
	} {
		if _, err := w.SwitchServiceLeg(ctx, req); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if len(f.wrote()) != 0 {
		t.Fatalf("writes: %q", f.wrote())
	}
	// Unknown target and unknown owner are found out from the device.
	if _, err := w.SwitchServiceLeg(ctx, LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: srcMain}); !errors.Is(err, ErrLegNotFound) {
		t.Errorf("unknown target: %v", err)
	}
	if _, err := w.SwitchServiceLeg(ctx, LegSwitchRequest{Owner: Ref{KindOutputService, "33333333-0000-0000-0000-000000000009"}, Target: inA}); !errors.Is(err, ErrLegNotFound) {
		t.Errorf("unknown owner: %v", err)
	}
	if len(f.wrote()) != 0 {
		t.Fatalf("writes: %q", f.wrote())
	}
}

func TestPickLegRefusesAmbiguity(t *testing.T) {
	legs := []LiveLeg{{Source: inA, Role: LegAlternate}, {Source: inA, Role: LegBackup, BackupIndex: 1}}
	if _, err := pickLeg(legs, inA); !errors.Is(err, ErrLegAmbiguous) {
		t.Fatal(err)
	}
}

func TestLegBodyFallsBackToTheListIndex(t *testing.T) {
	b, _ := json.Marshal(legBody(LiveLeg{Source: inB, Role: LegAlternate, AltID: -1, AltIndex: 3}))
	if string(b) != `{"activeAlternateIndex":3,"activeBackupIndex":0}` {
		t.Fatal(string(b))
	}
}

func TestSelectInputTS(t *testing.T) {
	f := newActionFake(t)
	w := f.writer(t)
	ctx := context.Background()
	res, err := w.SelectInputTS(ctx, InputSelectRequest{Main: srcMain, Target: srcBk2})
	if err != nil || !res.Verified || !res.Sent || res.Index != 2 || res.FromSource != srcMain || res.ToSource != srcBk2 {
		t.Fatalf("%+v %v", res, err)
	}
	want := `PATCH /api/v2/Sources/Backup {"sourcesBackupSettings":[{"sourceId":"` + srcMain + `","tsBackup":{"activeBackupTS":2}}]}`
	if got := f.wrote(); len(got) != 1 || got[0] != want {
		t.Fatalf("wire: %q", got)
	}
	if res.Before.Active != 0 || res.After.Active != 2 || len(res.Warnings) != 0 {
		t.Fatalf("%+v", res)
	}
	// Back to the main TS: index 0 is sent, not omitted.
	res, err = w.SelectInputTS(ctx, InputSelectRequest{Main: srcMain, Target: srcMain})
	if err != nil || !res.Verified || res.Index != 0 || res.FromSource != srcBk2 {
		t.Fatalf("%+v %v", res, err)
	}
	if got := f.wrote(); len(got) != 2 || !strings.HasSuffix(got[1], `"tsBackup":{"activeBackupTS":0}}]}`) {
		t.Fatalf("wire: %q", got)
	}
	// Already main: nothing sent.
	res, err = w.SelectInputTS(ctx, InputSelectRequest{Main: srcMain, Target: srcMain})
	if err != nil || !res.AlreadyActive || res.Sent || len(f.wrote()) != 2 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestSelectInputTSWarnsAboutRevertiveMode(t *testing.T) {
	f := newActionFake(t)
	f.tsMode = "Revertive"
	res, err := f.writer(t).SelectInputTS(context.Background(), InputSelectRequest{Main: srcMain, Target: srcBk1, DryRun: true})
	if err != nil || res.Sent || len(res.Warnings) != 1 || !strings.Contains(res.Warnings[0], "Revertive") || res.Payload == "" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestSelectInputTSUnverifiedAndErrors(t *testing.T) {
	f := newActionFake(t)
	f.ignore = true
	res, err := f.writer(t).SelectInputTS(context.Background(), InputSelectRequest{Main: srcMain, Target: srcBk1})
	if !errors.Is(err, ErrVerifyFailed) || res.Verified || res.After.Active != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	f = newActionFake(t)
	f.status = 403
	if _, err := f.writer(t).SelectInputTS(context.Background(), InputSelectRequest{Main: srcMain, Target: srcBk1}); !errors.Is(err, ErrForbidden) {
		t.Fatalf("%v", err)
	}
	f = newActionFake(t)
	w := f.writer(t)
	if _, err := w.SelectInputTS(context.Background(), InputSelectRequest{Main: srcMain, Target: inA}); !errors.Is(err, ErrLegNotFound) {
		t.Fatalf("%v", err)
	}
	if _, err := w.SelectInputTS(context.Background(), InputSelectRequest{Main: "nope", Target: inA}); !errors.Is(err, ErrInvalidChange) {
		t.Fatalf("%v", err)
	}
	if len(f.wrote()) != 0 {
		t.Fatalf("writes: %q", f.wrote())
	}
}

func TestActionAllowList(t *testing.T) {
	allowed := map[string]bool{
		"PUT /api/v2/OutputServices/" + outSvc + "/Activate": true,
		"PUT /api/v2/ProcessingServices/BulkActivate":        true,
		"PATCH /api/v2/Sources/Backup":                       true,
	}
	paths := []string{
		"/api/v2/OutputServices/" + outSvc + "/Activate",
		"/api/v2/ProcessingServices/BulkActivate",
		"/api/v2/Sources/Backup",
		"/api/v2/OutputServices/BulkActivate", // documented but not used: not allowed
		"/api/v2/OutputServices/Activate",
		"/api/v2/OutputServices/" + outSvc + "/Activate/",
		"/api/v2/OutputServices/" + outSvc + "/Activate?x=1",
		"/api/v2/OutputServices/" + outSvc + "/Alternates", // changes the configuration
		"/api/v2/OutputServices/" + outSvc,
		"/api/v2/OutputServices/../../Reboot/Activate",
		"/api/v2/OutputServices/x/Activate",
		"/api/v2/ProcessingServices/BulkAlternates",
		"/api/v2/Sources", "/api/v2/Sources/Backup/", "/api/v2/AppSettings/Node/Configuration/Backup",
		"/Reboot", "/api/authenticate", "",
	}
	for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", ""} {
		for _, p := range paths {
			_, isAction := allowed[method+" "+p]
			// The alarm-settings resources are tested in writer_test.go.
			if got := writePermitted(method, p); got != isAction {
				t.Errorf("writePermitted(%q, %q) = %v, want %v", method, p, got, isAction)
			}
		}
	}
	if len(ActionWritePatterns) != 3 {
		t.Fatalf("documented action resources: %v", ActionWritePatterns)
	}
}

func TestEveryActionRequestOnTheWireIsAllowListed(t *testing.T) {
	f := newActionFake(t)
	w := f.writer(t)
	ctx := context.Background()
	_, _ = w.SwitchServiceLeg(ctx, LegSwitchRequest{Owner: Ref{KindOutputService, outSvc}, Target: inA})
	_, _ = w.SwitchServiceLeg(ctx, LegSwitchRequest{Owner: Ref{KindProcessingService, procSvc}, Target: inB})
	_, _ = w.SelectInputTS(ctx, InputSelectRequest{Main: srcMain, Target: srcBk1})
	f.fakeVDCM.mu.Lock()
	defer f.fakeVDCM.mu.Unlock()
	writes := 0
	for _, r := range f.fakeVDCM.requests {
		method, rest, _ := strings.Cut(r, " ")
		switch {
		case method == "GET", r == "POST /api/authenticate":
		case (method == "PUT" || method == "PATCH") && writePermitted(method, rest):
			writes++
		default:
			t.Errorf("unexpected request on the wire: %s", r)
		}
	}
	if writes != 3 {
		t.Errorf("writes on the wire = %d, want 3", writes)
	}
}

func TestActionWriterNeedsAPrivilegedCredential(t *testing.T) {
	f := newActionFake(t)
	cfg := f.fakeVDCM.cfg(t)
	cfg.Login, cfg.Password = "", ""
	if _, err := NewWriter(cfg); !errors.Is(err, ErrNoPrivilegedCredential) {
		t.Fatal(err)
	}
}
