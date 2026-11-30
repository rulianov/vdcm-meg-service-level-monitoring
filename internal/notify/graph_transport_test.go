package notify

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// graphCall is one request that reached the fake Graph endpoint.
type graphCall struct {
	path, auth, ctype, accept, clientReqID string
	body                                   []byte
}

// graphRig is a Graph sender wired to a fake token endpoint and a fake Graph endpoint, with its own token cache, cooldown table
// and clock.
type graphRig struct {
	t     *testing.T
	idp   *fakeIdP
	gw    *httptest.Server
	clk   *gtClock
	s     *graphSender
	mu    sync.Mutex
	calls []graphCall
	// serve answers the n-th (1-based) sendMail request; nil answers 202 with request ids.
	serve func(w http.ResponseWriter, r *http.Request, n int)
	n     atomic.Int32
}

func gtConfig() ChannelConfig {
	return ChannelConfig{Transport: EmailTransportGraph, TenantID: gtTenant, ClientID: gtClient, From: "noc@example.com",
		To: []string{"ops@example.com"}, SubjectPrefix: "[VDCM]"}
}

func newGraphRig(t *testing.T, cfg ChannelConfig) *graphRig {
	t.Helper()
	r := &graphRig{t: t, idp: newFakeIdP(t), clk: newGTClock()}
	r.gw = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		n := int(r.n.Add(1))
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.calls = append(r.calls, graphCall{path: req.URL.EscapedPath(), auth: req.Header.Get("Authorization"), ctype: req.Header.Get("Content-Type"),
			accept: req.Header.Get("Accept"), clientReqID: req.Header.Get("client-request-id"), body: b})
		serve := r.serve
		r.mu.Unlock()
		if serve != nil {
			serve(w, req, n)
			return
		}
		w.Header().Set("request-id", fmt.Sprintf("rid-%d", n))
		w.Header().Set("client-request-id", req.Header.Get("client-request-id"))
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(r.gw.Close)
	s, err := newGraphSender(cfg, gtSecret, devGuard.HTTPClient(3*time.Second), 3*time.Second, "mon.example.com")
	if err != nil {
		t.Fatal(err)
	}
	s.loginBase, s.graphBase = r.idp.srv.URL, r.gw.URL
	s.tokens, s.cooldowns, s.now = &tokenCache{}, &cooldownTable{}, r.clk.now
	r.s = s
	return r
}

func (r *graphRig) gwCalls() []graphCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]graphCall(nil), r.calls...)
}

func (r *graphRig) send() (SendInfo, error) {
	r.t.Helper()
	return r.s.Send(context.Background(), sampleMsg())
}

