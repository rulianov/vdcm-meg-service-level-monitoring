//go:build integration

package query

import (
	"encoding/json"
	"testing"
)

type identityJSON struct {
	Basis      string
	Confidence float64
	Reliable   bool
	Reason     string
	Service    string
}

// The list and the detail carry the identity the correlation engine stored (additive), and "identity=unreliable" lists the services below
// 0.70 (a merged service when any member is). A service that has not been assessed has no identity and is not "unreliable".
func TestServiceIdentityInListDetailAndFilter(t *testing.T) {
	k := newKit(t)
	e := k.e
	one := k.str(`SELECT id::text FROM service WHERE name='Channel 1' AND anchor_key LIKE $1`, e.id+":%")
	two := k.str(`SELECT id::text FROM service WHERE name='Channel 2' AND anchor_key LIKE $1`, e.id+":%")
	three := k.str(`SELECT id::text FROM service WHERE name='Channel 3' AND anchor_key LIKE $1`, e.id+":%")
	in1 := k.str(`SELECT en.id::text FROM service_member m JOIN entity en ON en.id=m.entity_id WHERE m.service_id=$1::uuid AND en.kind='input_service'`, one)
	k.exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid,$2::uuid,'input')`, two, in1)
	gid := minID(one, two)

	raw := func(path string) map[string]json.RawMessage {
		var l struct{ Items []map[string]json.RawMessage }
		if code := e.get(path, &l); code != 200 {
			t.Fatalf("%s: %d", path, code)
		}
		m := map[string]json.RawMessage{}
		for _, it := range l.Items {
			var id string
			_ = json.Unmarshal(it["id"], &id)
			m[id] = it["identity"]
		}
		return m
	}
	// Nothing assessed: no identity member at all, and the filter finds nothing.
	for id, idn := range raw("/api/v1/services?vdcmId=" + e.id) {
		if idn != nil {
			t.Fatalf("%s: an identity before any run: %s", id, idn)
		}
	}
	if l := k.list("&identity=unreliable"); l.Total != 0 {
		t.Fatalf("not assessed is not unreliable: %d", l.Total)
	}

	set := func(id, basis string, conf float32, reason string) {
		k.exec(`UPDATE service SET identity_basis=$2, identity_confidence=$3, identity_reason=$4 WHERE id=$1::uuid`, id, basis, conf, reason)
	}
	set(one, "name", 0.80, "a name that no other service has")
	set(two, "generic_name", 0.40, "the device names the service with a word and a number only")
	set(three, "channel_id", 0.95, "a channel ID names the programme")

	var l struct {
		Items []struct {
			ID       string
			Identity *identityJSON
		}
	}
	if code := e.get("/api/v1/services?vdcmId="+e.id, &l); code != 200 {
		t.Fatal(code)
	}
	by := map[string]*identityJSON{}
	for _, it := range l.Items {
		by[it.ID] = it.Identity
	}
	if i := by[three]; i == nil || i.Basis != "channel_id" || !i.Reliable || i.Confidence != 0.95 || i.Reason == "" {
		t.Errorf("a reliable identity: %+v", i)
	}
	if i := by[gid]; i == nil || i.Basis != "generic_name" || i.Reliable || i.Confidence != 0.40 || i.Service == "" {
		t.Errorf("the merged service shows its least reliable member and names it: %+v", i)
	}

	f := k.list("&identity=unreliable")
	if f.Total != 1 || len(f.Items) != 1 || f.Items[0].ID != gid {
		t.Fatalf("identity=unreliable: %+v", f)
	}
	if code := e.get("/api/v1/services?vdcmId="+e.id+"&identity=reliable", nil); code != 400 {
		t.Errorf("an unknown value: %d", code)
	}

	// The detail has it too.
	var d struct {
		Service struct{ Identity *identityJSON }
	}
	if code := e.get("/api/v1/services/"+three, &d); code != 200 || d.Service.Identity == nil || d.Service.Identity.Basis != "channel_id" {
		t.Errorf("detail: %d %+v", code, d.Service.Identity)
	}

	// S4: exactly 0.70 is reliable in the row and left out of the unreliable filter; 0.69 is unreliable in both.
	set(three, "channel_id", 0.70, "boundary")
	set(one, "name", 0.69, "just below")
	set(two, "name", 0.70, "boundary")
	var edge struct {
		Items []struct {
			ID       string
			Identity *identityJSON
		}
	}
	if code := e.get("/api/v1/services?vdcmId="+e.id+"&merge=off", &edge); code != 200 {
		t.Fatal(code)
	}
	for _, it := range edge.Items {
		switch it.ID {
		case three, two:
			if it.Identity == nil || !it.Identity.Reliable {
				t.Errorf("0.70 is reliable: %+v", it.Identity)
			}
		case one:
			if it.Identity == nil || it.Identity.Reliable {
				t.Errorf("0.69 is unreliable: %+v", it.Identity)
			}
		}
	}
	var un struct{ Items []struct{ ID string } }
	if code := e.get("/api/v1/services?vdcmId="+e.id+"&merge=off&identity=unreliable", &un); code != 200 {
		t.Fatal(code)
	}
	if len(un.Items) != 1 || un.Items[0].ID != one {
		t.Errorf("only the service at 0.69 is unreliable: %+v", un.Items)
	}
}
