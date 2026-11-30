package metrics

import (
	"context"
	"fmt"
	"sort"
	"time"
)

// Entry is a catalogue row as served.
type Entry struct {
	Key   string `json:"key"`
	Group string `json:"group"`
	Title string `json:"title"`
	Unit  string `json:"unit"`
	// Kind is gauge, rate (a counter served as a rate), events (a counter
	// served as the number of events per step, Unit names what is counted) or ratio.
	Kind string `json:"kind"`
	// Scope is entity (a block of a service) or vdcm (host and application).
	Scope string `json:"scope"`
	// EntityKinds lists the block kinds an entity metric applies to.
	EntityKinds []string `json:"entityKinds,omitempty"`
	// Labels names the series labels the metric returns (besides the join labels), which the UI uses to name
	// a connection: direction, srt_config, client_id, client_ip, client_name, pid ...
	Labels []string `json:"labels,omitempty"`
	// Available says the store holds data for it from the last hour; absent
	// when that could not be checked.
	Available *bool `json:"available,omitempty"`
	// Custom marks a metric an administrator defined.
	Custom bool `json:"custom,omitempty"`
}

// CatalogueGroup is a group of entries.
type CatalogueGroup struct {
	Key     string  `json:"key"`
	Title   string  `json:"title"`
	Metrics []Entry `json:"metrics"`
}

func entry(m *Metric) Entry {
	return Entry{Key: m.Key, Group: m.Group, Title: m.Title, Unit: m.Unit, Kind: apiKind(m, false), Scope: m.Scope(), EntityKinds: m.Kinds, Labels: m.Labels, Custom: m.Custom}
}

// Catalogue lists every group and metric (GET /metrics/catalogue).
func (s *Service) Catalogue() []CatalogueGroup {
	var out []CatalogueGroup
	for _, g := range s.cat().Groups {
		cg := CatalogueGroup{Key: g.Key, Title: g.Title, Metrics: []Entry{}}
		for _, m := range g.Metrics {
			cg.Metrics = append(cg.Metrics, entry(m))
		}
		out = append(out, cg)
	}
	return out
}

// PanelCatalogue lists every section and panel (GET /metrics/catalogue).
func (s *Service) PanelCatalogue() ([]Section, []Panel) {
	return s.panelSet().pick(func(*Panel) bool { return true })
}

// Hop is one block of a service with the metrics that can be asked of it.
type Hop struct {
	Entity  Entity  `json:"entity"`
	Metrics []Entry `json:"metrics"`
	// PanelIDs are the panels (ServiceCatalogue.Panels) the block offers, in section order and Grafana order
	// within a section. A panel is worth drawing when one of its parts is available for the block (Metrics).
	PanelIDs []string `json:"panelIds"`
	// Transport is what the block is on the wire (srt, udp, abr2ts, ...; relevance.go), absent when unknown.
	Transport string `json:"transport,omitempty"`
	// RelevantPanelIDs are the PanelIDs of the sections that make sense for the block's transport (a section that
	// `requires` other transports is left out): what the UI shows by default and orders first. The other panels
	// stay in PanelIDs so a reader can still ask for them.
	RelevantPanelIDs []string `json:"relevantPanelIds"`
}

// ServiceCatalogue is the answer of GET /services/{id}/metrics.
type ServiceCatalogue struct {
	ServiceID string `json:"serviceId"`
	Name      string `json:"name"`
	Hops      []Hop  `json:"hops"`
	// Sections and Panels define, once, the sections and panels the hops refer to (panels.yaml), in order.
	Sections []Section `json:"sections"`
	Panels   []Panel   `json:"panels"`
	Partial  bool      `json:"partial"`
	Warnings []string  `json:"warnings,omitempty"`
}

// VDCMCatalogue is the answer of GET /vdcms/{id}/metrics.
type VDCMCatalogue struct {
	VDCM   VDCM             `json:"vdcm"`
	Groups []CatalogueGroup `json:"groups"`
	// Sections and Panels are those of a vDCM (host and application), in order.
	Sections []Section `json:"sections"`
	Panels   []Panel   `json:"panels"`
	Partial  bool      `json:"partial"`
	Warnings []string  `json:"warnings,omitempty"`
}

// presenceWindow is how far back a family must have data to be "available".
const presenceWindow = time.Hour

// present is the set of "family\x00joinkey" with data in presenceWindow.
type present map[string]bool

func (p present) has(m *Metric, key string) bool {
	return p[m.Family+"\x00"+key] || m.Fallback != "" && p[m.Fallback+"\x00"+key]
}

// presence asks the store which families have data for the entities of one
// vDCM. One instant query per join kind.
func (s *Service) presence(ctx context.Context, vdcmID string, source string, j Join, es []Entity) (present, error) {
	by := ""
	switch j {
	case JoinTS:
		by = "__name__," + labelTS
	case JoinTSService:
		by = "__name__," + labelTS + "," + labelService
	case JoinUsertag:
		by = "__name__," + labelUsertag
	case JoinGroup:
		by = "__name__," + labelGroup
	default:
		by = "__name__"
	}
	ms := []matcher{eq(labelVDCM, vdcmID)}
	if source != "" {
		ms = append(ms, eq(labelSource, source))
	}
	ms = append(ms, joinMatchers(j, es)...)
	q := fmt.Sprintf("count by (%s) (last_over_time(%s[%s]))", by, selectorNoName(ms), dur(presenceWindow))
	ctx, cancel := context.WithTimeout(ctx, s.Limits.withDefaults().Timeout)
	defer cancel()
	rs, err := s.Store.Query(ctx, q, s.clock().Now())
	if err != nil {
		return nil, err
	}
	p := present{}
	for _, r := range rs {
		p[r.Labels["__name__"]+"\x00"+seriesKey(j, r.Labels)] = true
	}
	return p, nil
}

