package notify

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/maintenance"
)

// ---- shared ----------------------------------------------------------------------------

// labelsFor resolves the IDs in scopes and matchers to names for the UI.
func (h *Handlers) labelsFor(ctx context.Context, ids []string) map[string]Ref {
	out := map[string]Ref{}
	if h.Labels == nil || len(ids) == 0 {
		return out
	}
	m, err := h.Labels.Lookup(ctx, ids)
	if err != nil {
		return out // names are a convenience; the lists work without them
	}
	return m
}

func scopeIDs(s maintenance.Scope) []string {
	var ids []string
	ids = append(ids, s.ServiceIDs...)
	ids = append(ids, s.VDCMIDs...)
	return append(ids, s.HAGroupIDs...)
}

func (h *Handlers) record(ctx context.Context, kind, serviceID, vdcmID string, payload any) {
	if h.Timeline == nil {
		return
	}
	actor := "system"
	if p := auth.PrincipalFrom(ctx); p != nil {
		actor = p.Username
	}
	h.Timeline.Record(ctx, kind, actor, serviceID, vdcmID, payload)
}

// ---- maintenance windows ---------------------------------------------------------------------

type windowBody struct {
	maintenance.Window
	State       string                 `json:"state"` // active, upcoming or ended
	NextStart   *time.Time             `json:"nextStart,omitempty"`
	Occurrences []maintenance.Interval `json:"occurrences"`
}

func (h *Handlers) windowBody(w maintenance.Window, from, to time.Time) windowBody {
	now := h.now()
	b := windowBody{Window: w, State: w.State(now), Occurrences: w.Occurrences(from, to)}
	if b.Occurrences == nil {
		b.Occurrences = []maintenance.Interval{}
	}
	if next, ok := w.NextStart(now); ok {
		b.NextStart = &next
	}
	return b
}

// maxRange bounds the span a list asks occurrences for.
const maxRange = 120 * 24 * time.Hour

func (h *Handlers) rangeOf(r *http.Request) (from, to time.Time, ok bool, msg string) {
	now := h.now()
	from, to = now.Add(-24*time.Hour), now.Add(14*24*time.Hour)
	for param, dst := range map[string]*time.Time{"from": &from, "to": &to} {
		if v := r.URL.Query().Get(param); v != "" {
			t, err := time.Parse(time.RFC3339, v)
			if err != nil {
				return from, to, false, param + " must be an RFC 3339 time"
			}
			*dst = t
		}
	}
	if !to.After(from) || to.Sub(from) > maxRange {
		return from, to, false, "to must be after from, at most 120 days apart"
	}
	return from, to, true, ""
}

func (h *Handlers) listWindows(w http.ResponseWriter, r *http.Request) {
	from, to, ok, msg := h.rangeOf(r)
	if !ok {
		httpx.WriteProblem(w, r, http.StatusBadRequest, msg)
		return
	}
	all, err := h.Windows.List(r.Context())
	if err != nil {
		h.fail(w, r, "list the maintenance windows")
		return
	}
	now := h.now()
	items := make([]windowBody, 0, len(all))
	var ids []string
	for _, win := range all {
		b := h.windowBody(win, from, to)
		// Hide what ended long ago unless the caller asks for the range it was in.
		if b.State == "ended" && len(b.Occurrences) == 0 && now.Sub(win.End) > 7*24*time.Hour && r.URL.Query().Get("include") != "ended" {
			continue
		}
		items = append(items, b)
		ids = append(ids, scopeIDs(win.Scope)...)
	}
	sort.SliceStable(items, func(i, j int) bool { return windowRank(items[i]) < windowRank(items[j]) })
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items), "from": from, "to": to,
		"labels": h.labelsFor(r.Context(), ids)})
}

// windowRank puts active windows first, then upcoming by start, then ended.
func windowRank(b windowBody) int64 {
	switch b.State {
	case "active":
		return 0
	case "upcoming":
		if b.NextStart != nil {
			return 1<<40 + b.NextStart.Unix()
		}
		return 1 << 41
	}
	return 1<<42 - b.End.Unix()
}

func (h *Handlers) windowOr404(w http.ResponseWriter, r *http.Request) (maintenance.Window, bool) {
	id := r.PathValue("id")
	if !IsID(id) {
		h.notFound(w, r, "maintenance window")
		return maintenance.Window{}, false
	}
	win, err := h.Windows.Get(r.Context(), id)
	switch {
	case errors.Is(err, maintenance.ErrNotFound):
		h.notFound(w, r, "maintenance window")
		return win, false
	case err != nil:
		h.fail(w, r, "read the maintenance window")
		return win, false
	}
	return win, true
}

