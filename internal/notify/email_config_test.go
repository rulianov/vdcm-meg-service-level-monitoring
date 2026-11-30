package notify

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

const (
	testGUID1 = "11111111-2222-4333-8444-555555555555"
	testGUID2 = "66666666-7777-4888-8999-000000000000"
)

func baseSMTP() ChannelConfig {
	return ChannelConfig{Host: "smtp.example.com", Port: 587, Security: "starttls", From: "Monitor <monitor@example.com>", To: []string{"noc@example.com"}}
}

func baseGraph() ChannelConfig {
	return ChannelConfig{Transport: "graph", TenantID: testGUID1, ClientID: testGUID2, From: "service-health@example.com", To: []string{"noc@example.com"}}
}

func addrs(prefix string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d@example.com", prefix, i)
	}
	return out
}

func certPEM(t *testing.T) string {
	t.Helper()
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: selfSigned(t).Certificates[0].Certificate[0]}))
}

func issueFields(is []FieldIssue) []string {
	var out []string
	for _, i := range is {
		out = append(out, i.Field)
	}
	return out
}

func hasField(is []FieldIssue, f string) bool {
	for _, i := range is {
		if i.Field == f {
			return true
		}
	}
	return false
}

// Every rule of design 7.3 for both transports. bad is the field that must carry an issue ("" means valid); msg, when set,
// must appear in that issue's text.
func TestValidateEmailTransports(t *testing.T) {
	cert := certPEM(t)
	key := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte("not a real key")}))
	soon := time.Now().AddDate(0, 6, 0).Format("2006-01-02")
	far := time.Now().AddDate(6, 0, 0).Format("2006-01-02")
	past := time.Now().AddDate(-1, 0, 0).Format("2006-01-02")
	mod := func(c ChannelConfig, f func(*ChannelConfig)) ChannelConfig { f(&c); return c }
	pw := ChannelSecrets{Password: "pw"}
	cs := ChannelSecrets{ClientSecret: "client-secret-value"}
	for _, tc := range []struct {
		name     string
		cfg      ChannelConfig
		sec      ChannelSecrets
		bad, msg string
	}{
		// common
		{"smtp ok", baseSMTP(), ChannelSecrets{}, "", ""},
		{"smtp transport spelled out", mod(baseSMTP(), func(c *ChannelConfig) { c.Transport = "smtp" }), ChannelSecrets{}, "", ""},
		{"unknown transport", mod(baseSMTP(), func(c *ChannelConfig) { c.Transport = "ews" }), ChannelSecrets{}, "config.transport", "smtp or graph"},
		{"all optional fields", mod(baseSMTP(), func(c *ChannelConfig) {
			c.Cc, c.Bcc, c.ReplyTo = []string{"cc@example.com"}, []string{"bcc@example.com"}, "Boss <boss@example.com>"
			c.Layout, c.SubjectStyle, c.Importance, c.TimeZone = "wide", "thread", "normal", "Europe/Berlin"
			c.AuthMechanism, c.HeloName, c.TLSCAPem, c.ReturnPath = "login", "monitor.example.com", cert, "bounces@example.com"
			c.Username = "u"
		}), pw, "", ""},
		{"no recipient", mod(baseSMTP(), func(c *ChannelConfig) { c.To = nil }), ChannelSecrets{}, "config.to", "at least one"},
		{"only cc is not enough", mod(baseSMTP(), func(c *ChannelConfig) { c.To, c.Cc = nil, []string{"a@example.com"} }), ChannelSecrets{}, "config.to", "at least one"},
		{"50 recipients in total", mod(baseSMTP(), func(c *ChannelConfig) { c.To, c.Cc, c.Bcc = addrs("t", 20), addrs("c", 20), addrs("b", 10) }), ChannelSecrets{}, "", ""},
		{"51 recipients in total", mod(baseSMTP(), func(c *ChannelConfig) { c.To, c.Cc, c.Bcc = addrs("t", 20), addrs("c", 20), addrs("b", 11) }), ChannelSecrets{}, "config.to", "at most 50"},
		{"51 entries but 50 distinct are fine", mod(baseSMTP(), func(c *ChannelConfig) {
			c.To = addrs("t", 40)
			c.Cc = append(addrs("t", 10), "T0@EXAMPLE.COM") // overlaps To, once with another case
		}), ChannelSecrets{}, "", ""},
		{"bad cc", mod(baseSMTP(), func(c *ChannelConfig) { c.Cc = []string{"oops"} }), ChannelSecrets{}, "config.cc", "not an e-mail address"},
		{"bad bcc", mod(baseSMTP(), func(c *ChannelConfig) { c.Bcc = []string{"a@example.com\r\nX: y"} }), ChannelSecrets{}, "config.bcc", ""},
		{"nul in to", mod(baseSMTP(), func(c *ChannelConfig) { c.To = []string{"a\x00@example.com"} }), ChannelSecrets{}, "config.to", ""},
		{"bad reply-to", mod(baseSMTP(), func(c *ChannelConfig) { c.ReplyTo = "nobody" }), ChannelSecrets{}, "config.replyTo", ""},
		{"two reply-to addresses", mod(baseSMTP(), func(c *ChannelConfig) { c.ReplyTo = "a@example.com, b@example.com" }), ChannelSecrets{}, "config.replyTo", ""},
		{"reply-to injection", mod(baseSMTP(), func(c *ChannelConfig) { c.ReplyTo = "a@example.com\r\nBcc: x@example.com" }), ChannelSecrets{}, "config.replyTo", ""},
		{"layout wide", mod(baseSMTP(), func(c *ChannelConfig) { c.Layout = "wide" }), ChannelSecrets{}, "", ""},
		{"layout bogus", mod(baseSMTP(), func(c *ChannelConfig) { c.Layout = "huge" }), ChannelSecrets{}, "config.layout", "compact or wide"},
		{"subject style bogus", mod(baseSMTP(), func(c *ChannelConfig) { c.SubjectStyle = "fancy" }), ChannelSecrets{}, "config.subjectStyle", "status or thread"},
		{"importance bogus", mod(baseSMTP(), func(c *ChannelConfig) { c.Importance = "low" }), ChannelSecrets{}, "config.importance", "auto or normal"},
		{"prefix with newline", mod(baseSMTP(), func(c *ChannelConfig) { c.SubjectPrefix = "a\nb" }), ChannelSecrets{}, "config.subjectPrefix", ""},
		{"time zone UTC", mod(baseSMTP(), func(c *ChannelConfig) { c.TimeZone = "UTC" }), ChannelSecrets{}, "", ""},
		{"time zone unknown", mod(baseSMTP(), func(c *ChannelConfig) { c.TimeZone = "Mars/Olympus" }), ChannelSecrets{}, "config.timeZone", "IANA"},
		{"time zone Local", mod(baseSMTP(), func(c *ChannelConfig) { c.TimeZone = "Local" }), ChannelSecrets{}, "config.timeZone", ""},
		{"time zone path", mod(baseSMTP(), func(c *ChannelConfig) { c.TimeZone = "../../etc/passwd" }), ChannelSecrets{}, "config.timeZone", ""},
		{"time zone abbreviation CET", mod(baseSMTP(), func(c *ChannelConfig) { c.TimeZone = "CET" }), ChannelSecrets{}, "", ""}, // a legal tz database name
		{"secret expiry ok", mod(baseSMTP(), func(c *ChannelConfig) { c.SecretExpiresAt, c.Username = soon, "u" }), pw, "", ""},
		{"secret expiry in the past is allowed (the UI warns)", mod(baseSMTP(), func(c *ChannelConfig) { c.SecretExpiresAt, c.Username = past, "u" }), pw, "", ""},
		{"secret expiry too far", mod(baseSMTP(), func(c *ChannelConfig) { c.SecretExpiresAt, c.Username = far, "u" }), pw, "config.secretExpiresAt", "5 years"},
		{"secret expiry not a date", mod(baseSMTP(), func(c *ChannelConfig) { c.SecretExpiresAt, c.Username = "next spring", "u" }), pw, "config.secretExpiresAt", "YYYY-MM-DD"},
		{"secret expiry without any secret", mod(baseSMTP(), func(c *ChannelConfig) { c.SecretExpiresAt = soon }), ChannelSecrets{}, "config.secretExpiresAt", ""},

		// smtp only
		{"auth plain", mod(baseSMTP(), func(c *ChannelConfig) { c.AuthMechanism = "plain" }), ChannelSecrets{}, "", ""},
		{"auth auto", mod(baseSMTP(), func(c *ChannelConfig) { c.AuthMechanism = "auto" }), ChannelSecrets{}, "", ""},
		{"auth xoauth2 is not supported", mod(baseSMTP(), func(c *ChannelConfig) { c.AuthMechanism = "xoauth2" }), ChannelSecrets{}, "config.authMechanism", "not supported yet"},
		{"auth cram-md5", mod(baseSMTP(), func(c *ChannelConfig) { c.AuthMechanism = "cram-md5" }), ChannelSecrets{}, "config.authMechanism", "auto, plain or login"},
		{"helo name with a space", mod(baseSMTP(), func(c *ChannelConfig) { c.HeloName = "my host" }), ChannelSecrets{}, "config.heloName", ""},
		{"helo name with CRLF", mod(baseSMTP(), func(c *ChannelConfig) { c.HeloName = "h\r\nMAIL FROM:<x@y>" }), ChannelSecrets{}, "config.heloName", ""},
		{"CA pem ok", mod(baseSMTP(), func(c *ChannelConfig) { c.TLSCAPem = cert }), ChannelSecrets{}, "", ""},
		{"CA pem two certificates", mod(baseSMTP(), func(c *ChannelConfig) { c.TLSCAPem = cert + cert }), ChannelSecrets{}, "", ""},
		{"CA pem garbage", mod(baseSMTP(), func(c *ChannelConfig) { c.TLSCAPem = "hello" }), ChannelSecrets{}, "config.tlsCaPem", "no certificate"},
		{"CA pem with a private key", mod(baseSMTP(), func(c *ChannelConfig) { c.TLSCAPem = cert + key }), ChannelSecrets{}, "config.tlsCaPem", "private key"},
		{"CA pem broken certificate", mod(baseSMTP(), func(c *ChannelConfig) {
			c.TLSCAPem = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("junk")}))
		}), ChannelSecrets{}, "config.tlsCaPem", "cannot be parsed"},
		{"CA pem too large", mod(baseSMTP(), func(c *ChannelConfig) { c.TLSCAPem = cert + strings.Repeat("\n", 33*1024) }), ChannelSecrets{}, "config.tlsCaPem", "32 KB"},
		{"return path bad", mod(baseSMTP(), func(c *ChannelConfig) { c.ReturnPath = "nope" }), ChannelSecrets{}, "config.returnPath", ""},
		{"smtp with a tenant id", mod(baseSMTP(), func(c *ChannelConfig) { c.TenantID = testGUID1 }), ChannelSecrets{}, "config.tenantId", "not used by the SMTP"},
		{"smtp with a client id", mod(baseSMTP(), func(c *ChannelConfig) { c.ClientID = testGUID1 }), ChannelSecrets{}, "config.clientId", "not used by the SMTP"},
		{"smtp with a cloud", mod(baseSMTP(), func(c *ChannelConfig) { c.Cloud = "global" }), ChannelSecrets{}, "config.cloud", "not used by the SMTP"},
		{"smtp with a client secret", baseSMTP(), cs, "secrets.clientSecret", "not used by the SMTP"},

		// graph
		{"graph ok", baseGraph(), cs, "", ""},
		{"graph tenant as a domain", mod(baseGraph(), func(c *ChannelConfig) { c.TenantID = "contoso.onmicrosoft.com" }), cs, "", ""},
		{"graph with a display name in From", mod(baseGraph(), func(c *ChannelConfig) { c.From = "Service Health <service-health@example.com>" }), cs, "", ""},
		{"graph usgov", mod(baseGraph(), func(c *ChannelConfig) { c.Cloud = "usgov" }), cs, "", ""},
		{"graph china", mod(baseGraph(), func(c *ChannelConfig) { c.Cloud = "china" }), cs, "", ""},
		{"graph cloud bogus", mod(baseGraph(), func(c *ChannelConfig) { c.Cloud = "https://evil.example/" }), cs, "config.cloud", "global, usgov or china"},
		{"graph without tenant", mod(baseGraph(), func(c *ChannelConfig) { c.TenantID = "" }), cs, "config.tenantId", "required"},
		{"graph tenant with a slash", mod(baseGraph(), func(c *ChannelConfig) { c.TenantID = "a/b" }), cs, "config.tenantId", ""},
		{"graph without client id", mod(baseGraph(), func(c *ChannelConfig) { c.ClientID = "" }), cs, "config.clientId", "required"},
		{"graph client id not a GUID", mod(baseGraph(), func(c *ChannelConfig) { c.ClientID = "my-app" }), cs, "config.clientId", "GUID"},
		{"graph without secret", baseGraph(), ChannelSecrets{}, "secrets.clientSecret", "required"},
		{"graph without from", mod(baseGraph(), func(c *ChannelConfig) { c.From = "" }), cs, "config.from", "required"},
		{"graph from not an address", mod(baseGraph(), func(c *ChannelConfig) { c.From = "nobody" }), cs, "config.from", ""},
		{"graph from with a slash", mod(baseGraph(), func(c *ChannelConfig) { c.From = "a/b@example.com" }), cs, "config.from", "must not contain"},
		{"graph from with a question mark", mod(baseGraph(), func(c *ChannelConfig) { c.From = `"a?x=1"@example.com` }), cs, "config.from", "must not contain"},
		{"graph from with a percent", mod(baseGraph(), func(c *ChannelConfig) { c.From = "a%2fb@example.com" }), cs, "config.from", "must not contain"},
		{"graph from with a backslash", mod(baseGraph(), func(c *ChannelConfig) { c.From = `"a\\b"@example.com` }), cs, "config.from", ""},
		{"graph from with a space in the local part", mod(baseGraph(), func(c *ChannelConfig) { c.From = `"a b"@example.com` }), cs, "config.from", "spaces"},
		{"graph from with a hash", mod(baseGraph(), func(c *ChannelConfig) { c.From = "a#b@example.com" }), cs, "config.from", "must not contain"},
		{"graph with a host", mod(baseGraph(), func(c *ChannelConfig) { c.Host = "smtp.example.com" }), cs, "config.host", "not used by the Microsoft Graph"},
		{"graph with a port", mod(baseGraph(), func(c *ChannelConfig) { c.Port = 25 }), cs, "config.port", ""},
		{"graph with security", mod(baseGraph(), func(c *ChannelConfig) { c.Security = "tls" }), cs, "config.security", ""},
		{"graph with a user name", mod(baseGraph(), func(c *ChannelConfig) { c.Username = "u" }), cs, "config.username", ""},
		{"graph with a password", baseGraph(), ChannelSecrets{ClientSecret: "x-client-secret", Password: "pw"}, "secrets.password", ""},
		{"graph with skip verify", mod(baseGraph(), func(c *ChannelConfig) { c.TLSSkipVerify = true }), cs, "config.tlsSkipVerify", ""},
		{"graph with an auth mechanism", mod(baseGraph(), func(c *ChannelConfig) { c.AuthMechanism = "plain" }), cs, "config.authMechanism", ""},
		{"graph with a helo name", mod(baseGraph(), func(c *ChannelConfig) { c.HeloName = "h.example.com" }), cs, "config.heloName", ""},
		{"graph with a CA", mod(baseGraph(), func(c *ChannelConfig) { c.TLSCAPem = cert }), cs, "config.tlsCaPem", ""},
		{"graph with a return path", mod(baseGraph(), func(c *ChannelConfig) { c.ReturnPath = "r@example.com" }), cs, "config.returnPath", ""},
		{"graph secret expiry ok", mod(baseGraph(), func(c *ChannelConfig) { c.SecretExpiresAt = soon }), cs, "", ""},
		{"graph shares the common rules", mod(baseGraph(), func(c *ChannelConfig) { c.To = nil }), cs, "config.to", ""},
		{"graph shares the layout enum", mod(baseGraph(), func(c *ChannelConfig) { c.Layout = "x" }), cs, "config.layout", ""},
	} {
		is := ValidateChannel(Guard{}, TypeEmail, tc.cfg, tc.sec)
		switch {
		case tc.bad == "" && len(is) != 0:
			t.Errorf("%s: unexpected issues %v", tc.name, is)
		case tc.bad != "":
			found := false
			for _, i := range is {
				if i.Field == tc.bad && strings.Contains(i.Message, tc.msg) {
					found = true
				}
			}
			if !found {
				t.Errorf("%s: want an issue on %s containing %q, got %v", tc.name, tc.bad, tc.msg, is)
			}
		}
		for _, i := range is { // no message ever repeats a secret
			if strings.Contains(i.Message, "client-secret-value") || strings.Contains(i.Message, "x-client-secret") {
				t.Errorf("%s: a secret is in the message %q", tc.name, i.Message)
			}
		}
	}
}

