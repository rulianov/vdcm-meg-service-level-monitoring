package notify

import (
	"encoding/json"
	"strings"
	"testing"
	"unicode/utf8"
)

// teamsCard is the Adaptive Card of a Teams payload, as the receiver parses it.
type teamsCard struct {
	Type        string `json:"type"`
	Attachments []struct {
		ContentType string `json:"contentType"`
		Content     struct {
			Schema       string           `json:"$schema"`
			Type         string           `json:"type"`
			Version      string           `json:"version"`
			FallbackText string           `json:"fallbackText"`
			Body         []map[string]any `json:"body"`
			Actions      []map[string]any `json:"actions"`
			MSTeams      map[string]any   `json:"msteams"`
		} `json:"content"`
	} `json:"attachments"`
}

func parseTeams(t *testing.T, v any) (teamsCard, []byte) {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var c teamsCard
	if err := json.Unmarshal(body, &c); err != nil {
		t.Fatal(err)
	}
	return c, body
}

func TestTeamsPayloadProperties(t *testing.T) {
	styles := map[string]bool{"attention": true, "warning": true, "good": true, "accent": true}
	for _, cs := range chatCases() {
		m := cs.m
		c, body := parseTeams(t, teamsPayload(m))
		if c.Type != "message" || len(c.Attachments) != 1 || c.Attachments[0].ContentType != "application/vnd.microsoft.card.adaptive" {
			t.Fatalf("%s: envelope", cs.name)
		}
		card := c.Attachments[0].Content
		if card.Type != "AdaptiveCard" || card.Version != "1.4" || card.MSTeams["width"] != "Full" || card.FallbackText != m.Subject {
			t.Errorf("%s: card %+v", cs.name, card)
		}
		if len(body) > 28000 {
			t.Errorf("%s: %d bytes", cs.name, len(body))
		}
		// The header: a Container in the colour of the severity with the bold headline.
		if len(card.Body) == 0 || card.Body[0]["type"] != "Container" || !styles[card.Body[0]["style"].(string)] {
			t.Fatalf("%s: header %v", cs.name, card.Body)
		}
		hdr := card.Body[0]["items"].([]any)
		first := hdr[0].(map[string]any)
		if first["type"] != "TextBlock" || first["weight"] != "Bolder" || !strings.HasPrefix(first["text"].(string), m.Icon) {
			t.Errorf("%s: headline %v", cs.name, first)
		}
		wantStyle := "accent"
		switch {
		case m.Event == EventCleared:
			wantStyle = "good"
		case m.Event == EventTest:
		case SeverityRank(m.Severity) >= SeverityRank("major"):
			wantStyle = "attention"
		case SeverityRank(m.Severity) >= SeverityRank("minor"):
			wantStyle = "warning"
		}
		if card.Body[0]["style"] != wantStyle {
			t.Errorf("%s: style %v, want %s", cs.name, card.Body[0]["style"], wantStyle)
		}
		// The action exactly when there is a link.
		if (len(card.Actions) == 1) != (m.Link != "") || len(card.Actions) > 1 {
			t.Errorf("%s: %d actions for link %q", cs.name, len(card.Actions), m.Link)
		}
		for _, a := range card.Actions {
			if a["type"] != "Action.OpenUrl" || a["style"] != "positive" || a["url"] != chatURL(m.Link) {
				t.Errorf("%s: action %v", cs.name, a)
			}
		}
		if m.Link == "" && strings.Contains(string(body), "Action.OpenUrl") {
			t.Errorf("%s: an action without a link", cs.name)
		}
		grouped := m.Total > 1 || len(m.Alarms) > 1
		walkTeams(card.Body, func(n map[string]any) {
			switch n["type"] {
			case "TextBlock":
				if s, ok := n["text"].(string); !ok || s == "" || !utf8.ValidString(s) || strings.Contains(s, "\n") {
					t.Errorf("%s: text block %v", cs.name, n)
				}
				if n["wrap"] != true {
					t.Errorf("%s: a text block that does not wrap", cs.name)
				}
			case "FactSet":
				if grouped {
					t.Errorf("%s: a FactSet in a group", cs.name)
				}
				for _, f := range n["facts"].([]any) {
					fm := f.(map[string]any)
					if fm["title"] == "" || fm["value"] == "" {
						t.Errorf("%s: fact %v", cs.name, fm)
					}
				}
			}
		})
	}
}

func walkTeams(items []map[string]any, f func(map[string]any)) {
	for _, n := range items {
		f(n)
		if sub, ok := n["items"].([]any); ok {
			var next []map[string]any
			for _, s := range sub {
				next = append(next, s.(map[string]any))
			}
			walkTeams(next, f)
		}
	}
}

func TestTeamsLayout(t *testing.T) {
	ps := goldenPayloads()
	facts := func(m Message) []string {
		c, _ := parseTeams(t, teamsPayload(m))
		var out []string
		walkTeams(c.Attachments[0].Content.Body, func(n map[string]any) {
			if n["type"] == "FactSet" {
				for _, f := range n["facts"].([]any) {
					fm := f.(map[string]any)
					out = append(out, fm["title"].(string)+"="+fm["value"].(string))
				}
			}
		})
		return out
	}
	if got := strings.Join(facts(goldenMessage("opened", ps["opened"])), "|"); got != "Where=vdcm-lab-1 › Output TS 3|Services=News HD|Since=11:53 UTC · 7 min ago" {
		t.Errorf("opened facts = %q", got)
	}
	if got := strings.Join(facts(goldenMessage("resolved", ps["resolved"])), "|"); got != "Where=vdcm-lab-1 › Output TS 3|Services=News HD|Opened=11:53 UTC|Cleared=11:59 UTC|Duration=6 min" {
		t.Errorf("resolved facts = %q", got)
	}
	if got := facts(goldenMessage("grouped", ps["grouped"])); len(got) != 0 {
		t.Errorf("grouped facts = %q", got)
	}
	// A backup alarm: the place without the detail, the short detail in italic.
	m := goldenMessage("backup", chatBackupPayload())
	c, body := parseTeams(t, teamsPayload(m))
	if got := strings.Join(facts(m), "|"); !strings.HasPrefix(got, "Where=vdcm-lab-1 › SRT caller :55012|") || strings.Contains(got, "feed chain") {
		t.Errorf("backup facts = %q", got)
	}
	if !strings.Contains(string(body), `"text":"_Transcode Nova Tournament`) {
		t.Errorf("no italic detail: %s", body)
	}
	_ = c
}
