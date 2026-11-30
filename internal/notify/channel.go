package notify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Channel types (notification_channel.type).
const (
	TypeEmail    = "email"
	TypeTeams    = "teams"
	TypeSlack    = "slack"
	TypeTelegram = "telegram"
	TypeWebhook  = "webhook"
)

// ChannelTypes lists the supported types.
var ChannelTypes = []string{TypeEmail, TypeTeams, TypeSlack, TypeTelegram, TypeWebhook}

// Sender delivers one message over one channel. Implementations return an
// error made with Permanent when retrying cannot help (rejected credentials, a
// URL that does not exist); every other error is retried.
type Sender interface {
	Send(ctx context.Context, m Message) (SendInfo, error)
}

// SendInfo is what a successful or failed send learned about the exchange. Every field is additive: a sender fills what it
// knows and the rest stays zero.
type SendInfo struct {
	HTTPStatus int
	// Reply is the final answer of the server, scrubbed of secrets: for SMTP "250 2.6.0 ... Queued mail for delivery", for
	// Graph "202 Accepted request-id ...". Shown by the test button; never contains a secret.
	Reply string
	// Steps lists what the sender did (connect, starttls, auth, rcpt, data) with the time each took.
	Steps []SendStep
	// Warnings are problems that did not fail the send (a rejected recipient, a missing public link, a secret about to expire).
	Warnings []string
	// RetryAfter is the server's request to wait before the next attempt (HTTP 429 or 503 with Retry-After); zero if none.
	RetryAfter time.Duration
}

// SendStep is one step of a send, for the test result.
type SendStep struct {
	Name string `json:"name"`
	OK   bool   `json:"ok"`
	Ms   int64  `json:"ms"`
	Note string `json:"note,omitempty"`
}

type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent marks err as not worth retrying.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// IsPermanent reports whether err was marked with Permanent.
func IsPermanent(err error) bool {
	var p permanentError
	return errors.As(err, &p)
}

// ChannelConfig is the non-secret configuration of a channel
// (notification_channel.config). One struct for all types; each type uses its
// own fields and validation rejects the others.
type ChannelConfig struct {
	// email
	Host          string   `json:"host,omitempty"`
	Port          int      `json:"port,omitempty"`
	Security      string   `json:"security,omitempty"` // none, starttls, tls
	Username      string   `json:"username,omitempty"`
	From          string   `json:"from,omitempty"`
	To            []string `json:"to,omitempty"`
	SubjectPrefix string   `json:"subjectPrefix,omitempty"`
	TLSSkipVerify bool     `json:"tlsSkipVerify,omitempty"`
	// email, added by docs/DESIGN_EMAIL_CHANNEL_2026-11-18.md 7.1. All optional: a channel stored before they existed has none
	// of them and behaves exactly as it did (SMTP, compact layout, status subjects).
	Transport     string   `json:"transport,omitempty"`     // "" or smtp, graph
	AuthMechanism string   `json:"authMechanism,omitempty"` // smtp: "" or auto, plain, login (xoauth2 is not supported yet)
	HeloName      string   `json:"heloName,omitempty"`      // smtp: name sent in EHLO
	TLSCAPem      string   `json:"tlsCaPem,omitempty"`      // smtp: extra trusted CA certificates (PEM, public data, not a secret)
	ReturnPath    string   `json:"returnPath,omitempty"`    // smtp: envelope sender
	TenantID      string   `json:"tenantId,omitempty"`      // graph: Entra tenant (GUID or domain); an identifier, not a secret
	ClientID      string   `json:"clientId,omitempty"`      // graph: application (client) ID; an identifier, not a secret
	Cloud         string   `json:"cloud,omitempty"`         // graph: global (default), usgov, china
	Cc            []string `json:"cc,omitempty"`
	Bcc           []string `json:"bcc,omitempty"`
	ReplyTo       string   `json:"replyTo,omitempty"`
	Layout        string   `json:"layout,omitempty"`       // "" or compact, wide
	SubjectStyle  string   `json:"subjectStyle,omitempty"` // "" or status, thread
	Importance    string   `json:"importance,omitempty"`   // "" or auto, normal
	TimeZone      string   `json:"timeZone,omitempty"`     // IANA name; "" is UTC
	// SecretExpiresAt is the day (YYYY-MM-DD) the password or client secret expires; informational, drives a warning in the UI.
	SecretExpiresAt string `json:"secretExpiresAt,omitempty"`
	// telegram
	ChatID string `json:"chatId,omitempty"`
	// webhook
	URL    string `json:"url,omitempty"`
	Format string `json:"format,omitempty"` // json (default) or alertmanager
	// HeaderNames lists the custom headers (their values are secrets). Derived
	// from the secrets when a channel is saved; whatever a client sends is ignored.
	HeaderNames []string `json:"headerNames,omitempty"`
	// all types
	RateLimitPerMinute int `json:"rateLimitPerMinute,omitempty"` // 0: DefaultRatePerMinute
}

