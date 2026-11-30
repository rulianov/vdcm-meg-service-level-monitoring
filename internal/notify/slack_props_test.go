package notify

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// chatCase is one message of the property tests of Slack, Teams and the webhook.
type chatCase struct {
	name string
	m    Message
}

// chatCases are all events x {1, 2, 14, 300} alarms x odd data x with and without a link.
func chatCases() []chatCase {
	odd := map[string]string{
		"plain":   "Output bitrate zero",
		"markup":  `<b>x</b> & "q" 'a' <https://evil.example|click> &amp; > <!channel> <@U123>`,
		"pipes":   "a|b || c|",
		"emoji":   "🔴 日本語のテキスト 🌊 é ✅",
		"huge":    strings.Repeat("N", 5000),
		"bigword": strings.Repeat("amp&<> ", 1500),
		"lines":   "two\nlines\r\n\ttabs",
		"empty":   "",
		"mrkdwn":  "*bold* _it_ ~st~ `code` > quote",
	}
	var out []chatCase
	for oddName, name := range odd {
		for _, ev := range []Event{EventOpen, EventCleared, EventRepeat, EventFlapping, EventTest} {
			for _, n := range []int{1, 2, 14, 300} {
				for _, base := range []string{"https://monitor.example.com", "", "https://m.example/a b|c>d"} {
					p := DeliveryPayload{Rule: name, Event: ev, Total: n}
					for i := 0; i < n && i < MaxPayloadAlarms; i++ {
						a := goldenAlarm(i+1, name, []string{"critical", "major", "minor", "warning", "info"}[i%5])
						a.VDCMName, a.EntityName, a.EntityNet = name, name, ":34004"
						a.Services = []ServiceRef{{Name: name}, {Name: name}, {Name: name}, {Name: name}}
						if i%3 == 0 { // a backup alarm with a long subject
							a.Category, a.Subject = "redundancy", "Service "+name+": Backup lost: "+name+" (feed chain: "+name+")"
						}
						if ev == EventCleared {
							end := goldenNow.Add(-time.Minute * time.Duration(i%4))
							a.ClearedAt = &end
						}
						p.Alarms = append(p.Alarms, a)
					}
					if ev == EventTest {
						p.Alarms, p.Total = []AlarmFacts{SampleAlarm(goldenNow)}, 1
					}
					out = append(out, chatCase{fmt.Sprintf("%s/%s/%d/%q", oddName, ev, n, base), BuildMessage("d", p, base, goldenNow)})
				}
			}
		}
	}
	return out
}

// walkSlackTexts calls f for every mrkdwn string of a Slack payload (sections, fields, context elements).
func slackMrkdwn(t *testing.T, blocks []map[string]any) []string {
	t.Helper()
	var out []string
	text := func(v any) {
		if m, ok := v.(map[string]any); ok && m["type"] == "mrkdwn" {
			out = append(out, m["text"].(string))
		}
	}
	for _, b := range blocks {
		switch b["type"] {
		case "section":
			text(b["text"])
			for _, f := range anySlice(b["fields"]) {
				text(f)
			}
		case "context":
			for _, e := range anySlice(b["elements"]) {
				text(e)
			}
		}
	}
	return out
}

func anySlice(v any) []any {
	s, _ := v.([]any)
	return s
}

var (
	slackLinkRE = regexp.MustCompile(`<https://[^<>| ]+\|[^<>|]*>`)
	slackAmpRE  = regexp.MustCompile(`&(amp|lt|gt);`)
)

