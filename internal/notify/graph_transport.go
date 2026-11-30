package notify

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// The Microsoft Graph transport of the email channel (docs/DESIGN_EMAIL_CHANNEL_2026-11-18.md 4.2, 8.1).
//
// The request is POST https://<graph>/v1.0/users/<from>/sendMail, Content-Type text/plain, body the base64 of the complete MIME
// message that the SMTP transport sends too (buildMIME with BccHeader). Unverified assumptions, to be settled by the first
// real-tenant test (design 10.2, T1/T2):
//
//  1. sendMail accepts a base64 MIME body with Content-Type text/plain (documented by Microsoft; confidence medium-high).
//  2. Exchange Online keeps our Message-ID, References and In-Reply-To (it may rewrite Message-ID).
//  3. A Bcc: header in the MIME makes Exchange deliver to the Bcc recipients and hide them from the others.
//  4. The message is saved to Sent Items. MIME mode has no saveToSentItems switch, so none is sent and the option is not offered
//     (design 4.2); the JSON form would be the fallback if the owner needs it off.
//  5. Graph's answer to a successful send is 202 with an empty body; its error body is {"error":{"code","message"}}.
//  6. The status mapping below (400/403/404/413 permanent, 408/429/5xx retryable) matches what Exchange Online really does.

// graphSender is the Sender of an email channel with transport "graph".
type graphSender struct {
	cfg     ChannelConfig
	secret  string
	hc      *http.Client
	timeout time.Duration
	host    string // Factory.Hostname: the Message-ID domain when the From address has none

	login, graph string // host names of the cloud
	cloud        string

	// Tests only (never reachable from configuration): replace the scheme and host of the two endpoints, e.g. an httptest
	// server. The token scope keeps the real Graph host.
	loginBase, graphBase string

	tokens    *tokenCache    // nil: the process-wide cache
	cooldowns *cooldownTable // nil: the process-wide table
	now       func() time.Time
}

// newGraphSender builds the sender for a validated configuration. hc is the guarded client (Factory.client): its dialer applies
// the egress guard to both Microsoft hosts, and redirects are refused whatever the client's own policy is.
func newGraphSender(c ChannelConfig, secret string, hc *http.Client, timeout time.Duration, hostname string) (*graphSender, error) {
	login, graph, ok := GraphHosts(c.Cloud)
	if !ok {
		return nil, Permanent(errors.New("the cloud must be global, usgov or china"))
	}
	if err := validMailboxForPath(c.From); err != nil {
		return nil, Permanent(fmt.Errorf("the sender mailbox is not usable: %v", err))
	}
	cloud := c.Cloud
	if cloud == "" {
		cloud = "global"
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &graphSender{cfg: c, secret: secret, hc: noRedirectClient(hc), timeout: timeout, host: hostname, login: login, graph: graph, cloud: cloud}, nil
}

func (s *graphSender) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *graphSender) cooldownTable() *cooldownTable {
	if s.cooldowns != nil {
		return s.cooldowns
	}
	return graphCooldowns
}

func (s *graphSender) loginURL() string {
	if s.loginBase != "" {
		return strings.TrimRight(s.loginBase, "/")
	}
	return "https://" + s.login
}

func (s *graphSender) graphURL() string {
	if s.graphBase != "" {
		return strings.TrimRight(s.graphBase, "/")
	}
	return "https://" + s.graph
}

// opts is the MIME configuration: exactly what the SMTP path uses, plus the Bcc header Graph reads recipients from.
func (s *graphSender) opts() emailOpts {
	es := emailSender{cfg: s.cfg, host: s.host, now: s.now}
	o := es.opts()
	o.BccHeader = true
	return o
}

