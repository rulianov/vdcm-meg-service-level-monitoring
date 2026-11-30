//go:build integration

package query

import (
	"context"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/platform/clock"
)

// A Warning message and its Cleared message one second apart are one alarm: the list and the detail carry its
// vDCM identity, its duration, how it ended and the message numbers; the Overview feed has two lines, one
// that says raised and one that says cleared, both with the PID.
func TestAlarmTrackingFields(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Now().Truncate(time.Second).Add(2 * time.Second))
	ing := &alarm.Ingestor{Pool: e.pool, Clock: clk, Params: alarm.NoSoak{}}
	raise := vdcm.RawAlarm{App: "XGRESS", Number: 120, Text: "Track Error", Subject: "Board 1, Port 1, TS 7", TypeID: 933, Board: 1, Port: 0, TSRef: 4242,
		Sub1: 65535, Sub2: 65535, Severity: "Warning", Status: "Open", Detail: map[string][]string{"PID": {"481"}}, Raw: []byte(`{"number":120}`)}
	clear := raise
	clear.Number, clear.Severity, clear.Status = 121, "Cleared", "Closed"
	if _, err := ing.ApplyHistory(ctx, e.id, []vdcm.RawAlarm{raise}); err != nil {
		t.Fatal(err)
	}
	clk.Advance(time.Second)
	if res, err := ing.ApplyHistory(ctx, e.id, []vdcm.RawAlarm{clear}); err != nil || res.Cleared != 1 {
		t.Fatalf("%+v %v", res, err)
	}

	type alarmJSON struct {
		ID              string
		Name, State     string
		PIDs            []string `json:"pids"`
		IdentityKey     string
		IdentityText    string
		DurationSeconds *int64
		ClearedBy       string
		RaiseNumber     int
		ClearNumber     int
	}
	var list struct {
		Items []alarmJSON
		Total int
	}
	if code := e.get("/api/v1/alarms?state=cleared&name=Track+Error&vdcmId="+e.id, &list); code != 200 || list.Total != 1 {
		t.Fatalf("a raise and its clear are one alarm: %d %+v", code, list)
	}
	a := list.Items[0]
	if a.IdentityKey != "XGRESS|933|1|0|4242|65535|65535" || a.IdentityText != "type 933, board 1, port 0, TS ref 4242" {
		t.Fatalf("identity %q / %q", a.IdentityKey, a.IdentityText)
	}
	if a.DurationSeconds == nil || *a.DurationSeconds != 1 || a.ClearedBy != "device" || a.RaiseNumber != 120 || a.ClearNumber != 121 {
		t.Fatalf("%+v", a)
	}
	if len(a.PIDs) != 1 || a.PIDs[0] != "481" {
		t.Fatalf("pids %v", a.PIDs)
	}

	var one struct {
		Alarm  alarmJSON
		Events []struct {
			Kind    string
			Payload map[string]any
		}
	}
	if code := e.get("/api/v1/alarms/"+a.ID, &one); code != 200 {
		t.Fatalf("%d", code)
	}
	if one.Alarm.RaiseNumber != 120 || one.Alarm.ClearNumber != 121 || one.Alarm.ClearedBy != "device" || one.Alarm.DurationSeconds == nil || *one.Alarm.DurationSeconds != 1 {
		t.Fatalf("%+v", one.Alarm)
	}
	got := map[string]float64{}
	for _, ev := range one.Events {
		if n, ok := ev.Payload["messageNumber"].(float64); ok {
			got[ev.Kind] = n
		}
	}
	if got["raised"] != 120 || got["cleared"] != 121 {
		t.Fatalf("event message numbers %v", got)
	}

	// An alarm stored before raise_number existed: the number comes from the stored message.
	if _, err := e.pool.Exec(ctx, `UPDATE alarm SET raise_number = NULL WHERE id::text=$1`, a.ID); err != nil {
		t.Fatal(err)
	}
	e.get("/api/v1/alarms/"+a.ID, &one)
	if one.Alarm.RaiseNumber != 120 {
		t.Fatalf("fallback to raw.number: %d", one.Alarm.RaiseNumber)
	}

	var ov struct {
		Activity []struct {
			Kind, Text string
			AlarmID    string
			PIDs       []string
		}
	}
	e.get("/api/v1/overview", &ov)
	kinds := map[string]string{}
	for _, it := range ov.Activity {
		if it.AlarmID == a.ID {
			kinds[it.Kind] = it.Text
			if len(it.PIDs) != 1 || it.PIDs[0] != "481" {
				t.Errorf("the feed line carries the PID: %+v", it)
			}
		}
	}
	if !strings.Contains(kinds["alarm.raised"], "Track Error (PID 481)") {
		t.Fatalf("raised line: %q", kinds["alarm.raised"])
	}
	if !strings.Contains(kinds["alarm.cleared"], "Track Error (PID 481)") || !strings.Contains(kinds["alarm.cleared"], "lasted 1 s") {
		t.Fatalf("cleared line: %q", kinds["alarm.cleared"])
	}
}
