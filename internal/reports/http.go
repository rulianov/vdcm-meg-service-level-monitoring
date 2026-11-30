package reports

import (
	"encoding/csv"
	"net/http"
	"strconv"
	"strings"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/sla"
)

// Guard is the part of auth.Service the handlers use.
type Guard interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves the report endpoints.
type Handlers struct {
	Reporter *Reporter
	Auth     Guard
	Clock    clock.Clock
}

// Register mounts the routes under /api/v1. A report is also served as
// /reports/{name}.csv (docs/API_SPEC.md §3.11).
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/reports/{name}", h.Auth.Require(auth.RoleViewer, h.report))
	mux.Handle("GET /api/v1/services/{id}/availability", h.Auth.Require(auth.RoleViewer, h.serviceAvailability))
}

func (h *Handlers) now() time.Time {
	if h.Clock != nil {
		return h.Clock.Now()
	}
	return time.Now()
}

func wantsCSV(r *http.Request, name string) bool {
	if strings.HasSuffix(name, ".csv") || r.URL.Query().Get("format") == "csv" {
		return true
	}
	for _, a := range strings.Split(r.Header.Get("Accept"), ",") {
		if strings.HasPrefix(strings.TrimSpace(a), "text/csv") {
			return true
		}
	}
	return false
}

func policyOf(r *http.Request) sla.Policy {
	q := r.URL.Query()
	return sla.Policy{IncludeMaintenance: q.Get("includeMaintenance") == "true", UnknownAsDown: q.Get("unknownAsDown") == "true"}
}

// filterOf reads the filters of a report, including the repeatable `deviceTag` (a tag, or "none" for
// the devices without one). An unknown tag is not an error: it selects no device and so no subject.
func (h *Handlers) filterOf(w http.ResponseWriter, r *http.Request) (Filter, bool) {
	q := r.URL.Query()
	f := Filter{Tag: q.Get("tag"), VDCMID: q.Get("vdcmId"), HAGroupID: q.Get("haGroupId"), ServiceID: q.Get("serviceId"), Text: q.Get("q")}
	if len(q["deviceTag"]) > 0 {
		sel, err := devicetag.NewResolver(devicetag.NewPGStore(h.Reporter.Pool)).FromQuery(r.Context(), q)
		if devicetag.WriteProblem(w, r, err) {
			return f, false
		}
		f.DeviceTag = sel
	}
	return f, true
}

func (h *Handlers) report(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	csvOut := wantsCSV(r, name)
	name = strings.TrimSuffix(name, ".csv")
	span, msg := sla.ParseRange(r, h.now(), 30*24*time.Hour)
	if msg != "" {
		httpx.WriteProblem(w, r, http.StatusBadRequest, msg)
		return
	}
	if span.To.After(h.now()) {
		span.To = h.now().UTC().Truncate(time.Second)
		if !span.To.After(span.From) {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "the period has not begun")
			return
		}
	}
	f, ok := h.filterOf(w, r)
	if !ok {
		return
	}
	p := policyOf(r)
	switch name {
	case "availability":
		by := r.URL.Query().Get("groupBy")
		if by == "" {
			by = ByService
		}
		switch by {
		case ByService, ByTag, ByHAGroup, ByVDCM, ByDeviceTag:
		default:
			httpx.WriteProblem(w, r, http.StatusBadRequest, "groupBy must be service, tag, haGroup, vdcm or deviceTag",
				httpx.FieldError{Field: "groupBy", Code: "invalid", Message: "service, tag, haGroup, vdcm or deviceTag"})
			return
		}
		res, err := h.Reporter.Availability(r.Context(), span, by, f, p)
		if err != nil {
			h.fail(w, r, "build the availability report")
			return
		}
		if csvOut {
			writeCSV(w, "availability-"+by+".csv", availabilityCSV(res))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"from": res.From, "to": res.To, "groupBy": by,
			"policy": map[string]bool{"includeMaintenance": p.IncludeMaintenance, "unknownAsDown": p.UnknownAsDown},
			"items":  res.Rows, "total": len(res.Rows), "totals": res.Totals, "collectingSince": res.Origin, "notes": res.Notes})
	case "top-offenders":
		by := r.URL.Query().Get("by")
		if by == "" {
			by = "downtime"
		}
		if by != "downtime" && by != "incidents" {
			httpx.WriteProblem(w, r, http.StatusBadRequest, "by must be downtime or incidents")
			return
		}
		kinds := sla.Multi(r, "kind")
		for _, k := range kinds {
			if k != sla.KindService && k != sla.KindVDCM {
				httpx.WriteProblem(w, r, http.StatusBadRequest, "kind must be service or vdcm")
				return
			}
		}
		limit := sla.IntParam(r, "limit", 10, 200)
		items, notes, err := h.Reporter.TopOffenders(r.Context(), span, by, kinds, limit, f, p)
		if err != nil {
			h.fail(w, r, "build the top-offenders report")
			return
		}
		if csvOut {
			writeCSV(w, "top-offenders.csv", offendersCSV(items))
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"from": span.From, "to": span.To, "by": by, "items": items, "notes": notes})
	case "failovers":
		svcs, events, notes, err := h.Reporter.Failovers(r.Context(), span, f, sla.IntParam(r, "eventLimit", 500, 5000))
		if err != nil {
			h.fail(w, r, "build the failover report")
			return
		}
		if csvOut {
			if r.URL.Query().Get("view") == "events" {
				writeCSV(w, "failover-events.csv", failoverEventsCSV(events))
			} else {
				writeCSV(w, "failovers.csv", failoversCSV(svcs))
			}
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"from": span.From, "to": span.To, "items": svcs, "events": events, "notes": notes})
	default:
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such report")
	}
}

