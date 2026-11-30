//go:build integration

package notify

import (
	"sort"
	"strings"
	"testing"
)

// Derived services (docs/PROPOSAL_BACKUP_SERVICE.md section 5): while a backup service is on air, the incident
// engine writes alarm_impact 'service' for the main service on the alarms of the backup chain. In these tests the
// rig's service (r.svc, tag premium) is the backup service, a member of the alarm's entity, and the derived service
// is the main (tag main).

// derivedService adds a service that is no member of the rig's entity and the alarm_impact row that makes it a derived
// service of the alarm. impact is 'service' for a derived position.
func (r *pgRig) derivedService(alarmID, tag, impact string) string {
	r.t.Helper()
	var id string
	r.must(r.pool.QueryRow(r.ctx, `INSERT INTO service (name, tags) VALUES ($1, ARRAY[$2::text]) RETURNING id::text`, "nt-svc-"+r.tag+"-"+tag, tag).Scan(&id))
	r.t.Cleanup(func() { _, _ = r.pool.Exec(r.ctx, `DELETE FROM service WHERE id=$1::uuid`, id) })
	r.exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,$3)`, alarmID, id, impact)
	return id
}

func (r *pgRig) bound(alarmID, serviceID string) {
	r.exec(`INSERT INTO alarm_event (alarm_id, at, kind, source, payload) VALUES ($1::uuid,$2,'bound','engine',jsonb_build_object('serviceAdded',$3::text))`,
		alarmID, r.clk.Now(), serviceID)
}

// ruleCounts is the number of messages per rule name (without the "nt-" prefix and the tag).
func ruleCounts(r *pgRig) map[string]int {
	out := map[string]int{}
	for _, m := range r.sender.sent() {
		out[strings.TrimSuffix(strings.TrimPrefix(m.Rule, "nt-"), r.tag)]++
	}
	return out
}

func serviceNames(refs []ServiceRef) string {
	var out []string
	for _, s := range refs {
		out = append(out, s.Name)
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

func TestPGLoadServicesIncludesDerivedServices(t *testing.T) {
	r := newPGRig(t)
	a := r.alarm("Output lost", "major")
	plain := r.alarm("Other", "major")
	main := r.derivedService(a, "main", "service")
	r.derivedService(a, "standby", "redundancy") // a redundancy impact is not a derived service

	// The service that is a member as well has an alarm_impact row of its own: it is listed once.
	r.exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,'service')`, a, r.svc)
	// A retired service is not listed.
	retired := r.derivedService(a, "gone", "service")
	r.exec(`UPDATE service SET retired_at = now() WHERE id=$1::uuid`, retired)

	// An alarm bound to no entity: with no derived row it has no services; a device-level alarm of a device that only
	// carries the backup chain has a derived row of its own and reaches the main service.
	hostAlarm := r.alarm("Host thing", "major")
	deviceAlarm := r.alarm("Device unreachable", "major")
	deviceMain := r.derivedService(deviceAlarm, "devmain", "service")
	facts := []*AlarmFacts{{ID: a, EntityID: r.entity}, {ID: plain, EntityID: r.entity}, {ID: hostAlarm}, {ID: deviceAlarm}}
	r.must(r.pg.loadServices(r.ctx, facts))
	if got := serviceNames(facts[0].Services); got != "nt-svc-"+r.tag+",nt-svc-"+r.tag+"-main" {
		t.Errorf("services of the chain alarm = %s", got)
	}
	var ids []string
	for _, s := range facts[0].Services {
		ids = append(ids, s.ID)
	}
	if len(ids) != 2 || !(ids[0] == r.svc && ids[1] == main) {
		t.Errorf("ids = %v, want the member then the derived service in name order", ids)
	}
	if len(facts[0].Services[1].Tags) != 1 || facts[0].Services[1].Tags[0] != "main" {
		t.Errorf("tags of the derived service = %v", facts[0].Services[1].Tags)
	}
	if len(facts[1].Services) != 1 || facts[1].Services[0].ID != r.svc {
		t.Errorf("another alarm of the same entity must not see the derived service: %+v", facts[1].Services)
	}
	if len(facts[2].Services) != 0 {
		t.Errorf("an alarm bound to no entity and with no derived row: %+v", facts[2].Services)
	}
	if len(facts[3].Services) != 1 || facts[3].Services[0].ID != deviceMain {
		t.Errorf("a device-level alarm with a derived row must reach the main service: %+v", facts[3].Services)
	}
}