// ChannelSecrets are the secret settings of a channel, stored encrypted
// (notification_channel.secret_enc) and never returned by the API.
type ChannelSecrets struct {
	Password     string            `json:"password,omitempty"`     // email (smtp)
	ClientSecret string            `json:"clientSecret,omitempty"` // email (graph): the Entra application's client secret
	WebhookURL   string            `json:"webhookUrl,omitempty"`   // slack, teams
	BotToken     string            `json:"botToken,omitempty"`     // telegram
	HMACSecret   string            `json:"hmacSecret,omitempty"`   // webhook signature key
	Headers      map[string]string `json:"headers,omitempty"`      // webhook custom headers
}

// SecretsSet says which secrets exist, without their values.
func (s ChannelSecrets) SecretsSet() map[string]bool {
	return map[string]bool{
		"password": s.Password != "", "clientSecret": s.ClientSecret != "", "webhookUrl": s.WebhookURL != "", "botToken": s.BotToken != "",
		"hmacSecret": s.HMACSecret != "", "headers": len(s.Headers) > 0,
	}
}

// changed names the secrets that a request sets (the non-empty ones; headers when the map is present, which is how a request
// clears them). Names only: the audit log records that a rotation happened, never what it was rotated to.
func (s ChannelSecrets) changed() []string {
	out := []string{}
	for _, f := range []struct {
		name string
		set  bool
	}{{"password", s.Password != ""}, {"clientSecret", s.ClientSecret != ""}, {"webhookUrl", s.WebhookURL != ""},
		{"botToken", s.BotToken != ""}, {"hmacSecret", s.HMACSecret != ""}, {"headers", s.Headers != nil}} {
		if f.set {
			out = append(out, f.name)
		}
	}
	return out
}

// IsEmpty reports that no secret is set.
func (s ChannelSecrets) IsEmpty() bool {
	for _, set := range s.SecretsSet() {
		if set {
			return false
		}
	}
	return true
}

// Merge returns s with the non-empty fields of in applied: an omitted secret
// keeps its stored value, which is what lets a client edit a channel without
// ever having seen the secrets.
func (s ChannelSecrets) Merge(in ChannelSecrets) ChannelSecrets {
	if in.Password != "" {
		s.Password = in.Password
	}
	if in.ClientSecret != "" {
		s.ClientSecret = in.ClientSecret
	}
	if in.WebhookURL != "" {
		s.WebhookURL = in.WebhookURL
	}
	if in.BotToken != "" {
		s.BotToken = in.BotToken
	}
	if in.HMACSecret != "" {
		s.HMACSecret = in.HMACSecret
	}
	if in.Headers != nil {
		s.Headers = in.Headers
	}
	return s
}

// values lists the secret values, for scrubbing them from error text.
func (s ChannelSecrets) values() []string {
	out := []string{}
	for _, v := range []string{s.Password, s.ClientSecret, s.WebhookURL, s.BotToken, s.HMACSecret} {
		if v != "" {
			out = append(out, v)
		}
	}
	for _, v := range s.Headers {
		if v != "" {
			out = append(out, v)
		}
	}
	// The parts of a webhook URL that identify it are secrets too: a server may
	// echo the token alone, not the whole URL.
	if u, err := url.Parse(s.WebhookURL); err == nil {
		segs := strings.Split(strings.Trim(u.Path, "/"), "/")
		for i, seg := range segs {
			if len(seg) >= 12 || (i == len(segs)-1 && len(seg) >= 6) {
				out = append(out, seg)
			}
		}
		for _, vals := range u.Query() {
			out = append(out, vals...)
		}
	}
	return out
}

// scrub removes secrets from text that may end up in the delivery log.
func (s ChannelSecrets) scrub(text string) string {
	for _, v := range s.values() {
		if len(v) >= 4 {
			text = strings.ReplaceAll(text, v, "***")
		}
	}
	return text
}

// DefaultRatePerMinute is the per-channel send limit when none is configured.
const DefaultRatePerMinute = 30

// FieldIssue is one problem found by ValidateChannel.
type FieldIssue struct{ Field, Message string }

var (
	reservedHeaders = map[string]bool{
		"host": true, "content-length": true, "content-type": true, "transfer-encoding": true, "connection": true,
		"user-agent": true, "x-vdcm-signature": true, "x-vdcm-timestamp": true, "x-vdcm-delivery": true, "x-vdcm-event": true,
	}
	headerNameRE = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	chatIDRE     = regexp.MustCompile(`^(-?[0-9]{1,20}|@[A-Za-z0-9_]{4,64})$`)
	hostRE       = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
)

