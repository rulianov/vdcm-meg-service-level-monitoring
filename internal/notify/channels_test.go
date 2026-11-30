package notify

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var devGuard = Guard{AllowLoopback: true}

type capture struct {
	mu      sync.Mutex
	hits    int
	path    string
	headers http.Header
	body    []byte
}

func (c *capture) snapshot() (int, string, http.Header, []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hits, c.path, c.headers, c.body
}

func mock(t *testing.T, status int, reply string) (*httptest.Server, *capture) {
	t.Helper()
	c := &capture{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		c.mu.Lock()
		c.hits++
		c.path, c.headers, c.body = r.URL.RequestURI(), r.Header.Clone(), b
		c.mu.Unlock()
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, c
}

func sampleMsg() Message {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	a := SampleAlarm(now)
	a.Services = []ServiceRef{{ID: "s1", Name: "News HD"}, {ID: "s2", Name: "Sports <1> & co"}}
	return BuildMessage("11111111-2222-4333-8444-555555555555", DeliveryPayload{Rule: "Critical to NOC", Event: EventOpen, Alarms: []AlarmFacts{a}, Total: 1}, "https://mon.example", now)
}

func TestSlackPayloadShape(t *testing.T) {
	srv, c := mock(t, 200, "ok")
	sec := ChannelSecrets{WebhookURL: srv.URL + "/services/T000/B000/XXXXXXXX"}
	s, err := Factory{Guard: devGuard}.New(TypeSlack, ChannelConfig{}, sec)
	if err != nil {
		t.Fatal(err)
	}
	info, err := s.Send(context.Background(), sampleMsg())
	if err != nil || info.HTTPStatus != 200 {
		t.Fatalf("send: %v %+v", err, info)
	}
	hits, path, h, body := c.snapshot()
	if hits != 1 || path != "/services/T000/B000/XXXXXXXX" || !strings.HasPrefix(h.Get("Content-Type"), "application/json") {
		t.Fatalf("hits=%d path=%q type=%q", hits, path, h.Get("Content-Type"))
	}
	var got struct {
		Text   string `json:"text"`
		Blocks []struct {
			Type string `json:"type"`
			Text *struct {
				Type, Text string
			} `json:"text"`
			Fields []struct {
				Text string
			} `json:"fields"`
			Elements []map[string]any `json:"elements"`
		} `json:"blocks"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "MAJOR") || len(got.Blocks) < 3 {
		t.Fatalf("payload: %s", body)
	}
	if got.Blocks[0].Type != "header" || got.Blocks[1].Type != "section" || got.Blocks[1].Text.Type != "mrkdwn" {
		t.Errorf("blocks: %s", body)
	}
	sec1 := got.Blocks[1].Text.Text
	if !strings.Contains(sec1, "*<https://mon.example/alarms?alarm=") || !strings.Contains(sec1, "|Sample alarm: SRT input link lost>*") {
		t.Errorf("section text = %q", sec1)
	}
	var fields []string
	for _, f := range got.Blocks[1].Fields {
		fields = append(fields, f.Text)
	}
	if all := strings.Join(fields, "|"); !strings.Contains(all, "Sports &lt;1&gt; &amp; co") || !strings.Contains(all, "*Where*\nvdcm-sample › SRT input 1") {
		t.Errorf("section fields = %q", fields)
	}
	last := got.Blocks[len(got.Blocks)-1]
	if last.Type != "actions" || last.Elements[0]["url"] == "" {
		t.Errorf("no action button: %s", body)
	}
}

func TestTeamsAdaptiveCard(t *testing.T) {
	srv, c := mock(t, 202, "")
	s, err := Factory{Guard: devGuard}.New(TypeTeams, ChannelConfig{}, ChannelSecrets{WebhookURL: srv.URL + "/workflows/abc/triggers/manual/paths/invoke?sig=SIGSECRET"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(context.Background(), sampleMsg()); err != nil {
		t.Fatal(err)
	}
	_, path, _, body := c.snapshot()
	if !strings.HasSuffix(path, "sig=SIGSECRET") {
		t.Errorf("the webhook URL was not used as given: %q", path)
	}
	var got struct {
		Type        string `json:"type"`
		Attachments []struct {
			ContentType string `json:"contentType"`
			Content     struct {
				Schema  string           `json:"$schema"`
				Type    string           `json:"type"`
				Version string           `json:"version"`
				Body    []map[string]any `json:"body"`
				Actions []map[string]any `json:"actions"`
			} `json:"content"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Type != "message" || len(got.Attachments) != 1 || got.Attachments[0].ContentType != "application/vnd.microsoft.card.adaptive" {
		t.Fatalf("envelope: %s", body)
	}
	card := got.Attachments[0].Content
	if card.Type != "AdaptiveCard" || card.Version != "1.4" || card.Body[0]["type"] != "Container" || card.Body[0]["style"] != "attention" || card.Body[1]["type"] != "Container" {
		t.Errorf("card: %s", body)
	}
	if len(card.Actions) != 1 || card.Actions[0]["type"] != "Action.OpenUrl" || card.Actions[0]["style"] != "positive" {
		t.Errorf("actions: %v", card.Actions)
	}
	if !strings.Contains(string(body), `"Where"`) || !strings.Contains(string(body), "News HD, Sports") || !strings.Contains(string(body), `"Since"`) {
		t.Errorf("facts missing: %s", body)
	}
}

func TestTelegramSendMessage(t *testing.T) {
	srv, c := mock(t, 200, `{"ok":true}`)
	const token = "123456789:AAH-abcdefghijklmnopqrstuvwxyz0123"
	s, err := Factory{Guard: devGuard, TelegramBase: srv.URL}.New(TypeTelegram, ChannelConfig{ChatID: "-1001234567890"}, ChannelSecrets{BotToken: token})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(context.Background(), sampleMsg()); err != nil {
		t.Fatal(err)
	}
	_, path, _, body := c.snapshot()
	if path != "/bot"+token+"/sendMessage" {
		t.Errorf("path = %q", path)
	}
	var got map[string]any
	_ = json.Unmarshal(body, &got)
	text, _ := got["text"].(string)
	if got["chat_id"] != "-1001234567890" || got["parse_mode"] != "HTML" || got["disable_web_page_preview"] != true {
		t.Errorf("request: %s", body)
	}
	if !strings.Contains(text, "<b>Major · Sample alarm: SRT input link lost</b>") || !strings.Contains(text, "Sports &lt;1&gt; &amp; co") || strings.Contains(text, "<a ") {
		t.Errorf("text = %q", text)
	}
	// The link is the button under the message.
	kb, _ := json.Marshal(got["reply_markup"])
	if want := `{"inline_keyboard":[[{"text":"Open alarm","url":"https://mon.example/alarms?alarm=00000000-0000-0000-0000-000000000000"}]]}`; string(kb) != want {
		t.Errorf("reply_markup = %s", kb)
	}
}

func TestTelegramLongMessageFallsBackToPlainText(t *testing.T) {
	// The layout clips what it shows, so the guard is exercised directly: an HTML text that is too long is replaced by
	// the cut plain text.
	m := sampleMsg()
	m.Alarms[0].Name = strings.Repeat("N", 5000)
	if text, _ := telegramMessage(m); len(text) > 4000 {
		t.Errorf("the layout let a %d-character name through", len(text))
	}
	text, html := telegramFit(strings.Repeat("<b>x</b>", 1000), m)
	if html || len(text) > 4000 || strings.Contains(text, "<b>") {
		t.Errorf("a long text should be plain and within 4000 characters: html=%v len=%d", html, len(text))
	}
}

func TestWebhookJSONSignatureAndHeaders(t *testing.T) {
	srv, c := mock(t, 200, "")
	sec := ChannelSecrets{HMACSecret: "s3cr3t-key", Headers: map[string]string{"Authorization": "Bearer tok123", "X-Env": "lab"}}
	w := &webhookSender{hc: Factory{Guard: devGuard}.client(), sec: sec, cfg: ChannelConfig{URL: srv.URL + "/in"}, now: func() time.Time { return time.Unix(1_800_000_000, 0) }}
	if _, err := w.Send(context.Background(), sampleMsg()); err != nil {
		t.Fatal(err)
	}
	_, path, h, body := c.snapshot()
	if path != "/in" || h.Get("Authorization") != "Bearer tok123" || h.Get("X-Env") != "lab" {
		t.Errorf("path=%q headers=%v", path, h)
	}
	if h.Get("X-VDCM-Delivery") != "11111111-2222-4333-8444-555555555555" || h.Get("X-VDCM-Event") != "open" || h.Get(TimestampHeader) != "1800000000" {
		t.Errorf("headers: %v", h)
	}
	if want := Sign("s3cr3t-key", 1_800_000_000, body); h.Get(SignatureHeader) != want || !strings.HasPrefix(want, "sha256=") {
		t.Errorf("signature = %q, want %q", h.Get(SignatureHeader), want)
	}
	if Sign("other", 1_800_000_000, body) == h.Get(SignatureHeader) || Sign("s3cr3t-key", 1_800_000_001, body) == h.Get(SignatureHeader) {
		t.Error("the signature does not depend on the key and the timestamp")
	}
	var got struct {
		Version    int    `json:"version"`
		DeliveryID string `json:"deliveryId"`
		Event      string `json:"event"`
		Severity   string `json:"severity"`
		Rule       string `json:"rule"`
		Total      int    `json:"total"`
		Alarms     []struct {
			Name, Severity, Category, Where, Since string
			Services                               []string
		} `json:"alarms"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 || got.Event != "open" || got.Severity != "major" || got.Rule != "Critical to NOC" || got.Total != 1 || len(got.Alarms) != 1 {
		t.Fatalf("payload: %s", body)
	}
	a := got.Alarms[0]
	if a.Name == "" || a.Where != "vdcm-sample › SRT input 1" || len(a.Services) != 2 || a.Since != "2026-11-06T11:58:00Z" {
		t.Errorf("alarm: %+v", a)
	}
}

func TestWebhookWithoutSecretIsNotSigned(t *testing.T) {
	srv, c := mock(t, 200, "")
	s, err := Factory{Guard: devGuard}.New(TypeWebhook, ChannelConfig{URL: srv.URL}, ChannelSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Send(context.Background(), sampleMsg()); err != nil {
		t.Fatal(err)
	}
	if _, _, h, _ := c.snapshot(); h.Get(SignatureHeader) != "" {
		t.Error("signed without a secret")
	}
}

func TestWebhookAlertmanagerFormat(t *testing.T) {
	srv, c := mock(t, 200, "")
	s, _ := Factory{Guard: devGuard}.New(TypeWebhook, ChannelConfig{URL: srv.URL, Format: "alertmanager"}, ChannelSecrets{})
	m := sampleMsg()
	end := m.Alarms[0].Since.Add(5 * time.Minute)
	m.Alarms[0].ClearedAt = &end
	m.Event = EventCleared
	if _, err := s.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	_, _, _, body := c.snapshot()
	var got struct {
		Version string `json:"version"`
		Status  string `json:"status"`
		Alerts  []struct {
			Status      string            `json:"status"`
			Labels      map[string]string `json:"labels"`
			Annotations map[string]string `json:"annotations"`
			StartsAt    string            `json:"startsAt"`
			EndsAt      string            `json:"endsAt"`
		} `json:"alerts"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	if got.Version != "4" || got.Status != "resolved" || len(got.Alerts) != 1 || got.Alerts[0].Labels["alertname"] == "" ||
		got.Alerts[0].Labels["severity"] != "major" || got.Alerts[0].EndsAt == "" || got.Alerts[0].Annotations["summary"] == "" {
		t.Errorf("payload: %s", body)
	}
}

func TestHTTPStatusClassification(t *testing.T) {
	for _, tc := range []struct {
		status    int
		permanent bool
	}{{500, false}, {502, false}, {503, false}, {429, false}, {408, false}, {400, true}, {401, true}, {403, true}, {404, true}, {410, true}} {
		srv, _ := mock(t, tc.status, "nope")
		s, _ := Factory{Guard: devGuard}.New(TypeWebhook, ChannelConfig{URL: srv.URL}, ChannelSecrets{})
		info, err := s.Send(context.Background(), sampleMsg())
		if err == nil || info.HTTPStatus != tc.status || IsPermanent(err) != tc.permanent || !strings.HasPrefix(err.Error(), "HTTP "+strconv.Itoa(tc.status)) {
			t.Errorf("status %d: err=%v permanent=%v info=%+v", tc.status, err, IsPermanent(err), info)
		}
	}
}

func TestErrorsDoNotLeakTheWebhookURLOrToken(t *testing.T) {
	// A closed port: the transport error names the URL, which holds the secret.
	srv, _ := mock(t, 200, "")
	url := srv.URL + "/services/T000/B000/LEAKYSECRET"
	srv.Close()
	for typ, sec := range map[string]ChannelSecrets{TypeSlack: {WebhookURL: url}, TypeTeams: {WebhookURL: url}} {
		s, _ := Factory{Guard: devGuard}.New(typ, ChannelConfig{}, sec)
		_, err := s.Send(context.Background(), sampleMsg())
		if err == nil || strings.Contains(err.Error(), "LEAKYSECRET") || strings.Contains(err.Error(), "/services/") {
			t.Errorf("%s: error %v", typ, err)
		}
	}
	// A server that echoes the secret back in its error body.
	echo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "bad token "+r.URL.Path, http.StatusInternalServerError)
	}))
	defer echo.Close()
	s, _ := Factory{Guard: devGuard}.New(TypeSlack, ChannelConfig{}, ChannelSecrets{WebhookURL: echo.URL + "/services/T000/B000/LEAKYSECRET"})
	_, err := s.Send(context.Background(), sampleMsg())
	if err == nil || strings.Contains(err.Error(), "LEAKYSECRET") {
		t.Errorf("echoed secret in %v", err)
	}
}

