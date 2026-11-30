package notify

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

const telegramTestToken = "123456789:AAH-abcdefghijklmnopqrstuvwxyz0123"

var (
	tgTagRe    = regexp.MustCompile(`^</?(b|i|code)>|^<a href="[^"<>]*">|^</a>`)
	tgEntityRe = regexp.MustCompile(`^&(amp|lt|gt);`)
	tgMoreRe   = regexp.MustCompile(`^➕ (\d+) more$`)
)

// checkTelegramHTML checks text against the rules of Telegram's HTML parse mode as the notifier uses it: only b, i, code
// and a (with an href), balanced and not interleaved, no raw < > & outside tags and entities, valid UTF-8.
func checkTelegramHTML(t *testing.T, text string) {
	t.Helper()
	if !utf8.ValidString(text) {
		t.Error("invalid UTF-8")
	}
	var open []string
	for i := 0; i < len(text); {
		rest := text[i:]
		switch rest[0] {
		case '<':
			tag := tgTagRe.FindString(rest)
			if tag == "" {
				t.Errorf("raw or unknown tag at %q", clip(rest, 40))
				return
			}
			name := strings.Trim(strings.SplitN(strings.TrimPrefix(tag, "<"), " ", 2)[0], "/>")
			if strings.HasPrefix(tag, "</") {
				if len(open) == 0 || open[len(open)-1] != name {
					t.Errorf("closing %s with %v open", tag, open)
					return
				}
				open = open[:len(open)-1]
			} else {
				open = append(open, name)
			}
			if name == "a" && !strings.HasPrefix(tag, "</") {
				checkTelegramAttr(t, tag)
			}
			i += len(tag)
		case '>':
			t.Errorf("raw > at %q", clip(text[max(0, i-20):], 40))
			return
		case '&':
			e := tgEntityRe.FindString(rest)
			if e == "" {
				t.Errorf("raw & at %q", clip(rest, 40))
				return
			}
			i += len(e)
		default:
			i++
		}
	}
	if len(open) != 0 {
		t.Errorf("unclosed tags %v", open)
	}
}

