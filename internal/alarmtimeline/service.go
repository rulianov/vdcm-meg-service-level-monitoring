package alarmtimeline

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strconv"
	"time"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/auditcfg"
	"vdcm-monitor/internal/platform/clock"
)

// Limits bound one request.
const (
	// MaxRange is the longest from..to (alarms are kept 13 months).
	MaxRange = 366 * 24 * time.Hour
	// DefaultLimit and MaxLimit bound the intervals in one response.
	DefaultLimit = 2000
	MaxLimit     = 5000
	// maxAuditVDCMs bounds the audit lookups of one response.
	maxAuditVDCMs = 200
)

// Store reads the intervals from the database.
type Store interface {
	// Scope returns the name and the vDCMs of a service or vDCM, or ErrNotFound.
	Scope(ctx context.Context, kind ScopeKind, id string) (ScopeInfo, error)
	// Intervals returns the alarms of the subject that overlap [from, to) and
	// the number that matched in all. When more than limit match, the open
	// alarms and then the newest come first. The result is in start order;
	// Priority and ActiveSeconds are left to the service.
	Intervals(ctx context.Context, kind ScopeKind, id string, from, to time.Time, limit int) ([]Interval, int, error)
	// Entities returns the member entities of a service with the attributes the applicability rules read.
	// A vDCM has none: its answer is neutral.
	Entities(ctx context.Context, kind ScopeKind, id string) ([]EntityFact, error)
}

// AuditSource is the part of the alarm-settings audit store the graph reads.
type AuditSource interface {
	// Profile returns a profile, or the default one when id is empty.
	Profile(ctx context.Context, id string) (*auditcfg.Profile, error)
	// Latest returns the stored audit of a vDCM, or auditcfg.ErrNotFound.
	Latest(ctx context.Context, vdcmID, profileID string) (*auditcfg.Stored, error)
}

// Service builds the alarm timeline.
type Service struct {
	Store Store
	Audit AuditSource // nil: the response says the audit is not available
	Clock clock.Clock
	Log   *slog.Logger
}

