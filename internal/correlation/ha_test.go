package correlation

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func bptr(b bool) *bool { return &b }

func TestSummarisePoolSpares(t *testing.T) {
	g := HAGroupState{Type: HAPool, Members: []HAMember{
		{VDCMID: "m1", Role: "main", Active: bptr(true), Reachable: true},
		{VDCMID: "m2", Role: "main", Active: bptr(true), Reachable: true},
		{VDCMID: "b1", Role: "backup", Active: bptr(false), Reachable: true},
		{VDCMID: "b2", Role: "spare", Active: bptr(false), Reachable: true},
	}}
	cp := func() HAGroupState { c := g; c.Members = append([]HAMember(nil), g.Members...); return c }
	tests := []struct {
		name         string
		mutate       func(*HAGroupState)
		spares, tot  int
		active, warn string
	}{
		{"both spares standing by", func(*HAGroupState) {}, 2, 2, "", ""},
		{"one spare unreachable", func(g *HAGroupState) { g.Members[2].Reachable = false }, 1, 2, "", ""},
		{"one spare took over", func(g *HAGroupState) { g.Members[2].Active = bptr(true) }, 1, 2, "b1", ""},
		{"no spare left", func(g *HAGroupState) { g.Members[2].Active = bptr(true); g.Members[3].Reachable = false }, 0, 2, "b1", "pool has no backup available"},
		{"unknown activation counts as a spare", func(g *HAGroupState) { g.Members[3].Active = nil }, 2, 2, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := cp()
			tc.mutate(&c)
			got := Summarise(c)
			act := ""
			if len(got.ActiveLegs) > 0 {
				act = got.ActiveLegs[0]
			}
			if got.Spares != tc.spares || got.SpareTotal != tc.tot || act != tc.active || got.Warning != tc.warn {
				t.Errorf("spares %d/%d active %q warning %q", got.Spares, got.SpareTotal, act, got.Warning)
			}
		})
	}
}

func TestSummarisePair(t *testing.T) {
	g := Summarise(HAGroupState{Type: HAPair, Members: []HAMember{
		{VDCMID: "a", Role: "main", Active: bptr(false), Reachable: true},
		{VDCMID: "b", Role: "backup", Active: bptr(true), Reachable: true}}})
	if !reflect.DeepEqual(g.ActiveLegs, []string{"b"}) || g.Warning != "" || g.Members[0].State != "standby" {
		t.Errorf("%+v", g)
	}
	g = Summarise(HAGroupState{Type: HAPair, Members: []HAMember{
		{VDCMID: "a", Role: "main", Active: bptr(true), Reachable: false},
		{VDCMID: "b", Role: "backup", Active: bptr(false), Reachable: false}}})
	if g.Warning == "" || g.Members[0].State != "unreachable" {
		t.Errorf("%+v", g)
	}
}

func TestValidateGroup(t *testing.T) {
	ok := []struct {
		typ   string
		roles map[string]string
	}{
		{HAPair, map[string]string{"a": "main", "b": "backup"}},
		{HAPair, map[string]string{"a": "main"}},
		{HAPool, map[string]string{"a": "main", "b": "main", "c": "backup", "d": "spare"}},
	}
	for _, c := range ok {
		if err := ValidateGroup(c.typ, c.roles); err != nil {
			t.Errorf("%v: %v", c, err)
		}
	}
	bad := []struct {
		typ   string
		roles map[string]string
	}{
		{"cluster", nil},
		{HAPair, map[string]string{"a": "main", "b": "main"}},
		{HAPair, map[string]string{"a": "main", "b": "backup", "c": "backup"}},
		{HAPair, map[string]string{"a": "spare"}},
		{HAPool, map[string]string{"a": "king"}},
	}
	for _, c := range bad {
		if err := ValidateGroup(c.typ, c.roles); err == nil {
			t.Errorf("%v accepted", c)
		}
	}
}

func devs(ids ...string) []HADevice {
	var out []HADevice
	for _, id := range ids {
		out = append(out, HADevice{Device: Device{ID: id, Name: "vDCM-" + id, Addrs: []string{"10.0.0." + id}}, Reachable: true})
	}
	return out
}

func keysOf(n int, prefix string) map[string]bool {
	m := map[string]bool{}
	for i := 0; i < n; i++ {
		m[fmt.Sprintf("udp|udp:233.31.1.%s%d:50000", prefix, i)] = true
	}
	return m
}