// The Guard names the Microsoft hosts of the chosen cloud, so an operator who set VDCM_MON_NOTIFY_ALLOW_HOSTS knows what to add.
func TestValidateGraphGuardNamesTheCloudHosts(t *testing.T) {
	cs := ChannelSecrets{ClientSecret: "s3cret-value"}
	for _, tc := range []struct{ cloud, login, graph string }{
		{"", "login.microsoftonline.com", "graph.microsoft.com"},
		{"global", "login.microsoftonline.com", "graph.microsoft.com"},
		{"usgov", "login.microsoftonline.us", "graph.microsoft.us"},
		{"china", "login.chinacloudapi.cn", "microsoftgraph.chinacloudapi.cn"},
	} {
		cfg := baseGraph()
		cfg.Cloud = tc.cloud
		if l, g, ok := GraphHosts(tc.cloud); !ok || l != tc.login || g != tc.graph {
			t.Errorf("GraphHosts(%q) = %q %q %v", tc.cloud, l, g, ok)
		}
		if is := ValidateChannel(Guard{}, TypeEmail, cfg, cs); len(is) != 0 {
			t.Errorf("%s: an open guard refused: %v", tc.cloud, is)
		}
		// An allow-list that has neither host: the message names both and the variable.
		is := ValidateChannel(Guard{AllowHosts: []string{"smtp.example.com"}}, TypeEmail, cfg, cs)
		if len(is) != 1 || is[0].Field != "config.transport" {
			t.Fatalf("%s: issues = %v", tc.cloud, is)
		}
		for _, want := range []string{tc.login, tc.graph, "VDCM_MON_NOTIFY_ALLOW_HOSTS"} {
			if !strings.Contains(is[0].Message, want) {
				t.Errorf("%s: %q does not name %s", tc.cloud, is[0].Message, want)
			}
		}
		// Both allowed: valid. Only one of them: still refused.
		if is := ValidateChannel(Guard{AllowHosts: []string{tc.login, tc.graph}}, TypeEmail, cfg, cs); len(is) != 0 {
			t.Errorf("%s: both hosts allowed but %v", tc.cloud, is)
		}
		if is := ValidateChannel(Guard{AllowHosts: []string{tc.graph}}, TypeEmail, cfg, cs); len(is) != 1 {
			t.Errorf("%s: only the Graph host allowed: %v", tc.cloud, is)
		}
	}
	// The SMTP transport is not affected by the Microsoft names.
	if is := ValidateChannel(Guard{AllowHosts: []string{"smtp.example.com"}}, TypeEmail, baseSMTP(), ChannelSecrets{}); len(is) != 0 {
		t.Errorf("smtp with its host allowed: %v", is)
	}
}