func checkTelegramAttr(t *testing.T, tag string) {
	t.Helper()
	v := strings.TrimSuffix(strings.TrimPrefix(tag, `<a href="`), `">`)
	if strings.Contains(strings.NewReplacer("&amp;", "", "&lt;", "", "&gt;", "").Replace(v), "&") {
		t.Errorf("raw & in href %q", v)
	}
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// visible is the text of a line of Telegram HTML as the reader sees it.
func visible(line string) string {
	s := regexp.MustCompile(`</?(b|i|code|a)[^>]*>`).ReplaceAllString(line, "")
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&").Replace(s)
}

// oddFields are names, entities and subjects that try to break the markup or the limits.
func oddField(i int) string {
	return []string{
		`<b>&"'`,
		`</b></code><a href="x">`,
		"line one\nline two\r\n\ttab",
		"🔴🟠🟡 emoji 🧪 日本語 ‮ rtl",
		strings.Repeat("N", 5000),
		strings.Repeat("a <b> & ", 700),
		"\xff\xfe invalid utf-8 \xc3",
		"",
		" ",
	}[i%9]
}

func oddAlarm(i int, sev string, odd bool) AlarmFacts {
	a := goldenAlarm(1000+i, "Output bitrate zero", sev)
	if !odd {
		a.EntityName = fmt.Sprintf("Output TS %d", i)
		return a
	}
	a.Name = oddField(i)
	a.EntityName = oddField(i + 1)
	a.EntityNet = oddField(i + 2)
	a.VDCMName = oddField(i + 3)
	a.Subject = oddField(i + 4)
	if i%3 == 0 {
		a.Category = "redundancy"
		a.Name = "redundancy_lost"
		a.Subject = "Backup lost: " + oddField(i+5)
	}
	a.Services = []ServiceRef{{Name: oddField(i + 6)}, {Name: oddField(i + 7)}, {Name: "x"}, {Name: "y"}}
	return a
}

var telegramEvents = []Event{EventOpen, EventCleared, EventRepeat, EventFlapping, EventTest}

func TestTelegramProperties(t *testing.T) {
	sevs := []string{"critical", "major", "minor", "warning", "info"}
	for _, ev := range telegramEvents {
		for _, n := range []int{1, 2, 14, 300} {
			for _, odd := range []bool{false, true} {
				for _, mixed := range []bool{false, true} {
					for _, base := range []string{"https://monitor.example.com", "", `https://m.example/a"b&c<d>`} {
						name := fmt.Sprintf("%s/%d/odd=%v/mixed=%v/base=%q", ev, n, odd, mixed, clip(base, 12))
						p := DeliveryPayload{Rule: "Critical to NOC", Event: ev, Total: n}
						if odd {
							p.Rule = oddField(4)
						}
						end := goldenNow.Add(-2 * time.Minute)
						for i := 0; i < n; i++ {
							sev := "critical"
							if mixed {
								sev = sevs[i%len(sevs)]
							}
							a := oddAlarm(i, sev, odd)
							if !mixed && odd {
								a.Name = oddField(4)
							}
							if ev == EventCleared {
								a.ClearedAt = &end
							}
							p.Alarms = append(p.Alarms, a)
						}
						if n == 300 { // the payload keeps 100 alarms, Total keeps the count
							p.Alarms = p.Alarms[:MaxPayloadAlarms]
						}
						m := BuildMessage("d", p, base, goldenNow)
						for _, inline := range []bool{false, true} {
							text, markup := telegramRender(m, inline)
							checkTelegramMessage(t, name, m, text, markup, inline)
						}
					}
				}
			}
		}
	}
}

func checkTelegramMessage(t *testing.T, name string, m Message, text string, markup any, inline bool) {
	t.Helper()
	fail := func(f string, a ...any) {
		t.Helper()
		t.Errorf("%s (inline=%v): %s\n%s", name, inline, fmt.Sprintf(f, a...), clip(text, 1500))
	}
	if text == "" || strings.TrimSpace(text) != text {
		fail("empty or padded text")
	}
	if utf8.RuneCountInString(text) > 4096 {
		fail("%d characters", utf8.RuneCountInString(text))
	}
	if len(text) > tgGuard {
		fail("%d bytes: the HTML path would fall back to plain text", len(text))
	}
	if body, html := telegramFit(text, m); !html || body != text {
		fail("telegramFit gave up")
	}
	checkTelegramHTML(t, text)

	lines := strings.Split(text, "\n")
	listed, moreLines := m.Total, 0
	for _, l := range lines {
		v := visible(l)
		if strings.TrimSpace(v) == "" {
			fail("blank line %q", l)
		}
		for _, bullet := range []string{"📍 ", "📺 ", "🕐 ", "⏱ ", "➕ ", "Rule: ", "🔗 "} {
			if strings.HasPrefix(v, bullet) && strings.TrimSpace(strings.TrimPrefix(v, bullet)) == "" {
				fail("empty bullet %q", l)
			}
		}
		if strings.HasPrefix(l, "    ") && strings.TrimSpace(v) == "" {
			fail("empty indented line")
		}
		if mm := tgMoreRe.FindStringSubmatch(l); mm != nil {
			var more int
			fmt.Sscan(mm[1], &more)
			listed, moreLines = m.Total-more, moreLines+1
		}
	}
	grouped := m.Event != EventTest && m.Total > 1
	if grouped {
		if len(lines) > 22 {
			fail("%d lines", len(lines))
		}
		if listed > tgMaxListed || listed < 1 {
			fail("%d alarms listed", listed)
		}
		if (m.Total > tgMaxListed) != (moreLines == 1) || moreLines > 1 {
			fail("'➕ N more' lines: %d for %d alarms", moreLines, m.Total)
		}
	}

	// The link: a button, or (inline) a text link; exactly when the message has one; never both.
	hasA := strings.Contains(text, "<a ")
	switch {
	case m.Link == "":
		if markup != nil || hasA {
			fail("a link without a link: markup=%v a=%v", markup, hasA)
		}
	case inline:
		if markup != nil || strings.Count(text, "<a ") != 1 || !strings.Contains(text, `<a href="`+tgAttr(m.Link)+`">`) {
			fail("inline link missing or doubled")
		}
	default:
		kb, _ := markup.(map[string]any)["inline_keyboard"].([][]map[string]string)
		if hasA || len(kb) != 1 || len(kb[0]) != 1 || kb[0][0]["url"] != m.Link || kb[0][0]["text"] != telegramButtonLabel(m) {
			fail("button missing or wrong: %v", markup)
		}
		if b, err := json.Marshal(markup); err != nil || !strings.Contains(string(b), `"inline_keyboard"`) {
			fail("markup does not marshal")
		}
	}
}

// Lines of the layouts that matter on a phone stay within about 38 characters (the backup detail is the one long line).
func TestTelegramGoldenLinesFitAPhone(t *testing.T) {
	for name, p := range telegramGoldenPayloads() {
		text, _ := telegramMessage(goldenMessage(name, p))
		for _, l := range strings.Split(text, "\n") {
			if strings.HasPrefix(l, "<i>") {
				continue
			}
			if w := utf8.RuneCountInString(visible(l)); w > 42 {
				t.Errorf("%s: %d characters: %q", name, w, l)
			}
		}
	}
}

func TestTelegramLayoutRules(t *testing.T) {
	ps := telegramGoldenPayloads()
	text := func(name string) string {
		s, _ := telegramMessage(goldenMessage(name, ps[name]))
		return s
	}
	// A place wider than a phone line is split into the vDCM and the entity; a short one stays on one line.
	if got := text("long-place"); !strings.Contains(got, "📍 <code>vdcm-production-site-2</code>\n    <code>Output TS Eurosprint 3 HD (net :34004)</code>\n") {
		t.Errorf("long place:\n%s", got)
	}
	if got := text("opened"); !strings.Contains(got, "📍 <code>vdcm-lab-1 › Output TS 3</code>\n") {
		t.Errorf("short place:\n%s", got)
	}
	// The name of a group of one name is in the header only.
	if got := text("grouped14"); strings.Count(got, "Output bitrate zero") != 1 || strings.Count(got, "📍") != 5 || !strings.Contains(got, "➕ 9 more") {
		t.Errorf("grouped14:\n%s", got)
	}
	// Opened alarm: the stream ID of an SRT leg never shows (the facts have no such field); the detail is italic and short.
	if got := text("backup-lost"); !strings.Contains(got, "<i>Transcode Nova Tournament") || strings.Contains(got, "feed chain") || strings.Contains(got, "Service The Gold Plaza:") {
		t.Errorf("backup-lost:\n%s", got)
	}
	// Buttons: the label follows the message.
	for name, want := range map[string]string{"opened": "Open alarm", "resolved": "Open alarm", "grouped14": "Open all alarms", "grouped-mixed": "Open all alarms", "test": "Open notifications"} {
		_, markup := telegramMessage(goldenMessage(name, ps[name]))
		kb := markup.(map[string]any)["inline_keyboard"].([][]map[string]string)
		if kb[0][0]["text"] != want {
			t.Errorf("%s: button %q, want %q", name, kb[0][0]["text"], want)
		}
	}
	// No base URL: no button and no link.
	m := BuildMessage("d", ps["opened"], "", goldenNow)
	if s, markup := telegramMessage(m); markup != nil || strings.Contains(s, "<a ") {
		t.Errorf("a link without a base URL: %v\n%s", markup, s)
	}
}

func TestTelegramEscapesTheLink(t *testing.T) {
	m := goldenMessage("opened", telegramGoldenPayloads()["opened"])
	m.Link = `https://m.example/a?x="1"&y=<2>`
	s, markup := telegramRender(m, true)
	if !strings.Contains(s, `<a href="https://m.example/a?x=%221%22&amp;y=&lt;2&gt;">Open alarm</a>`) || markup != nil {
		t.Errorf("inline link:\n%s", s)
	}
	checkTelegramHTML(t, s)
}

// ---- sending -------------------------------------------------------------------------------------------------------

type tgReply struct {
	status int
	body   string
}

// scriptedTelegram answers the requests in order (the last reply repeats) and records their JSON bodies.
func scriptedTelegram(t *testing.T, replies ...tgReply) (*httptest.Server, func() []map[string]any) {
	t.Helper()
	var mu sync.Mutex
	var got []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var req map[string]any
		_ = json.Unmarshal(b, &req)
		mu.Lock()
		i := len(got)
		got = append(got, req)
		mu.Unlock()
		if i >= len(replies) {
			i = len(replies) - 1
		}
		w.WriteHeader(replies[i].status)
		_, _ = io.WriteString(w, replies[i].body)
	}))
	t.Cleanup(srv.Close)
	return srv, func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return append([]map[string]any(nil), got...)
	}
}

