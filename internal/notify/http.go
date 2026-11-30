package notify

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/crypto"
)

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
	Audit(ctx context.Context, p *auth.Principal, action, target string, before, after any)
}

// WindowStore is the part of maintenance.Store the handlers use.
type WindowStore interface {
	List(ctx context.Context) ([]maintenance.Window, error)
	Get(ctx context.Context, id string) (maintenance.Window, error)
	Create(ctx context.Context, w maintenance.Window) (maintenance.Window, error)
	Update(ctx context.Context, w maintenance.Window) (maintenance.Window, error)
	Delete(ctx context.Context, id string) error
}

// Ref names something a scope or matcher points at.
type Ref struct {
	Kind string `json:"kind"` // service, vdcm or ha_group
	Name string `json:"name"`
	// MemberCount is, for a service, how many services the merged service it belongs to has (1: it stands alone).
	// A service Name is the name of the merged service. Zero for the other kinds.
	MemberCount int `json:"memberCount,omitempty"`
}

// Labeler resolves IDs to the services, vDCMs and HA groups they belong to.
// IDs it does not know are absent from the result.
type Labeler interface {
	Lookup(ctx context.Context, ids []string) (map[string]Ref, error)
}

// Timeline records events for the service timeline (best effort).
type Timeline interface {
	Record(ctx context.Context, kind, actor, serviceID, vdcmID string, payload any)
}

// Handlers serves the notification, maintenance window and silence API
// (docs/API_SPEC.md §3.9).
//
// Roles: operators see everything and manage maintenance windows and silences
// (planned work and noise are the NOC's call); engineers manage channels and
// rules, send test messages and read nothing secret: secrets are write-only.
type Handlers struct {
	Config   Config
	Windows  WindowStore
	Labels   Labeler
	Timeline Timeline
	Auth     Authorizer
	Keys     *crypto.Keyring // nil: channels with secrets cannot be saved
	Guard    Guard
	// Dispatch sends test messages; nil builds one from Keys and Guard.
	Dispatch *Dispatcher
	BaseURL  string
	Clock    clock.Clock
}

func (h *Handlers) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now()
	}
	return time.Now()
}

func (h *Handlers) dispatcher() *Dispatcher {
	if h.Dispatch != nil {
		return h.Dispatch
	}
	return &Dispatcher{Keys: h.Keys, Factory: Factory{Guard: h.Guard}}
}

// Register mounts the routes under /api/v1.
func (h *Handlers) Register(mux *http.ServeMux) {
	op, eng := auth.RoleOperator, auth.RoleEngineer
	mux.Handle("GET /api/v1/notification-channels", h.Auth.Require(op, h.listChannels))
	mux.Handle("POST /api/v1/notification-channels", h.Auth.Require(eng, h.createChannel))
	mux.Handle("GET /api/v1/notification-channels/{id}", h.Auth.Require(op, h.getChannel))
	mux.Handle("PATCH /api/v1/notification-channels/{id}", h.Auth.Require(eng, h.patchChannel))
	mux.Handle("DELETE /api/v1/notification-channels/{id}", h.Auth.Require(eng, h.deleteChannel))
	mux.Handle("POST /api/v1/notification-channels/{id}/test", h.Auth.Require(eng, h.testChannel))

	mux.Handle("GET /api/v1/notification-rules", h.Auth.Require(op, h.listRules))
	mux.Handle("POST /api/v1/notification-rules", h.Auth.Require(eng, h.createRule))
	mux.Handle("PUT /api/v1/notification-rules/order", h.Auth.Require(eng, h.orderRules))
	mux.Handle("GET /api/v1/notification-rules/{id}", h.Auth.Require(op, h.getRule))
	mux.Handle("PATCH /api/v1/notification-rules/{id}", h.Auth.Require(eng, h.patchRule))
	mux.Handle("DELETE /api/v1/notification-rules/{id}", h.Auth.Require(eng, h.deleteRule))
	mux.Handle("POST /api/v1/notification-rules/{id}/test", h.Auth.Require(eng, h.testRule))

	mux.Handle("GET /api/v1/notifications/deliveries", h.Auth.Require(op, h.listDeliveries))
	mux.Handle("GET /api/v1/notifications/deliveries/{id}", h.Auth.Require(op, h.getDelivery))

	mux.Handle("GET /api/v1/maintenance-windows", h.Auth.Require(op, h.listWindows))
	mux.Handle("POST /api/v1/maintenance-windows", h.Auth.Require(op, h.createWindow))
	mux.Handle("GET /api/v1/maintenance-windows/{id}", h.Auth.Require(op, h.getWindow))
	mux.Handle("PATCH /api/v1/maintenance-windows/{id}", h.Auth.Require(op, h.patchWindow))
	mux.Handle("DELETE /api/v1/maintenance-windows/{id}", h.Auth.Require(op, h.deleteWindow))

	mux.Handle("GET /api/v1/silences", h.Auth.Require(op, h.listSilences))
	mux.Handle("POST /api/v1/silences", h.Auth.Require(op, h.createSilence))
	mux.Handle("GET /api/v1/silences/{id}", h.Auth.Require(op, h.getSilence))
	mux.Handle("PATCH /api/v1/silences/{id}", h.Auth.Require(op, h.patchSilence))
	mux.Handle("DELETE /api/v1/silences/{id}", h.Auth.Require(op, h.endSilence))
}