func TestSlackPayloadProperties(t *testing.T) {
	for _, c := range chatCases() {
		m := c.m
		body, err := json.Marshal(slackPayload(m))
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		var got struct {
			Text   string           `json:"text"`
			Blocks []map[string]any `json:"blocks"`
		}
		if err := json.Unmarshal(body, &got); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if got.Text != escSlack(m.Subject) || got.Text == "" { // the fallback is mrkdwn too: <!channel> must not fire
			t.Errorf("%s: fallback text %q, subject %q", c.name, got.Text, m.Subject)
		}
		if n := len(got.Blocks); n < 1 || n > 50 {
			t.Errorf("%s: %d blocks", c.name, n)
		}
		if h := got.Blocks[0]; h["type"] != "header" || h["text"].(map[string]any)["type"] != "plain_text" ||
			utf8.RuneCountInString(h["text"].(map[string]any)["text"].(string)) > 150 || !strings.Contains(h["text"].(map[string]any)["text"].(string), m.Icon) {
			t.Errorf("%s: header %v", c.name, h)
		}
		buttons := 0
		for i, b := range got.Blocks {
			switch b["type"] {
			case "header":
				if i != 0 {
					t.Errorf("%s: header at %d", c.name, i)
				}
			case "section":
				if tx := b["text"].(map[string]any)["text"].(string); utf8.RuneCountInString(tx) > 3000 || tx == "" {
					t.Errorf("%s: section text of %d runes", c.name, utf8.RuneCountInString(tx))
				}
				fields := anySlice(b["fields"])
				if len(fields) > 10 {
					t.Errorf("%s: %d fields", c.name, len(fields))
				}
				for _, f := range fields {
					if tx := f.(map[string]any)["text"].(string); utf8.RuneCountInString(tx) > 2000 || tx == "" {
						t.Errorf("%s: field of %d runes", c.name, utf8.RuneCountInString(tx))
					}
				}
			case "context":
				els := anySlice(b["elements"])
				if len(els) < 1 || len(els) > 10 {
					t.Errorf("%s: %d context elements", c.name, len(els))
				}
				for _, e := range els {
					if utf8.RuneCountInString(e.(map[string]any)["text"].(string)) > 3000 {
						t.Errorf("%s: long context", c.name)
					}
				}
			case "actions":
				buttons++
				btn := anySlice(b["elements"])[0].(map[string]any)
				style := btn["style"]
				if btn["type"] != "button" || btn["url"] != chatURL(m.Link) || (style != "danger" && style != "primary") {
					t.Errorf("%s: button %v", c.name, btn)
				}
				if style == "danger" && (!strings.EqualFold(m.Severity, "critical") || m.Event == EventCleared || m.Event == EventTest) {
					t.Errorf("%s: danger button for %s %s", c.name, m.Severity, m.Event)
				}
				if style == "primary" && strings.EqualFold(m.Severity, "critical") && m.Event != EventCleared && m.Event != EventTest {
					t.Errorf("%s: primary button for a critical alarm", c.name)
				}
				if tx := btn["text"].(map[string]any)["text"]; tx != "Open alarm" && tx != "Open all alarms" && tx != "Open notifications" {
					t.Errorf("%s: button text %v", c.name, tx)
				}
				if i != len(got.Blocks)-1 {
					t.Errorf("%s: the button is not last", c.name)
				}
			default:
				t.Errorf("%s: block type %v", c.name, b["type"])
			}
		}
		// A button, and any URL at all, exactly when the message has a link.
		if (buttons == 1) != (m.Link != "") || buttons > 1 {
			t.Errorf("%s: %d buttons for link %q", c.name, buttons, m.Link)
		}
		// mrkdwn: only our own links carry < > |; everything else is escaped.
		for _, tx := range slackMrkdwn(t, got.Blocks) {
			if m.Link == "" && slackLinkRE.MatchString(tx) {
				t.Errorf("%s: a link without a link: %.200q", c.name, tx)
			}
			rest := slackLinkRE.ReplaceAllString(tx, "")
			if strings.ContainsAny(rest, "<>") || strings.Contains(slackAmpRE.ReplaceAllString(rest, ""), "&") {
				t.Errorf("%s: unescaped text %.200q", c.name, tx)
			}
			if !utf8.ValidString(tx) || strings.Contains(tx, "\r") {
				t.Errorf("%s: bad text", c.name)
			}
		}
		if m.Link != "" {
			for _, tx := range slackMrkdwn(t, got.Blocks) {
				for _, l := range slackLinkRE.FindAllString(tx, -1) {
					if !strings.HasPrefix(l, "<https://monitor.example.com/alarms") && !strings.HasPrefix(l, "<https://m.example/a%20b%7Cc%3Ed/alarms") {
						t.Errorf("%s: link %q", c.name, l)
					}
				}
			}
		}
	}
}