func (h *Handlers) fail(w http.ResponseWriter, r *http.Request, what string) {
	httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not "+what)
}

// DayRow is one UTC day of GET /services/{id}/availability.
type DayRow struct {
	Day                string   `json:"day"`
	Availability       *float64 `json:"availability"`
	HasData            bool     `json:"hasData"`
	OKSeconds          int64    `json:"okSeconds"`
	WarningSeconds     int64    `json:"warningSeconds"`
	AlarmSeconds       int64    `json:"alarmSeconds"`
	UnknownSeconds     int64    `json:"unknownSeconds"`
	MaintenanceSeconds int64    `json:"maintenanceSeconds"`
	UnmonitoredSeconds int64    `json:"unmonitoredSeconds"`
	Outages            int      `json:"outages"`
	LongestOutage      int64    `json:"longestOutageSeconds"`
	MTTRSeconds        *float64 `json:"mttrSeconds"`
	Failovers          int      `json:"failovers"`
	ErroredSeconds     *int64   `json:"erroredSeconds"`
	// Rolled: the row came from kpi_daily rather than from the state history.
	Rolled bool `json:"rolled"`
}

func (h *Handlers) serviceAvailability(w http.ResponseWriter, r *http.Request) {
	if b := r.URL.Query().Get("bucket"); b != "" && b != "day" {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "only bucket=day is supported")
		return
	}
	span, msg := sla.ParseRange(r, h.now(), 30*24*time.Hour)
	if msg != "" {
		httpx.WriteProblem(w, r, http.StatusBadRequest, msg)
		return
	}
	sub, ok, err := h.Reporter.Store.Subject(r.Context(), sla.KindService, r.PathValue("id"))
	if err != nil {
		h.fail(w, r, "read the service")
		return
	}
	if !ok {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
		return
	}
	p := policyOf(r)
	var meta sla.Meta
	first := span.From.UTC()
	last := span.To.Add(-time.Second).UTC()
	days, err := h.Reporter.Calc.Days(r.Context(), sla.KindService, []sla.Subject{sub}, first, last, &meta)
	if err != nil {
		h.fail(w, r, "compute the availability")
		return
	}
	rows := make([]DayRow, 0, len(days[sub.ID]))
	for _, d := range days[sub.ID] {
		row := DayRow{Day: d.Date.Format("2006-01-02"), HasData: d.Monitored() > 0, OKSeconds: d.OK, WarningSeconds: d.Warning,
			AlarmSeconds: d.Alarm, UnknownSeconds: d.Unknown, MaintenanceSeconds: d.Maintenance, UnmonitoredSeconds: d.Unmonitored,
			Outages: d.Outages, LongestOutage: d.Longest, Failovers: d.Failovers, Rolled: d.Rolled}
		if a, ok := d.Availability(p); ok {
			row.Availability = &a
		}
		if m, ok := d.MTTR(); ok {
			row.MTTRSeconds = &m
		}
		rows = append(rows, row)
	}
	res, err := h.Reporter.Availability(r.Context(), span, ByService, Filter{ServiceID: sub.ID}, p)
	if err != nil {
		h.fail(w, r, "compute the availability")
		return
	}
	var summary any
	if len(res.Rows) == 1 {
		summary = res.Rows[0]
	}
	notes := res.Notes
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"serviceId": sub.ID, "from": span.From, "to": span.To, "bucket": "day",
		"days": rows, "summary": summary, "collectingSince": meta.Origin, "notes": notes})
}