func (s *Service) now() time.Time {
	if s.Clock != nil {
		return s.Clock.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Request is a validated query.
type Request struct {
	Kind  ScopeKind
	ID    string
	From  time.Time
	To    time.Time
	Limit int
}

// RequestError is a request the service refuses (HTTP 400).
type RequestError struct{ Field, Detail string }

func (e *RequestError) Error() string { return e.Detail }

// Window fills the defaults (the last hour ending now) and checks the range.
func (s *Service) Window(from, to *time.Time) (time.Time, time.Time, error) {
	t := s.now()
	if to != nil {
		t = *to
	}
	f := t.Add(-time.Hour)
	if from != nil {
		f = *from
	}
	if !f.Before(t) {
		return f, t, &RequestError{"from", "from must be before to"}
	}
	if t.Sub(f) > MaxRange {
		return f, t, &RequestError{"from", fmt.Sprintf("the range is limited to %s", MaxRange)}
	}
	return f, t, nil
}

// Catalogue returns the ETR 290 groups: the priority of every alarm the audit
// baseline requires, from the alarm classification (internal/alarm), so there
// is one mapping and the audit and the graph cannot disagree.
func Catalogue() []ETR290Group {
	titles := map[int][2]string{
		1: {"P1", "ETR 290 priority 1: the stream cannot be decoded reliably"},
		2: {"P2", "ETR 290 priority 2: the stream is decodable but degraded"},
		3: {"P3", "ETR 290 priority 3: application dependent errors"},
	}
	groups := make([]ETR290Group, 0, 3)
	idx := map[int]int{}
	for p := 1; p <= 3; p++ {
		idx[p] = len(groups)
		groups = append(groups, ETR290Group{Key: "p" + strconv.Itoa(p), Title: titles[p][0], Description: titles[p][1], Alarms: []ETR290Alarm{}})
	}
	for _, it := range auditcfg.Baseline().Items {
		p, ok := alarm.ETR290PriorityOfType(it.AlarmID)
		if !ok {
			continue
		}
		g := &groups[idx[p]]
		g.Alarms = append(g.Alarms, ETR290Alarm{AlarmID: it.AlarmID, Name: it.Name, Priority: g.Key, Required: true})
	}
	// Alarms with a condition get a chip even when they never occurred, because their note is the point.
	for _, r := range conditionalRules {
		p, ok := alarm.ETR290PriorityOfType(r.AlarmID)
		if !ok {
			continue
		}
		g := &groups[idx[p]]
		if !slices.ContainsFunc(g.Alarms, func(a ETR290Alarm) bool { return a.AlarmID == r.AlarmID }) {
			g.Alarms = append(g.Alarms, ETR290Alarm{AlarmID: r.AlarmID, Name: r.Name, Priority: g.Key})
		}
	}
	for i := range groups {
		sort.SliceStable(groups[i].Alarms, func(a, b int) bool { return groups[i].Alarms[a].AlarmID < groups[i].Alarms[b].AlarmID })
	}
	return groups
}

func priorityOfType(typeID int) (string, bool) {
	p, ok := alarm.ETR290PriorityOfType(typeID)
	if !ok {
		return "", false
	}
	return "p" + strconv.Itoa(p), true
}

// priorityKey is "p1".."p3" for an interval in an ETR 290 group.
func priorityKey(category string, typeID *int) string {
	id := -1
	if typeID != nil {
		id = *typeID
	}
	if p, ok := alarm.ETR290Priority(category, id); ok {
		return "p" + strconv.Itoa(p)
	}
	return ""
}

// Timeline answers a request.
func (s *Service) Timeline(ctx context.Context, req Request) (*Response, error) {
	limit := req.Limit
	if limit <= 0 {
		limit = DefaultLimit
	}
	limit = min(limit, MaxLimit)
	info, err := s.Store.Scope(ctx, req.Kind, req.ID)
	if err != nil {
		return nil, err
	}
	items, total, err := s.Store.Intervals(ctx, req.Kind, req.ID, req.From, req.To, limit)
	if err != nil {
		return nil, err
	}
	now := s.now()
	for i := range items {
		it := &items[i]
		it.Priority = priorityKey(it.Category, it.TypeID)
		it.ActiveSeconds = ClipSeconds(it.Start, it.End, req.From, req.To, now)
	}
	if items == nil {
		items = []Interval{}
	}
	resp := &Response{
		Scope:       ScopeRef{Kind: req.Kind, ID: req.ID, Name: info.Name},
		From:        req.From,
		To:          req.To,
		GeneratedAt: now,
		Intervals:   items,
		Total:       total,
		Truncated:   total > len(items),
		ETR290:      Catalogue(),
		Audit:       Audit{VDCMs: []VDCMAudit{}},
	}
	var facts []EntityFact
	if req.Kind == ScopeService {
		if facts, err = s.Store.Entities(ctx, req.Kind, req.ID); err != nil {
			return nil, err
		}
	}
	resp.Applicability = Applicabilities(req.Kind, facts)
	resp.Audit = s.audit(ctx, info.VDCMs, resp)
	return resp, nil
}

// audit reads the stored alarm-settings audit of each vDCM and keeps what
// matters to the ETR 290 graph: the required alarms that are not sent.
func (s *Service) audit(ctx context.Context, vdcms []VDCMRef, resp *Response) Audit {
	out := Audit{VDCMs: []VDCMAudit{}}
	if s.Audit == nil {
		return out
	}
	profile, err := s.Audit.Profile(ctx, "")
	if err != nil {
		if !errors.Is(err, auditcfg.ErrNotFound) {
			s.log().Warn("alarm timeline: reading the audit profile", "error", err.Error())
			resp.Warnings = append(resp.Warnings, "the alarm-settings audit could not be read")
		}
		return out
	}
	out.Available = true
	out.ProfileName = profile.Name
	priority := map[int]string{}
	for _, g := range resp.ETR290 {
		for _, a := range g.Alarms {
			priority[a.AlarmID] = g.Key
		}
	}
	if len(vdcms) > maxAuditVDCMs {
		resp.Warnings = append(resp.Warnings, fmt.Sprintf("alarm-settings audit shown for the first %d of %d devices", maxAuditVDCMs, len(vdcms)))
		vdcms = vdcms[:maxAuditVDCMs]
	}
	for _, v := range vdcms {
		a := VDCMAudit{VDCMID: v.ID, VDCMName: v.Name, Status: "never", Notes: []AuditNote{}}
		st, err := s.Audit.Latest(ctx, v.ID, profile.ID)
		switch {
		case errors.Is(err, auditcfg.ErrNotFound):
		case err != nil:
			s.log().Warn("alarm timeline: reading an audit result", "vdcm", v.ID, "error", err.Error())
			a.Status = "unavailable"
		default:
			a.Status = string(st.Status)
			a.CheckedAt = st.CheckedAt
			for _, f := range st.Findings {
				p, required := priority[f.AlarmID]
				if !required || f.Scope != auditcfg.ScopeXgress {
					continue
				}
				switch f.Status {
				case auditcfg.StatusDisabled, auditcfg.StatusNorthboundOff, auditcfg.StatusMissing, auditcfg.StatusUnknown:
					a.Notes = append(a.Notes, AuditNote{AlarmID: f.AlarmID, Name: f.Name, Priority: p, Status: string(f.Status), Problems: nonNil(f.Problems)})
				}
			}
		}
		out.VDCMs = append(out.VDCMs, a)
	}
	return out
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