// ---- helpers ---------------------------------------------------------------------

var uuidRE = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// IsID reports whether s is a UUID.
func IsID(s string) bool { return uuidRE.MatchString(s) }

type issues []httpx.FieldError

func (is *issues) add(field, msg string) {
	*is = append(*is, httpx.FieldError{Field: field, Code: "invalid", Message: msg})
}

func (h *Handlers) invalid(w http.ResponseWriter, r *http.Request, what string, is issues) bool {
	if len(is) == 0 {
		return false
	}
	httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid "+what, is...)
	return true
}

func (h *Handlers) fail(w http.ResponseWriter, r *http.Request, what string) {
	httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not "+what)
}

func (h *Handlers) notFound(w http.ResponseWriter, r *http.Request, what string) {
	httpx.WriteProblem(w, r, http.StatusNotFound, "no such "+what)
}

func pageOf(r *http.Request) (limit, offset int) {
	limit = 50
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = n
	}
	if limit > 500 {
		limit = 500
	}
	if n, err := strconv.Atoi(r.URL.Query().Get("cursor")); err == nil && n > 0 {
		offset = n
	}
	return
}

func trimmed(s string) string { return strings.TrimSpace(s) }

func uniq(in []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, s := range in {
		if s = trimmed(s); s != "" && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// ---- channels ----------------------------------------------------------------------

type channelBody struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Type       string          `json:"type"`
	Enabled    bool            `json:"enabled"`
	Config     ChannelConfig   `json:"config"`
	SecretsSet map[string]bool `json:"secretsSet"`
	CreatedAt  time.Time       `json:"createdAt"`
	UpdatedAt  time.Time       `json:"updatedAt"`
}

func (h *Handlers) channelBody(rec ChannelRecord) channelBody {
	sec, err := DecryptSecrets(h.Keys, rec.SecretEnc)
	set := sec.SecretsSet()
	if err != nil { // the secrets exist but cannot be read here: say so rather than "not set"
		set = map[string]bool{"unreadable": true}
	}
	return channelBody{ID: rec.ID, Name: rec.Name, Type: rec.Type, Enabled: rec.Enabled, Config: rec.Config, SecretsSet: set,
		CreatedAt: rec.CreatedAt, UpdatedAt: rec.UpdatedAt}
}

// auditView is what the audit log keeps of a channel: no secrets, not even
// whether they changed beyond which ones exist.
func (h *Handlers) auditView(rec ChannelRecord) map[string]any {
	b := h.channelBody(rec)
	return map[string]any{"name": b.Name, "type": b.Type, "enabled": b.Enabled, "config": b.Config, "secretsSet": b.SecretsSet}
}

func (h *Handlers) listChannels(w http.ResponseWriter, r *http.Request) {
	recs, err := h.Config.Channels(r.Context())
	if err != nil {
		h.fail(w, r, "list the channels")
		return
	}
	items := make([]channelBody, 0, len(recs))
	for _, rec := range recs {
		items = append(items, h.channelBody(rec))
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (h *Handlers) channelOr404(w http.ResponseWriter, r *http.Request) (ChannelRecord, bool) {
	id := r.PathValue("id")
	if !IsID(id) {
		h.notFound(w, r, "channel")
		return ChannelRecord{}, false
	}
	rec, err := h.Config.Channel(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound):
		h.notFound(w, r, "channel")
		return rec, false
	case err != nil:
		h.fail(w, r, "read the channel")
		return rec, false
	}
	return rec, true
}

func (h *Handlers) getChannel(w http.ResponseWriter, r *http.Request) {
	if rec, ok := h.channelOr404(w, r); ok {
		httpx.WriteJSON(w, http.StatusOK, h.channelBody(rec))
	}
}

// channelIn is a create or update request. On update it starts as the stored
// channel, so omitted fields keep their values; omitted secrets are kept as well.
type channelIn struct {
	Name    string         `json:"name"`
	Type    string         `json:"type"`
	Enabled bool           `json:"enabled"`
	Config  ChannelConfig  `json:"config"`
	Secrets ChannelSecrets `json:"secrets"`
}

// build validates the request and returns the record to store.
func (h *Handlers) buildChannel(in channelIn, prev *ChannelRecord) (ChannelRecord, issues) {
	var is issues
	rec := ChannelRecord{Name: trimmed(in.Name), Type: in.Type, Enabled: in.Enabled, Config: in.Config}
	var stored ChannelSecrets
	if prev != nil {
		rec.ID, rec.CreatedAt = prev.ID, prev.CreatedAt
		var err error
		if stored, err = DecryptSecrets(h.Keys, prev.SecretEnc); err != nil {
			is.add("secrets", err.Error())
			return rec, is
		}
	}
	secrets := stored.Merge(in.Secrets)
	if n := len([]rune(rec.Name)); n < 1 || n > 100 {
		is.add("name", "between 1 and 100 characters")
	}
	if prev != nil && in.Type != prev.Type {
		is.add("type", "the type of a channel cannot change; create a new channel")
	}
	rec.Config.HeaderNames = nil
	for k := range secrets.Headers {
		rec.Config.HeaderNames = append(rec.Config.HeaderNames, k)
	}
	sort.Strings(rec.Config.HeaderNames)
	for _, p := range ValidateChannel(h.Guard, rec.Type, rec.Config, secrets) {
		is.add(p.Field, p.Message)
	}
	if len(is) > 0 {
		return rec, is
	}
	if !secrets.IsEmpty() {
		enc, err := EncryptSecrets(h.Keys, secrets)
		if err != nil {
			is.add("secrets", "secrets cannot be stored: no master key is configured")
			return rec, is
		}
		rec.SecretEnc = enc
	}
	return rec, is
}

func (h *Handlers) createChannel(w http.ResponseWriter, r *http.Request) {
	in := channelIn{Enabled: true}
	if !httpx.Decode(w, r, &in) {
		return
	}
	rec, is := h.buildChannel(in, nil)
	if h.invalid(w, r, "channel", is) {
		return
	}
	out, err := h.Config.CreateChannel(r.Context(), rec)
	switch {
	case errors.Is(err, ErrNameTaken):
		httpx.WriteProblem(w, r, http.StatusConflict, "a channel with this name exists")
		return
	case err != nil:
		h.fail(w, r, "create the channel")
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "notification_channel.create", out.ID, nil, h.auditView(out))
	w.Header().Set("Location", "/api/v1/notification-channels/"+out.ID)
	httpx.WriteJSON(w, http.StatusCreated, h.channelBody(out))
}

func (h *Handlers) patchChannel(w http.ResponseWriter, r *http.Request) {
	prev, ok := h.channelOr404(w, r)
	if !ok {
		return
	}
	in := channelIn{Name: prev.Name, Type: prev.Type, Enabled: prev.Enabled, Config: prev.Config}
	if !httpx.Decode(w, r, &in) {
		return
	}
	rec, is := h.buildChannel(in, &prev)
	if h.invalid(w, r, "channel", is) {
		return
	}
	out, err := h.Config.UpdateChannel(r.Context(), rec)
	switch {
	case errors.Is(err, ErrNotFound):
		h.notFound(w, r, "channel")
		return
	case errors.Is(err, ErrNameTaken):
		httpx.WriteProblem(w, r, http.StatusConflict, "a channel with this name exists")
		return
	case err != nil:
		h.fail(w, r, "update the channel")
		return
	}
	after := h.auditView(out)
	after["secretsChanged"] = in.Secrets.changed() // the names of the secrets this request set, never their values
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "notification_channel.update", out.ID, h.auditView(prev), after)
	httpx.WriteJSON(w, http.StatusOK, h.channelBody(out))
}

func (h *Handlers) deleteChannel(w http.ResponseWriter, r *http.Request) {
	prev, ok := h.channelOr404(w, r)
	if !ok {
		return
	}
	if err := h.Config.DeleteChannel(r.Context(), prev.ID); err != nil {
		if errors.Is(err, ErrNotFound) {
			h.notFound(w, r, "channel")
		} else {
			h.fail(w, r, "delete the channel")
		}
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "notification_channel.delete", prev.ID, h.auditView(prev), nil)
	w.WriteHeader(http.StatusNoContent)
}

// testResult is the outcome of a test send.
type testResult struct {
	ChannelID   string      `json:"channelId"`
	ChannelName string      `json:"channelName"`
	OK          bool        `json:"ok"`
	Error       string      `json:"error,omitempty"`
	HTTPStatus  int         `json:"httpStatus,omitempty"`
	DurationMS  int         `json:"durationMs"`
	DeliveryID  string      `json:"deliveryId,omitempty"`
	Detail      *testDetail `json:"detail,omitempty"`
}

// testDetail is what the sender learned about the exchange (SendInfo), for the test result panel. Absent when the sender
// reported nothing. Nothing in it is a secret: the senders scrub the server's reply before it is returned.
type testDetail struct {
	Reply    string     `json:"reply,omitempty"`
	Steps    []SendStep `json:"steps,omitempty"`
	Warnings []string   `json:"warnings,omitempty"`
}

func detailOf(info SendInfo) *testDetail {
	if info.Reply == "" && len(info.Steps) == 0 && len(info.Warnings) == 0 {
		return nil
	}
	return &testDetail{Reply: info.Reply, Steps: info.Steps, Warnings: info.Warnings}
}

// sendTest sends the sample message over a channel and logs it like any delivery.
func (h *Handlers) sendTest(ctx context.Context, rec ChannelRecord, rule string) testResult {
	now := h.now()
	id := newID()
	msg := SampleMessage(id, rule, h.BaseURL, now)
	started := time.Now()
	info, err := h.dispatcher().Send(ctx, rec, msg)
	res := testResult{ChannelID: rec.ID, ChannelName: rec.Name, OK: err == nil, HTTPStatus: info.HTTPStatus,
		DurationMS: int(time.Since(started).Milliseconds()), DeliveryID: id, Detail: detailOf(info)}
	if err != nil {
		res.Error = err.Error()
	}
	d := Delivery{ID: id, CreatedAt: now, ChannelID: rec.ID, Event: EventTest, Status: StatusSent, AlarmCount: 1,
		Payload: DeliveryPayload{Rule: rule, Event: EventTest, Alarms: []AlarmFacts{SampleAlarm(now)}, Total: 1}}
	if err != nil {
		d.Status, d.LastError = StatusFailed, res.Error
	} else {
		d.SentAt = &now
	}
	a := Attempt{DeliveryID: id, At: now, OK: res.OK, Error: res.Error, HTTPStatus: res.HTTPStatus, DurationMS: res.DurationMS}
	if lerr := h.Config.RecordTest(ctx, d, a); lerr != nil {
		res.DeliveryID = "" // the send happened; only the log entry is missing
	}
	return res
}

func (h *Handlers) testChannel(w http.ResponseWriter, r *http.Request) {
	rec, ok := h.channelOr404(w, r)
	if !ok {
		return
	}
	res := h.sendTest(r.Context(), rec, "")
	after := map[string]any{"ok": res.OK}
	if rec.Type == TypeEmail {
		after["transport"] = EffectiveTransport(rec.Config)
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "notification_channel.test", rec.ID, nil, after)
	httpx.WriteJSON(w, http.StatusOK, res)
}

// ---- rules ---------------------------------------------------------------------------

func (h *Handlers) listRules(w http.ResponseWriter, r *http.Request) {
	rs, err := h.Config.Rules(r.Context())
	if err != nil {
		h.fail(w, r, "list the rules")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": rs, "total": len(rs)})
}

func (h *Handlers) ruleOr404(w http.ResponseWriter, r *http.Request) (Rule, bool) {
	id := r.PathValue("id")
	if !IsID(id) {
		h.notFound(w, r, "rule")
		return Rule{}, false
	}
	rule, err := h.Config.Rule(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound):
		h.notFound(w, r, "rule")
		return rule, false
	case err != nil:
		h.fail(w, r, "read the rule")
		return rule, false
	}
	return rule, true
}

func (h *Handlers) getRule(w http.ResponseWriter, r *http.Request) {
	if rule, ok := h.ruleOr404(w, r); ok {
		httpx.WriteJSON(w, http.StatusOK, rule)
	}
}

var (
	categoryRE = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)
	validEvent = map[string]bool{"open": true, "flapping": true, "cleared": true}
)