func TestRedirectsAreNotFollowed(t *testing.T) {
	target, c := mock(t, 200, "")
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/internal", http.StatusFound)
	}))
	defer redir.Close()
	s, _ := Factory{Guard: devGuard}.New(TypeWebhook, ChannelConfig{URL: redir.URL}, ChannelSecrets{})
	if _, err := s.Send(context.Background(), sampleMsg()); err == nil {
		t.Error("a redirect counted as success")
	}
	if hits, _, _, _ := c.snapshot(); hits != 0 {
		t.Error("the redirect target was contacted")
	}
}

func TestGuardBlocksTheConnectionItself(t *testing.T) {
	srv, c := mock(t, 200, "")
	// Default guard: loopback is refused when connecting, even for a client that
	// skipped the host check (as a name that resolves to 127.0.0.1 would).
	conn, err := Guard{}.Dialer().DialContext(context.Background(), "tcp", strings.TrimPrefix(srv.URL, "http://"))
	if err == nil {
		conn.Close()
		t.Fatal("the dialer connected to loopback")
	}
	hc := Guard{}.HTTPClient(2 * time.Second)
	if _, err := hc.Get(srv.URL); err == nil {
		t.Fatal("the guarded client reached loopback")
	}
	if hits, _, _, _ := c.snapshot(); hits != 0 {
		t.Error("the server saw a request")
	}
	// And through the factory: a stored channel that no longer passes the guard is refused.
	if _, err := (Factory{Guard: Guard{}}).New(TypeWebhook, ChannelConfig{URL: srv.URL}, ChannelSecrets{}); err == nil || !IsPermanent(err) {
		t.Errorf("factory accepted a loopback webhook: %v", err)
	}
}

