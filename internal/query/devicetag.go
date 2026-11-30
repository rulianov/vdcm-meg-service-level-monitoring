package query

import (
	"context"
	"net/http"
	"net/url"

	"vdcm-monitor/internal/devicetag"
)

// The device tag filter (docs/API_SPEC.md, "Device tags"). `deviceTag=<tag>` is repeatable (values are ORed), case
// insensitive, and `deviceTag=none` selects the devices without a tag. The tags are resolved once to the devices
// they carry (devicetag.Resolver); every query then narrows by that device list:
//
//	alarms        a.vdcm_id = ANY(devices)
//	services      EXISTS (service_member -> entity e WHERE e.vdcm_id = ANY(devices)): a service matches when ANY of
//	              its devices carries a selected tag, and it is then shown and counted with its full health
//	incidents     the root alarm's device is among them, OR an affected service has a device there
//	counts        the same predicates over the same tables
//
// A tag no device carries is not an error: it selects nothing. A tag is a view filter, not an access boundary.

// resolver builds the shared resolver over the pool.
func (h *Handlers) resolver() *devicetag.Resolver {
	return devicetag.NewResolver(devicetag.NewPGStore(h.Pool))
}

// selection resolves the `deviceTag` values of q. It answers the request itself (400 for too many values) and
// returns false when the request cannot go on. A request without `deviceTag` costs nothing.
func (h *Handlers) selection(w http.ResponseWriter, r *http.Request, q url.Values) (*devicetag.Selection, bool) {
	if len(q["deviceTag"]) == 0 {
		return &devicetag.Selection{}, true
	}
	sel, err := h.resolver().Select(r.Context(), q["deviceTag"])
	if devicetag.WriteProblem(w, r, err) {
		return nil, false
	}
	return sel, true
}

// serviceOnDevicesSQL is the condition "service <alias> has a device among the devices in parameter $n".
func serviceOnDevicesSQL(alias, param string) string {
	return `EXISTS (SELECT 1 FROM service_member lm JOIN entity le ON le.id = lm.entity_id WHERE lm.service_id = ` + alias + `.id AND le.vdcm_id = ANY(` + param + `::uuid[]))`
}

// incidentOnDevicesSQL is the condition "incident i is on the devices of parameter $n": its root alarm is on one of
// them, or a service it affects has one. It looks at the incident only, so the page can be cut before the joins.
func incidentOnDevicesSQL(param string) string {
	return `(EXISTS (SELECT 1 FROM alarm lra WHERE lra.id = i.root_alarm_id AND lra.vdcm_id = ANY(` + param + `::uuid[]))
 OR EXISTS (SELECT 1 FROM incident_service lis JOIN service_member lm ON lm.service_id = lis.service_id JOIN entity le ON le.id = lm.entity_id
            WHERE lis.incident_id = i.id AND le.vdcm_id = ANY(` + param + `::uuid[])))`
}

// deviceTagsOf is the sorted, de-duplicated union of the tags of a list of devices.
func deviceTagsOf(devs []vdcmTag) []string {
	lists := make([][]string, 0, len(devs))
	for _, d := range devs {
		lists = append(lists, d.Tags)
	}
	return devicetag.Union(lists...)
}

// lowerTags lower-cases and trims the values of a repeatable text parameter, dropping the empty ones.
func lowerTags(vs []string) []string {
	out := make([]string, 0, len(vs))
	for _, v := range vs {
		if k := devicetag.Key(v); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// incidentsDeviceTags returns, for each incident, the tags of its devices: the root alarm's device and the devices of
// every service it affects, which is what the incident list filter looks at. One query for all the incidents of a
// page (no query per incident). A failure leaves the map empty: the incident is still worth showing.
func (h *Handlers) incidentsDeviceTags(ctx context.Context, ids []string) map[string][]string {
	out := map[string][]string{}
	if len(ids) == 0 {
		return out
	}
	rows, err := h.Pool.Query(ctx, `SELECT x.incident_id, v.tags FROM (
		  SELECT i.id::text AS incident_id, ra.vdcm_id FROM incident i JOIN alarm ra ON ra.id = i.root_alarm_id WHERE i.id = ANY($1::uuid[])
		  UNION
		  SELECT s.incident_id::text, e.vdcm_id FROM incident_service s JOIN service_member m ON m.service_id = s.service_id
		    JOIN entity e ON e.id = m.entity_id WHERE s.incident_id = ANY($1::uuid[])) x
		JOIN vdcm v ON v.id = x.vdcm_id`, ids)
	if err != nil {
		return out
	}
	defer rows.Close()
	lists := map[string][][]string{}
	for rows.Next() {
		var id string
		var tags []string
		if rows.Scan(&id, &tags) == nil {
			lists[id] = append(lists[id], tags)
		}
	}
	for id, l := range lists {
		out[id] = devicetag.Union(l...)
	}
	return out
}
