package notify

import (
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"
)

// emailPayloads are the golden payloads plus the two that only the email goldens use: a lost backup and a group of mixed
// alarms.
func emailPayloads() map[string]DeliveryPayload {
	ps := goldenPayloads()
	lost := goldenAlarm(1, "redundancy_lost", "warning")
	lost.Category, lost.EntityName = "redundancy", "SRT caller :55012"
	lost.Subject = `Service The Gold Plaza: Backup lost: IN SRT caller :55012 on xCoder 01 (programme "Nova Tournament") is not healthy, ` +
		`a failure of the active leg would take it off air (feed chain: Transcode Nova Tournament on Source alarm Service Loss (critical))`
	ps["backup"] = DeliveryPayload{Rule: "Backups to NOC", Event: EventOpen, Alarms: []AlarmFacts{lost}, Total: 1}

	mixed := DeliveryPayload{Rule: "Everything", Event: EventOpen, Total: 12}
	for i, s := range []struct{ name, sev string }{
		{"Output bitrate zero", "critical"}, {"SRT input link lost", "major"}, {"SRT input link lost", "major"},
		{"Input signal lost", "critical"}, {"Packet loss high", "minor"}, {"Packet loss high", "warning"},
	} {
		a := goldenAlarm(200+i, s.name, s.sev)
		a.EntityName = fmt.Sprintf("Output TS %d", i+1)
		mixed.Alarms = append(mixed.Alarms, a)
	}
	b := goldenAlarm(210, "redundancy_degraded", "warning")
	b.Category, b.EntityName = "redundancy", "SRT caller :55012"
	b.Subject = `Service The Gold Plaza: Backup degraded: IN SRT caller :55012 on xCoder 01 (programme "Nova Tournament") has a degraded feed chain, ` +
		`it may not deliver when it is needed (feed chain: OUT SRT :26010 on Source state WARNING)`
	mixed.Alarms = append(mixed.Alarms, b)
	ps["grouped-mixed"] = mixed
	return ps
}

func TestGoldenEmail(t *testing.T) {
	ps := emailPayloads()
	for _, name := range []string{"opened", "resolved", "repeat", "flapping", "grouped", "grouped-mixed", "backup", "test"} {
		golden(t, name+".html", goldenMessage(name, ps[name]).HTML())
	}
}

// The subject of every event, single and grouped, as the email shows it (and Slack and Teams use it as their fallback text).
func TestGoldenSubjects(t *testing.T) {
	ps := emailPayloads()
	names := make([]string, 0, len(ps))
	for n := range ps {
		names = append(names, n)
	}
	sort.Strings(names)
	var b strings.Builder
	for _, n := range names {
		fmt.Fprintf(&b, "%-16s %s\n", n, goldenMessage(n, ps[n]).Subject)
	}
	// The other events with a group, and a group of one name for each.
	for _, ev := range []Event{EventOpen, EventCleared, EventRepeat, EventFlapping} {
		p := ps["grouped"]
		p.Event = ev
		fmt.Fprintf(&b, "%-16s %s\n", "grouped/"+string(ev), goldenMessage("g", p).Subject)
	}
	two := ps["grouped-mixed"]
	two.Event, two.Total = EventCleared, 2
	two.Alarms = two.Alarms[:2]
	fmt.Fprintf(&b, "%-16s %s\n", "mixed2/cleared", goldenMessage("m", two).Subject)
	deg := emailPayloads()["backup"]
	deg.Alarms[0].Name = "redundancy_degraded"
	fmt.Fprintf(&b, "%-16s %s\n", "backup-degr", goldenMessage("b", deg).Subject)
	deg.Event = EventCleared
	end := goldenNow.Add(-time.Minute)
	deg.Alarms[0].ClearedAt = &end
	fmt.Fprintf(&b, "%-16s %s\n", "backup-clear", goldenMessage("b", deg).Subject)
	golden(t, "subjects.txt", b.String())
}
