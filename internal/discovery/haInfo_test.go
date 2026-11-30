package discovery

import (
	"encoding/json"
	"reflect"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func TestHAInfoOf(t *testing.T) {
	tests := []struct {
		name string
		ha   vdcm.HA
		want string
	}{
		{"stand-alone with nothing to say", vdcm.HA{Role: "StandAlone", CurrentActivation: "Active", SettingsSync: vdcm.SettingsSync{Mode: "Off", Peer: "0.0.0.0"}},
			`{"role":"StandAlone","activation":"Active"}`},
		{"main with heartbeat and settings sync peers", vdcm.HA{Role: "Main", CurrentActivation: "Active", PeerAddrs: []string{"10.0.0.2", " 10.0.0.2 "},
			SettingsSync: vdcm.SettingsSync{Mode: "Auto", Peer: "10.0.0.3"}},
			`{"role":"Main","activation":"Active","peers":["10.0.0.2","10.0.0.3"]}`},
		{"n over 1 backup with the main it replaced", vdcm.HA{Role: "Backup_N_Over_1", PeerAddrs: []string{"10.0.0.9"},
			Peers: []vdcm.HeartbeatPeer{{Addr: "10.0.0.9", IsMainPeer: true}, {Addr: "10.0.0.8"}}},
			`{"role":"Backup_N_Over_1","peers":["10.0.0.9"],"mainPeers":["10.0.0.9"]}`},
		{"unspecified peer is dropped", vdcm.HA{Role: "Backup", PeerAddrs: []string{"0.0.0.0"}}, `{"role":"Backup"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			b, _ := json.Marshal(haInfoOf(tc.ha))
			var got, want map[string]any
			_ = json.Unmarshal(b, &got)
			_ = json.Unmarshal([]byte(tc.want), &want)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("got %s, want %s", b, tc.want)
			}
		})
	}
}