// ---- CSV -----------------------------------------------------------------------

// cell neutralises spreadsheet formulas: names come from the devices, and a
// name that starts with = + - or @ would be run by a spreadsheet.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}

func pct(f *float64) string {
	if f == nil {
		return ""
	}
	return strconv.FormatFloat(*f*100, 'f', 4, 64)
}

func num(f *float64) string {
	if f == nil {
		return ""
	}
	return strconv.FormatFloat(*f, 'f', 1, 64)
}

func ts(t *time.Time) string {
	if t == nil {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

func i64(n int64) string { return strconv.FormatInt(n, 10) }
func in(n int) string    { return strconv.Itoa(n) }

func availabilityCSV(res Availability) [][]string {
	out := [][]string{{"key", "name", "services", "availability_pct", "has_data", "collecting_since", "period_s", "monitored_s", "coverage_pct",
		"ok_s", "warning_s", "alarm_s", "unknown_s", "maintenance_s", "unmonitored_s", "outages", "total_outage_s", "longest_outage_s",
		"mttr_s", "failovers", "incidents", "errored_s"}}
	for _, r := range append(append([]Row{}, res.Rows...), res.Totals) {
		out = append(out, []string{cell(r.Key), cell(r.Name), in(r.Count), pct(r.Availability), strconv.FormatBool(r.HasData), ts(r.CollectingSince),
			i64(r.PeriodSeconds), i64(r.MonitoredSeconds), strconv.FormatFloat(r.Coverage*100, 'f', 2, 64),
			i64(r.OKSeconds), i64(r.WarningSeconds), i64(r.AlarmSeconds), i64(r.UnknownSeconds), i64(r.MaintenanceSeconds), i64(r.UnmonitoredSeconds),
			in(r.Outages), i64(r.OutageSeconds), i64(r.LongestOutage), num(r.MTTRSeconds), in(r.Failovers), in(r.IncidentCount), ""})
	}
	return out
}

func offendersCSV(items []Offender) [][]string {
	out := [][]string{{"kind", "id", "name", "incidents", "outages", "downtime_s", "longest_outage_s", "availability_pct"}}
	for _, o := range items {
		out = append(out, []string{o.Kind, o.ID, cell(o.Name), in(o.Incidents), in(o.Outages), i64(o.DowntimeSeconds), i64(o.LongestOutage), pct(o.Availability)})
	}
	return out
}

func failoversCSV(items []FailoverService) [][]string {
	out := [][]string{{"service_id", "name", "failovers", "switch_backs", "last"}}
	for _, s := range items {
		out = append(out, []string{s.ServiceID, cell(s.Name), in(s.Failovers), in(s.SwitchBacks), ts(s.Last)})
	}
	return out
}

func failoverEventsCSV(items []FailoverEvent) [][]string {
	out := [][]string{{"at", "service_id", "name", "kind", "stage", "from", "to", "source"}}
	for _, e := range items {
		out = append(out, []string{e.At.UTC().Format(time.RFC3339), e.ServiceID, cell(e.Name), e.Kind, in(e.Stage), cell(e.From), cell(e.To), e.Source})
	}
	return out
}

func writeCSV(w http.ResponseWriter, filename string, rows [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	cw := csv.NewWriter(w)
	_ = cw.WriteAll(rows)
}