// graphReply writes a Graph error answer.
func graphReply(w http.ResponseWriter, status int, code, msg string, hdr map[string]string) {
	for k, v := range hdr {
		w.Header().Set(k, v)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	fmt.Fprintf(w, `{"error":{"code":%q,"message":%q,"innerError":{"request-id":"inner-rid","client-request-id":"inner-crid","date":"2026-11-18T09:00:00"}}}`, code, msg)
}

func TestGraphSendAccepted(t *testing.T) {
	cfg := gtConfig()
	cfg.Cc = []string{"cc@example.com"}
	cfg.Bcc = []string{"bcc@example.com"}
	cfg.ReplyTo = "reply@example.com"
	r := newGraphRig(t, cfg)
	m := sampleMsg()
	info, err := r.s.Send(context.Background(), m)
	if err != nil {
		t.Fatal(err)
	}
	calls := r.gwCalls()
	if len(calls) != 1 {
		t.Fatalf("%d sendMail requests", len(calls))
	}
	c := calls[0]
	if c.path != "/v1.0/users/noc@example.com/sendMail" || c.auth != "Bearer tok-1" || c.ctype != "text/plain" || c.accept != "application/json" {
		t.Errorf("request = %+v", c)
	}
	if len(c.clientReqID) != 36 {
		t.Errorf("client-request-id = %q", c.clientReqID)
	}
	raw, err := base64.StdEncoding.DecodeString(string(c.body))
	if err != nil {
		t.Fatalf("the body is not base64: %v", err)
	}
	// The decoded body is exactly the MIME the SMTP path builds, plus the Bcc header Graph reads recipients from.
	o := (&emailSender{cfg: cfg, host: "mon.example.com", now: r.clk.now}).opts()
	o.BccHeader = true
	want, err := buildMIME(m, o)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, want) {
		t.Errorf("the posted MIME differs from buildMIME:\n%s", raw)
	}
	for _, h := range []string{"Bcc: <bcc@example.com>", "Cc: <cc@example.com>", "Reply-To:", "Message-ID: <11111111-2222-4333-8444-555555555555@example.com>"} {
		if !bytes.Contains(raw, []byte(h)) {
			t.Errorf("header %q is missing from the MIME", h)
		}
	}
	if info.HTTPStatus != 202 || info.Reply != "202 Accepted request-id rid-1 client-request-id "+c.clientReqID || info.RetryAfter != 0 {
		t.Errorf("info = %+v", info)
	}
	if len(info.Steps) != 2 || info.Steps[0].Name != "token" || !info.Steps[0].OK || info.Steps[0].Note != "requested" ||
		info.Steps[1].Name != "send" || !info.Steps[1].OK || info.Steps[1].Note != "HTTP 202" {
		t.Errorf("steps = %+v", info.Steps)
	}
	if len(info.Warnings) != 1 || !strings.Contains(info.Warnings[0], "Bcc") {
		t.Errorf("warnings = %v", info.Warnings)
	}
}

func TestGraphNoBccNoWarningAndNoBccHeader(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	info, err := r.send()
	if err != nil || len(info.Warnings) != 0 {
		t.Fatalf("%v %+v", err, info)
	}
	raw, _ := base64.StdEncoding.DecodeString(string(r.gwCalls()[0].body))
	if bytes.Contains(raw, []byte("Bcc:")) {
		t.Error("a Bcc header without Bcc recipients")
	}
}

func TestGraphAnyOtherSuccessStatusIsSuccess(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.serve = func(w http.ResponseWriter, _ *http.Request, _ int) { w.WriteHeader(http.StatusOK) }
	info, err := r.send()
	if err != nil || info.Reply != "200 OK" {
		t.Fatalf("%v %+v", err, info)
	}
}

func TestGraphTokenIsCachedAcrossSends(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	for i := 0; i < 3; i++ {
		if _, err := r.send(); err != nil {
			t.Fatal(err)
		}
	}
	if r.idp.requests() != 1 || len(r.gwCalls()) != 3 {
		t.Fatalf("token requests %d, sends %d", r.idp.requests(), len(r.gwCalls()))
	}
	info, _ := r.send()
	if info.Steps[0].Note != "cached" {
		t.Errorf("token step = %+v", info.Steps[0])
	}
	r.clk.advance(56 * time.Minute) // inside the refresh margin
	if _, err := r.send(); err != nil {
		t.Fatal(err)
	}
	if r.idp.requests() != 2 {
		t.Errorf("the token was not refreshed near its expiry: %d requests", r.idp.requests())
	}
	if got := r.gwCalls()[4].auth; got != "Bearer tok-2" {
		t.Errorf("auth after the refresh = %q", got)
	}
}

func TestGraphConcurrentSendsShareOneToken(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.idp.serve = func(w http.ResponseWriter, _ *http.Request, n int) {
		time.Sleep(80 * time.Millisecond)
		idpToken(w, fmt.Sprintf("tok-%d", n), 3600)
	}
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := r.send(); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if r.idp.requests() != 1 || len(r.gwCalls()) != 12 {
		t.Fatalf("token requests %d, sends %d", r.idp.requests(), len(r.gwCalls()))
	}
}