func telegramSenderFor(t *testing.T, srv *httptest.Server) Sender {
	t.Helper()
	s, err := Factory{Guard: devGuard, TelegramBase: srv.URL}.New(TypeTelegram, ChannelConfig{ChatID: "42"}, ChannelSecrets{BotToken: telegramTestToken})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

var (
	okReply     = tgReply{200, `{"ok":true}`}
	buttonReply = tgReply{400, `{"ok":false,"error_code":400,"description":"Bad Request: BUTTON_URL_INVALID"}`}
	parseReply  = tgReply{400, `{"ok":false,"error_code":400,"description":"Bad Request: can't parse entities: Unsupported start tag \"x\" at byte offset 4"}`}
)

func TestTelegramButtonURLInvalidResendsWithALinkInTheText(t *testing.T) {
	srv, reqs := scriptedTelegram(t, buttonReply, okReply)
	m := goldenMessage("opened", telegramGoldenPayloads()["opened"])
	if _, err := telegramSenderFor(t, srv).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	got := reqs()
	if len(got) != 2 {
		t.Fatalf("%d requests, want 2", len(got))
	}
	first, second := got[0], got[1]
	if _, has := first["reply_markup"]; !has || first["parse_mode"] != "HTML" {
		t.Errorf("first request: %v", first)
	}
	if _, has := second["reply_markup"]; has || second["parse_mode"] != "HTML" || second["disable_web_page_preview"] != true || second["chat_id"] != "42" {
		t.Errorf("second request keeps the button or lost its mode: %v", second)
	}
	text, _ := second["text"].(string)
	if !strings.Contains(text, `<a href="`+m.Link+`">Open alarm</a>`) || !strings.HasPrefix(text, first["text"].(string)) {
		t.Errorf("second text:\n%s", text)
	}
	checkTelegramHTML(t, text)
}

func TestTelegramCantParseEntitiesResendsAsPlainText(t *testing.T) {
	srv, reqs := scriptedTelegram(t, parseReply, okReply)
	m := goldenMessage("opened", telegramGoldenPayloads()["opened"])
	if _, err := telegramSenderFor(t, srv).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	got := reqs()
	if len(got) != 2 {
		t.Fatalf("%d requests, want 2", len(got))
	}
	second := got[1]
	if _, has := second["parse_mode"]; has {
		t.Errorf("plain resend has a parse mode: %v", second)
	}
	if _, has := second["reply_markup"]; has {
		t.Errorf("plain resend has a button: %v", second)
	}
	if second["text"] != m.Text() {
		t.Errorf("plain text = %q", second["text"])
	}
}

func TestTelegramRetriesAreBoundedAndOnlyForKnownReasons(t *testing.T) {
	m := goldenMessage("opened", telegramGoldenPayloads()["opened"])
	send := func(replies ...tgReply) (int, error) {
		srv, reqs := scriptedTelegram(t, replies...)
		_, err := telegramSenderFor(t, srv).Send(context.Background(), m)
		return len(reqs()), err
	}
	// The button is refused, then the entities: three requests, the last one plain.
	if n, err := send(buttonReply, parseReply, okReply); n != 3 || err != nil {
		t.Errorf("button then parse: %d requests, err %v", n, err)
	}
	// A plain resend that fails too is the end.
	if n, err := send(parseReply); n != 2 || err == nil {
		t.Errorf("parse forever: %d requests, err %v", n, err)
	}
	// Whatever way Telegram words the refusal of the button, the link goes into the text once (a 400 delivered nothing);
	// a 400 on that second try is final, as are other statuses.
	other := tgReply{400, `{"ok":false,"error_code":400,"description":"Bad Request: chat not found"}`}
	if n, err := send(other, okReply); n != 2 || err != nil {
		t.Errorf("a 400 with a button: %d requests, err %v", n, err)
	}
	if n, err := send(other, other, okReply); n != 2 || err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Errorf("chat not found twice: %d requests, err %v", n, err)
	}
	wrong := tgReply{400, `{"ok":false,"error_code":400,"description":"Bad Request: inline keyboard button URL 'https://192.0.2.105:8080/alarms' is invalid: Wrong HTTP URL"}`}
	if n, err := send(wrong, okReply); n != 2 || err != nil {
		t.Errorf("wrong HTTP URL wording: %d requests, err %v", n, err)
	}
	if n, err := send(tgReply{403, `{"description":"Forbidden: bot was blocked by the user"}`}, okReply); n != 1 || err == nil {
		t.Errorf("403: %d requests, err %v", n, err)
	}
	if n, err := send(tgReply{500, "boom"}, okReply); n != 1 || err == nil {
		t.Errorf("500: %d requests, err %v", n, err)
	}
	if n, err := send(okReply); n != 1 || err != nil {
		t.Errorf("ok: %d requests, err %v", n, err)
	}
	// A message without a link has no button to be refused.
	m.Link = ""
	if n, err := send(buttonReply, okReply); n != 1 || err == nil {
		t.Errorf("button reason without a button: %d requests, err %v", n, err)
	}
}

