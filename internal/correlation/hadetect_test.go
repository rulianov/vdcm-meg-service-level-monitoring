package correlation

import (
	"reflect"
	"strings"
	"testing"
)

func evidenceKinds(s HASuggestion) map[string]int {
	m := map[string]int{}
	for _, e := range s.Evidence {
		m[e.Kind]++
	}
	return m
}

func roleOf(s HASuggestion, id string) string {
	for _, m := range s.Members {
		if m.VDCMID == id {
			return m.Role
		}
	}
	return "?"
}

// Detection from what the devices report: both must agree, the evidence says which facts, and nothing that is in a
// group is proposed.
func TestDetectPairFromDeviceReports(t *testing.T) {
	ha := func(role string, peers ...string) HAInfo { return HAInfo{Role: role, Peers: peers} }

	t.Run("main and backup that name each other are confirmable, with the facts", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Info, d[0].Active = ha("Main", "10.0.0.2"), bptr(true)
		d[1].Info, d[1].Active = ha("Backup", "10.0.0.1"), bptr(false)
		got := Suggest(d, nil)
		if len(got) != 1 {
			t.Fatalf("%+v", got)
		}
		s := got[0]
		if !s.Agreed || !s.Confirmable || s.NeedsRoles || s.Type != HAPair || s.Mode != HAModeActiveStandby ||
			roleOf(s, "1") != "main" || roleOf(s, "2") != "backup" || s.Name != "vDCM-1 + vDCM-2" {
			t.Errorf("%+v", s)
		}
		k := evidenceKinds(s)
		if k[EvDeviceRole] != 2 || k[EvPeer] != 2 || k[EvNodeActive] != 2 {
			t.Errorf("evidence %v: %+v", k, s.Evidence)
		}
		for _, e := range s.Evidence {
			if e.VDCMID == "" || e.Fact == "" || e.Name == "" {
				t.Errorf("evidence without a device or a fact: %+v", e)
			}
		}
	})

	t.Run("two mains do not agree", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Info, d[1].Info = ha("Main", "10.0.0.2"), ha("Main", "10.0.0.1")
		if got := Suggest(d, nil); len(got) != 0 {
			t.Errorf("%+v", got)
		}
	})

	t.Run("a device that names a stand-alone device does not agree", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Info, d[1].Info = ha("Main", "10.0.0.2"), ha("StandAlone")
		if got := Suggest(d, nil); len(got) != 0 {
			t.Errorf("%+v", got)
		}
	})

	t.Run("roles that agree but no peer link do not make a pair", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Info, d[1].Info = ha("Main"), ha("Backup")
		if got := Suggest(d, nil); len(got) != 0 {
			t.Errorf("%+v", got)
		}
	})

	t.Run("two Live/Live devices: active_active proposed, the roles are for the operator", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Info, d[1].Info = ha("LiveLive", "10.0.0.2"), ha("LiveLive", "10.0.0.1")
		got := Suggest(d, nil)
		if len(got) != 1 {
			t.Fatalf("%+v", got)
		}
		s := got[0]
		if s.Mode != HAModeActiveActive || !s.NeedsRoles || s.Confirmable || roleOf(s, "1") != "" {
			t.Errorf("%+v", s)
		}
	})

	t.Run("a pool: the mains are members, the backup is the spare", func(t *testing.T) {
		d := devs("1", "2", "3")
		d[0].Info = ha("Main_N_Over_1", "10.0.0.3")
		d[1].Info = ha("Main_N_Over_1", "10.0.0.3")
		d[2].Info = ha("Backup_N_Over_1", "10.0.0.1", "10.0.0.2")
		got := Suggest(d, nil)
		if len(got) != 1 || got[0].Type != HAPool || !got[0].Confirmable ||
			roleOf(got[0], "1") != "member" || roleOf(got[0], "2") != "member" || roleOf(got[0], "3") != "spare" {
			t.Fatalf("%+v", got)
		}
	})

	t.Run("a device in a group is never proposed", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Info, d[1].Info = ha("Main", "10.0.0.2"), ha("Backup", "10.0.0.1")
		for _, which := range []int{0, 1} {
			c := append([]HADevice(nil), d...)
			c[which].HAGroup = "g1"
			if got := Suggest(c, nil); len(got) != 0 {
				t.Errorf("device %d grouped: %+v", which, got)
			}
		}
		d[0].HAGroup, d[1].HAGroup = "g1", "g1"
		if got := Suggest(d, nil); len(got) != 0 {
			t.Errorf("both in one group: %+v", got)
		}
	})
}

