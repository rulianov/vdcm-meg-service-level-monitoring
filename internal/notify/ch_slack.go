package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

type slackSender struct {
	hc  *http.Client
	sec ChannelSecrets
}

func (s *slackSender) Send(ctx context.Context, m Message) (SendInfo, error) {
	body, _ := json.Marshal(slackPayload(m))
	return post(ctx, s.hc, s.sec, s.sec.WebhookURL, nil, body)
}

// Slack limits (Block Kit): a header is plain text of at most 150 characters, a section's text 3000 and a field 2000
// characters with at most 10 fields, a message 50 blocks. truncate counts bytes, which is the stricter measure. Text is cut
// before it is escaped, so an entity such as "&amp;" is never cut in half; escaping grows a character five times at most,
// and the raw limits below leave room for that.
const (
	slackHeaderMax    = 150
	slackNameMax      = 300 // raw characters of an alarm name in a section (at most 1500 once escaped)
	slackGroupRestMax = 200 // raw characters of the second line of a group section (name 1500 + this 1000 + the link stay under the 3000 of a section)
	slackFieldMax     = 350 // raw characters of a field value (at most 1750 once escaped)
	slackMaxFields    = 10
)

// slackLine is text for a place where it must stay on one line.
func slackLine(s string) string { return strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ") }

// slackLabel is the text of a link: escaped, and without "|", which would end the label of `<url|label>`.
func slackLabel(s string) string {
	s = strings.ReplaceAll(slackLine(s), "|", "¦")
	if s == "" {
		s = "(no name)"
	}
	return escSlack(s)
}

// chatURL makes a link safe for a button or a mrkdwn link: a space, "<", ">" and "|" would end or break it.
func chatURL(u string) string {
	return strings.NewReplacer("<", "%3C", ">", "%3E", "|", "%7C", " ", "%20", "\n", "", "\r", "").Replace(u)
}

// slackURL escapes a URL for `<url|label>`: "&" is written as an entity.
func slackURL(u string) string { return strings.ReplaceAll(chatURL(u), "&", "&amp;") }

// slackName is an alarm name for a section: bold, and linked to the alarm when it has a link.
func slackName(name, link string) string {
	label := slackLabel(truncate(slackLine(name), slackNameMax))
	if link == "" {
		return "*" + label + "*"
	}
	return "*<" + slackURL(link) + "|" + label + ">*"
}

func slackField(label, value string) map[string]any {
	return map[string]any{"type": "mrkdwn", "text": "*" + label + "*\n" + escSlack(truncate(slackLine(value), slackFieldMax))}
}

func slackSection(text string) map[string]any {
	return map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": text}}
}

func slackContext(text string) map[string]any {
	return map[string]any{"type": "context", "elements": []any{map[string]any{"type": "mrkdwn", "text": text}}}
}

// chatWhere is the place of an alarm for Slack and Teams: without the detail of a backup alarm, which gets a line of its own.
func chatWhere(l AlarmLine) string {
	if l.showsDetail() && l.Place != "" {
		return l.Place
	}
	return l.Where
}

// slackPayload is a Block Kit message; "text" is the fallback for notifications. Layout: a header block with the icon and
// the headline; one section per alarm (bold name linked to the alarm, fields for where, services and time; an italic
// context line with the short detail of a backup alarm); for a group a context line with the counts and a compact section
// per alarm; a context line with the rule and the sending time; a button when there is a link to open.
func slackPayload(m Message) map[string]any {
	fallback := m.Subject
	if fallback == "" {
		fallback = m.Title
	}
	fallback = escSlack(fallback)
	head := slackLine(strings.TrimSpace(m.Icon + " " + m.Headline))
	if m.Headline == "" {
		head = slackLine(m.Title)
	}
	blocks := []any{map[string]any{"type": "header", "text": map[string]any{"type": "plain_text", "text": truncate(head, slackHeaderMax), "emoji": true}}}

	grouped := m.Total > 1 || len(m.Alarms) > 1
	if m.Event == EventTest {
		blocks = append(blocks, slackSection("Your Slack channel works."))
	}
	if grouped {
		blocks = append(blocks, slackGroup(m)...)
	} else {
		for _, l := range m.Alarms {
			blocks = append(blocks, slackAlarm(m, l)...)
		}
	}
	if n := m.more(); n > 0 {
		blocks = append(blocks, slackContext(fmt.Sprintf("➕ %d more not listed", n)))
	}
	var foot []string
	if m.Rule != "" {
		foot = append(foot, "Rule: "+escSlack(truncate(slackLine(m.Rule), slackFieldMax)))
	}
	if !m.SentAt.IsZero() {
		foot = append(foot, "sent "+shortTS(m.SentAt, m.SentAt))
	}
	if len(foot) > 0 {
		blocks = append(blocks, slackContext(capitalize(strings.Join(foot, " · "))))
	}
	if m.Link != "" {
		btn := map[string]any{"type": "button", "text": map[string]any{"type": "plain_text", "text": chatLinkLabel(m, grouped)}, "url": chatURL(m.Link)}
		if strings.EqualFold(m.Severity, "critical") && m.Event != EventCleared && m.Event != EventTest {
			btn["style"] = "danger"
		} else {
			btn["style"] = "primary"
		}
		blocks = append(blocks, map[string]any{"type": "actions", "elements": []any{btn}})
	}
	return map[string]any{"text": fallback, "blocks": blocks}
}

// chatLinkLabel is the text of the button or action that opens the message's link.
func chatLinkLabel(m Message, grouped bool) string {
	switch {
	case m.Event == EventTest:
		return "Open notifications"
	case grouped:
		return "Open all alarms"
	}
	return "Open alarm"
}

// slackAlarm is the blocks of one alarm of a message about a single alarm.
func slackAlarm(m Message, l AlarmLine) []any {
	text := l.Icon + " " + slackName(l.Name, l.Link)
	if l.ClearedAt != nil {
		text += " _was " + escSlack(strings.ToLower(severityWord(l.Severity))) + "_"
	}
	var fields []any
	if w := chatWhere(l); w != "" {
		fields = append(fields, slackField("Where", w))
	}
	if s := l.servicesText(); s != "" {
		fields = append(fields, slackField("Services", s))
	}
	switch {
	case l.ClearedAt != nil:
		if !l.Since.IsZero() {
			fields = append(fields, slackField("Opened", shortTS(l.Since, m.SentAt)))
		}
		cleared := shortTS(*l.ClearedAt, m.SentAt)
		if l.DurationText != "" {
			cleared += " · lasted " + l.DurationText
		}
		fields = append(fields, slackField("Cleared", cleared))
	case !l.Since.IsZero():
		fields = append(fields, slackField("Since", strings.TrimSpace(chatSince(l, m))))
	}
	if len(fields) > slackMaxFields {
		fields = fields[:slackMaxFields]
	}
	sec := slackSection(strings.TrimSpace(text))
	if len(fields) > 0 {
		sec["fields"] = fields
	}
	out := []any{sec}
	if l.showsDetail() && l.DetailShort != "" {
		out = append(out, slackContext("_"+escSlack(l.DetailShort)+"_"))
	}
	return out
}

// chatSince is "11:53 UTC · 7 min ago" (the date is added when the alarm opened on another day).
func chatSince(l AlarmLine, m Message) string {
	if l.TimeText != "" {
		return l.TimeText
	}
	return shortTS(l.Since, m.SentAt)
}

// slackGroup is the blocks of a message about several alarms: the counts, then a compact section per alarm.
func slackGroup(m Message) []any {
	var out []any
	var counts []string
	for _, c := range m.Counts {
		counts = append(counts, fmt.Sprintf("%s %d %s", c.Icon, c.N, escSlack(c.Word)))
	}
	if len(counts) > 0 {
		out = append(out, slackContext(strings.Join(counts, " · ")))
	}
	sameName := true
	for _, l := range m.Alarms {
		if l.Name != m.Alarms[0].Name {
			sameName = false
		}
	}
	for _, l := range m.Alarms {
		// Alarms of one name: the header has the name, so the place leads and the services follow.
		lead, rest := l.Name, chatWhere(l)
		if sameName && l.Place != "" {
			lead, rest = l.Place, l.servicesText()
		} else if l.ClearedAt != nil && l.DurationText != "" {
			rest = strings.Join(nonEmpty(rest, "lasted "+l.DurationText), " · ")
		} else if l.AgeText != "" {
			rest = strings.Join(nonEmpty(rest, l.AgeText), " · ")
		}
		text := l.Icon + " " + slackName(lead, l.Link)
		if rest = slackLine(rest); rest != "" {
			text += "\n" + escSlack(truncate(rest, slackGroupRestMax))
		}
		out = append(out, slackSection(text))
	}
	return out
}
