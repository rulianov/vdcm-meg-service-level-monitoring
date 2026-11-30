package notify

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var update = flag.Bool("update", false, "rewrite the golden files")

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run the tests with -update to create it)", err)
	}
	if string(want) != got {
		t.Errorf("%s differs from the golden file; run with -update after reviewing.\n--- got ---\n%s", name, got)
	}
}

func pretty(v any) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
	return b.String()
}

var goldenNow = time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)

func goldenAlarm(i int, name, sev string) AlarmFacts {
	return AlarmFacts{ID: fmt.Sprintf("00000000-0000-4000-8000-%012d", i), Name: name, Severity: sev, Category: "loss", State: "open",
		VDCMID: "v1", VDCMName: "vdcm-lab-1", EntityName: "Output TS 3", OpenedAt: goldenNow.Add(-7 * time.Minute),
		Services: []ServiceRef{{ID: "s1", Name: "News HD"}}}
}

// goldenPayloads is the table the golden tests of every channel render.
func goldenPayloads() map[string]DeliveryPayload {
	one := goldenAlarm(1, "SRT input link lost", "major")
	cleared := one
	end := goldenNow.Add(-time.Minute)
	cleared.ClearedAt, cleared.State = &end, "cleared"
	many := DeliveryPayload{Rule: "Critical to NOC", Event: EventOpen, Total: 14}
	for i := 0; i < 14; i++ {
		a := goldenAlarm(100+i, "Output bitrate zero", "critical")
		a.Services = []ServiceRef{{Name: fmt.Sprintf("Service %02d", i)}, {Name: "Shared"}, {Name: "Third"}, {Name: "Fourth"}}
		many.Alarms = append(many.Alarms, a)
	}
	return map[string]DeliveryPayload{
		"opened":   {Rule: "Critical to NOC", Event: EventOpen, Alarms: []AlarmFacts{one}, Total: 1},
		"resolved": {Rule: "Critical to NOC", Event: EventCleared, Alarms: []AlarmFacts{cleared}, Total: 1},
		"repeat":   {Rule: "Critical to NOC", Event: EventRepeat, Alarms: []AlarmFacts{one}, Total: 1},
		"flapping": {Rule: "Critical to NOC", Event: EventFlapping, Alarms: []AlarmFacts{goldenAlarm(2, "SRT input link lost", "minor")}, Total: 1},
		"grouped":  many,
		"test":     {Rule: "", Event: EventTest, Alarms: []AlarmFacts{SampleAlarm(goldenNow)}, Total: 1},
	}
}

// goldenMessage builds the message of a payload of goldenPayloads the way the golden tests do.
func goldenMessage(name string, p DeliveryPayload) Message {
	return BuildMessage("d-"+name, p, "https://monitor.example.com", goldenNow)
}

func TestMessageWithoutBaseURLHasNoLinks(t *testing.T) {
	m := BuildMessage("d", DeliveryPayload{Event: EventOpen, Alarms: []AlarmFacts{goldenAlarm(1, "X", "major")}, Total: 1}, "", goldenNow)
	if m.Link != "" || m.Alarms[0].Link != "" || strings.Contains(m.Text(), "Open in") || strings.Contains(m.HTML(), "href") {
		t.Error("links appeared without a base URL")
	}
	if got := slackPayload(m); strings.Contains(pretty(got), "actions") {
		t.Error("a Slack button without a link")
	}
}

func TestDeepLinks(t *testing.T) {
	a := goldenAlarm(7, "X", "major")
	single := BuildMessage("d", DeliveryPayload{Event: EventOpen, Alarms: []AlarmFacts{a}, Total: 1}, "https://m.example/", goldenNow)
	if single.Link != "https://m.example/alarms?alarm="+a.ID {
		t.Errorf("single alarm link = %q", single.Link)
	}
	group := BuildMessage("d", DeliveryPayload{Event: EventOpen, Alarms: []AlarmFacts{a, a}, Total: 2}, "https://m.example", goldenNow)
	if group.Link != "https://m.example/alarms" {
		t.Errorf("group link = %q", group.Link)
	}
}