// ValidateChannel checks a complete channel configuration (secrets already
// merged with the stored ones) and returns the problems found.
func ValidateChannel(g Guard, typ string, c ChannelConfig, s ChannelSecrets) []FieldIssue {
	var out []FieldIssue
	add := func(f, m string) { out = append(out, FieldIssue{f, m}) }
	if c.RateLimitPerMinute < 0 || c.RateLimitPerMinute > 6000 {
		add("config.rateLimitPerMinute", "must be between 0 (default) and 6000")
	}
	webhookURL := func(field, raw string) {
		if raw == "" {
			add(field, "required")
		} else if err := g.CheckURL(raw); err != nil {
			add(field, err.Error())
		}
	}
	switch typ {
	case TypeEmail:
		out = append(out, validateEmail(g, c, s)...)
	case TypeSlack, TypeTeams:
		webhookURL("secrets.webhookUrl", s.WebhookURL)
	case TypeTelegram:
		if s.BotToken == "" {
			add("secrets.botToken", "required")
		} else if !regexp.MustCompile(`^[0-9]{3,20}:[A-Za-z0-9_-]{20,100}$`).MatchString(s.BotToken) {
			add("secrets.botToken", "does not look like a bot token (123456:ABC...)")
		}
		if !chatIDRE.MatchString(c.ChatID) {
			add("config.chatId", "a numeric chat ID or @channelname")
		}
	case TypeWebhook:
		webhookURL("config.url", c.URL)
		switch c.Format {
		case "", "json", "alertmanager":
		default:
			add("config.format", "must be json or alertmanager")
		}
		if len(s.Headers) > 20 {
			add("secrets.headers", "at most 20 headers")
		}
		for k, v := range s.Headers {
			if !headerNameRE.MatchString(k) || reservedHeaders[strings.ToLower(k)] {
				add("secrets.headers", fmt.Sprintf("header name %q is not allowed", k))
				break
			}
			if strings.ContainsAny(v, "\r\n") || len(v) > 1000 {
				add("secrets.headers", fmt.Sprintf("value of %q must be one line of at most 1000 characters", k))
				break
			}
		}
	default:
		add("type", "must be email, teams, slack, telegram or webhook")
	}
	return out
}

func validIPLiteral(h string) bool {
	h = strings.Trim(h, "[]")
	return strings.Contains(h, ":") && regexp.MustCompile(`^[0-9A-Fa-f:.]+$`).MatchString(h)
}

// Factory builds Senders. The zero value works: a default guard and timeouts.
type Factory struct {
	Guard   Guard
	Timeout time.Duration
	// HTTP overrides the guarded client (tests that need TLS).
	HTTP *http.Client
	// TelegramBase overrides https://api.telegram.org (tests).
	TelegramBase string
	// Hostname is used in the Message-ID of mails; default "vdcm-monitor".
	Hostname string
}

func (f Factory) timeout() time.Duration {
	if f.Timeout > 0 {
		return f.Timeout
	}
	return 20 * time.Second
}

func (f Factory) client() *http.Client {
	if f.HTTP != nil {
		return f.HTTP
	}
	return f.Guard.HTTPClient(f.timeout())
}

// New builds the Sender for a channel. The configuration is validated again:
// what the database holds is not trusted to still satisfy the guard.
func (f Factory) New(typ string, c ChannelConfig, s ChannelSecrets) (Sender, error) {
	if issues := ValidateChannel(f.Guard, typ, c, s); len(issues) > 0 {
		return nil, Permanent(fmt.Errorf("channel configuration is invalid: %s: %s", issues[0].Field, issues[0].Message))
	}
	switch typ {
	case TypeEmail:
		if EffectiveTransport(c) == EmailTransportGraph {
			// Validation above consulted the Guard for both hosts of the cloud (with the allow-list hint); the client dials
			// through the Guard again at connection time. The token cache and the throttle table are process-wide.
			gs, err := newGraphSender(c, s.ClientSecret, f.client(), f.timeout(), f.Hostname)
			if err != nil {
				return nil, err
			}
			return gs, nil
		}
		return &emailSender{cfg: c, pass: s.Password, guard: f.Guard, timeout: f.timeout(), host: f.Hostname}, nil
	case TypeSlack:
		return &slackSender{hc: f.client(), sec: s}, nil
	case TypeTeams:
		return &teamsSender{hc: f.client(), sec: s}, nil
	case TypeTelegram:
		return &telegramSender{hc: f.client(), sec: s, chatID: c.ChatID, base: f.TelegramBase}, nil
	case TypeWebhook:
		return &webhookSender{hc: f.client(), sec: s, cfg: c}, nil
	}
	return nil, Permanent(fmt.Errorf("unknown channel type %q", typ))
}