// ValidateRule checks a rule and normalises its lists. channelExists answers
// whether a channel ID is known.
func ValidateRule(r *Rule, channelExists func(string) bool) []httpx.FieldError {
	var is issues
	r.Name = trimmed(r.Name)
	if n := len([]rune(r.Name)); n < 1 || n > 100 {
		is.add("name", "between 1 and 100 characters")
	}
	m := &r.Match
	if m.MinSeverity != "" && SeverityRank(m.MinSeverity) < 0 {
		is.add("match.minSeverity", "must be one of "+strings.Join(Severities, ", "))
	}
	m.MinSeverity = strings.ToLower(m.MinSeverity)
	m.Events = uniq(m.Events)
	for _, e := range m.Events {
		if !validEvent[e] {
			is.add("match.events", "events are open, flapping and cleared")
			break
		}
	}
	m.Categories = uniq(m.Categories)
	for _, c := range m.Categories {
		if !categoryRE.MatchString(c) {
			is.add("match.categories", "lower-case names such as etr290_p1")
			break
		}
	}
	m.ServiceTags = uniq(m.ServiceTags)
	if len(m.ServiceTags) > 50 {
		is.add("match.serviceTags", "at most 50 tags")
	}
	for _, t := range m.ServiceTags {
		if len(t) > 64 {
			is.add("match.serviceTags", "a tag is at most 64 characters")
			break
		}
	}
	m.VDCMIDs, m.HAGroupIDs = uniq(m.VDCMIDs), uniq(m.HAGroupIDs)
	for field, ids := range map[string][]string{"match.vdcmIds": m.VDCMIDs, "match.haGroupIds": m.HAGroupIDs} {
		if len(ids) > 500 {
			is.add(field, "at most 500 entries")
		}
		for _, id := range ids {
			if !IsID(id) {
				is.add(field, "entries are IDs")
				break
			}
		}
	}
	if m.AlarmNamePattern != "" {
		if err := ValidatePattern(m.AlarmNamePattern); err != nil {
			is.add("match.alarmNamePattern", "not a valid regular expression: "+err.Error())
		}
	}
	if m.Schedule != nil {
		for _, msg := range m.Schedule.Validate() {
			field, text, _ := strings.Cut(msg, ": ")
			is.add("match."+field, text)
		}
	}
	r.ChannelIDs = uniq(r.ChannelIDs)
	if len(r.ChannelIDs) == 0 {
		is.add("channelIds", "choose at least one channel")
	}
	for _, id := range r.ChannelIDs {
		if !IsID(id) || !channelExists(id) {
			is.add("channelIds", "unknown channel "+id)
			break
		}
	}
	if r.GroupWaitS < 0 || r.GroupWaitS > 3600 {
		is.add("groupWaitSeconds", "between 0 and 3600")
	}
	if r.RepeatS != 0 && (r.RepeatS < 60 || r.RepeatS > 7*86400) {
		is.add("repeatSeconds", "0 (no reminders) or between 60 and 604800")
	}
	return is
}