func (h *Handlers) getWindow(w http.ResponseWriter, r *http.Request) {
	win, ok := h.windowOr404(w, r)
	if !ok {
		return
	}
	now := h.now()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"window": h.windowBody(win, now.Add(-24*time.Hour), now.Add(30*24*time.Hour)),
		"labels": h.labelsFor(r.Context(), scopeIDs(win.Scope))})
}

// checkWindow validates a window and normalises its scope.
func (h *Handlers) checkWindow(ctx context.Context, win *maintenance.Window) issues {
	var is issues
	sc := &win.Scope
	sc.ServiceIDs, sc.VDCMIDs, sc.HAGroupIDs, sc.Tags = uniq(sc.ServiceIDs), uniq(sc.VDCMIDs), uniq(sc.HAGroupIDs), uniq(sc.Tags)
	if len(scopeIDs(*sc))+len(sc.Tags) > 500 {
		is.add("scope", "at most 500 entries")
	}
	for field, ids := range map[string][]string{"scope.serviceIds": sc.ServiceIDs, "scope.vdcmIds": sc.VDCMIDs, "scope.haGroupIds": sc.HAGroupIDs} {
		for _, id := range ids {
			if !IsID(id) {
				is.add(field, "entries are IDs")
				break
			}
		}
	}
	for _, t := range sc.Tags {
		if len(t) > 64 {
			is.add("scope.tags", "a tag is at most 64 characters")
			break
		}
	}
	win.Reason = trimmed(win.Reason)
	if n := len([]rune(win.Reason)); n < 1 || n > 500 {
		is.add("reason", "required, at most 500 characters")
	}
	if win.TZ == "" {
		win.TZ = "UTC"
	}
	for _, msg := range win.Validate() {
		field, text, _ := strings.Cut(msg, ": ")
		is.add(field, text)
	}
	if len(is) > 0 {
		return is
	}
	// Every service, vDCM and HA group named must exist, and be the right kind.
	known := h.labelsFor(ctx, scopeIDs(*sc))
	for field, spec := range map[string]struct {
		ids  []string
		kind string
	}{"scope.serviceIds": {sc.ServiceIDs, "service"}, "scope.vdcmIds": {sc.VDCMIDs, "vdcm"}, "scope.haGroupIds": {sc.HAGroupIDs, "ha_group"}} {
		for _, id := range spec.ids {
			if h.Labels != nil && known[id].Kind != spec.kind {
				is.add(field, "unknown "+strings.ReplaceAll(spec.kind, "_", " ")+" "+id)
				break
			}
		}
	}
	return is
}

func (h *Handlers) createWindow(w http.ResponseWriter, r *http.Request) {
	var win maintenance.Window
	if !httpx.Decode(w, r, &win) {
		return
	}
	if h.invalid(w, r, "maintenance window", h.checkWindow(r.Context(), &win)) {
		return
	}
	p := auth.PrincipalFrom(r.Context())
	win.CreatedBy = "system"
	if p != nil {
		win.CreatedBy = p.Username
	}
	out, err := h.Windows.Create(r.Context(), win)
	if err != nil {
		h.fail(w, r, "create the maintenance window")
		return
	}
	h.Auth.Audit(r.Context(), p, "maintenance_window.create", out.ID, nil, out)
	h.record(r.Context(), "maintenance", "", "", map[string]any{"action": "created", "windowId": out.ID, "reason": out.Reason, "scope": out.Scope, "from": out.Start, "to": out.End})
	now := h.now()
	w.Header().Set("Location", "/api/v1/maintenance-windows/"+out.ID)
	httpx.WriteJSON(w, http.StatusCreated, h.windowBody(out, now.Add(-24*time.Hour), now.Add(30*24*time.Hour)))
}

func (h *Handlers) patchWindow(w http.ResponseWriter, r *http.Request) {
	prev, ok := h.windowOr404(w, r)
	if !ok {
		return
	}
	win := prev
	if !httpx.Decode(w, r, &win) {
		return
	}
	win.ID, win.CreatedBy, win.CreatedAt = prev.ID, prev.CreatedBy, prev.CreatedAt
	if h.invalid(w, r, "maintenance window", h.checkWindow(r.Context(), &win)) {
		return
	}
	out, err := h.Windows.Update(r.Context(), win)
	if errors.Is(err, maintenance.ErrNotFound) {
		h.notFound(w, r, "maintenance window")
		return
	} else if err != nil {
		h.fail(w, r, "update the maintenance window")
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "maintenance_window.update", out.ID, prev, out)
	h.record(r.Context(), "maintenance", "", "", map[string]any{"action": "updated", "windowId": out.ID, "reason": out.Reason})
	now := h.now()
	httpx.WriteJSON(w, http.StatusOK, h.windowBody(out, now.Add(-24*time.Hour), now.Add(30*24*time.Hour)))
}

