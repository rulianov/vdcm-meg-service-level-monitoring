package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"
)

type telegramSender struct {
	hc     *http.Client
	sec    ChannelSecrets
	chatID string
	base   string
}

// Telegram limits and layout (docs/DESIGN_NOTIFICATIONS.md, Telegram). A phone shows about 38 characters of a line of
// this font without wrapping.
const (
	tgGuard      = 4000 // Telegram allows 4096; the HTML path stays below this, and a longer message is sent as plain text
	tgMaxListed  = 5    // alarms a Telegram message lists; the rest is "➕ N more"
	tgPlaceWidth = 38   // a place longer than this is split into the vDCM and the entity
	tgNameMax    = 120  // clip of a headline
	tgPartMax    = 70   // clip of a place part, a rule, a service list
	tgItemMax    = 44   // clip of an item of a group
)

// telegramStage says what the next request of Send looks like. A request that Telegram answers with 400 and a known
// reason is repeated once in the next stage.
type telegramStage int

const (
	tgStageButton telegramStage = iota // HTML text and the inline keyboard
	tgStageLink                        // HTML text with the link inside, no keyboard (Telegram refused the button's URL)
	tgStagePlain                       // m.Text() without a parse mode (Telegram refused the entities)
)

func (t *telegramSender) Send(ctx context.Context, m Message) (SendInfo, error) {
	base := strings.TrimRight(t.base, "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	target := base + "/bot" + t.sec.BotToken + "/sendMessage"
	text, markup := telegramMessage(m)
	stage := tgStageButton
	for {
		req := map[string]any{"chat_id": t.chatID, "disable_web_page_preview": true}
		if stage == tgStagePlain {
			req["text"] = truncate(m.Text(), tgGuard)
		} else {
			body, html := telegramFit(text, m)
			req["text"] = body
			if html {
				req["parse_mode"] = "HTML"
			}
			if markup != nil {
				req["reply_markup"] = markup
			}
		}
		body, _ := json.Marshal(req)
		info, err := post(ctx, t.hc, t.sec, target, nil, body)
		if err == nil || info.HTTPStatus != http.StatusBadRequest || stage == tgStagePlain {
			return info, err
		}
		why := strings.ToLower(err.Error()) // post has scrubbed the bot token from it
		switch {
		case strings.Contains(why, "can't parse entities"):
			stage, markup = tgStagePlain, nil
		case stage == tgStageButton && markup != nil:
			// Telegram refuses a button whose address it does not accept (a local or private host) and words that in more
			// than one way; a 400 means nothing was delivered, so the link goes into the text, as it always did.
			text, markup = telegramRender(m, true)
			stage = tgStageLink
		default:
			return info, err
		}
	}
}

// telegramFit is the last resort against Telegram's 4096-character limit: a longer HTML text cannot be cut (the cut
// would leave a tag open and Telegram would refuse it), so the message is sent as the plain text, cut. html says whether
// the returned text is the HTML one.
func telegramFit(text string, m Message) (out string, html bool) {
	if len(text) > tgGuard {
		return truncate(m.Text(), tgGuard), false
	}
	return text, true
}

// telegramMessage lays a message out for Telegram: HTML text (only b, i, code and a) and the inline keyboard with one
// button that opens the alarm (nil when the message has no link).
func telegramMessage(m Message) (text string, markup any) { return telegramRender(m, false) }

// telegramRender is telegramMessage; with inlineLink the link is a line of the text instead of the button.
func telegramRender(m Message, inlineLink bool) (string, any) {
	var b strings.Builder
	line := func(s string) {
		if s != "" {
			b.WriteString(s)
			b.WriteByte('\n')
		}
	}
	switch {
	case m.Event == EventTest:
		telegramTest(m, line)
	case m.Total == 1 && len(m.Alarms) == 1:
		telegramSingle(m, line)
	case len(m.Alarms) > 0:
		telegramGroup(m, line)
	default:
		line(m.Icon + " <b>" + tgText(m.Headline, tgNameMax) + "</b>")
	}
	if m.Rule != "" {
		line("Rule: " + tgText(m.Rule, tgPartMax))
	}
	var markup any
	if m.Link != "" {
		label := telegramButtonLabel(m)
		if inlineLink {
			line(`🔗 <a href="` + tgAttr(m.Link) + `">` + label + `</a>`)
		} else {
			markup = map[string]any{"inline_keyboard": [][]map[string]string{{{"text": label, "url": m.Link}}}}
		}
	}
	return strings.TrimRight(b.String(), "\n"), markup
}

func telegramButtonLabel(m Message) string {
	switch {
	case m.Event == EventTest:
		return "Open notifications"
	case m.Total > 1:
		return "Open all alarms"
	}
	return "Open alarm"
}

// telegramTest is the test notification: the channel works, and where the sample alarm would be.
func telegramTest(m Message, line func(string)) {
	line("🧪 <b>Test notification</b>")
	line("Your Telegram channel works.")
	if len(m.Alarms) > 0 {
		tgPlace(m.Alarms[0], line)
	}
}

// telegramSingle is one alarm: opened, resolved, still open or flapping.
func telegramSingle(m Message, line func(string)) {
	l := m.Alarms[0]
	line(m.Icon + " <b>" + tgText(m.Headline, tgNameMax) + "</b>")
	sev := severityWord(l.Severity)
	switch m.Event {
	case EventCleared:
		tgPlace(l, line)
		if l.DurationText != "" && l.ClearedAt != nil {
			line("⏱ Resolved after " + escHTML(l.DurationText) + " (was " + sev + ")")
		} else {
			line("⏱ Resolved (was " + sev + ")")
		}
		if span, _, _ := strings.Cut(l.TimeText, " · "); span != "" { // "11:53–11:59 UTC"; the duration is above
			line("🕐 " + escHTML(span))
		}
	case EventRepeat:
		sub := l.Icon + " " + sev
		if l.DurationText != "" {
			sub += " · for " + l.DurationText
		}
		line(escHTML(sub))
		tgPlace(l, line)
		if !l.Since.IsZero() {
			line("🕐 since " + escHTML(shortTS(l.Since, m.SentAt)))
		}
	case EventFlapping:
		sub := l.Icon + " " + sev + " · up and down"
		if !l.Since.IsZero() {
			sub += " since " + shortTS(l.Since, m.SentAt)
		}
		line(escHTML(sub))
		tgPlace(l, line)
	default: // opened
		tgPlace(l, line)
		if s := l.servicesText(); s != "" {
			line("📺 " + tgText(s, tgPartMax))
		}
		if l.TimeText != "" {
			line("🕐 " + escHTML(l.TimeText))
		}
	}
	if l.DetailShort != "" { // a backup alarm: what is wrong, shortened; the full text is in the other channels
		line("<i>" + tgText(l.DetailShort, 160) + "</i>")
	}
}

// telegramGroup is a group of alarms: the header says how many, at most tgMaxListed are listed, the rest is "➕ N more".
// Alarms of one name are collapsed into the header and listed by their place; others are listed with their name.
func telegramGroup(m Message, line func(string)) {
	shown := m.Alarms
	if len(shown) > tgMaxListed {
		shown = shown[:tgMaxListed]
	}
	counts := tgCounts(m.Counts)
	lead := ""
	if m.Event != EventOpen {
		lead = m.EventWord + " · "
	}
	// BuildMessage writes "N × name" into the headline of a group that has one name only.
	first := m.Alarms[0].Name
	sameName := strings.HasSuffix(m.Headline, fmt.Sprintf("%d × %s", m.Total, first))
	mixedSev := len(counts) > 1
	if !sameName {
		head := m.Icon + " <b>" + lead + fmt.Sprintf("%d alarms", m.Total) + "</b>"
		if mixedSev {
			head += " · " + strings.Join(counts, " · ")
		}
		line(head)
		for _, l := range shown {
			line(l.Icon + " " + tgText(l.Name, tgItemMax))
			if s := tgPlaceShort(l); s != "" {
				line("    <code>" + escHTML(clipRunes(s, tgItemMax)) + "</code>")
			}
		}
	} else {
		line(m.Icon + " <b>" + lead + fmt.Sprintf("%d × ", m.Total) + tgText(first, tgNameMax-20) + "</b>")
		sub := severityWord(m.Severity)
		if mixedSev {
			sub = strings.Join(counts, " · ")
		}
		line(escHTML(sub + tgGroupPhrase(m)))
		for _, l := range shown {
			mark := "📍"
			if mixedSev {
				mark = l.Icon
			}
			line(tgItem(mark+" ", l))
		}
	}
	if n := m.Total - len(shown); n > 0 {
		line(fmt.Sprintf("➕ %d more", n))
	}
}

// tgGroupPhrase is what the second line of a same-name group says after the severity: " · opened 7 min ago".
func tgGroupPhrase(m Message) string {
	oldest := m.Alarms[0]
	for _, l := range m.Alarms {
		if l.Age > oldest.Age {
			oldest = l
		}
	}
	switch m.Event {
	case EventCleared:
		return " · resolved"
	case EventRepeat:
		if oldest.DurationText != "" {
			return " · open for " + oldest.DurationText
		}
		return " · still open"
	case EventFlapping:
		return " · up and down"
	}
	if oldest.AgeText != "" {
		return " · opened " + oldest.AgeText
	}
	return " · opened"
}

// tgPlaceShort is "entity · vdcm", the place of an alarm in a group ("" when it has neither).
func tgPlaceShort(l AlarmLine) string {
	return strings.Join(nonEmpty(tgClean(l.Entity), tgClean(l.VDCM)), " · ")
}

// tgItem is the line of an alarm in a group of one name: its place in <code> after prefix. It is never empty.
func tgItem(prefix string, l AlarmLine) string {
	s := tgPlaceShort(l)
	if s == "" {
		s = tgClean(l.DetailShort)
	}
	if s == "" {
		s = tgClean(l.Name)
	}
	if s == "" {
		s = "alarm"
	}
	return prefix + "<code>" + escHTML(clipRunes(s, tgItemMax)) + "</code>"
}

// tgPlace is the place line of an alarm: "📍 vdcm › entity" in <code>, on two lines when it is wider than a phone line.
func tgPlace(l AlarmLine, line func(string)) {
	vdcm, entity := tgClean(l.VDCM), tgClean(l.Entity)
	switch {
	case vdcm == "" && entity == "":
		if p := tgClean(l.Place); p != "" {
			line("📍 <code>" + escHTML(clipRunes(p, tgPartMax)) + "</code>")
		}
	case vdcm == "" || entity == "" || utf8.RuneCountInString(vdcm+" › "+entity) <= tgPlaceWidth:
		line("📍 <code>" + escHTML(clipRunes(strings.Join(nonEmpty(vdcm, entity), " › "), tgPartMax)) + "</code>")
	default:
		line("📍 <code>" + escHTML(clipRunes(vdcm, tgPartMax)) + "</code>")
		line("    <code>" + escHTML(clipRunes(entity, tgPartMax)) + "</code>")
	}
}

// tgCounts is "🔴 3", "🟠 5": the counts of a message, one per icon (minor and warning share one).
func tgCounts(cs []SevCount) []string {
	var icons []string
	n := map[string]int{}
	for _, c := range cs {
		if _, seen := n[c.Icon]; !seen {
			icons = append(icons, c.Icon)
		}
		n[c.Icon] += c.N
	}
	out := make([]string, 0, len(icons))
	for _, i := range icons {
		out = append(out, fmt.Sprintf("%s %d", i, n[i]))
	}
	return out
}

// tgClean is s on one line, valid UTF-8, without the spaces around it.
func tgClean(s string) string {
	return strings.Join(strings.Fields(strings.ToValidUTF8(s, "")), " ")
}

// tgText is data for a text node: on one line, cut to max characters, escaped.
func tgText(s string, max int) string { return escHTML(clipRunes(tgClean(s), max)) }

// tgAttr is a URL for a double-quoted attribute.
func tgAttr(u string) string { return escHTML(strings.ReplaceAll(strings.TrimSpace(u), `"`, "%22")) }