func TestValidateChannel(t *testing.T) {
	g := Guard{}
	okEmail := ChannelConfig{Host: "smtp.example.com", Port: 587, Security: "starttls", From: "Monitor <monitor@example.com>", To: []string{"noc@example.com"}}
	const token = "123456789:AAH-abcdefghijklmnopqrstuvwxyz0123"
	for _, tc := range []struct {
		name string
		typ  string
		cfg  ChannelConfig
		sec  ChannelSecrets
		bad  string // field expected in the issues; "" means valid
	}{
		{"email ok", TypeEmail, okEmail, ChannelSecrets{}, ""},
		{"email with auth ok", TypeEmail, withUser(okEmail, "monitor"), ChannelSecrets{Password: "pw"}, ""},
		{"email no host", TypeEmail, withHost(okEmail, ""), ChannelSecrets{}, "config.host"},
		{"email host with a path", TypeEmail, withHost(okEmail, "smtp.example.com/x"), ChannelSecrets{}, "config.host"},
		{"email loopback host", TypeEmail, withHost(okEmail, "127.0.0.1"), ChannelSecrets{}, "config.host"},
		{"email metadata host", TypeEmail, withHost(okEmail, "169.254.169.254"), ChannelSecrets{}, "config.host"},
		{"email bad port", TypeEmail, withPort(okEmail, 70000), ChannelSecrets{}, "config.port"},
		{"email bad security", TypeEmail, withSecurity(okEmail, "ssl"), ChannelSecrets{}, "config.security"},
		{"email bad sender", TypeEmail, withFrom(okEmail, "nobody"), ChannelSecrets{}, "config.from"},
		{"email header injection in sender", TypeEmail, withFrom(okEmail, "a@example.com\r\nBcc: x@example.com"), ChannelSecrets{}, "config.from"},
		{"email no recipient", TypeEmail, withTo(okEmail), ChannelSecrets{}, "config.to"},
		{"email bad recipient", TypeEmail, withTo(okEmail, "noc@example.com", "oops"), ChannelSecrets{}, "config.to"},
		{"email user without password", TypeEmail, withUser(okEmail, "monitor"), ChannelSecrets{}, "secrets.password"},
		{"email password without user", TypeEmail, okEmail, ChannelSecrets{Password: "pw"}, "secrets.password"},
		{"email auth in clear", TypeEmail, withSecurity(withUser(okEmail, "m"), "none"), ChannelSecrets{Password: "pw"}, "config.security"},
		{"email without auth in clear is allowed", TypeEmail, withSecurity(okEmail, "none"), ChannelSecrets{}, ""},
		{"slack ok", TypeSlack, ChannelConfig{}, ChannelSecrets{WebhookURL: "https://hooks.slack.com/services/T/B/x"}, ""},
		{"slack no url", TypeSlack, ChannelConfig{}, ChannelSecrets{}, "secrets.webhookUrl"},
		{"slack loopback url", TypeSlack, ChannelConfig{}, ChannelSecrets{WebhookURL: "http://127.0.0.1/x"}, "secrets.webhookUrl"},
		{"teams ok", TypeTeams, ChannelConfig{}, ChannelSecrets{WebhookURL: "https://prod-1.westeurope.logic.azure.com/workflows/x"}, ""},
		{"teams file url", TypeTeams, ChannelConfig{}, ChannelSecrets{WebhookURL: "file:///etc/passwd"}, "secrets.webhookUrl"},
		{"telegram ok", TypeTelegram, ChannelConfig{ChatID: "-1001234567890"}, ChannelSecrets{BotToken: token}, ""},
		{"telegram channel name", TypeTelegram, ChannelConfig{ChatID: "@noc_alerts"}, ChannelSecrets{BotToken: token}, ""},
		{"telegram no token", TypeTelegram, ChannelConfig{ChatID: "42"}, ChannelSecrets{}, "secrets.botToken"},
		{"telegram malformed token", TypeTelegram, ChannelConfig{ChatID: "42"}, ChannelSecrets{BotToken: "../../etc"}, "secrets.botToken"},
		{"telegram bad chat", TypeTelegram, ChannelConfig{ChatID: "me; DROP"}, ChannelSecrets{BotToken: token}, "config.chatId"},
		{"webhook ok", TypeWebhook, ChannelConfig{URL: "https://example.com/hook"}, ChannelSecrets{}, ""},
		{"webhook no url", TypeWebhook, ChannelConfig{}, ChannelSecrets{}, "config.url"},
		{"webhook bad format", TypeWebhook, ChannelConfig{URL: "https://example.com/", Format: "xml"}, ChannelSecrets{}, "config.format"},
		{"webhook reserved header", TypeWebhook, ChannelConfig{URL: "https://example.com/"}, ChannelSecrets{Headers: map[string]string{"Host": "x"}}, "secrets.headers"},
		{"webhook signature header spoof", TypeWebhook, ChannelConfig{URL: "https://example.com/"}, ChannelSecrets{Headers: map[string]string{"x-vdcm-signature": "x"}}, "secrets.headers"},
		{"webhook header value with newline", TypeWebhook, ChannelConfig{URL: "https://example.com/"}, ChannelSecrets{Headers: map[string]string{"X-A": "a\r\nX-B: b"}}, "secrets.headers"},
		{"webhook bad header name", TypeWebhook, ChannelConfig{URL: "https://example.com/"}, ChannelSecrets{Headers: map[string]string{"X A": "a"}}, "secrets.headers"},
		{"rate limit out of range", TypeWebhook, ChannelConfig{URL: "https://example.com/", RateLimitPerMinute: -1}, ChannelSecrets{}, "config.rateLimitPerMinute"},
		{"unknown type", "sms", ChannelConfig{}, ChannelSecrets{}, "type"},
	} {
		issues := ValidateChannel(g, tc.typ, tc.cfg, tc.sec)
		if tc.bad == "" && len(issues) != 0 {
			t.Errorf("%s: unexpected %v", tc.name, issues)
		}
		if tc.bad != "" {
			found := false
			for _, is := range issues {
				found = found || is.Field == tc.bad
			}
			if !found {
				t.Errorf("%s: want an issue on %s, got %v", tc.name, tc.bad, issues)
			}
		}
	}
}