func TestSuggestFromSharedOutputs(t *testing.T) {
	d := devs("1", "2", "3")
	a := keysOf(39, "")
	b := keysOf(39, "")
	for k := range keysOf(36, "x") { // the second device has more outputs of its own
		b[k] = true
	}
	t.Run("39 of 39 shared, nothing else: no suggestion (two setups fed by the same sources)", func(t *testing.T) {
		if got := Suggest(d, map[string]map[string]bool{"1": a, "2": b}); len(got) != 0 {
			t.Fatalf("shared outputs alone proposed %+v", got)
		}
	})
	t.Run("same outputs, devices of two setups, no roles: no suggestion (the owner's case)", func(t *testing.T) {
		o := devs("1", "2")
		o[0].Name, o[1].Name = "Source", "vDCM-Source-01"
		// (location and tags are the owner's way to tell them apart; the detector never reads them, so they cannot
		// make the shared outputs count)
		o[0].Info, o[1].Info = HAInfo{Role: "StandAlone"}, HAInfo{Role: "StandAlone"}
		if got := Suggest(o, map[string]map[string]bool{"1": a, "2": a}); len(got) != 0 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("as supporting evidence of a declared pair", func(t *testing.T) {
		o := devs("1", "2", "3")
		o[0].Role, o[1].Role = "main", "backup"
		got := Suggest(o, map[string]map[string]bool{"1": a, "2": b})
		if len(got) != 1 || got[0].SharedOutputs != 39 || got[0].OfOutputs != 39 || got[0].Type != HAPair ||
			!reflect.DeepEqual(got[0].Reasons, []string{"declared_roles", "shared_outputs"}) {
			t.Fatalf("%+v", got)
		}
		if evidenceKinds(got[0])[EvSharedOutputs] != 1 || !strings.Contains(got[0].Detail[len(got[0].Detail)-1], "39 of 39 output keys in common") {
			t.Errorf("evidence text: %+v %v", got[0].Evidence, got[0].Detail)
		}
	})
	t.Run("as supporting evidence of a pair that the devices report", func(t *testing.T) {
		o := devs("1", "2")
		o[0].Info, o[1].Info = HAInfo{Role: "Main", Peers: []string{"10.0.0.2"}}, HAInfo{Role: "Backup"}
		got := Suggest(o, map[string]map[string]bool{"1": a, "2": b})
		if len(got) != 1 || !reflect.DeepEqual(got[0].Reasons, []string{"backup_role", "shared_outputs"}) {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("a device reporting a role without a peer link is not a reason", func(t *testing.T) {
		o := devs("1", "2")
		o[0].Info, o[1].Info = HAInfo{Role: "Main"}, HAInfo{Role: "Backup"}
		if got := Suggest(o, map[string]map[string]bool{"1": a, "2": b}); len(got) != 0 {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("below 80 percent", func(t *testing.T) {
		c := map[string]bool{}
		i := 0
		for k := range a {
			if i < 30 {
				c[k] = true
			}
			i++
		}
		for k := range keysOf(10, "y") {
			c[k] = true
		}
		o := devs("1", "3")
		o[0].Role, o[1].Role = "main", "backup"
		got := Suggest(o, map[string]map[string]bool{"1": a, "3": c})
		if len(got) != 1 || got[0].SharedOutputs != 0 || len(got[0].Reasons) != 1 {
			t.Errorf("30/40 is no evidence: %+v", got)
		}
	})
	t.Run("a single shared key is a coincidence", func(t *testing.T) {
		one := map[string]bool{"udp|udp:233.1.1.1:1": true}
		if got := Suggest(d, map[string]map[string]bool{"1": one, "2": one}); len(got) != 0 {
			t.Errorf("%+v", got)
		}
	})
	t.Run("already one group", func(t *testing.T) {
		g := devs("1", "2")
		g[0].HAGroup, g[1].HAGroup = "g", "g"
		if got := Suggest(g, map[string]map[string]bool{"1": a, "2": b}); len(got) != 0 {
			t.Errorf("%+v", got)
		}
	})
	t.Run("keys everybody has do not tell twins", func(t *testing.T) {
		many := devs("1", "2", "3", "4", "5", "6", "7", "8", "9", "10")
		m := map[string]map[string]bool{}
		for _, x := range many {
			m[x.ID] = keysOf(5, "")
		}
		if got := Suggest(many, m); len(got) != 0 {
			t.Errorf("%d suggestions from keys shared by 10 devices", len(got))
		}
	})
}

func TestDropDismissed(t *testing.T) {
	d := devs("1", "2", "3", "4")
	d[0].Role, d[1].Role, d[2].Role, d[3].Role = "main", "backup", "main", "backup"
	d[0].Info, d[1].Info = HAInfo{Role: "Main", Peers: []string{"10.0.0.2"}}, HAInfo{Role: "Backup"}
	d[2].Info, d[3].Info = HAInfo{Role: "Main", Peers: []string{"10.0.0.4"}}, HAInfo{Role: "Backup"}
	all := Suggest(d, nil)
	if len(all) != 2 {
		t.Fatalf("%+v", all)
	}
	id12 := suggestionID([]string{"2", "1"}) // the order of the devices does not matter
	if got := DropDismissed(all, map[string]bool{id12: true}); len(got) != 1 || got[0].ID == id12 {
		t.Errorf("a dismissed pair is still proposed: %+v", got)
	}
	// Whatever its evidence says: more reasons for the same pair do not bring it back.
	more := Suggest(d, map[string]map[string]bool{"1": keysOf(5, ""), "2": keysOf(5, "")})
	if got := DropDismissed(more, map[string]bool{id12: true}); len(got) != 1 || got[0].ID == id12 {
		t.Errorf("stronger evidence brought the dismissed pair back: %+v", got)
	}
	if got := DropDismissed(all, nil); len(got) != 2 {
		t.Errorf("without dismissals nothing is dropped: %+v", got)
	}
}

func TestSuggestFromBackupRole(t *testing.T) {
	ha := func(role string, peers ...string) HAInfo { return HAInfo{Role: role, Peers: peers} }
	t.Run("main and backup that name each other", func(t *testing.T) {
		d := devs("1", "2", "3")
		d[0].Info = ha("Main", "10.0.0.2")
		d[1].Info = ha("Backup", "10.0.0.1")
		got := Suggest(d, nil)
		if len(got) != 1 || got[0].Type != HAPair || got[0].Members[0].Role != "main" || got[0].Members[1].Role != "backup" ||
			!reflect.DeepEqual(got[0].Reasons, []string{"backup_role"}) {
			t.Fatalf("%+v", got)
		}
	})
	t.Run("one side naming the other is enough", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Info = ha("Main", "10.0.0.2")
		d[1].Info = ha("Backup")
		if got := Suggest(d, nil); len(got) != 1 {
			t.Errorf("%+v", got)
		}
	})
	t.Run("N over 1 gives a pool", func(t *testing.T) {
		d := devs("1", "2", "3")
		d[0].Info = ha("Main_N_Over_1", "10.0.0.3")
		d[1].Info = ha("Main_N_Over_1", "10.0.0.3")
		d[2].Info = ha("Backup_N_Over_1", "10.0.0.1", "10.0.0.2")
		got := Suggest(d, nil)
		if len(got) != 1 || got[0].Type != HAPool || len(got[0].Members) != 3 {
			t.Fatalf("%+v", got)
		}
		if got[0].Members[2].Role != "spare" {
			t.Errorf("roles %+v", got[0].Members)
		}
	})
	t.Run("a peer that is not registered", func(t *testing.T) {
		d := devs("1")
		d[0].Info = ha("Main", "192.0.2.9")
		if got := Suggest(d, nil); len(got) != 0 {
			t.Errorf("%+v", got)
		}
	})
	t.Run("stand-alone devices are not paired", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Info = ha("StandAlone", "10.0.0.2")
		d[1].Info = ha("StandAlone", "10.0.0.1")
		if got := Suggest(d, nil); len(got) != 0 {
			t.Errorf("%+v", got)
		}
	})
	t.Run("both reasons are merged", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Info = ha("Main", "10.0.0.2")
		d[1].Info = ha("Backup")
		got := Suggest(d, map[string]map[string]bool{"1": keysOf(4, ""), "2": keysOf(4, "")})
		if len(got) != 1 || len(got[0].Reasons) != 2 {
			t.Errorf("%+v", got)
		}
	})
}

func TestHAInfoOf(t *testing.T) {
	info := HAInfoOf(vdcm.HA{Role: "Backup_N_Over_1", CurrentActivation: "Active", PeerAddrs: []string{"10.0.0.2"},
		Peers:        []vdcm.HeartbeatPeer{{Addr: "10.0.0.2", IsMainPeer: true}},
		SettingsSync: vdcm.SettingsSync{Mode: "Auto", Peer: "10.0.0.3"}})
	if !reflect.DeepEqual(info.Peers, []string{"10.0.0.2", "10.0.0.3"}) || !reflect.DeepEqual(info.MainPeers, []string{"10.0.0.2"}) || info.Role != "Backup_N_Over_1" {
		t.Errorf("%+v", info)
	}
	if off := HAInfoOf(vdcm.HA{SettingsSync: vdcm.SettingsSync{Mode: "Off", Peer: "0.0.0.0"}}); len(off.Peers) != 0 {
		t.Errorf("sync off must not add a peer: %+v", off)
	}
}

func TestPeersOf(t *testing.T) {
	dev := func(id, role string, peers []string, addrs ...string) HADevice {
		d := HADevice{Info: HAInfo{Role: role, Peers: canonAddrs(peers)}}
		d.ID, d.Name, d.Addrs = id, id, canonAddrs(addrs)
		return d
	}
	devs := []HADevice{
		dev("mux1", "Main", []string{"10.0.0.2", "192.168.1.2"}, "10.0.0.1", "192.168.1.1"),
		dev("mux2", "Backup", []string{"10.0.0.1"}, "10.0.0.2", "192.168.1.2"),
		dev("solo", "StandAlone", nil, "10.0.0.3"),
		dev("other", "Main", []string{"10.0.0.99"}, "10.0.0.4"), // names an address nobody owns
		dev("g1", "StandAlone", nil, "10.0.5.1"),
		dev("g2", "StandAlone", nil, "10.0.5.2"),
	}
	devs[4].HAGroup, devs[5].HAGroup = "grp", "grp"
	cases := []struct {
		id   string
		want []string
	}{
		{"mux1", []string{"mux2"}},
		{"mux2", []string{"mux1"}}, // found from either side
		{"solo", []string{}},
		{"other", []string{}},
		{"g1", []string{"g2"}}, // same HA group
		{"nobody", nil},
	}
	for _, c := range cases {
		if got := PeersOf(devs, c.id); !reflect.DeepEqual(got, c.want) && !(len(got) == 0 && len(c.want) == 0) {
			t.Errorf("PeersOf(%s) = %v, want %v", c.id, got, c.want)
		}
	}
	// A device that is not configured for redundancy is nobody's partner, even when named.
	devs[2].Info.Peers = []string{"10.0.0.1"}
	if got := PeersOf(devs, "mux1"); !reflect.DeepEqual(got, []string{"mux2"}) {
		t.Errorf("a stand-alone device became a partner: %v", got)
	}
}

func TestSummariseMode(t *testing.T) {
	g := Summarise(HAGroupState{Type: HAPair, Members: []HAMember{
		{VDCMID: "a", Role: "main", Active: bptr(true), Reachable: true},
		{VDCMID: "b", Role: "backup", Active: bptr(false), Reachable: true}}})
	if g.Mode != HAModeActiveStandby || g.ModeHint != "" {
		t.Errorf("an empty mode is active_standby and a normal pair has no hint: %+v", g)
	}
	// Both devices report themselves active: a hint, never a change of the mode.
	both := []HAMember{
		{VDCMID: "a", Role: "main", Active: bptr(true), Reachable: true},
		{VDCMID: "b", Role: "backup", Active: bptr(true), Reachable: true}}
	g = Summarise(HAGroupState{Type: HAPair, Mode: HAModeActiveStandby, Members: both})
	if g.ModeHint != HAModeActiveActive || g.ModeHintReason == "" || g.Mode != HAModeActiveStandby {
		t.Errorf("%+v", g)
	}
	// Already active/active: no hint, and nobody counts as having taken over.
	g = Summarise(HAGroupState{Type: HAPair, Mode: HAModeActiveActive, Members: both})
	if g.ModeHint != "" || len(g.ActiveLegs) != 0 || g.ActiveLegs == nil {
		t.Errorf("%+v", g)
	}
	// Live/Live on both devices is a hint even while one reports nothing.
	g = Summarise(HAGroupState{Type: HAPair, Members: []HAMember{
		{VDCMID: "a", Role: "main", Active: nil, Reachable: true, DeviceRole: "LiveLive"},
		{VDCMID: "b", Role: "backup", Active: bptr(false), Reachable: true, DeviceRole: "LiveLive"}}})
	if g.ModeHint != HAModeActiveActive || g.ModeHintReason != "Both devices are configured as Live/Live." {
		t.Errorf("%+v", g)
	}
	// One device unreachable, a pool, or one member: no hint.
	down := []HAMember{both[0], {VDCMID: "b", Role: "backup", Active: bptr(true), Reachable: false}}
	for name, in := range map[string]HAGroupState{
		"unreachable": {Type: HAPair, Members: down},
		"pool":        {Type: HAPool, Members: both},
		"one member":  {Type: HAPair, Members: both[:1]},
	} {
		if g := Summarise(in); g.ModeHint != "" {
			t.Errorf("%s: %+v", name, g)
		}
	}
}
