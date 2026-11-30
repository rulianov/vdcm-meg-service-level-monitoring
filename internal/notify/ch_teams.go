package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type teamsSender struct {
	hc  *http.Client
	sec ChannelSecrets
}

func (t *teamsSender) Send(ctx context.Context, m Message) (SendInfo, error) {
	body, _ := json.Marshal(teamsPayload(m))
	return post(ctx, t.hc, t.sec, t.sec.WebhookURL, nil, body)
}

// teamsTextMax bounds one text of the card: Teams takes about 28 KB for a whole message.
const teamsTextMax = 250

// teamsText is a text for one line of the card, cut to a sensible length.
func teamsText(s string) string { return truncate(slackLine(s), teamsTextMax) }

// teamsStyle is the Container style of the card's header: attention for critical and major, warning for minor and warning,
// good for a resolved alarm and accent for the rest (info, test).
func teamsStyle(m Message) string {
	switch {
	case m.Event == EventCleared:
		return "good"
	case m.Event == EventTest:
		return "accent"
	case SeverityRank(m.Severity) >= SeverityRank("major"):
		return "attention"
	case SeverityRank(m.Severity) >= SeverityRank("minor"):
		return "warning"
	}
	return "accent"
}

func teamsFact(title, value string) map[string]any {
	return map[string]any{"title": title, "value": teamsText(value)}
}

func teamsBlock(text string, extra map[string]any) map[string]any {
	b := map[string]any{"type": "TextBlock", "text": text, "wrap": true}
	for k, v := range extra {
		b[k] = v
	}
	return b
}

// teamsPayload is the message the Workflows "post to a channel when a webhook request is received" trigger takes: an
// Adaptive Card 1.4 in an attachment. Layout: a header Container in the colour of the severity with the headline and a
// subtle line with the rule and the sending time; one Container per alarm (a bold name, a FactSet, the short detail of a
// backup alarm in italic); a group lists compact lines instead of FactSets; a button when there is a link to open.
func teamsPayload(m Message) map[string]any {
	head := slackLine(strings.TrimSpace(m.Icon + " " + m.Headline))
	if m.Headline == "" {
		head = slackLine(m.Title)
	}
	header := []any{teamsBlock(truncate(head, teamsTextMax), map[string]any{"weight": "Bolder", "size": "Medium"})}
	var foot []string
	if m.Rule != "" {
		foot = append(foot, "Rule: "+teamsText(m.Rule))
	}
	if !m.SentAt.IsZero() {
		foot = append(foot, "sent "+shortTS(m.SentAt, m.SentAt))
	}
	if len(foot) > 0 {
		header = append(header, teamsBlock(capitalize(strings.Join(foot, " · ")), map[string]any{"isSubtle": true, "size": "Small", "spacing": "None"}))
	}
	body := []any{map[string]any{"type": "Container", "style": teamsStyle(m), "bleed": true, "items": header}}

	grouped := m.Total > 1 || len(m.Alarms) > 1
	if m.Event == EventTest {
		body = append(body, teamsBlock("Your Teams channel works.", nil))
	}
	if grouped {
		body = append(body, teamsGroup(m)...)
	} else {
		for _, l := range m.Alarms {
			body = append(body, teamsAlarm(m, l))
		}
	}
	if n := m.more(); n > 0 {
		body = append(body, teamsBlock(fmt.Sprintf("➕ %d more not listed", n), map[string]any{"isSubtle": true}))
	}
	card := map[string]any{
		"$schema": "http://adaptivecards.io/schemas/adaptive-card.json", "type": "AdaptiveCard", "version": "1.4", "body": body,
		"msteams": map[string]any{"width": "Full"},
	}
	if m.Subject != "" {
		card["fallbackText"] = m.Subject
	}
	if m.Link != "" {
		card["actions"] = []any{map[string]any{"type": "Action.OpenUrl", "title": chatLinkLabel(m, grouped), "url": chatURL(m.Link), "style": "positive"}}
	}
	return map[string]any{"type": "message", "attachments": []any{map[string]any{
		"contentType": "application/vnd.microsoft.card.adaptive", "contentUrl": nil, "content": card}}}
}

// teamsAlarm is the Container of one alarm of a message about a single alarm.
func teamsAlarm(m Message, l AlarmLine) map[string]any {
	name := strings.TrimSpace(l.Icon + " " + teamsText(l.Name))
	if l.ClearedAt != nil {
		name += " (was " + strings.ToLower(severityWord(l.Severity)) + ")"
	}
	items := []any{teamsBlock(name, map[string]any{"weight": "Bolder"})}
	var facts []any
	if w := chatWhere(l); w != "" {
		facts = append(facts, teamsFact("Where", w))
	}
	if s := l.servicesText(); s != "" {
		facts = append(facts, teamsFact("Services", s))
	}
	switch {
	case l.ClearedAt != nil:
		if !l.Since.IsZero() {
			facts = append(facts, teamsFact("Opened", shortTS(l.Since, m.SentAt)))
		}
		facts = append(facts, teamsFact("Cleared", shortTS(*l.ClearedAt, m.SentAt)))
		if l.DurationText != "" {
			facts = append(facts, teamsFact("Duration", l.DurationText))
		}
	case !l.Since.IsZero():
		facts = append(facts, teamsFact("Since", chatSince(l, m)))
	}
	if len(facts) > 0 {
		items = append(items, map[string]any{"type": "FactSet", "facts": facts})
	}
	if l.showsDetail() && l.DetailShort != "" {
		items = append(items, teamsBlock("_"+l.DetailShort+"_", map[string]any{"isSubtle": true, "size": "Small"}))
	}
	return map[string]any{"type": "Container", "separator": true, "items": items}
}

// teamsGroup is the blocks of a message about several alarms: the counts, then one compact line per alarm.
func teamsGroup(m Message) []any {
	var out []any
	var counts []string
	for _, c := range m.Counts {
		counts = append(counts, fmt.Sprintf("%s %d %s", c.Icon, c.N, c.Word))
	}
	if len(counts) > 0 {
		out = append(out, teamsBlock(strings.Join(counts, " · "), map[string]any{"isSubtle": true}))
	}
	sameName := true
	for _, l := range m.Alarms {
		if l.Name != m.Alarms[0].Name {
			sameName = false
		}
	}
	var items []any
	for _, l := range m.Alarms {
		lead, rest := l.Name, chatWhere(l)
		if sameName && l.Place != "" {
			lead, rest = l.Place, l.servicesText()
		} else if l.ClearedAt != nil && l.DurationText != "" {
			rest = strings.Join(nonEmpty(rest, "lasted "+l.DurationText), " · ")
		} else if l.AgeText != "" {
			rest = strings.Join(nonEmpty(rest, l.AgeText), " · ")
		}
		text := l.Icon + " " + teamsText(lead)
		if rest = teamsText(rest); rest != "" {
			text += " · " + rest
		}
		items = append(items, teamsBlock(truncate(text, 2*teamsTextMax), map[string]any{"spacing": "Small"}))
	}
	if len(items) > 0 {
		out = append(out, map[string]any{"type": "Container", "separator": true, "items": items})
	}
	return out
}
