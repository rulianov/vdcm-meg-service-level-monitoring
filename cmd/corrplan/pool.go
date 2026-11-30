package main

import (
	"sort"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redgroup"
)

// inputPool holds everything the path inputs of the stored services read, so that the Input of a service the plan creates
// or changes can be assembled from its planned members without a second look at the database. The rules are the ones of
// the path loader (internal/path/load.go): members with the role the service gives them, the in-device edges between
// members, the links whose input side is a member, the entities at the far end of such a link as Outside, the status
// gauges of the members, the redundancy groups whose owner is a member.
type inputPool struct {
	members map[string]path.Member
	edges   map[[3]string]path.DeviceEdge
	links   map[string]path.Link
	devices map[string]path.Device
	groups  map[string]path.Group
	flags   map[string]map[string]float64
	rgroups map[string]redgroup.Group
}

func newInputPool(in map[string]*path.Input) *inputPool {
	p := &inputPool{members: map[string]path.Member{}, edges: map[[3]string]path.DeviceEdge{}, links: map[string]path.Link{},
		devices: map[string]path.Device{}, groups: map[string]path.Group{}, flags: map[string]map[string]float64{}, rgroups: map[string]redgroup.Group{}}
	ids := make([]string, 0, len(in))
	for id := range in {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		x := in[id]
		for _, m := range append(append([]path.Member(nil), x.Members...), x.Outside...) {
			if cur, ok := p.members[m.ID]; !ok || (cur.Role == "" && m.Role != "") {
				p.members[m.ID] = m
			}
		}
		for _, e := range x.Edges {
			p.edges[[3]string{e.From, e.To, string(e.Kind)}] = e
		}
		for _, l := range x.Links {
			p.links[l.ID] = l
		}
		for _, d := range x.Devices {
			p.devices[d.ID] = d
		}
		for _, g := range x.Groups {
			p.groups[g.ID] = g
		}
		for ent, f := range x.Flags {
			p.flags[ent] = f
		}
		for _, g := range x.RGroups {
			p.rgroups[g.ID] = g
		}
	}
	return p
}

// assemble builds the groups-model Input of a planned service.
func (p *inputPool) assemble(w correlation.XService, serviceID string) *path.Input {
	if serviceID == "" {
		serviceID = "new:" + w.Anchor
	}
	in := &path.Input{ServiceID: serviceID, Name: w.Name, Functions: w.Functions, ReceiversOmitted: w.ReceiversOmitted,
		Flags: map[string]map[string]float64{}, Model: appsettings.ModelGroups}
	member := map[string]bool{}
	ids := make([]string, 0, len(w.Members))
	for id := range w.Members {
		if _, ok := p.members[id]; ok {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		m := p.members[id]
		m.Role = w.Members[id]
		in.Members = append(in.Members, m)
		member[id] = true
		if f, ok := p.flags[id]; ok {
			in.Flags[id] = f
		}
	}
	keys := make([][3]string, 0, len(p.edges))
	for k := range p.edges {
		if member[k[0]] && member[k[1]] {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		for n := 0; n < 3; n++ {
			if keys[i][n] != keys[j][n] {
				return keys[i][n] < keys[j][n]
			}
		}
		return false
	})
	for _, k := range keys {
		in.Edges = append(in.Edges, p.edges[k])
	}
	lids := make([]string, 0, len(p.links))
	for id, l := range p.links {
		if member[l.To] {
			lids = append(lids, id)
		}
	}
	sort.Strings(lids)
	outside := map[string]bool{}
	for _, id := range lids {
		l := p.links[id]
		in.Links = append(in.Links, l)
		if !member[l.From] {
			outside[l.From] = true
		}
	}
	oids := make([]string, 0, len(outside))
	for id := range outside {
		if _, ok := p.members[id]; ok {
			oids = append(oids, id)
		}
	}
	sort.Strings(oids)
	for _, id := range oids {
		m := p.members[id]
		m.Role = ""
		in.Outside = append(in.Outside, m)
	}
	dids := make([]string, 0, len(p.devices))
	for id := range p.devices {
		dids = append(dids, id)
	}
	sort.Strings(dids)
	for _, id := range dids {
		in.Devices = append(in.Devices, p.devices[id])
	}
	gids := make([]string, 0, len(p.groups))
	for id := range p.groups {
		gids = append(gids, id)
	}
	sort.Strings(gids)
	for _, id := range gids {
		in.Groups = append(in.Groups, p.groups[id])
	}
	rids := make([]string, 0, len(p.rgroups))
	for id, g := range p.rgroups {
		if member[g.OwnerEntityID] {
			rids = append(rids, id)
		}
	}
	sort.Strings(rids)
	for _, id := range rids {
		in.RGroups = append(in.RGroups, p.rgroups[id])
	}
	return in
}