func TestGraph401ThenOKAfterTokenRefresh(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.serve = func(w http.ResponseWriter, req *http.Request, n int) {
		if n == 1 {
			graphReply(w, 401, "InvalidAuthenticationToken", "Access token has expired or is not yet valid.", nil)
			return
		}
		w.Header().Set("request-id", "rid-ok")
		w.WriteHeader(202)
	}
	info, err := r.send()
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	calls := r.gwCalls()
	if len(calls) != 2 || calls[0].auth != "Bearer tok-1" || calls[1].auth != "Bearer tok-2" || r.idp.requests() != 2 {
		t.Fatalf("calls %+v, token requests %d", calls, r.idp.requests())
	}
	if calls[0].clientReqID == calls[1].clientReqID {
		t.Error("the repeated request reused the client-request-id")
	}
	if !strings.Contains(info.Reply, "rid-ok") || len(info.Steps) != 4 {
		t.Errorf("info = %+v", info)
	}
	// The bad token is gone for good: the next send uses the new one without asking again.
	if _, err := r.send(); err != nil || r.idp.requests() != 2 {
		t.Fatalf("%v, token requests %d", err, r.idp.requests())
	}
}

func TestGraph401TwiceIsPermanent(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
		graphReply(w, 401, "InvalidAuthenticationToken", "bad token", map[string]string{"request-id": "rid-401"})
	}
	info, err := r.send()
	if err == nil || !IsPermanent(err) {
		t.Fatalf("err = %v, want permanent", err)
	}
	if len(r.gwCalls()) != 2 || r.idp.requests() != 2 {
		t.Errorf("sends %d, token requests %d: want exactly one repeat", len(r.gwCalls()), r.idp.requests())
	}
	if !strings.Contains(err.Error(), "HTTP 401") || !strings.Contains(err.Error(), "request-id rid-401") || !strings.Contains(err.Error(), "NTP") {
		t.Errorf("error = %q", err.Error())
	}
	if info.HTTPStatus != 401 {
		t.Errorf("HTTPStatus = %d", info.HTTPStatus)
	}
}

func TestGraphStatusMapping(t *testing.T) {
	for _, tc := range []struct {
		status    int
		permanent bool
		code      string
		hint      string
	}{
		{400, true, "ErrorInvalidRecipients", "rejected the message"},
		{403, true, "ErrorAccessDenied", "admin consent"},
		{404, true, "ErrorInvalidUser", "does not exist in Exchange Online"},
		{413, true, "ErrorMessageSizeExceeded", "too large"},
		{408, false, "RequestTimeout", "temporary problem"},
		{429, false, "ApplicationThrottled", "throttling this mailbox"},
		{500, false, "InternalServerError", "temporary problem"},
		{502, false, "BadGateway", "temporary problem"},
		{503, false, "ServiceUnavailable", "temporary problem"},
		{504, false, "GatewayTimeout", "temporary problem"},
		{409, false, "Conflict", "Unexpected answer"},
		{418, false, "Teapot", "Unexpected answer"},
	} {
		t.Run(fmt.Sprint(tc.status), func(t *testing.T) {
			r := newGraphRig(t, gtConfig())
			r.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
				graphReply(w, tc.status, tc.code, "message text", map[string]string{"request-id": "rid-x", "client-request-id": "crid-x", "Retry-After": "11"})
			}
			info, err := r.send()
			if err == nil {
				t.Fatal("no error")
			}
			if IsPermanent(err) != tc.permanent {
				t.Errorf("permanent = %v, want %v (%v)", IsPermanent(err), tc.permanent, err)
			}
			for _, want := range []string{fmt.Sprintf("HTTP %d", tc.status), "request-id rid-x", "client-request-id crid-x", tc.hint, tc.code + ": message text"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("%q missing from %q", want, err.Error())
				}
			}
			if strings.ContainsAny(err.Error(), "\r\n") {
				t.Errorf("not one line: %q", err.Error())
			}
			if info.HTTPStatus != tc.status || info.RetryAfter != 11*time.Second {
				t.Errorf("info = %+v", info)
			}
			// The ids come before Graph's own text so that they survive the dispatcher's cut to 500 characters.
			if i, j := strings.Index(err.Error(), "request-id"), strings.Index(err.Error(), "Graph said"); i < 0 || j < i {
				t.Errorf("order: %q", err.Error())
			}
			if tc.status != 401 && len(r.gwCalls()) != 1 {
				t.Errorf("%d requests, want 1", len(r.gwCalls()))
			}
		})
	}
}