func (h *Handlers) knownChannels(ctx context.Context) (func(string) bool, error) {
	recs, err := h.Config.Channels(ctx)
	if err != nil {
		return nil, err
	}
	ids := map[string]bool{}
	for _, c := range recs {
		ids[c.ID] = true
	}
	return func(id string) bool { return ids[id] }, nil
}

func (h *Handlers) createRule(w http.ResponseWriter, r *http.Request) {
	rule := Rule{Enabled: true, GroupWaitS: 30, RepeatS: 3600}
	if !httpx.Decode(w, r, &rule) {
		return
	}
	exists, err := h.knownChannels(r.Context())
	if err != nil {
		h.fail(w, r, "read the channels")
		return
	}
	if h.invalid(w, r, "rule", ValidateRule(&rule, exists)) {
		return
	}
	out, err := h.Config.CreateRule(r.Context(), rule)
	if err != nil {
		h.fail(w, r, "create the rule")
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "notification_rule.create", out.ID, nil, out)
	w.Header().Set("Location", "/api/v1/notification-rules/"+out.ID)
	httpx.WriteJSON(w, http.StatusCreated, out)
}

func (h *Handlers) patchRule(w http.ResponseWriter, r *http.Request) {
	prev, ok := h.ruleOr404(w, r)
	if !ok {
		return
	}
	rule := prev
	if !httpx.Decode(w, r, &rule) {
		return
	}
	rule.ID, rule.Position = prev.ID, prev.Position
	exists, err := h.knownChannels(r.Context())
	if err != nil {
		h.fail(w, r, "read the channels")
		return
	}
	if h.invalid(w, r, "rule", ValidateRule(&rule, exists)) {
		return
	}
	out, err := h.Config.UpdateRule(r.Context(), rule)
	if errors.Is(err, ErrNotFound) {
		h.notFound(w, r, "rule")
		return
	} else if err != nil {
		h.fail(w, r, "update the rule")
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "notification_rule.update", out.ID, prev, out)
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (h *Handlers) deleteRule(w http.ResponseWriter, r *http.Request) {
	prev, ok := h.ruleOr404(w, r)
	if !ok {
		return
	}
	if err := h.Config.DeleteRule(r.Context(), prev.ID); err != nil {
		if errors.Is(err, ErrNotFound) {
			h.notFound(w, r, "rule")
		} else {
			h.fail(w, r, "delete the rule")
		}
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "notification_rule.delete", prev.ID, prev, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handlers) orderRules(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if !httpx.Decode(w, r, &in) {
		return
	}
	for _, id := range in.IDs {
		if !IsID(id) {
			httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid order", httpx.FieldError{Field: "ids", Code: "invalid", Message: "entries are rule IDs"})
			return
		}
	}
	before, _ := h.Config.Rules(r.Context())
	if err := h.Config.ReorderRules(r.Context(), in.IDs); err != nil {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, err.Error())
		return
	}
	rs, err := h.Config.Rules(r.Context())
	if err != nil {
		h.fail(w, r, "list the rules")
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "notification_rule.reorder", "notification_rule", ruleNames(before), ruleNames(rs))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": rs, "total": len(rs)})
}

func ruleNames(rs []Rule) []string {
	out := make([]string, len(rs))
	for i, r := range rs {
		out[i] = r.Name
	}
	return out
}

// testRule sends the sample over every channel of the rule, whether or not the
// rule is enabled: it tests the delivery path, not the conditions.
func (h *Handlers) testRule(w http.ResponseWriter, r *http.Request) {
	rule, ok := h.ruleOr404(w, r)
	if !ok {
		return
	}
	results := []testResult{}
	for _, id := range rule.ChannelIDs {
		rec, err := h.Config.Channel(r.Context(), id)
		if err != nil {
			results = append(results, testResult{ChannelID: id, Error: "the channel no longer exists"})
			continue
		}
		results = append(results, h.sendTest(r.Context(), rec, rule.Name))
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "notification_rule.test", rule.ID, nil, map[string]any{"channels": len(results)})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"results": results})
}

