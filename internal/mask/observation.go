package mask

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Origins of an observation, like alarm.origin.
const (
	OriginVDCM    = "vdcm"
	OriginMonitor = "monitor"
)

// naPort and naSub are the not-applicable values of the alarm identity.
const (
	naPort = 65535
	naSub  = 65535
	// ports at or above this are board-internal pseudo ports (65532, 65533 in
	// the lab captures), not something an operator would name.
	pseudoPort = 60000
)

// Observation is one sighting of an alarm that is about to be stored: what
// the selector and the scope are matched against.
type Observation struct {
	Origin   string
	VDCMID   string
	EntityID string // empty when the alarm is not bound to an entity
	// TypeIDs and Names hold the alarm's own type and name first, then those
	// of the device alarm it stands in for (a status-derived ts_loss is the
	// device's alarm 55, "TS Loss"): a mask for either catches both.
	TypeIDs []int
	Names   []string
	PIDs    []int
	Ports   []int
	Detail  map[string][]string
}

// FromRaw builds the observation of a device alarm. entityID is the entity the
// alarm was bound to, "" if it was not.
func FromRaw(vdcmID, entityID string, a vdcm.RawAlarm) Observation {
	o := Observation{Origin: OriginVDCM, VDCMID: vdcmID, EntityID: entityID,
		TypeIDs: []int{a.TypeID}, Names: []string{a.Text}, Detail: a.Detail}
	if a.Sub2 != naSub {
		o.PIDs = append(o.PIDs, a.Sub2)
	}
	o.addDetail()
	if a.Port != naPort && a.Port < pseudoPort {
		o.Ports = append(o.Ports, a.Port)
	}
	return o
}

// statusAlias names the device alarm a status-derived alarm stands in for
// (alarm.StatusConditions: "the vDCM's own TS Loss (alarm 55) ... are the same
// conditions; when northbound-disabled they never arrive").
var statusAlias = map[string]struct {
	typeID int
	name   string
}{
	"ts_loss": {55, "TS Loss"},
}

// FromCondition builds the observation of an alarm the monitor raises itself.
func FromCondition(vdcmID, entityID, name string, detail map[string]any) Observation {
	o := Observation{Origin: OriginMonitor, VDCMID: vdcmID, EntityID: entityID, Names: []string{name}, Detail: flatDetail(detail)}
	if al, ok := statusAlias[name]; ok {
		o.TypeIDs = append(o.TypeIDs, al.typeID)
		o.Names = append(o.Names, al.name)
	}
	o.addDetail()
	return o
}

// FromRow builds the observation of a stored alarm from its columns.
func FromRow(vdcmID, entityID, origin, identityKey, name string, typeID *int, detail []byte) Observation {
	o := Observation{Origin: origin, VDCMID: vdcmID, EntityID: entityID, Names: []string{name}}
	if typeID != nil {
		o.TypeIDs = []int{*typeID}
	}
	var d map[string]any
	_ = json.Unmarshal(detail, &d)
	if md, ok := d["measureDetail"].(map[string]any); ok { // device alarms keep the parsed measure detail there
		d = md
	}
	o.Detail = flatDetail(d)
	if origin == OriginMonitor {
		if al, ok := statusAlias[name]; ok {
			o.TypeIDs = append(o.TypeIDs, al.typeID)
			o.Names = append(o.Names, al.name)
		}
	} else if p := strings.Split(identityKey, "|"); len(p) == 7 { // App|TypeID|Board|Port|TSRef|Sub1|Sub2
		if sub2, err := strconv.Atoi(p[6]); err == nil && sub2 != naSub {
			o.PIDs = append(o.PIDs, sub2)
		}
		if port, err := strconv.Atoi(p[3]); err == nil && port != naPort && port < pseudoPort {
			o.Ports = append(o.Ports, port)
		}
	}
	o.addDetail()
	return o
}

// flatDetail turns a decoded JSON object into the list form the device detail
// has: {"PID": ["94"]}. Scalars become one-element lists.
func flatDetail(d map[string]any) map[string][]string {
	out := make(map[string][]string, len(d))
	for k, v := range d {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				out[k] = append(out[k], fmt.Sprint(e))
			}
		case []string:
			out[k] = append(out[k], x...)
		case nil, map[string]any:
		default:
			out[k] = []string{fmt.Sprint(x)}
		}
	}
	return out
}

// addDetail derives the PIDs and ports a device puts in the measure detail.
func (o *Observation) addDetail() {
	for k, vs := range o.Detail {
		switch strings.ToLower(k) {
		case "pid":
			for _, v := range vs {
				if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
					o.PIDs = append(o.PIDs, n)
				}
			}
		case "ts":
			for _, v := range vs {
				if i := strings.LastIndexByte(v, ':'); i >= 0 {
					if n, err := strconv.Atoi(strings.TrimSpace(v[i+1:])); err == nil {
						o.Ports = append(o.Ports, n)
					}
				}
			}
		}
	}
}

func hasInt(xs []int, v int) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

// Matches reports whether the selector selects the observation.
func (s Selector) Matches(o Observation) bool {
	if s.AlarmID != nil && !hasInt(o.TypeIDs, *s.AlarmID) {
		return false
	}
	if s.Name != "" {
		found := false
		for _, n := range o.Names {
			if strings.EqualFold(n, s.Name) {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if s.PID != nil && !hasInt(o.PIDs, *s.PID) {
		return false
	}
	if s.Port != nil && !hasInt(o.Ports, *s.Port) {
		return false
	}
	for k, want := range s.Detail {
		found := false
		for dk, vs := range o.Detail {
			if !strings.EqualFold(dk, k) {
				continue
			}
			for _, v := range vs {
				if strings.EqualFold(strings.TrimSpace(v), want) {
					found = true
				}
			}
		}
		if !found {
			return false
		}
	}
	return true
}