// Slack's own syntax: <url|label>, bold name outside, the label without "|", "<" and ">".
func TestSlackLinkSyntaxAndEscaping(t *testing.T) {
	a := goldenAlarm(1, `A|B <x> & "y"`, "major")
	m := BuildMessage("d", DeliveryPayload{Rule: "r", Event: EventOpen, Alarms: []AlarmFacts{a}, Total: 1}, "https://m.example", goldenNow)
	sec := slackPayload(m)["blocks"].([]any)[1].(map[string]any)["text"].(map[string]any)["text"].(string)
	want := "🟠 *<https://m.example/alarms?alarm=00000000-0000-4000-8000-000000000001|A¦B &lt;x&gt; &amp; \"y\">*"
	if sec != want {
		t.Errorf("section = %q\nwant      %q", sec, want)
	}
	if slackURL("https://x/a b|c>d?q=1&r=2") != "https://x/a%20b%7Cc%3Ed?q=1&amp;r=2" {
		t.Errorf("slackURL = %q", slackURL("https://x/a b|c>d?q=1&r=2"))
	}
	// Without a link the name is bold and not a link.
	m = BuildMessage("d", DeliveryPayload{Rule: "r", Event: EventOpen, Alarms: []AlarmFacts{a}, Total: 1}, "", goldenNow)
	if sec := slackPayload(m)["blocks"].([]any)[1].(map[string]any)["text"].(map[string]any)["text"].(string); sec != "🟠 *A¦B &lt;x&gt; &amp; \"y\"*" {
		t.Errorf("section without link = %q", sec)
	}
}

// The fields of a single alarm and the context lines of a backup alarm and a group.
func TestSlackLayout(t *testing.T) {
	blocks := func(m Message) []map[string]any {
		var out []map[string]any
		for _, b := range slackPayload(m)["blocks"].([]any) {
			out = append(out, b.(map[string]any))
		}
		return out
	}
	fieldTexts := func(b map[string]any) []string {
		var out []string
		for _, f := range anySlice(b["fields"]) {
			out = append(out, f.(map[string]any)["text"].(string))
		}
		return out
	}
	ps := goldenPayloads()
	opened := blocks(goldenMessage("opened", ps["opened"]))
	if got := strings.Join(fieldTexts(opened[1]), "|"); got != "*Where*\nvdcm-lab-1 › Output TS 3|*Services*\nNews HD|*Since*\n11:53 UTC · 7 min ago" {
		t.Errorf("opened fields = %q", got)
	}
	if opened[0]["text"].(map[string]any)["text"] != "🟠 Major · SRT input link lost" {
		t.Errorf("header = %v", opened[0])
	}
	resolved := blocks(goldenMessage("resolved", ps["resolved"]))
	if got := strings.Join(fieldTexts(resolved[1]), "|"); got != "*Where*\nvdcm-lab-1 › Output TS 3|*Services*\nNews HD|*Opened*\n11:53 UTC|*Cleared*\n11:59 UTC · lasted 6 min" {
		t.Errorf("resolved fields = %q", got)
	}

	bp := chatBackupPayload()
	backup := blocks(goldenMessage("backup", bp))
	if got := strings.Join(fieldTexts(backup[1]), "|"); !strings.HasPrefix(got, "*Where*\nvdcm-lab-1 › SRT caller :55012|") || strings.Contains(got, "feed chain") {
		t.Errorf("backup fields = %q", got)
	}
	if backup[2]["type"] != "context" || !strings.HasPrefix(backup[2]["elements"].([]any)[0].(map[string]any)["text"].(string), "_Transcode Nova Tournament") {
		t.Errorf("backup detail block = %v", backup[2])
	}

	grouped := blocks(goldenMessage("grouped", ps["grouped"]))
	if grouped[0]["text"].(map[string]any)["text"] != "🔴 Critical · 14 × Output bitrate zero" {
		t.Errorf("group header = %v", grouped[0])
	}
	if grouped[1]["type"] != "context" || grouped[1]["elements"].([]any)[0].(map[string]any)["text"] != "🔴 14 Critical" {
		t.Errorf("group summary = %v", grouped[1])
	}
	sections := 0
	for _, b := range grouped {
		if b["type"] == "section" {
			sections++
			if b["fields"] != nil {
				t.Error("a group section with fields")
			}
		}
	}
	if sections != MaxListed {
		t.Errorf("%d sections", sections)
	}
}