// Whatever Telegram answers, however often the send is repeated, the bot token is not in the error.
func TestTelegramErrorsNeverContainTheBotToken(t *testing.T) {
	m := goldenMessage("opened", telegramGoldenPayloads()["opened"])
	echo := func(d string) tgReply {
		return tgReply{400, fmt.Sprintf(`{"ok":false,"error_code":400,"description":"%s /bot%s/sendMessage"}`, d, telegramTestToken)}
	}
	for name, replies := range map[string][]tgReply{
		"plain 400":      {echo("Bad Request: nope")},
		"button, parse":  {{400, strings.Replace(buttonReply.body, "}", ` /bot`+telegramTestToken+`"}`, 1)}, echo("Bad Request: can't parse entities")},
		"parse forever":  {echo("Bad Request: can't parse entities")},
		"server error":   {{500, "oops " + telegramTestToken}},
		"token only":     {{400, telegramTestToken}},
		"rate limited":   {{429, `{"parameters":{"retry_after":3},"description":"` + telegramTestToken + `"}`}},
		"button forever": {echo("Bad Request: BUTTON_URL_INVALID")},
	} {
		srv, _ := scriptedTelegram(t, replies...)
		_, err := telegramSenderFor(t, srv).Send(context.Background(), m)
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		if strings.Contains(err.Error(), telegramTestToken) || strings.Contains(err.Error(), "AAH-abcdef") {
			t.Errorf("%s: the error contains the token: %v", name, err)
		}
	}
	// A refused connection: the URL of the request, which holds the token, is not in the error either.
	srv, _ := scriptedTelegram(t, okReply)
	s := telegramSenderFor(t, srv)
	srv.Close()
	if _, err := s.Send(context.Background(), m); err == nil || strings.Contains(err.Error(), telegramTestToken) {
		t.Errorf("connection error: %v", err)
	}
}