func TestGraphRequestIDFallsBackToTheErrorBodyAndRefusesOddValues(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
		graphReply(w, 403, "ErrorAccessDenied", "denied", map[string]string{"request-id": "bad value with spaces <script>"})
	}
	_, err := r.send()
	if !strings.Contains(err.Error(), "request-id inner-rid client-request-id inner-crid") || strings.Contains(err.Error(), "<script>") {
		t.Errorf("error = %q", err.Error())
	}
}

func TestGraphErrorBodyIsCutToFourKBOneLine(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(502)
		fmt.Fprint(w, "<html>\r\n"+strings.Repeat("bad gateway line\n", 2000)+"</html>")
	}
	_, err := r.send()
	if err == nil || strings.ContainsAny(err.Error(), "\r\n") {
		t.Fatalf("err = %q", err)
	}
	if len(err.Error()) > maxErrorText+400 {
		t.Errorf("error is %d bytes", len(err.Error()))
	}
}

func TestGraphRetryAfterAndCooldown(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.serve = func(w http.ResponseWriter, _ *http.Request, n int) {
		if n == 1 {
			graphReply(w, 429, "ApplicationThrottled", "slow down", map[string]string{"Retry-After": "40"})
			return
		}
		w.WriteHeader(202)
	}
	info, err := r.send()
	if err == nil || IsPermanent(err) || info.RetryAfter != 40*time.Second {
		t.Fatalf("first send: %v %+v", err, info)
	}
	// Deliveries claimed in the next seconds do not call Graph.
	r.clk.advance(5 * time.Second)
	for i := 0; i < 5; i++ {
		info, err = r.send()
		if err == nil || IsPermanent(err) || !strings.Contains(err.Error(), "throttled, retry in 35 s") || info.RetryAfter != 35*time.Second {
			t.Fatalf("send during the cooldown: %v %+v", err, info)
		}
	}
	if len(r.gwCalls()) != 1 {
		t.Fatalf("Graph was called %d times during the cooldown", len(r.gwCalls()))
	}
	if info.HTTPStatus != 0 || len(info.Steps) != 0 {
		t.Errorf("a throttled send claims work it did not do: %+v", info)
	}
	r.clk.advance(36 * time.Second)
	if _, err = r.send(); err != nil {
		t.Fatalf("after the cooldown: %v", err)
	}
	if len(r.gwCalls()) != 2 {
		t.Errorf("calls = %d", len(r.gwCalls()))
	}
}

func TestGraphCooldownIsPerTenantAndMailbox(t *testing.T) {
	table := &cooldownTable{}
	mk := func(tenant, from string) *graphRig {
		cfg := gtConfig()
		cfg.TenantID, cfg.From = tenant, from
		r := newGraphRig(t, cfg)
		r.s.cooldowns = table
		return r
	}
	a := mk(gtTenant, "noc@example.com")
	a.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
		graphReply(w, 503, "ServiceUnavailable", "busy", map[string]string{"Retry-After": "60"})
	}
	if _, err := a.send(); err == nil {
		t.Fatal("no error")
	}
	// The same mailbox with another letter case is the same mailbox.
	same := mk(strings.ToUpper(gtTenant), "NOC@Example.com")
	if _, err := same.send(); err == nil || !strings.Contains(err.Error(), "throttled") || len(same.gwCalls()) != 0 {
		t.Fatalf("same mailbox: %v", err)
	}
	for name, r := range map[string]*graphRig{
		"another mailbox": mk(gtTenant, "other@example.com"),
		"another tenant":  mk("22222222-2222-3333-4444-555555555555", "noc@example.com"),
	} {
		if _, err := r.send(); err != nil {
			t.Errorf("%s was held back: %v", name, err)
		}
	}
}

