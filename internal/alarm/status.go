package alarm

import (
	"fmt"
	"sort"
)

// Gauge is one raised loss flag of the service metrics:
// vdcm_ts_status_gauge{type="Input_TSLoss"} and its siblings, or
// vdcm_service_status_gauge{type="Input_Svc_Loss"}.
type Gauge struct {
	Type      string // Input_TSLoss, Input_Svc_Loss, Output_TSLoss or Output_Svc_Loss
	TS        string // the TS label
	ServiceID string // the service_id label; empty for the TS-level gauges
}

// statusKind says which alarm a loss gauge produces.
type statusKind struct {
	name        string
	service     bool // a service-level gauge: binds to an input or output service
	out         bool
	description string
}

// statusKinds maps the gauge types to the monitor alarms of docs/TASKS.md
// M2-06. The vDCM's own TS Loss (alarm 55), Service Loss, TS Out Loss and the
// like are the same conditions; when northbound-disabled they never arrive,
// which is why the monitor raises these itself.
var statusKinds = map[string]statusKind{
	"Input_TSLoss":    {"ts_loss", false, false, "TS loss at input"},
	"Input_Svc_Loss":  {"service_loss", true, false, "Service loss at input"},
	"Output_TSLoss":   {"output_ts_loss", false, true, "TS loss at output"},
	"Output_Svc_Loss": {"output_service_loss", true, true, "Service loss at output"},
}

// IsLossGauge reports whether a gauge type feeds a status-derived alarm.
func IsLossGauge(gaugeType string) bool { _, ok := statusKinds[gaugeType]; return ok }

// StatusConditions turns the raised loss gauges into conditions, one per
// alarm: bound to the entity the TS and service ID name (the way device alarms
// are bound to the TS label when they carry no identification), or to the vDCM
// when the entity is unknown. The alarms are critical and of category loss,
// like the device alarms they stand in for (docs/ARCHITECTURE.md §8.2).
func StatusConditions(ix *EntityIndex, gauges []Gauge) []Condition {
	byKey := map[string]Condition{}
	for _, g := range gauges {
		k, ok := statusKinds[g.Type]
		if !ok || (k.service && g.ServiceID == "") {
			continue
		}
		dir := "in"
		if k.out {
			dir = "out"
		}
		key := fmt.Sprintf("%s|%s|%s|%s", k.name, dir, g.TS, g.ServiceID)
		if _, dup := byKey[key]; dup {
			continue
		}
		subject := fmt.Sprintf("%s, TS %s", k.description, g.TS)
		if k.service {
			subject = fmt.Sprintf("%s, TS %s, service %s", k.description, g.TS, g.ServiceID)
		}
		detail := map[string]any{"gauge": g.Type, "ts": g.TS, "direction": dir, "statusDerived": true}
		if k.service {
			detail["serviceId"] = g.ServiceID
		}
		c := Condition{Key: key, Name: k.name, Severity: severityByCategory[CatLoss], Category: CatLoss,
			Subject: subject, Detail: detail, MergeLoss: true}
		if ix != nil {
			if e, ok := ix.BindGauge(g.TS, g.ServiceID, k.out); ok {
				c.EntityID = e.ID
				detail["boundBy"] = "ts"
			}
		}
		if c.EntityID == "" {
			detail["boundBy"] = "vdcm"
		}
		byKey[key] = c
	}
	out := make([]Condition, 0, len(byKey))
	for _, c := range byKey {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}