// The request carries the HTML text, the parse mode and the keyboard.
func TestTelegramRequestShape(t *testing.T) {
	srv, reqs := scriptedTelegram(t, okReply)
	m := goldenMessage("grouped14", telegramGoldenPayloads()["grouped14"])
	if _, err := telegramSenderFor(t, srv).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	req := reqs()[0]
	text, _ := telegramMessage(m)
	if req["text"] != text || req["parse_mode"] != "HTML" || req["chat_id"] != "42" || req["disable_web_page_preview"] != true {
		t.Errorf("request: %v", req)
	}
	kb, _ := json.Marshal(req["reply_markup"])
	if want := `{"inline_keyboard":[[{"text":"Open all alarms","url":"https://monitor.example.com/alarms"}]]}`; string(kb) != want {
		t.Errorf("reply_markup = %s", kb)
	}
}

// The 4000-character guard is the last resort: a text that is too long is not cut (that would leave tags open) but
// replaced by the plain text of the message, which is cut.
func TestTelegramFitGuard(t *testing.T) {
	m := goldenMessage("opened", telegramGoldenPayloads()["opened"])
	m.Alarms[0].Name = strings.Repeat("日", 5000)
	short := strings.Repeat("x", tgGuard)
	if got, html := telegramFit(short, m); !html || got != short {
		t.Error("a text at the limit is sent as it is")
	}
	long := "<b>" + strings.Repeat("x", tgGuard) + "</b>"
	got, html := telegramFit(long, m)
	if html || len(got) > tgGuard || !utf8.ValidString(got) || strings.Contains(got, "<b>") || !strings.HasPrefix(got, m.Title[:10]) {
		t.Errorf("guard: html=%v len=%d", html, len(got))
	}
	// And in a send: the button is refused, the link goes into the text, which is now too long: plain text, within
	// Telegram's limit.
	srv, reqs := scriptedTelegram(t, buttonReply, okReply)
	m.Link = "https://m.example/" + strings.Repeat("l", 4000)
	if _, err := telegramSenderFor(t, srv).Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	got2 := reqs()
	if len(got2) != 2 {
		t.Fatalf("%d requests", len(got2))
	}
	if _, has := got2[1]["parse_mode"]; has || len(got2[1]["text"].(string)) > 4096 || got2[1]["text"] == "" {
		t.Errorf("long text: parse_mode=%v len=%d", got2[1]["parse_mode"], len(got2[1]["text"].(string)))
	}
}

// The checker of the property tests is not vacuous: it refuses what Telegram would refuse.
func TestTelegramHTMLCheckerRefusesBadMarkup(t *testing.T) {
	for _, bad := range []string{"<b>x", "x</b>", "<b><i>x</b></i>", "a < b", "a > b", "a & b", "<u>x</u>", `<a href=x>y</a>`, "&nbsp;", "\xff"} {
		ft := &testing.T{}
		done := make(chan struct{})
		go func() { defer close(done); checkTelegramHTML(ft, bad) }() // Errorf on a zero T does not stop the goroutine
		<-done
		if !ft.Failed() {
			t.Errorf("%q passed the checker", bad)
		}
	}
	for _, good := range []string{"<b>x</b> <i>y</i> <code>a &lt; b &amp; c</code>", `<a href="https://x/?a=1&amp;b=2">go</a>`, "plain 🔴"} {
		ft := &testing.T{}
		checkTelegramHTML(ft, good)
		if ft.Failed() {
			t.Errorf("%q failed the checker", good)
		}
	}
}