func TestEffectiveTransport(t *testing.T) {
	if EffectiveTransport(ChannelConfig{}) != "smtp" || EffectiveTransport(ChannelConfig{Transport: "graph"}) != "graph" {
		t.Error("EffectiveTransport")
	}
}

// Factory.New re-validates and builds the Graph sender for transport "graph" (WP3; graph_transport_test.go has the rest).
func TestFactoryBuildsTheGraphSender(t *testing.T) {
	g, err := Factory{Guard: Guard{}}.New(TypeEmail, baseGraph(), ChannelSecrets{ClientSecret: "csecret-value"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := g.(*graphSender); !ok {
		t.Errorf("sender = %T", g)
	}
	s, err := Factory{Guard: Guard{}}.New(TypeEmail, baseSMTP(), ChannelSecrets{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.(*emailSender); !ok {
		t.Errorf("sender = %T", s)
	}
}

// ---- secrets -------------------------------------------------------------------

func TestClientSecretMergeSetAndEmpty(t *testing.T) {
	stored := ChannelSecrets{Password: "pw", ClientSecret: "old-client-secret"}
	if got := stored.Merge(ChannelSecrets{Password: "new"}); got.ClientSecret != "old-client-secret" || got.Password != "new" {
		t.Errorf("an omitted client secret was not kept: %+v", got)
	}
	if got := stored.Merge(ChannelSecrets{ClientSecret: "new-client-secret"}); got.ClientSecret != "new-client-secret" || got.Password != "pw" {
		t.Errorf("a new client secret was not applied: %+v", got)
	}
	set := ChannelSecrets{ClientSecret: "x"}.SecretsSet()
	if !set["clientSecret"] || set["password"] {
		t.Errorf("SecretsSet = %v", set)
	}
	for _, k := range []string{"password", "clientSecret", "webhookUrl", "botToken", "hmacSecret", "headers"} {
		if _, ok := set[k]; !ok {
			t.Errorf("SecretsSet has no %q", k)
		}
	}
	if (ChannelSecrets{ClientSecret: "x"}).IsEmpty() || !(ChannelSecrets{}).IsEmpty() {
		t.Error("IsEmpty ignores the client secret")
	}
	want := []string{"password", "clientSecret"}
	if got := (ChannelSecrets{Password: "a", ClientSecret: "b"}).changed(); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("changed = %v", got)
	}
	if got := (ChannelSecrets{}).changed(); got == nil || len(got) != 0 {
		t.Errorf("changed of nothing = %#v", got)
	}
}

type echoSender struct{ msg string }

func (e echoSender) Send(context.Context, Message) (SendInfo, error) {
	return SendInfo{}, errors.New(e.msg)
}

// Neither the password nor the client secret appears in an error that leaves the dispatcher, whatever the server echoed.
func TestSecretsNeverAppearInErrors(t *testing.T) {
	const pw, cs = "Passw0rd-unique-1", "Cl13nt-S3cret-unique-2"
	keys := testKeys(t)
	enc, err := EncryptSecrets(keys, ChannelSecrets{Password: pw, ClientSecret: cs})
	if err != nil {
		t.Fatal(err)
	}
	sec := ChannelSecrets{Password: pw, ClientSecret: cs}
	if got := sec.scrub("535 bad login " + pw + " and client_secret=" + cs); strings.Contains(got, pw) || strings.Contains(got, cs) {
		t.Errorf("scrub left a secret: %q", got)
	}
	for _, perm := range []bool{false, true} {
		d := &Dispatcher{Keys: keys, NewSender: func(string, ChannelConfig, ChannelSecrets) (Sender, error) {
			return echoSender{"the server said: " + pw + " / " + cs + " / " + strings.ToUpper("x") + "\r\nsecond line " + cs}, nil
		}}
		if perm {
			d.NewSender = func(string, ChannelConfig, ChannelSecrets) (Sender, error) {
				return permSender{"AADSTS7000215 " + cs + " " + pw}, nil
			}
		}
		_, err := d.Send(context.Background(), ChannelRecord{Type: TypeEmail, SecretEnc: enc}, sampleMsg())
		if err == nil || strings.Contains(err.Error(), pw) || strings.Contains(err.Error(), cs) {
			t.Errorf("permanent=%v: err = %v", perm, err)
		}
		if perm != IsPermanent(err) {
			t.Errorf("permanent=%v but IsPermanent=%v", perm, IsPermanent(err))
		}
	}
}

type permSender struct{ msg string }

func (p permSender) Send(context.Context, Message) (SendInfo, error) {
	return SendInfo{}, Permanent(errors.New(p.msg))
}

// A channel stored before the new fields existed has no new key; it round-trips unchanged and behaves as it did.
func TestOldStoredEmailChannelIsUnchanged(t *testing.T) {
	const old = `{"host":"smtp.example.com","port":587,"security":"starttls","username":"monitor","from":"Monitor <monitor@example.com>","to":["noc@example.com","duty@example.com"],"subjectPrefix":"[vDCM]","tlsSkipVerify":true,"rateLimitPerMinute":20}`
	var c ChannelConfig
	if err := json.Unmarshal([]byte(old), &c); err != nil {
		t.Fatal(err)
	}
	back, _ := json.Marshal(c)
	var a, b map[string]any
	_ = json.Unmarshal([]byte(old), &a)
	_ = json.Unmarshal(back, &b)
	if fmt.Sprint(a) != fmt.Sprint(b) {
		t.Errorf("round trip changed the config:\n%s\n%s", old, back)
	}
	for _, k := range []string{"transport", "authMechanism", "heloName", "tlsCaPem", "returnPath", "tenantId", "clientId", "cloud", "cc", "bcc", "replyTo", "layout", "subjectStyle", "importance", "timeZone", "secretExpiresAt"} {
		if _, ok := b[k]; ok {
			t.Errorf("a new key %q is written for an old channel", k)
		}
	}
	if is := ValidateChannel(Guard{}, TypeEmail, c, ChannelSecrets{Password: "pw"}); len(is) != 0 {
		t.Errorf("an old channel no longer validates: %v", is)
	}
	if EffectiveTransport(c) != "smtp" {
		t.Error("an old channel is not SMTP")
	}
	// The defaults are today's behaviour: compact body, status subject, no Cc, no Reply-To, no extra recipients.
	s, err := Factory{Guard: Guard{}}.New(TypeEmail, c, ChannelSecrets{Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	o := s.(*emailSender).opts()
	if o.Layout != "" || o.SubjectStyle != "" || o.Importance != "" || o.ReplyTo != "" || len(o.Cc) != 0 || len(o.Bcc) != 0 || o.TimeZone != nil {
		t.Errorf("an old channel got new behaviour: %+v", o)
	}
	env, _ := o.envelope()
	if fmt.Sprint(env) != "[noc@example.com duty@example.com]" {
		t.Errorf("envelope = %v", env)
	}
}

// The new keys survive a JSON round trip and the API body carries them.
func TestNewConfigKeysRoundTrip(t *testing.T) {
	in := baseGraph()
	in.Cc, in.Bcc, in.ReplyTo, in.Layout, in.SubjectStyle, in.Importance, in.TimeZone, in.Cloud, in.SecretExpiresAt =
		[]string{"c@example.com"}, []string{"b@example.com"}, "r@example.com", "wide", "thread", "normal", "Europe/Berlin", "usgov", "2027-05-01"
	raw, _ := json.Marshal(in)
	for _, k := range []string{`"transport":"graph"`, `"tenantId"`, `"clientId"`, `"cloud":"usgov"`, `"cc":["c@example.com"]`, `"bcc":["b@example.com"]`, `"replyTo"`,
		`"layout":"wide"`, `"subjectStyle":"thread"`, `"importance":"normal"`, `"timeZone":"Europe/Berlin"`, `"secretExpiresAt":"2027-05-01"`} {
		if !strings.Contains(string(raw), k) {
			t.Errorf("%s missing from %s", k, raw)
		}
	}
	var out ChannelConfig
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprintf("%+v", in) != fmt.Sprintf("%+v", out) {
		t.Errorf("round trip: %+v != %+v", in, out)
	}
}

// ---- API -----------------------------------------------------------------------

// GET never returns a secret value, only that it is set; the audit log has the names of what changed and no value.
func TestAPINeverReturnsEmailSecretsAndAuditsTheirNames(t *testing.T) {
	r := newHTTPRig(t)
	const pw, cs = "Passw0rd-unique-1", "Cl13nt-S3cret-unique-2"
	smtp := r.mustCreateChannel(map[string]any{"name": "smtp", "type": "email",
		"config":  map[string]any{"host": "smtp.example.com", "port": 587, "security": "starttls", "username": "u", "from": "m@example.com", "to": []string{"n@example.com"}, "layout": "wide", "secretExpiresAt": "2030-01-01"},
		"secrets": map[string]any{"password": pw}})
	graph := r.mustCreateChannel(map[string]any{"name": "graph", "type": "email",
		"config": map[string]any{"transport": "graph", "tenantId": testGUID1, "clientId": testGUID2, "cloud": "usgov", "from": "m@example.com", "to": []string{"n@example.com"},
			"cc": []string{"c@example.com"}, "replyTo": "r@example.com", "subjectStyle": "thread", "importance": "normal", "timeZone": "Europe/Berlin"},
		"secrets": map[string]any{"clientSecret": cs}})
	if set := graph["secretsSet"].(map[string]any); set["clientSecret"] != true || set["password"] != false {
		t.Errorf("secretsSet = %v", set)
	}
	cfg := graph["config"].(map[string]any)
	for k, want := range map[string]string{"transport": "graph", "tenantId": testGUID1, "clientId": testGUID2, "cloud": "usgov", "replyTo": "r@example.com", "subjectStyle": "thread", "importance": "normal", "timeZone": "Europe/Berlin"} {
		if cfg[k] != want {
			t.Errorf("config.%s = %v, want %s", k, cfg[k], want)
		}
	}
	if smtp["config"].(map[string]any)["secretExpiresAt"] != "2030-01-01" {
		t.Errorf("secretExpiresAt lost: %v", smtp["config"])
	}
	_, _, list := r.do("GET", "/api/v1/notification-channels", "operator", nil)
	_, _, one := r.do("GET", "/api/v1/notification-channels/"+graph["id"].(string), "operator", nil)
	for name, raw := range map[string]string{"list": list, "get": one, "create smtp": mustJSON(smtp), "create graph": mustJSON(graph)} {
		if strings.Contains(raw, cs) || strings.Contains(raw, pw) {
			t.Errorf("%s response leaks a secret: %s", name, raw)
		}
	}
	// A PATCH that only rotates the client secret: audited by name, never by value.
	code, _, raw := r.do("PATCH", "/api/v1/notification-channels/"+graph["id"].(string), "engineer", map[string]any{"secrets": map[string]any{"clientSecret": "N3w-Cl13nt-S3cret-3"}})
	if code != 200 || strings.Contains(raw, "N3w-Cl13nt") {
		t.Fatalf("patch: %d %s", code, raw)
	}
	// And one that sends none.
	r.do("PATCH", "/api/v1/notification-channels/"+graph["id"].(string), "engineer", map[string]any{"enabled": false})
	var updates []auditRow
	for _, a := range r.auth.audits {
		if strings.Contains(a.Before+a.After, cs) || strings.Contains(a.Before+a.After, pw) || strings.Contains(a.Before+a.After, "N3w-Cl13nt") {
			t.Errorf("audit %s leaks a secret: %s", a.Action, a.After)
		}
		if a.Action == "notification_channel.update" {
			updates = append(updates, a)
		}
	}
	if len(updates) != 2 || !strings.Contains(updates[0].After, `"secretsChanged":["clientSecret"]`) || !strings.Contains(updates[1].After, `"secretsChanged":[]`) {
		t.Errorf("secretsChanged: %+v", updates)
	}
	// The Graph channel is rejected by the production guard when its hosts are not allowed.
	h := &Handlers{Config: r.cfg, Windows: r.cfg, Auth: r.auth, Keys: testKeys(t), Guard: Guard{AllowHosts: []string{"smtp.example.com"}}}
	mux := http.NewServeMux()
	h.Register(mux)
	in := channelIn{Name: "g2", Type: "email", Enabled: true, Config: baseGraph(), Secrets: ChannelSecrets{ClientSecret: "x-secret-value"}}
	if _, is := h.buildChannel(in, nil); len(is) != 1 || !strings.Contains(is[0].Message, "login.microsoftonline.com and graph.microsoft.com") {
		t.Errorf("issues = %v", is)
	}
}

func mustJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

// The test answer carries what the sender learned; the audit entry says which transport was tested and whether it worked.
func TestChannelTestAnswerHasDetailAndAuditHasTransport(t *testing.T) {
	r := newHTTPRig(t)
	ch := r.mustCreateChannel(map[string]any{"name": "mail", "type": "email",
		"config": map[string]any{"host": "smtp.example.com", "port": 587, "security": "starttls", "from": "m@example.com", "to": []string{"n@example.com"}}})
	id := ch["id"].(string)
	info := SendInfo{HTTPStatus: 0, Reply: "250 2.6.0 queued", Steps: []SendStep{{Name: "connect", OK: true, Ms: 12}, {Name: "data", OK: true, Ms: 3, Note: "ok"}},
		Warnings: []string{"public address not set"}}
	h := &Handlers{Config: r.cfg, Windows: r.cfg, Labels: r.cfg, Auth: r.auth, Keys: testKeys(t), Guard: devGuard, Clock: fixedClock{r.now},
		Dispatch: &Dispatcher{Keys: testKeys(t), NewSender: func(string, ChannelConfig, ChannelSecrets) (Sender, error) { return infoSender{info}, nil }}}
	mux := http.NewServeMux()
	h.Register(mux)
	r.mux = mux
	code, out, raw := r.do("POST", "/api/v1/notification-channels/"+id+"/test", "engineer", nil)
	if code != 200 || out["ok"] != true {
		t.Fatalf("%d %s", code, raw)
	}
	d, _ := out["detail"].(map[string]any)
	if d["reply"] != "250 2.6.0 queued" || len(d["steps"].([]any)) != 2 || d["warnings"].([]any)[0] != "public address not set" {
		t.Errorf("detail = %v", out["detail"])
	}
	if st := d["steps"].([]any)[1].(map[string]any); st["name"] != "data" || st["ok"] != true || st["ms"] != float64(3) || st["note"] != "ok" {
		t.Errorf("step = %v", st)
	}
	last := r.auth.audits[len(r.auth.audits)-1]
	if last.Action != "notification_channel.test" || last.After != `{"ok":true,"transport":"smtp"}` {
		t.Errorf("audit = %+v", last)
	}
	// A sender that reports nothing leaves "detail" out, so the answer is what it was.
	h.Dispatch.NewSender = func(string, ChannelConfig, ChannelSecrets) (Sender, error) { return infoSender{}, nil }
	_, out, raw = r.do("POST", "/api/v1/notification-channels/"+id+"/test", "engineer", nil)
	if _, has := out["detail"]; has || strings.Contains(raw, "detail") {
		t.Errorf("empty detail was written: %s", raw)
	}
	// A non-email channel has no transport in its audit entry.
	hook := r.mustCreateChannel(map[string]any{"name": "hook", "type": "webhook", "config": map[string]any{"url": "https://example.com/x"}})
	r.do("POST", "/api/v1/notification-channels/"+hook["id"].(string)+"/test", "engineer", nil)
	if last := r.auth.audits[len(r.auth.audits)-1]; last.After != `{"ok":true}` {
		t.Errorf("webhook audit = %+v", last)
	}
}

type infoSender struct{ info SendInfo }

func (i infoSender) Send(context.Context, Message) (SendInfo, error) { return i.info, nil }