// ---- delivery log ----------------------------------------------------------------------

type deliveryBody struct {
	ID            string     `json:"id"`
	CreatedAt     time.Time  `json:"createdAt"`
	ChannelID     string     `json:"channelId"`
	ChannelName   string     `json:"channelName"`
	RuleID        string     `json:"ruleId,omitempty"`
	RuleName      string     `json:"ruleName,omitempty"`
	Event         Event      `json:"event"`
	Status        string     `json:"status"`
	Attempts      int        `json:"attempts"`
	NextAttemptAt *time.Time `json:"nextAttemptAt,omitempty"`
	LastError     string     `json:"lastError,omitempty"`
	Note          string     `json:"note,omitempty"`
	SentAt        *time.Time `json:"sentAt,omitempty"`
	AlarmCount    int        `json:"alarmCount"`
	Title         string     `json:"title"`
	Alarms        []string   `json:"alarms"`
}

func (h *Handlers) deliveryBody(d DeliveryRow) deliveryBody {
	b := deliveryBody{ID: d.ID, CreatedAt: d.CreatedAt, ChannelID: d.ChannelID, ChannelName: d.ChannelName, RuleID: d.RuleID,
		RuleName: d.RuleName, Event: d.Event, Status: d.Status, Attempts: d.Attempts, LastError: d.LastError, Note: d.Note,
		SentAt: d.SentAt, AlarmCount: d.AlarmCount, Alarms: []string{}}
	if b.RuleName == "" {
		b.RuleName = d.Payload.Rule
	}
	if d.Status == StatusQueued || d.Status == StatusFailed || d.Status == StatusSending {
		t := d.NextAttemptAt
		b.NextAttemptAt = &t
	}
	b.Title = BuildMessage(d.ID, d.Payload, "", d.CreatedAt).Title
	for i, a := range d.Payload.Alarms {
		if i == 3 {
			break
		}
		b.Alarms = append(b.Alarms, a.Name)
	}
	return b
}

