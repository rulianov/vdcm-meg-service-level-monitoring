package health

import (
	"errors"
	"net/http"
	"sort"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/clock"
)

// Guard is the part of auth.Service the handlers use.
type Guard interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves the vDCM health API (docs/API_SPEC.md §3.5). All routes are
// reads for viewers.
type Handlers struct {
	Store *Store
	Auth  Guard
	Clock clock.Clock
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/vdcms/{id}/health", h.Auth.Require(auth.RoleViewer, h.health))
	mux.Handle("GET /api/v1/vdcms/{id}/interfaces", h.Auth.Require(auth.RoleViewer, h.interfaces))
	mux.Handle("GET /api/v1/vdcms/{id}/processes", h.Auth.Require(auth.RoleViewer, h.processes))
	mux.Handle("GET /api/v1/vdcms/{id}/licences", h.Auth.Require(auth.RoleViewer, h.licences))
	mux.Handle("GET /api/v1/vdcms/{id}/application", h.Auth.Require(auth.RoleViewer, h.application))
}

func (h *Handlers) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now()
	}
	return time.Now()
}

// load reads the stored state, answering the problem itself on failure.
func (h *Handlers) load(w http.ResponseWriter, r *http.Request) (string, *Stored, bool) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) { // the store compares the uuid column itself; anything else names no device
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such device")
		return "", nil, false
	}
	st, err := h.Store.Load(r.Context(), id)
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such device")
		return "", nil, false
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the device health")
		return "", nil, false
	}
	return id, st, true
}

func fail(w http.ResponseWriter, r *http.Request, what string) {
	httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read "+what)
}

// ---- GET /vdcms/{id}/health ---------------------------------------------------

// ClockView is the device clock against the monitor's.
type ClockView struct {
	SkewMs    int64     `json:"skewMs"`
	CheckedAt time.Time `json:"checkedAt"`
}

// Counts is a small tally for the summary.
type Counts struct {
	Total   int `json:"total"`
	Up      int `json:"up,omitempty"`
	Down    int `json:"down,omitempty"`
	Running int `json:"running,omitempty"`
	Stopped int `json:"stopped,omitempty"`
	// Degraded counts bonds running on fewer members than configured.
	Degraded    int `json:"degraded,omitempty"`
	Restarts24h int `json:"restarts24h,omitempty"`
}

// LicenceBrief is the licence line of the summary.
type LicenceBrief struct {
	State            string     `json:"state,omitempty"`
	Type             string     `json:"type,omitempty"`
	ExpiresAt        *time.Time `json:"expiresAt,omitempty"`
	ExpiresInSeconds *int64     `json:"expiresInSeconds,omitempty"`
	ExpiringSoon     bool       `json:"expiringSoon"`
}

// AppBrief is the application line of the summary.
type AppBrief struct {
	NodeState          string `json:"nodeState,omitempty"`
	OperationalFailure bool   `json:"operationalFailure"`
	PortsLinkLoss      int    `json:"portsLinkLoss"`
	ProxiesDown        int    `json:"proxiesDown"`
	PackagersAlarmed   int    `json:"packagersAlarmed"`
	ProcessingProblems int    `json:"processingProblems"`
}

// Summary is the response of GET /vdcms/{id}/health.
type Summary struct {
	VDCMID string `json:"vdcmId"`
	Name   string `json:"name"`
	Health string `json:"health"`
	// Reasons say why the vDCM is not OK (empty when it is).
	Reasons []Reason `json:"reasons"`
	// Host is nil until a host scrape has been seen.
	Host  *HostView  `json:"host"`
	Clock *ClockView `json:"clock,omitempty"`
	// HostStale is true when the host summary is older than a few scrape
	// intervals (the host metrics endpoint stopped answering).
	HostStale   bool          `json:"hostStale"`
	Interfaces  *Counts       `json:"interfaces,omitempty"`
	Processes   *Counts       `json:"processes,omitempty"`
	Licence     *LicenceBrief `json:"licence,omitempty"`
	Time        *RestTimeSync `json:"timeSyncDevice,omitempty"`
	Application *AppBrief     `json:"application,omitempty"`
	Events      []Event       `json:"events"`
	// LastReboot is the newest reboot the monitor noticed.
	LastReboot *Event `json:"lastReboot,omitempty"`
	Observed   struct {
		Host        *time.Time `json:"host"`
		Application *time.Time `json:"application"`
		Licence     *time.Time `json:"licence"`
	} `json:"observed"`
}