// A rule of the backup service (premium), one of the main service (main) and one of both (tags of both): at the open
// of a chain alarm each sends exactly one message.
func TestPGChainAlarmSendsOneMessagePerRule(t *testing.T) {
	r := newPGRig(t)
	ch := r.channel("slack")
	scope := func(tags ...string) func(*Rule) {
		return func(x *Rule) { x.GroupWaitS = 0; x.Match.ServiceTags = tags }
	}
	r.rule("backup", ch, scope("premium"))
	r.rule("main", ch, scope("main"))
	r.rule("both", ch, scope("premium", "main"))
	r.tick()

	a := r.alarm("Output lost", "major")
	r.derivedService(a, "main", "service")
	r.tick()
	if got := ruleCounts(r); len(got) != 3 || got["backup"] != 1 || got["main"] != 1 || got["both"] != 1 {
		t.Fatalf("messages per rule = %v", got)
	}
	// A replay of the same events (a lost cursor) sends nothing.
	r.exec(`UPDATE outbox_consumer SET last_seq = 0 WHERE name = $1`, cursorName)
	r.n.started = false
	r.tick()
	if n := len(r.sender.sent()); n != 3 {
		t.Errorf("messages after a replay = %d", n)
	}
}

// The backup goes on air after the alarm was raised: the late 'bound' event tells only the rule that did not match
// before, and replaying it sends nothing.
func TestPGBoundEventSendsOnlyForTheNewlyMatchingRule(t *testing.T) {
	r := newPGRig(t)
	ch := r.channel("slack")
	scope := func(tags ...string) func(*Rule) {
		return func(x *Rule) { x.GroupWaitS = 0; x.RepeatS = 3600; x.Match.ServiceTags = tags }
	}
	r.rule("backup", ch, scope("premium"))
	r.rule("main", ch, scope("main"))
	r.rule("both", ch, scope("premium", "main"))
	r.tick()

	a := r.alarm("Output lost", "major")
	r.tick()
	if got := ruleCounts(r); len(got) != 2 || got["backup"] != 1 || got["both"] != 1 {
		t.Fatalf("before the backup went on air: %v", got)
	}

	main := r.derivedService(a, "main", "service")
	r.bound(a, main)
	r.tick()
	if got := ruleCounts(r); len(got) != 3 || got["backup"] != 1 || got["both"] != 1 || got["main"] != 1 {
		t.Fatalf("after the bound event: %v, want one new message for the main rule", got)
	}
	// The sent facts of the late message list both services.
	for _, m := range r.sender.sent() {
		if strings.HasPrefix(m.Rule, "nt-main") && len(m.Alarms[0].Services) != 2 {
			t.Errorf("services in the main rule's message: %v", m.Alarms[0].Services)
		}
	}
	if n := r.count(`SELECT count(*) FROM notification_alarm_state WHERE alarm_id=$1::uuid AND announced`, a); n != 3 {
		t.Errorf("rules that announced the alarm = %d, want 3", n)
	}

	r.exec(`UPDATE outbox_consumer SET last_seq = 0 WHERE name = $1`, cursorName)
	r.n.started = false
	r.tick()
	r.bound(a, main) // the engine could write it again
	r.tick()
	if n := len(r.sender.sent()); n != 3 {
		t.Errorf("messages after replays = %d, want 3", n)
	}
}

func TestPGBoundEventWithoutServiceAddedSendsNothing(t *testing.T) {
	r := newPGRig(t)
	ch := r.channel("slack")
	r.rule("main", ch, func(x *Rule) { x.GroupWaitS = 0; x.Match.ServiceTags = []string{"main"} })
	r.tick()
	a := r.alarm("Output lost", "major")
	r.tick() // the raise: the main service is not derived yet
	r.derivedService(a, "main", "service")
	r.event(a, "bound") // payload {}
	r.tick()
	if n := len(r.sender.sent()); n != 0 {
		t.Errorf("a bound event without serviceAdded sent %d messages", n)
	}
}