func (h *Handlers) listDeliveries(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := DeliveryFilter{ChannelID: q.Get("channelId"), RuleID: q.Get("ruleId"), Event: q.Get("event"), Q: trimmed(q.Get("q"))}
	if (f.ChannelID != "" && !IsID(f.ChannelID)) || (f.RuleID != "" && !IsID(f.RuleID)) {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "channelId and ruleId are IDs")
		return
	}
	for _, st := range q["status"] {
		switch st {
		case StatusQueued, StatusSending, StatusSent, StatusFailed, StatusDead, StatusSuppressed:
			f.Statuses = append(f.Statuses, st)
		default:
			httpx.WriteProblem(w, r, http.StatusBadRequest, "status must be queued, sending, sent, failed, dead or suppressed")
			return
		}
	}
	for param, dst := range map[string]*time.Time{"from": &f.From, "to": &f.To} {
		if v := q.Get(param); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				httpx.WriteProblem(w, r, http.StatusBadRequest, param+" must be an RFC 3339 time")
				return
			}
			*dst = t
		}
	}
	if f.From.IsZero() {
		f.From = h.now().AddDate(0, 0, -7) // bounds the work of a query that names no range
	}
	f.Limit, f.Offset = pageOf(r)
	page, err := h.Config.Deliveries(r.Context(), f)
	if err != nil {
		h.fail(w, r, "read the delivery log")
		return
	}
	items := make([]deliveryBody, 0, len(page.Items))
	for _, d := range page.Items {
		items = append(items, h.deliveryBody(d))
	}
	resp := map[string]any{"items": items, "total": page.Total}
	if f.Offset+len(items) < page.Total {
		resp["nextCursor"] = strconv.Itoa(f.Offset + len(items))
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handlers) getDelivery(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !IsID(id) {
		h.notFound(w, r, "delivery")
		return
	}
	d, attempts, err := h.Config.DeliveryDetail(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		h.notFound(w, r, "delivery")
		return
	} else if err != nil {
		h.fail(w, r, "read the delivery")
		return
	}
	body := h.deliveryBody(DeliveryRow{Delivery: d})
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"delivery": body, "attempts": attempts, "payload": d.Payload})
}