// hostStaleAfter marks a host summary as stale (several 30 s scrapes missed).
const hostStaleAfter = 3 * time.Minute

func (h *Handlers) health(w http.ResponseWriter, r *http.Request) {
	id, st, ok := h.load(w, r)
	if !ok {
		return
	}
	now := h.now()
	alarms, err := h.Store.ReasonAlarms(r.Context(), id)
	if err != nil {
		fail(w, r, "the alarms of the device")
		return
	}
	events, err := h.Store.RecentEvents(r.Context(), id, 10)
	if err != nil {
		fail(w, r, "the host events")
		return
	}
	reboot, err := h.Store.LastReboot(r.Context(), id)
	if err != nil {
		fail(w, r, "the host events")
		return
	}
	restarts, err := h.Store.Restarts(r.Context(), id, now)
	if err != nil {
		fail(w, r, "the host events")
		return
	}

	sum := Summary{VDCMID: id, Name: st.Reachable.Name, Health: st.Reachable.Health,
		Reasons: Reasons(st.Reachable, alarms), Events: events, LastReboot: reboot}
	if sum.Health == "OK" {
		sum.Reasons = []Reason{}
	}
	if st.Reachable.SkewMs != nil && st.Reachable.SkewCheckAt != nil {
		sum.Clock = &ClockView{SkewMs: *st.Reachable.SkewMs, CheckedAt: *st.Reachable.SkewCheckAt}
	}
	if st.Host != nil && st.HostAt != nil {
		host := st.Host.Host
		sum.Host = &host
		sum.HostStale = now.Sub(*st.HostAt) > hostStaleAfter
		sum.Observed.Host = st.HostAt
		c := &Counts{}
		for _, i := range st.Host.Interfaces.Interfaces {
			c.Total++
			if i.State == "up" {
				c.Up++
			} else if i.State == "down" {
				c.Down++
			}
		}
		for _, b := range st.Host.Interfaces.Bonds {
			if b.Degraded {
				c.Degraded++
			}
		}
		sum.Interfaces = c
		p := &Counts{}
		for _, row := range st.Host.Processes.Processes {
			p.Total++
			if row.Running {
				p.Running++
			} else {
				p.Stopped++
			}
			p.Restarts24h += restarts[row.Name].H24
		}
		sum.Processes = p
	}
	if st.Slow != nil {
		sum.Observed.Licence = st.SlowAt
		sum.Time = st.Slow.TimeSync
		if l := st.Slow.Licence; l != nil {
			markExpiry(l, now)
			sum.Licence = &LicenceBrief{State: l.State, Type: l.Type, ExpiresAt: l.ExpiresAt, ExpiresInSeconds: l.ExpiresInSeconds, ExpiringSoon: l.ExpiringSoon}
		}
	}
	if st.App != nil {
		sum.Observed.Application = st.AppAt
		sum.Application = appBrief(st.App)
	}
	httpx.WriteJSON(w, http.StatusOK, sum)
}

// markExpiry brings the expiry of a stored licence up to date: it was
// computed when the licence was read, possibly an hour ago.
func markExpiry(l *LicenceView, now time.Time) {
	if l.ExpiresAt == nil {
		return
	}
	left := int64(l.ExpiresAt.Sub(now).Seconds())
	l.ExpiresInSeconds = &left
	l.ExpiringSoon = l.ExpiresAt.Sub(now) < ExpiryWarning
}

func appBrief(a *AppView) *AppBrief {
	b := &AppBrief{}
	if a.Node != nil {
		b.NodeState = a.Node.ActiveState
		b.OperationalFailure = a.Node.OperationalFailure
	}
	if a.Xgress != nil && a.Xgress.OperationalFailure || a.VMFP != nil && a.VMFP.OperationalFailure {
		b.OperationalFailure = true
	}
	for _, p := range a.Ports {
		if p.LinkLoss {
			b.PortsLinkLoss++
		}
	}
	for _, p := range a.Proxies {
		if !p.Connected {
			b.ProxiesDown++
		}
	}
	for _, p := range a.Packagers {
		if p.Alarmed {
			b.PackagersAlarmed++
		}
	}
	for _, p := range a.Processing {
		if len(processingConditions(p)) > 0 {
			b.ProcessingProblems++
		}
	}
	return b
}

// ---- GET /vdcms/{id}/interfaces -------------------------------------------------