func (h *Handlers) deleteWindow(w http.ResponseWriter, r *http.Request) {
	prev, ok := h.windowOr404(w, r)
	if !ok {
		return
	}
	if err := h.Windows.Delete(r.Context(), prev.ID); err != nil {
		if errors.Is(err, maintenance.ErrNotFound) {
			h.notFound(w, r, "maintenance window")
		} else {
			h.fail(w, r, "delete the maintenance window")
		}
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "maintenance_window.delete", prev.ID, prev, nil)
	h.record(r.Context(), "maintenance", "", "", map[string]any{"action": "deleted", "windowId": prev.ID, "reason": prev.Reason})
	w.WriteHeader(http.StatusNoContent)
}

// ---- silences ----------------------------------------------------------------------------------

type silenceBody struct {
	Silence
	State string `json:"state"` // active, upcoming or expired
}

func silenceState(s Silence, now time.Time) string {
	switch {
	case !now.Before(s.End):
		return "expired"
	case now.Before(s.Start):
		return "upcoming"
	}
	return "active"
}

func (h *Handlers) listSilences(w http.ResponseWriter, r *http.Request) {
	now := h.now()
	since := now
	if r.URL.Query().Get("include") == "expired" {
		since = now.AddDate(0, 0, -7)
	}
	all, err := h.Config.Silences(r.Context(), since)
	if err != nil {
		h.fail(w, r, "list the silences")
		return
	}
	items := make([]silenceBody, 0, len(all))
	var ids []string
	for _, s := range all {
		items = append(items, silenceBody{s, silenceState(s, now)})
		ids = append(ids, s.Matcher.ServiceID, s.Matcher.VDCMID)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items), "labels": h.labelsFor(r.Context(), uniq(ids))})
}

func (h *Handlers) getSilence(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !IsID(id) {
		h.notFound(w, r, "silence")
		return
	}
	s, err := h.Config.Silence(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		h.notFound(w, r, "silence")
		return
	} else if err != nil {
		h.fail(w, r, "read the silence")
		return
	}
	httpx.WriteJSON(w, http.StatusOK, silenceBody{s, silenceState(s, h.now())})
}

// maxSilence is the longest a silence may last; a longer mute belongs in an
// alarm mask or a rule.
const maxSilence = 90 * 24 * time.Hour

type silenceIn struct {
	Matcher SilenceMatcher `json:"matcher"`
	From    *time.Time     `json:"from"`
	To      *time.Time     `json:"to"`
	// DurationSeconds is an alternative to To.
	DurationSeconds int    `json:"durationSeconds"`
	Reason          string `json:"reason"`
}

// buildSilence validates a silence request and works out its matcher and
// period. A silence that starts now has start = now.
func (h *Handlers) buildSilence(ctx context.Context, in *silenceIn, now time.Time) (m *SilenceMatcher, start, end time.Time, is issues) {
	m = &in.Matcher
	m.AlarmID, m.AlarmName, m.EntityID, m.ServiceID, m.VDCMID = trimmed(m.AlarmID), trimmed(m.AlarmName), trimmed(m.EntityID), trimmed(m.ServiceID), trimmed(m.VDCMID)
	if m.Empty() {
		is.add("matcher", "name at least one of alarmId, alarmName, entityId, serviceId, vdcmId")
	}
	for field, id := range map[string]string{"matcher.alarmId": m.AlarmID, "matcher.entityId": m.EntityID, "matcher.serviceId": m.ServiceID, "matcher.vdcmId": m.VDCMID} {
		if id != "" && !IsID(id) {
			is.add(field, "must be an ID")
		}
	}
	if len(m.AlarmName) > 200 {
		is.add("matcher.alarmName", "at most 200 characters")
	}
	if in.Reason = trimmed(in.Reason); in.Reason == "" || len([]rune(in.Reason)) > 500 {
		is.add("reason", "required, at most 500 characters")
	}
	start = now
	if in.From != nil {
		start = *in.From
	}
	switch {
	case in.To != nil && in.DurationSeconds != 0:
		is.add("to", "give either to or durationSeconds")
	case in.To != nil:
		end = *in.To
	case in.DurationSeconds > 0:
		end = start.Add(time.Duration(in.DurationSeconds) * time.Second)
	default:
		is.add("to", "give to or durationSeconds")
	}
	if len(is) == 0 {
		if !end.After(start) || !end.After(now) {
			is.add("to", "must be in the future and after from")
		} else if end.Sub(start) > maxSilence {
			is.add("to", "a silence may last at most 90 days")
		}
	}
	if len(is) == 0 && h.Labels != nil {
		known := h.labelsFor(ctx, uniq([]string{m.ServiceID, m.VDCMID}))
		if m.ServiceID != "" && known[m.ServiceID].Kind != "service" {
			is.add("matcher.serviceId", "unknown service")
		}
		if m.VDCMID != "" && known[m.VDCMID].Kind != "vdcm" {
			is.add("matcher.vdcmId", "unknown device")
		}
	}
	return m, start, end, is
}