func TestGraphCooldownIsCappedAt15Minutes(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
		graphReply(w, 429, "ApplicationThrottled", "x", map[string]string{"Retry-After": "86400"})
	}
	info, _ := r.send()
	if info.RetryAfter != 15*time.Minute {
		t.Errorf("RetryAfter = %s", info.RetryAfter)
	}
	r.clk.advance(15*time.Minute + time.Second)
	r.serve = nil
	if _, err := r.send(); err != nil {
		t.Errorf("still cooling down after 15 minutes: %v", err)
	}
}

func TestGraphTokenThrottleSetsTheCooldownToo(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.idp.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(429)
	}
	info, err := r.send()
	if err == nil || IsPermanent(err) || info.RetryAfter != 30*time.Second {
		t.Fatalf("%v %+v", err, info)
	}
	if len(info.Steps) != 1 || info.Steps[0].OK || info.Steps[0].Name != "token" {
		t.Errorf("steps = %+v", info.Steps)
	}
	if len(r.gwCalls()) != 0 {
		t.Error("Graph was called without a token")
	}
	if _, err := r.send(); err == nil || !strings.Contains(err.Error(), "throttled") || r.idp.requests() != 1 {
		t.Errorf("the second send went to the token endpoint again: %v (%d requests)", err, r.idp.requests())
	}
}

func TestGraphTokenFailuresClassify(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.idp.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
		idpError(w, 401, "invalid_client", "AADSTS7000215: Invalid client secret provided.")
	}
	info, err := r.send()
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "client secret is wrong or has expired") {
		t.Fatalf("err = %v", err)
	}
	if len(r.gwCalls()) != 0 || len(info.Steps) != 1 || info.Steps[0].OK {
		t.Errorf("calls %d, steps %+v", len(r.gwCalls()), info.Steps)
	}
	r2 := newGraphRig(t, gtConfig())
	r2.idp.serve = func(w http.ResponseWriter, _ *http.Request, _ int) { w.WriteHeader(500) }
	if _, err := r2.send(); err == nil || IsPermanent(err) {
		t.Errorf("token 5xx must be retryable: %v", err)
	}
}

func TestGraphSecretsAndTokensNeverAppear(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	// Graph echoes the token and the request in its answer and in its headers; the token endpoint echoes the secret.
	r.serve = func(w http.ResponseWriter, req *http.Request, _ int) {
		w.Header().Set("request-id", "rid")
		w.Header().Set("X-Echo", req.Header.Get("Authorization"))
		w.WriteHeader(403)
		fmt.Fprintf(w, `{"error":{"code":"ErrorAccessDenied","message":%q}}`, "denied for Bearer tok-1: "+req.Header.Get("Authorization")+" "+gtSecret+" "+url.QueryEscape(gtSecret))
	}
	info, err := r.send()
	if err == nil {
		t.Fatal("no error")
	}
	check := func(where, text string) {
		for _, leak := range []string{gtSecret, url.QueryEscape(gtSecret), "tok-1"} {
			if strings.Contains(text, leak) {
				t.Errorf("%s leaks %q: %s", where, leak, text)
			}
		}
	}
	check("error", err.Error())
	check("reply", info.Reply)
	for _, s := range info.Steps {
		check("step", s.Note)
	}
	for _, w := range info.Warnings {
		check("warning", w)
	}

	// The same through the token endpoint.
	r2 := newGraphRig(t, gtConfig())
	r2.idp.serve = func(w http.ResponseWriter, rq *http.Request, _ int) {
		w.WriteHeader(500)
		fmt.Fprintf(w, "oops client_secret=%s raw=%s", url.QueryEscape(rq.PostForm.Get("client_secret")), rq.PostForm.Get("client_secret"))
	}
	info, err = r2.send()
	if err == nil {
		t.Fatal("no error")
	}
	check("token error", err.Error())
	for _, s := range info.Steps {
		check("token step", s.Note)
	}

	// And through the dispatcher, which scrubs the stored secrets as well.
	d := &Dispatcher{NewSender: func(string, ChannelConfig, ChannelSecrets) (Sender, error) { return r.s, nil }}
	_, err = d.Send(context.Background(), ChannelRecord{Type: TypeEmail}, sampleMsg())
	if err == nil {
		t.Fatal("no error")
	}
	check("dispatcher error", err.Error())
}