// Send posts the message. One deadline covers the token and the send; a 401 drops the token and repeats the request once.
func (s *graphSender) Send(ctx context.Context, m Message) (SendInfo, error) {
	var info SendInfo
	scrub := &secretScrubber{}
	scrub.add(s.secret)
	fail := func(err error) (SendInfo, error) { return s.fail(info, scrub, err) }

	from, ok := cleanAddr(s.cfg.From)
	if !ok {
		return info, Permanent(errors.New("the From address is not valid"))
	}
	data, err := buildMIME(m, s.opts())
	if err != nil {
		return info, Permanent(err) // nothing was sent and nothing will make it better
	}
	if len(s.cfg.Bcc) > 0 {
		info.Warnings = append(info.Warnings, "Bcc recipients are sent as a Bcc header; confirm with a test that they receive the message and that the others cannot see them")
	}

	key := cooldownKey(s.cfg.TenantID, from.Address)
	if wait := s.cooldownTable().remaining(key, s.clock()); wait > 0 {
		info.RetryAfter = wait
		return info, fmt.Errorf("throttled, retry in %d s (Microsoft Graph asked to wait; no request was made)", secondsUp(wait))
	}

	ctx, cancel := context.WithTimeout(ctx, s.timeout)
	defer cancel()

	ts := newTokenSource(s.hc, s.loginURL(), s.graph, s.cloud, s.cfg.TenantID, s.cfg.ClientID, s.secret, s.tokens, s.now, scrub)
	endpoint := s.graphURL() + "/v1.0/users/" + url.PathEscape(from.Address) + "/sendMail"
	body := base64.StdEncoding.EncodeToString(data)

	for attempt := 1; ; attempt++ {
		t0 := s.clock()
		tok, cached, err := ts.Token(ctx)
		tokStep := SendStep{Name: "token", OK: err == nil, Ms: s.clock().Sub(t0).Milliseconds()}
		switch {
		case err != nil:
			tokStep.Note = oneLineMax(scrub.scrub(err.Error()), 200)
		case cached:
			tokStep.Note = "cached"
		default:
			tokStep.Note = "requested"
		}
		info.Steps = append(info.Steps, tokStep)
		if err != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				err = fmt.Errorf("timed out after %s getting a token: %w", s.timeout, err)
			}
			var te *transportError
			if errors.As(err, &te) && te.retryAfter > 0 {
				s.setCooldown(key, te.retryAfter)
			}
			return fail(err)
		}

		t1 := s.clock()
		status, hdr, rbody, err := s.post(ctx, endpoint, tok, body)
		step := SendStep{Name: "send", Ms: s.clock().Sub(t1).Milliseconds()}
		if err != nil {
			step.Note = oneLineMax(scrub.scrub(err.Error()), 200)
			info.Steps = append(info.Steps, step)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				err = fmt.Errorf("timed out after %s sending the message: %w", s.timeout, err)
			}
			return fail(err)
		}
		info.HTTPStatus = status
		ids := graphIDs(hdr, rbody)
		step.Note = fmt.Sprintf("HTTP %d", status)
		if status >= 200 && status < 300 {
			step.OK = true
			info.Steps = append(info.Steps, step)
			info.Reply = strings.TrimSpace(fmt.Sprintf("%d %s%s", status, http.StatusText(status), ids.text()))
			return info, nil
		}
		info.Steps = append(info.Steps, step)

		if status == http.StatusUnauthorized && attempt == 1 {
			// The token was refused (revoked, or issued for another audience): forget it and ask once more, inside this attempt.
			ts.Drop(tok)
			continue
		}
		info.RetryAfter = parseRetryAfter(hdr.Get("Retry-After"), s.clock())
		if info.RetryAfter > 0 {
			s.setCooldown(key, info.RetryAfter)
		}
		return fail(graphStatusError(status, ids, info.RetryAfter, scrub.scrub(graphErrorText(rbody))))
	}
}

// fail returns err as the sender's error: scrubbed, permanent when it says so, with the server's wait in info.
func (s *graphSender) fail(info SendInfo, scrub *secretScrubber, err error) (SendInfo, error) {
	var te *transportError
	text := oneLineMax(scrub.scrub(err.Error()), maxErrorText)
	out := errors.New(text)
	if IsPermanent(err) {
		return info, Permanent(out)
	}
	if errors.As(err, &te) {
		if te.retryAfter > info.RetryAfter {
			info.RetryAfter = te.retryAfter
		}
		if te.permanent {
			return info, Permanent(out)
		}
	}
	return info, out
}

// post makes one sendMail request; any error returned is a network-level failure.
func (s *graphSender) post(ctx context.Context, endpoint, token, body string) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(body))
	if err != nil {
		return 0, nil, nil, Permanent(errors.New("could not build the sendMail request"))
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "text/plain")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("client-request-id", newUUID())
	req.Header.Set("return-client-request-id", "true")
	resp, err := s.hc.Do(req)
	if err != nil {
		return 0, nil, nil, fmt.Errorf("Microsoft Graph sendMail failed: %w", err)
	}
	defer resp.Body.Close()
	return resp.StatusCode, resp.Header, readBody(resp), nil
}

func (s *graphSender) setCooldown(key string, d time.Duration) {
	if d > maxServerWait {
		d = maxServerWait
	}
	s.cooldownTable().set(key, s.clock().Add(d), s.clock())
}

// graphIDs are the identifiers Microsoft support asks for. They are not secrets, but they are checked for their shape so that
// nothing else can travel in them.
type graphRequestIDs struct{ requestID, clientRequestID string }

var idValueRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)

