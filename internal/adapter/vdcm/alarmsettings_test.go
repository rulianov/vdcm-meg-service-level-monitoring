package vdcm

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
)

func readAlarmSettings(t *testing.T, r *replay) AlarmSettings {
	t.Helper()
	c := r.client(t)
	as, err := c.AlarmSettings(testCtx(t))
	if err != nil {
		t.Fatal(err)
	}
	return as
}

func TestRealAlarmSettingsMatchTheCaptures(t *testing.T) {
	for _, ip := range labDevices {
		t.Run(ip, func(t *testing.T) {
			r := newReplay(t, ip)
			as := readAlarmSettings(t, r)
			if len(as.Missing) != 0 || len(as.Failures) != 0 {
				t.Fatalf("missing %v failures %v", as.Missing, as.Failures)
			}
			for sc, file := range map[AlarmScope]string{ScopeNode: "api_v2_AlarmSettings_Node", ScopeXgress: "api_v2_AlarmSettings_Xgress", ScopeVMFP: "api_v2_AlarmSettings_vMFP"} {
				raw := rawList(t, ip, file, "alarms")
				got, ok := as.Family(sc)
				if !ok || len(got) != len(raw) || len(raw) == 0 {
					t.Fatalf("%s: read %d of %d", sc, len(got), len(raw))
				}
				for i, item := range raw {
					var d struct {
						ID         int    `json:"alarmID"`
						Name       string `json:"alarmName"`
						Enable     bool   `json:"enable"`
						Northbound bool   `json:"enableNorthbound"`
						Severity   string `json:"severity"`
					}
					_ = json.Unmarshal(item, &d)
					if g := got[i]; g.ID != d.ID || g.Name != d.Name || g.Enabled != d.Enable || g.Northbound != d.Northbound || g.Severity != d.Severity {
						t.Fatalf("%s[%d]: %+v does not match %+v", sc, i, g, d)
					}
				}
			}
			if as.XgressOptions == nil || as.XgressOptions.GenerateAlarms != "GroomedOnly" || as.XgressOptions.PATInterval != 1000 {
				t.Errorf("xgress options: %+v", as.XgressOptions)
			}
			if as.NodeOptions == nil || !as.NodeOptions.SendNorthbound {
				t.Errorf("node options: %+v", as.NodeOptions)
			}
			var th struct {
				Thumbnail struct {
					Enable bool `json:"enable"`
				} `json:"thumbnail"`
			}
			captureJSON(t, ip, "api_v2_AppSettings_Node_Configuration_Thumbnail", &th)
			if as.Thumbnail == nil || as.Thumbnail.Enabled != th.Thumbnail.Enable {
				t.Errorf("thumbnail: %+v want enable=%v", as.Thumbnail, th.Thumbnail.Enable)
			}
		})
	}
}

func TestRealPATErrorNorthboundIsOffOnTheSource(t *testing.T) {
	r := newReplay(t, "192.0.2.103")
	as := readAlarmSettings(t, r)
	for _, a := range as.Xgress {
		if a.ID == 34 {
			if a.Name != "PAT Error" || !a.Enabled || a.Northbound {
				t.Fatalf("PAT Error on 192.0.2.103: %+v", a)
			}
			return
		}
	}
	t.Fatal("PAT Error not found")
}

func TestAlarmSettingsFamiliesFailOnTheirOwn(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
	}{"500": {500}, "403": {403}, "404": {404}, "410": {410}} {
		t.Run(name, func(t *testing.T) {
			r := newReplay(t, "192.0.2.103")
			r.setStatus(pathAlarmSettingsXgress, tc.status)
			r.setStatus(pathThumbnailCfg, tc.status)
			as := readAlarmSettings(t, r)
			if len(as.Missing) != 1 || as.Missing[0] != ScopeXgress {
				t.Fatalf("missing = %v", as.Missing)
			}
			if _, ok := as.Family(ScopeXgress); ok {
				t.Fatal("a failed family must not look like an empty one")
			}
			if len(as.Node) != 42 || len(as.VMFP) != 120 {
				t.Fatalf("the other families must still be read: %d %d", len(as.Node), len(as.VMFP))
			}
			if len(as.Failures) != 1 || as.Failures[0].Path != pathAlarmSettingsXgress {
				t.Fatalf("failures: %+v", as.Failures)
			}
			if as.Thumbnail != nil || len(as.Warnings) < 2 {
				t.Fatalf("thumbnail: %v warnings %v", as.Thumbnail, as.Warnings)
			}
		})
	}
}

func TestAlarmSettingsUnreadablePayloadIsOneMissingFamily(t *testing.T) {
	r := newReplay(t, "192.0.2.103")
	r.setBody(pathAlarmSettingsVMFP, `{"unexpected": true}`)
	r.setBody(pathAlarmSettingsNode, `not json at all`)
	as := readAlarmSettings(t, r)
	if len(as.Missing) != 2 || len(as.Xgress) != 151 {
		t.Fatalf("missing %v, xgress %d", as.Missing, len(as.Xgress))
	}
	for _, f := range as.Failures {
		if !errors.Is(f.Err, ErrDecode) {
			t.Errorf("%s: %v is not ErrDecode", f.Path, f.Err)
		}
	}
}

func TestAlarmSettingsAreDecodedTolerantly(t *testing.T) {
	r := newReplay(t, "192.0.2.103")
	r.setBody(pathAlarmSettingsNode, `{"alarms":[
	  {"alarmID":"17","alarmName":" X ","enable":"true","enableNorthbound":null,"debouncingBegin":"3","severity":"Strange","extra":{"a":1}},
	  {"alarmID":18,"alarmName":null,"enable":1,"enableNorthbound":true,"severity":5}],
	  "alarmSettings":{"sendNorthbound":"false"}}`)
	as := readAlarmSettings(t, r)
	if len(as.Node) != 2 {
		t.Fatalf("%+v", as.Node)
	}
	if a := as.Node[0]; a.ID != 17 || a.Name != "X" || !a.Enabled || a.Northbound || a.DebounceBegin != 3 || a.Severity != "Strange" {
		t.Errorf("%+v", a)
	}
	if as.NodeOptions == nil || as.NodeOptions.SendNorthbound {
		t.Errorf("sendNorthbound=\"false\": %+v", as.NodeOptions)
	}
}

func TestAlarmSettingsOnlyUseGet(t *testing.T) {
	r := newReplay(t, "192.0.2.103")
	_ = readAlarmSettings(t, r)
	r.fakeVDCM.mu.Lock()
	defer r.fakeVDCM.mu.Unlock()
	for _, req := range r.fakeVDCM.requests {
		if req[:3] != "GET" && req != "POST /api/authenticate" {
			t.Errorf("read path sent %s", req)
		}
	}
}

func TestAlarmSettingsAuthFailureIsNotSoftened(t *testing.T) {
	f := newFake(t)
	f.authStatus = http.StatusUnauthorized
	c := f.client(t)
	if _, err := c.AlarmSettings(testCtx(t)); !errors.Is(err, ErrAuth) {
		t.Fatalf("err = %v, want ErrAuth", err)
	}
}