func TestGraphSovereignCloudHosts(t *testing.T) {
	for _, tc := range []struct {
		cloud, login, graph string
	}{
		{"", "login.microsoftonline.com", "graph.microsoft.com"},
		{"global", "login.microsoftonline.com", "graph.microsoft.com"},
		{"usgov", "login.microsoftonline.us", "graph.microsoft.us"},
		{"china", "login.chinacloudapi.cn", "microsoftgraph.chinacloudapi.cn"},
	} {
		t.Run("cloud="+tc.cloud, func(t *testing.T) {
			idp, gw := newFakeIdP(t), httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(202) }))
			defer gw.Close()
			var mu sync.Mutex
			var hosts []string
			// A transport that records the host the sender asked for and serves it from the fakes.
			rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
				mu.Lock()
				hosts = append(hosts, req.URL.Scheme+"://"+req.URL.Host+req.URL.Path)
				mu.Unlock()
				target := gw.URL
				if strings.Contains(req.URL.Path, "/oauth2/") {
					target = idp.srv.URL
				}
				u, _ := url.Parse(target)
				req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
				return http.DefaultTransport.RoundTrip(req)
			})
			cfg := gtConfig()
			cfg.Cloud = tc.cloud
			s, err := Factory{Guard: devGuard, HTTP: &http.Client{Transport: rt}, Hostname: "mon.example.com"}.New(TypeEmail, cfg, ChannelSecrets{ClientSecret: gtSecret})
			if err != nil {
				t.Fatal(err)
			}
			gs := s.(*graphSender)
			gs.tokens, gs.cooldowns = &tokenCache{}, &cooldownTable{}
			if _, err := gs.Send(context.Background(), sampleMsg()); err != nil {
				t.Fatal(err)
			}
			want := []string{"https://" + tc.login + "/" + gtTenant + "/oauth2/v2.0/token", "https://" + tc.graph + "/v1.0/users/noc@example.com/sendMail"}
			if strings.Join(hosts, " ") != strings.Join(want, " ") {
				t.Errorf("requests = %v, want %v", hosts, want)
			}
			if got := idp.forms[0].Get("scope"); got != "https://"+tc.graph+"/.default" {
				t.Errorf("scope = %q", got)
			}
		})
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestGraphFactoryBuildsTheSenderAndConsultsTheGuard(t *testing.T) {
	cfg := gtConfig()
	sec := ChannelSecrets{ClientSecret: gtSecret}
	s, err := Factory{Guard: devGuard}.New(TypeEmail, cfg, sec)
	if err != nil {
		t.Fatal(err)
	}
	if gs, ok := s.(*graphSender); !ok || gs.login != "login.microsoftonline.com" || gs.graph != "graph.microsoft.com" || gs.cloud != "global" {
		t.Fatalf("sender = %#v", s)
	}
	// The default transport is still SMTP.
	cfg2 := ChannelConfig{Host: "smtp.example.com", Port: 587, Security: "starttls", From: "a@example.com", To: []string{"b@example.com"}}
	if s, err := (Factory{Guard: devGuard}).New(TypeEmail, cfg2, ChannelSecrets{}); err != nil {
		t.Fatal(err)
	} else if _, ok := s.(*emailSender); !ok {
		t.Fatalf("SMTP channel got %T", s)
	}

	// An allow-list that lacks the Microsoft hosts blocks the channel and names what to add.
	g := Guard{AllowHosts: []string{"smtp.example.com"}}
	_, err = Factory{Guard: g}.New(TypeEmail, cfg, sec)
	if err == nil || !IsPermanent(err) || !strings.Contains(err.Error(), "login.microsoftonline.com") ||
		!strings.Contains(err.Error(), "graph.microsoft.com") || !strings.Contains(err.Error(), "VDCM_MON_NOTIFY_ALLOW_HOSTS") {
		t.Fatalf("allow-list error = %v", err)
	}
	// Both names allowed: fine. Only one of them: still blocked.
	if _, err := (Factory{Guard: Guard{AllowHosts: []string{"login.microsoftonline.com", "graph.microsoft.com"}}}).New(TypeEmail, cfg, sec); err != nil {
		t.Errorf("both hosts allowed: %v", err)
	}
	if _, err := (Factory{Guard: Guard{AllowHosts: []string{"login.microsoftonline.com"}}}).New(TypeEmail, cfg, sec); err == nil {
		t.Error("only the login host allowed: the channel was built")
	}
	// A wildcard works the way it does for every channel.
	if _, err := (Factory{Guard: Guard{AllowHosts: []string{"*.microsoftonline.com", "*.microsoft.com"}}}).New(TypeEmail, cfg, sec); err != nil {
		t.Errorf("wildcards: %v", err)
	}
	// The sovereign hosts are the ones checked for their cloud.
	cfg.Cloud = "usgov"
	if _, err := (Factory{Guard: Guard{AllowHosts: []string{"login.microsoftonline.com", "graph.microsoft.com"}}}).New(TypeEmail, cfg, sec); err == nil ||
		!strings.Contains(err.Error(), "login.microsoftonline.us") {
		t.Errorf("usgov with the global names allowed: %v", err)
	}
	// Bad stored values stay permanent errors.
	cfg.Cloud = "mars"
	if _, err := (Factory{Guard: devGuard}).New(TypeEmail, cfg, sec); err == nil || !IsPermanent(err) {
		t.Errorf("unknown cloud: %v", err)
	}
	cfg.Cloud = ""
	cfg.From = "a/../b@example.com"
	if _, err := (Factory{Guard: devGuard}).New(TypeEmail, cfg, sec); err == nil || !IsPermanent(err) {
		t.Errorf("path characters in From: %v", err)
	}
	if _, err := newGraphSender(cfg, "x", http.DefaultClient, 0, ""); err == nil || !IsPermanent(err) {
		t.Errorf("the constructor must refuse a path-changing mailbox too: %v", err)
	}
}