func graphIDs(h http.Header, body []byte) graphRequestIDs {
	pick := func(v string) string {
		if idValueRE.MatchString(v) {
			return v
		}
		return ""
	}
	ids := graphRequestIDs{requestID: pick(h.Get("request-id")), clientRequestID: pick(h.Get("client-request-id"))}
	if ids.requestID == "" || ids.clientRequestID == "" { // the error body repeats them in innerError
		var e struct {
			Error struct {
				Inner struct {
					RequestID       string `json:"request-id"`
					ClientRequestID string `json:"client-request-id"`
				} `json:"innerError"`
			} `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil {
			if ids.requestID == "" {
				ids.requestID = pick(e.Error.Inner.RequestID)
			}
			if ids.clientRequestID == "" {
				ids.clientRequestID = pick(e.Error.Inner.ClientRequestID)
			}
		}
	}
	return ids
}

func (i graphRequestIDs) text() string {
	var b strings.Builder
	if i.requestID != "" {
		b.WriteString(" request-id " + i.requestID)
	}
	if i.clientRequestID != "" {
		b.WriteString(" client-request-id " + i.clientRequestID)
	}
	return b.String()
}

// graphErrorText is what Graph said: "code: message" of its error object, else the raw body; the caller cuts it to 4 KB.
func graphErrorText(body []byte) string {
	var e struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &e) == nil && (e.Error.Code != "" || e.Error.Message != "") {
		return strings.TrimSpace(e.Error.Code + ": " + e.Error.Message)
	}
	return string(bytes.TrimSpace(body))
}

// graphStatusError classifies a failed sendMail answer (design 8.1 table) and words it for the operator (8.4). The Graph request
// id comes before the server's text so that it survives the dispatcher's cut to 500 characters. said is already scrubbed.
func graphStatusError(status int, ids graphRequestIDs, retryAfter time.Duration, said string) error {
	permanent := false
	hint := ""
	switch {
	case status == http.StatusUnauthorized:
		permanent = true
		hint = "Graph refused the access token twice (wrong tenant or audience). If the server text mentions time, the monitor's clock may be wrong: check NTP."
	case status == http.StatusBadRequest:
		permanent = true
		hint = "Graph rejected the message or a recipient address."
	case status == http.StatusForbidden:
		permanent = true
		hint = "The app has no Mail.Send application permission with admin consent, or an Exchange access policy does not allow this app to send as this mailbox. A tenant administrator must grant admin consent; after a policy change wait up to an hour."
	case status == http.StatusNotFound:
		permanent = true
		hint = "This sender mailbox does not exist in Exchange Online, is not licensed, or lives on-premises."
	case status == http.StatusRequestEntityTooLarge:
		permanent = true
		hint = "The message is too large for Graph."
	case status == http.StatusTooManyRequests:
		hint = "Microsoft is throttling this mailbox." + waitText(retryAfter) + " Retrying."
	case status == http.StatusRequestTimeout || status >= 500:
		hint = "Microsoft Graph had a temporary problem." + waitText(retryAfter) + " Retrying."
	case status >= 300 && status < 400:
		hint = "Graph answered a redirect, which is never followed."
	default:
		hint = "Unexpected answer from Graph. Retrying."
	}
	msg := fmt.Sprintf("Microsoft Graph sendMail failed: HTTP %d%s. %s", status, ids.text(), hint)
	if said != "" {
		msg += " Graph said: " + oneLineMax(said, maxErrorText)
	}
	return &transportError{msg: msg, permanent: permanent, retryAfter: retryAfter}
}

func secondsUp(d time.Duration) int { return int((d + time.Second - 1) / time.Second) }

func newUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// cooldownTable remembers, per (tenant, mailbox), until when Microsoft asked us to leave the mailbox alone, so that deliveries
// claimed in the next seconds do not each earn another 429 (design 8.1). One table for the whole process because the dispatcher
// builds a new sender for every send.
type cooldownTable struct {
	mu    sync.Mutex
	until map[string]time.Time
}

// graphCooldowns is the process-wide table.
var graphCooldowns = &cooldownTable{}

func cooldownKey(tenant, mailbox string) string {
	return strings.ToLower(tenant) + "|" + strings.ToLower(mailbox)
}

// remaining is how long the key is still cooling down at now; zero when it is not.
func (c *cooldownTable) remaining(key string, now time.Time) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	u, ok := c.until[key]
	if !ok {
		return 0
	}
	if d := u.Sub(now); d > 0 {
		return d
	}
	delete(c.until, key)
	return 0
}

// set extends the cooldown of key to until (it never shortens an existing one).
func (c *cooldownTable) set(key string, until, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.until == nil {
		c.until = map[string]time.Time{}
	}
	if len(c.until) > 1024 { // forget the expired ones; the table cannot grow without bound
		for k, u := range c.until {
			if !u.After(now) {
				delete(c.until, k)
			}
		}
	}
	if cur, ok := c.until[key]; !ok || until.After(cur) {
		c.until[key] = until
	}
}