func TestDetectDeclaredRoles(t *testing.T) {
	t.Run("the only declared main and backup are the implicit pair", func(t *testing.T) {
		d := devs("1", "2", "3")
		d[0].Role, d[1].Role = "main", "backup"
		got := Suggest(d, nil)
		if len(got) != 1 {
			t.Fatalf("%+v", got)
		}
		s := got[0]
		if !reflect.DeepEqual(s.Reasons, []string{"declared_roles"}) || s.Agreed || !s.Confirmable || s.Type != HAPair ||
			roleOf(s, "1") != "main" || roleOf(s, "2") != "backup" {
			t.Errorf("%+v", s)
		}
		if evidenceKinds(s)[EvDeclaredRole] != 2 || !strings.Contains(strings.Join(s.Detail, " "), "declared main") {
			t.Errorf("%+v", s)
		}
	})

	t.Run("a declared spare is the backup of a pair", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Role, d[1].Role = "main", "spare"
		got := Suggest(d, nil)
		if len(got) != 1 || roleOf(got[0], "2") != "backup" || !got[0].Confirmable {
			t.Errorf("%+v", got)
		}
	})

	t.Run("several declared mains and backups: only the pair the devices tie together", func(t *testing.T) {
		d := devs("1", "2", "3", "4")
		d[0].Role, d[1].Role, d[2].Role, d[3].Role = "main", "backup", "main", "backup"
		if got := Suggest(d, nil); len(got) != 0 {
			t.Fatalf("no guess without evidence: %+v", got)
		}
		d[0].Info, d[1].Info = HAInfo{Role: "Main", Peers: []string{"10.0.0.2"}}, HAInfo{Role: "Backup", Peers: []string{"10.0.0.1"}}
		got := Suggest(d, nil)
		if len(got) != 1 || !reflect.DeepEqual(got[0].Reasons, []string{"backup_role", "declared_roles"}) || !got[0].Agreed {
			t.Fatalf("%+v", got)
		}
		k := evidenceKinds(got[0])
		if k[EvDeclaredRole] != 2 || k[EvDeviceRole] != 2 {
			t.Errorf("both kinds of evidence: %v", k)
		}
		// shared outputs tie the other two
		got = Suggest(d, map[string]map[string]bool{"3": keysOf(4, ""), "4": keysOf(4, "")})
		if len(got) != 2 {
			t.Errorf("%+v", got)
		}
	})

	t.Run("declared role against what the device reports: the declaration is proposed and the conflict said", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Role, d[1].Role = "main", "backup"
		d[0].Info, d[1].Info = HAInfo{Role: "Backup", Peers: []string{"10.0.0.2"}}, HAInfo{Role: "Main", Peers: []string{"10.0.0.1"}}
		got := Suggest(d, nil)
		if len(got) != 1 || roleOf(got[0], "1") != "main" || len(got[0].Warnings) != 2 {
			t.Fatalf("%+v", got)
		}
		if !strings.Contains(got[0].Warnings[0], "declared main") {
			t.Errorf("%v", got[0].Warnings)
		}
	})

	t.Run("a declared pool", func(t *testing.T) {
		d := devs("1", "2", "3")
		d[0].Role, d[1].Role, d[2].Role = "member", "member", "spare"
		got := Suggest(d, nil)
		if len(got) != 1 || got[0].Type != HAPool || !got[0].Confirmable || roleOf(got[0], "3") != "spare" {
			t.Fatalf("%+v", got)
		}
	})

	t.Run("a declared device that is in a group is not proposed", func(t *testing.T) {
		d := devs("1", "2")
		d[0].Role, d[1].Role = "main", "backup"
		d[0].HAGroup = "g1"
		if got := Suggest(d, nil); len(got) != 0 {
			t.Errorf("%+v", got)
		}
	})
}

func TestGroupWarnings(t *testing.T) {
	grp := HAGroupState{ID: "g1", Name: "Mux pair", Type: HAPair, Members: []HAMember{
		{VDCMID: "1", Name: "vDCM-1", Role: "main"}, {VDCMID: "2", Name: "vDCM-2", Role: "backup"}}}
	d := devs("1", "2", "3")
	d[0].Info = HAInfo{Role: "Main", Peers: []string{"10.0.0.2"}}
	d[1].Info = HAInfo{Role: "Backup", Peers: []string{"10.0.0.1"}}
	if w := GroupWarnings(grp, d); len(w) != 0 {
		t.Errorf("a group that agrees with its devices: %v", w)
	}
	// not discovered yet: nothing to say
	if w := GroupWarnings(grp, devs("1", "2")); len(w) != 0 {
		t.Errorf("%v", w)
	}
	// the device reports the other role
	d[1].Info.Role = "Main"
	w := GroupWarnings(grp, d)
	if len(w) != 1 || !strings.Contains(w[0], "vDCM-2 is backup in this group, but the device reports backup.role Main") {
		t.Errorf("%v", w)
	}
	// stand-alone
	d[1].Info.Role = "StandAlone"
	if w := GroupWarnings(grp, d); len(w) != 1 || !strings.Contains(w[0], "StandAlone") {
		t.Errorf("%v", w)
	}
	// a peer that is a registered device outside the group
	d[1].Info = HAInfo{Role: "Backup", Peers: []string{"10.0.0.3"}}
	w = GroupWarnings(grp, d)
	if len(w) != 1 || !strings.Contains(w[0], "vDCM-2 names vDCM-3 as its redundancy peer, but vDCM-3 is not in this group") {
		t.Errorf("%v", w)
	}
	// a peer address that is registered nowhere says nothing; Live/Live fits a pair
	d[1].Info = HAInfo{Role: "LiveLive", Peers: []string{"192.0.2.9"}}
	if w := GroupWarnings(grp, d); len(w) != 0 {
		t.Errorf("%v", w)
	}
	// Summarise keeps the field a list, never null
	if g := Summarise(HAGroupState{Type: HAPair}); g.Warnings == nil {
		t.Error("warnings must be an empty list")
	}
}