func TestGraphEgressGuardBlocksTheDial(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	// The guarded client without AllowLoopback refuses to connect to the (loopback) fakes: the guard works at connection time.
	r.s.hc = noRedirectClient(Guard{}.HTTPClient(3 * time.Second))
	_, err := r.send()
	if err == nil || IsPermanent(err) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "not allowed for notifications") {
		t.Errorf("the guard's reason is missing: %v", err)
	}
	if r.idp.requests() != 0 || len(r.gwCalls()) != 0 {
		t.Error("a request got through the guard")
	}
	// With an allow-list at the dialer the Microsoft hosts are blocked unless listed, before any name is resolved.
	g := Guard{AllowHosts: []string{"example.org"}}
	r2 := newGraphRig(t, gtConfig())
	r2.s.hc = noRedirectClient(g.HTTPClient(3 * time.Second))
	r2.s.loginBase, r2.s.graphBase = "", ""
	_, err = r2.send()
	if err == nil || !strings.Contains(err.Error(), "is not in the allowed host list") {
		t.Errorf("allow-list at the dialer: %v", err)
	}
}

func TestGraphRedirectIsRefused(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer other.Close()
	r := newGraphRig(t, gtConfig())
	r.serve = func(w http.ResponseWriter, req *http.Request, _ int) {
		http.Redirect(w, req, other.URL+"/collect", http.StatusTemporaryRedirect)
	}
	// A client that would follow redirects; the sender neutralises that.
	s2, err := newGraphSender(gtConfig(), gtSecret, &http.Client{Timeout: 3 * time.Second}, time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	s2.loginBase, s2.graphBase, s2.tokens, s2.cooldowns, s2.now = r.s.loginBase, r.s.graphBase, &tokenCache{}, &cooldownTable{}, r.clk.now
	_, err = s2.Send(context.Background(), sampleMsg())
	if err == nil || !strings.Contains(err.Error(), "HTTP 307") || !strings.Contains(err.Error(), "never followed") {
		t.Fatalf("err = %v", err)
	}
	if hits.Load() != 0 {
		t.Fatal("the redirect was followed: the bearer token went to another host")
	}
}

func TestGraphOneDeadlineForTokenAndSend(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.s.timeout = 300 * time.Millisecond
	r.idp.serve = func(w http.ResponseWriter, _ *http.Request, n int) {
		time.Sleep(200 * time.Millisecond) // the token takes two thirds of the deadline
		idpToken(w, "tok", 3600)
	}
	r.serve = func(w http.ResponseWriter, req *http.Request, _ int) {
		select {
		case <-time.After(2 * time.Second):
		case <-req.Context().Done():
		}
		w.WriteHeader(202)
	}
	start := time.Now()
	info, err := r.send()
	if err == nil || IsPermanent(err) || !strings.Contains(err.Error(), "timed out") {
		t.Fatalf("err = %v", err)
	}
	if el := time.Since(start); el > 1500*time.Millisecond {
		t.Errorf("took %s: the send got a deadline of its own", el)
	}
	if len(info.Steps) != 2 || !info.Steps[0].OK || info.Steps[1].OK {
		t.Errorf("steps = %+v", info.Steps)
	}
	// A slow token endpoint alone is also a retryable timeout, naming the step.
	r2 := newGraphRig(t, gtConfig())
	r2.s.timeout = 150 * time.Millisecond
	r2.idp.serve = func(w http.ResponseWriter, req *http.Request, _ int) { <-req.Context().Done() }
	_, err = r2.send()
	if err == nil || IsPermanent(err) || !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "token") {
		t.Errorf("slow token endpoint: %v", err)
	}
}