func withHost(c ChannelConfig, v string) ChannelConfig     { c.Host = v; return c }
func withPort(c ChannelConfig, v int) ChannelConfig        { c.Port = v; return c }
func withSecurity(c ChannelConfig, v string) ChannelConfig { c.Security = v; return c }
func withFrom(c ChannelConfig, v string) ChannelConfig     { c.From = v; return c }
func withUser(c ChannelConfig, v string) ChannelConfig     { c.Username = v; return c }
func withTo(c ChannelConfig, v ...string) ChannelConfig    { c.To = v; return c }

func TestSecretsMergeKeepsWhatIsNotSent(t *testing.T) {
	stored := ChannelSecrets{Password: "old", WebhookURL: "https://x/y", Headers: map[string]string{"A": "1"}}
	got := stored.Merge(ChannelSecrets{Password: "new"})
	if got.Password != "new" || got.WebhookURL != "https://x/y" || got.Headers["A"] != "1" {
		t.Errorf("merge = %+v", got)
	}
	if got := stored.Merge(ChannelSecrets{Headers: map[string]string{}}); len(got.Headers) != 0 {
		t.Error("an empty header map should clear the headers")
	}
	if !(ChannelSecrets{}).IsEmpty() || stored.IsEmpty() {
		t.Error("IsEmpty")
	}
}