func (h *Handlers) createSilence(w http.ResponseWriter, r *http.Request) {
	var in silenceIn
	if !httpx.Decode(w, r, &in) {
		return
	}
	now := h.now()
	m, start, end, is := h.buildSilence(r.Context(), &in, now)
	if h.invalid(w, r, "silence", is) {
		return
	}
	p := auth.PrincipalFrom(r.Context())
	by := "system"
	if p != nil {
		by = p.Username
	}
	out, err := h.Config.CreateSilence(r.Context(), Silence{Matcher: *m, Start: start, End: end, Reason: in.Reason, CreatedBy: by})
	if err != nil {
		h.fail(w, r, "create the silence")
		return
	}
	h.Auth.Audit(r.Context(), p, "silence.create", out.ID, nil, out)
	h.record(r.Context(), "silence", m.ServiceID, m.VDCMID, map[string]any{"action": "created", "silenceId": out.ID, "matcher": out.Matcher, "to": out.End, "reason": out.Reason})
	w.Header().Set("Location", "/api/v1/silences/"+out.ID)
	httpx.WriteJSON(w, http.StatusCreated, silenceBody{out, silenceState(out, now)})
}

// silencePatch changes a silence. Whatever is left out stays as it is; a
// matcher replaces the whole matcher. To is the new end (an ended silence is
// brought back by giving a future one).
type silencePatch struct {
	Matcher         *SilenceMatcher `json:"matcher"`
	From            *time.Time      `json:"from"`
	To              *time.Time      `json:"to"`
	DurationSeconds int             `json:"durationSeconds"`
	Reason          *string         `json:"reason"`
}

func (h *Handlers) patchSilence(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !IsID(id) {
		h.notFound(w, r, "silence")
		return
	}
	var p silencePatch
	if !httpx.Decode(w, r, &p) {
		return
	}
	prev, err := h.Config.Silence(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		h.notFound(w, r, "silence")
		return
	} else if err != nil {
		h.fail(w, r, "read the silence")
		return
	}
	in := silenceIn{Matcher: prev.Matcher, From: &prev.Start, To: p.To, DurationSeconds: p.DurationSeconds, Reason: prev.Reason}
	if p.Matcher != nil {
		in.Matcher = *p.Matcher
	}
	if p.From != nil {
		in.From = p.From
	}
	if p.Reason != nil {
		in.Reason = *p.Reason
	}
	if in.To == nil && in.DurationSeconds == 0 {
		in.To = &prev.End
	}
	now := h.now()
	m, start, end, is := h.buildSilence(r.Context(), &in, now)
	if h.invalid(w, r, "silence", is) {
		return
	}
	out, err := h.Config.UpdateSilence(r.Context(), Silence{ID: id, Matcher: *m, Start: start, End: end, Reason: in.Reason})
	if errors.Is(err, ErrNotFound) {
		h.notFound(w, r, "silence")
		return
	} else if err != nil {
		h.fail(w, r, "update the silence")
		return
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), "silence.update", id, prev, out)
	h.record(r.Context(), "silence", out.Matcher.ServiceID, out.Matcher.VDCMID, map[string]any{"action": "updated", "silenceId": id, "matcher": out.Matcher, "to": out.End, "reason": out.Reason})
	httpx.WriteJSON(w, http.StatusOK, silenceBody{out, silenceState(out, now)})
}

// endSilence ends an active silence now (it stays in the list as expired) and
// removes one that is over or has not started.
func (h *Handlers) endSilence(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !IsID(id) {
		h.notFound(w, r, "silence")
		return
	}
	prev, err := h.Config.Silence(r.Context(), id)
	if errors.Is(err, ErrNotFound) {
		h.notFound(w, r, "silence")
		return
	} else if err != nil {
		h.fail(w, r, "read the silence")
		return
	}
	ended, err := h.Config.EndSilence(r.Context(), id, h.now())
	if errors.Is(err, ErrNotFound) {
		h.notFound(w, r, "silence")
		return
	} else if err != nil {
		h.fail(w, r, "end the silence")
		return
	}
	action := "silence.delete"
	if ended {
		action = "silence.end"
	}
	h.Auth.Audit(r.Context(), auth.PrincipalFrom(r.Context()), action, id, prev, nil)
	h.record(r.Context(), "silence", prev.Matcher.ServiceID, prev.Matcher.VDCMID, map[string]any{"action": "ended", "silenceId": id})
	w.WriteHeader(http.StatusNoContent)
}