// selectorNoName renders {matchers} for a selector without a metric name.
func selectorNoName(ms []matcher) string { return selector("", ms) }

func boolp(b bool) *bool { return &b }

// ServiceCatalogue lists, for every block of a service, the metrics that can
// be asked of it and whether the store has data for them.
func (s *Service) ServiceCatalogue(ctx context.Context, serviceID string) (*ServiceCatalogue, error) {
	if !IsID(serviceID) {
		return nil, ErrNotFound
	}
	es, name, err := s.Inv.ServiceEntities(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	out := &ServiceCatalogue{ServiceID: serviceID, Name: name, Hops: []Hop{}, Sections: []Section{}, Panels: []Panel{}}

	// Presence per (vDCM, join kind), over the entities that join that way.
	type gk struct {
		vdcm string
		j    Join
	}
	have := map[gk]present{}
	known := true
	if s.Store == nil {
		known = false
		out.Partial = true
		out.Warnings = append(out.Warnings, "the metrics store is not configured")
	} else {
		groups := map[gk][]Entity{}
		var keys []gk
		for _, e := range es {
			for _, j := range []Join{JoinTS, JoinTSService, JoinUsertag, JoinGroup} {
				if joinKey(j, e) != "" && s.anyMetric(j, e.Kind) {
					k := gk{e.VDCMID, j}
					if _, ok := groups[k]; !ok {
						keys = append(keys, k)
					}
					groups[k] = append(groups[k], e)
				}
			}
		}
		sort.Slice(keys, func(a, b int) bool {
			if keys[a].vdcm != keys[b].vdcm {
				return keys[a].vdcm < keys[b].vdcm
			}
			return keys[a].j < keys[b].j
		})
		for _, k := range keys {
			p, err := s.presence(ctx, k.vdcm, "svc", k.j, groups[k])
			if err != nil {
				s.log().Warn("metrics presence check failed", "vdcm", k.vdcm, "error", err.Error())
				known = false
				out.Partial = true
				out.Warnings = append(out.Warnings, "the metrics store did not answer: availability is unknown")
				break
			}
			have[k] = p
		}
	}

	ps := s.panelSet()
	usedPanel := map[string]bool{}
	for _, e := range es {
		h := Hop{Entity: e, Metrics: []Entry{}, PanelIDs: []string{}, RelevantPanelIDs: []string{}, Transport: TransportOf(e)}
		for _, m := range s.cat().Metrics() {
			if !m.AppliesTo(e.Kind) {
				continue
			}
			en := entry(m)
			if k := joinKey(m.Join, e); k == "" {
				en.Available = boolp(false) // the inventory cannot say which series belong to it
			} else if known {
				en.Available = boolp(have[gk{e.VDCMID, m.Join}].has(m, k))
			}
			h.Metrics = append(h.Metrics, en)
		}
		if len(h.Metrics) > 0 {
			for _, p := range ps.ForKind(e.Kind) {
				h.PanelIDs = append(h.PanelIDs, p.ID)
				usedPanel[p.ID] = true
			}
			for _, p := range ps.RelevantForKind(e.Kind, h.Transport) {
				h.RelevantPanelIDs = append(h.RelevantPanelIDs, p.ID)
			}
			out.Hops = append(out.Hops, h)
		}
	}
	out.Sections, out.Panels = ps.pick(func(p *Panel) bool { return usedPanel[p.ID] })
	return out, nil
}

func (s *Service) anyMetric(j Join, kind string) bool {
	for _, m := range s.cat().Metrics() {
		if m.Join == j && m.AppliesTo(kind) {
			return true
		}
	}
	return false
}

// VDCMCatalogue lists the host and application metrics with their availability.
func (s *Service) VDCMCatalogue(ctx context.Context, vdcmID string) (*VDCMCatalogue, error) {
	if !IsID(vdcmID) {
		return nil, ErrNotFound
	}
	v, err := s.Inv.VDCM(ctx, vdcmID)
	if err != nil {
		return nil, err
	}
	out := &VDCMCatalogue{VDCM: v, Groups: []CatalogueGroup{}}
	vps := s.panelSet()
	out.Sections, out.Panels = vps.pick(func(p *Panel) bool { return vps.sec[p.Section].Scope == "vdcm" })
	var p present
	known := false
	if s.Store == nil {
		out.Partial = true
		out.Warnings = append(out.Warnings, "the metrics store is not configured")
	} else if p, err = s.presence(ctx, vdcmID, "", JoinVDCM, nil); err != nil {
		s.log().Warn("metrics presence check failed", "vdcm", vdcmID, "error", err.Error())
		out.Partial = true
		out.Warnings = append(out.Warnings, "the metrics store did not answer: availability is unknown")
	} else {
		known = true
	}
	for _, g := range s.cat().Groups {
		cg := CatalogueGroup{Key: g.Key, Title: g.Title, Metrics: []Entry{}}
		for _, m := range g.Metrics {
			if m.Scope() != "vdcm" {
				continue
			}
			en := entry(m)
			if known {
				en.Available = boolp(p.has(m, ""))
			}
			cg.Metrics = append(cg.Metrics, en)
		}
		if len(cg.Metrics) > 0 {
			out.Groups = append(out.Groups, cg)
		}
	}
	return out, nil
}