type interfacesResponse struct {
	VDCMID     string          `json:"vdcmId"`
	ObservedAt *time.Time      `json:"observedAt"`
	Stale      bool            `json:"stale"`
	Interfaces []InterfaceView `json:"interfaces"`
	Bonds      []BondView      `json:"bonds"`
}

func (h *Handlers) interfaces(w http.ResponseWriter, r *http.Request) {
	id, st, ok := h.load(w, r)
	if !ok {
		return
	}
	resp := interfacesResponse{VDCMID: id, Interfaces: []InterfaceView{}, Bonds: []BondView{}}
	if st.Host != nil {
		resp.ObservedAt = st.HostAt
		resp.Stale = st.HostAt != nil && h.now().Sub(*st.HostAt) > hostStaleAfter
		resp.Interfaces, resp.Bonds = st.Host.Interfaces.Interfaces, st.Host.Interfaces.Bonds
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// ---- GET /vdcms/{id}/processes ---------------------------------------------------

type processesResponse struct {
	VDCMID     string       `json:"vdcmId"`
	ObservedAt *time.Time   `json:"observedAt"`
	Stale      bool         `json:"stale"`
	Processes  []ProcessRow `json:"processes"`
	// Events are the newest process and reboot events, newest first.
	Events     []Event    `json:"events"`
	LastReboot *Event     `json:"lastReboot,omitempty"`
	BootTime   *time.Time `json:"bootTime,omitempty"`
}

func (h *Handlers) processes(w http.ResponseWriter, r *http.Request) {
	id, st, ok := h.load(w, r)
	if !ok {
		return
	}
	now := h.now()
	restarts, err := h.Store.Restarts(r.Context(), id, now)
	if err != nil {
		fail(w, r, "the host events")
		return
	}
	events, err := h.Store.RecentEvents(r.Context(), id, 50)
	if err != nil {
		fail(w, r, "the host events")
		return
	}
	reboot, err := h.Store.LastReboot(r.Context(), id)
	if err != nil {
		fail(w, r, "the host events")
		return
	}
	resp := processesResponse{VDCMID: id, Processes: []ProcessRow{}, Events: events, LastReboot: reboot}
	if st.Host != nil {
		resp.ObservedAt = st.HostAt
		resp.Stale = st.HostAt != nil && now.Sub(*st.HostAt) > hostStaleAfter
		resp.BootTime = st.Host.Host.BootTime
		rows := append([]ProcessRow(nil), st.Host.Processes.Processes...)
		for i := range rows {
			if s, ok := restarts[rows[i].Name]; ok {
				last := s.Last
				rows[i].LastRestartAt, rows[i].Restarts24h, rows[i].Restarts7d = &last, s.H24, s.D7
			}
		}
		// Problems first: stopped, then the most restarted, then by name.
		sort.SliceStable(rows, func(i, j int) bool {
			a, b := rows[i], rows[j]
			if a.Running != b.Running {
				return !a.Running
			}
			if a.Restarts24h != b.Restarts24h {
				return a.Restarts24h > b.Restarts24h
			}
			return a.Name < b.Name
		})
		resp.Processes = rows
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// ---- GET /vdcms/{id}/licences ------------------------------------------------------

type licencesResponse struct {
	VDCMID     string       `json:"vdcmId"`
	ObservedAt *time.Time   `json:"observedAt"`
	Licence    *LicenceView `json:"licence"`
	Warnings   []string     `json:"warnings,omitempty"`
}

func (h *Handlers) licences(w http.ResponseWriter, r *http.Request) {
	id, st, ok := h.load(w, r)
	if !ok {
		return
	}
	resp := licencesResponse{VDCMID: id}
	if st.Slow != nil {
		resp.ObservedAt, resp.Warnings = st.SlowAt, st.Slow.Warnings
		if l := st.Slow.Licence; l != nil {
			markExpiry(l, h.now())
			resp.Licence = l
		}
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// ---- GET /vdcms/{id}/application -----------------------------------------------------

type applicationResponse struct {
	VDCMID      string     `json:"vdcmId"`
	ObservedAt  *time.Time `json:"observedAt"`
	Application *AppView   `json:"application"`
}

func (h *Handlers) application(w http.ResponseWriter, r *http.Request) {
	id, st, ok := h.load(w, r)
	if !ok {
		return
	}
	resp := applicationResponse{VDCMID: id}
	if st.App != nil {
		resp.ObservedAt, resp.Application = st.AppAt, st.App
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}