func TestGraphParentContextCancelIsRetryable(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := r.s.Send(ctx, sampleMsg())
	if err == nil || IsPermanent(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestGraphUnbuildableMessageIsPermanentAndSendsNothing(t *testing.T) {
	cfg := gtConfig()
	cfg.To = []string{"not an address"}
	r := newGraphRig(t, cfg)
	_, err := r.send()
	if err == nil || !IsPermanent(err) {
		t.Fatalf("err = %v", err)
	}
	if r.idp.requests() != 0 || len(r.gwCalls()) != 0 {
		t.Error("a request was made for a message that cannot be built")
	}
}

func TestGraphMailboxIsPathEscapedAndNotTheDisplayName(t *testing.T) {
	cfg := gtConfig()
	cfg.From = `"Service Health" <service+health@example.com>`
	r := newGraphRig(t, cfg)
	if _, err := r.send(); err != nil {
		t.Fatal(err)
	}
	if p := r.gwCalls()[0].path; p != "/v1.0/users/service+health@example.com/sendMail" {
		t.Errorf("path = %q", p)
	}
}

func TestGraphErrorsUnwrapForTheEngine(t *testing.T) {
	r := newGraphRig(t, gtConfig())
	r.serve = func(w http.ResponseWriter, _ *http.Request, _ int) {
		graphReply(w, 404, "ErrorInvalidUser", "no such user", nil)
	}
	_, err := r.send()
	var p permanentError
	if !errors.As(err, &p) {
		t.Fatalf("not permanent: %v", err)
	}
}
