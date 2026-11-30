package path

import (
	"context"
	"errors"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/servicegroup"
)

// SharedService is one member service of a merged service's picture, with its own health (service.health, not
// derived from the picture).
type SharedService struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Functions []string `json:"functions"`
	Health    string   `json:"health"`
}

// Shared is the path of a merged service (internal/servicegroup): the union of the paths of the live services that
// read the same input service, drawn as one picture (docs/API_SPEC.md §3.3 "Merged service path"). It is computed on
// request from each member's stored path and never stored.
type Shared struct {
	// ServiceID is the canonical id of the merged service (its group id), whichever member id was asked for.
	ServiceID  string    `json:"serviceId"`
	Version    int       `json:"version"`
	ComputedAt time.Time `json:"computedAt"`
	Graph
	// Label is the shared input service, as the vDCM names it; empty for a service that shares its input with nobody.
	Label string `json:"label"`
	// Services are the member services in the picture: the anchor first, the others by name.
	Services []SharedService `json:"services"`
	// Branches counts the lanes of the picture (a hop without lanes counts one).
	Branches int `json:"branches"`
	// Omitted counts member services that are not in the picture because of the cap (the worst ones stay).
	Omitted int `json:"omitted"`
	// Skipped lists member services that could not be placed in the picture, with the reason.
	Skipped []SharedSkipped `json:"skipped"`
	// Backups are the services whose chain is drawn into the picture because they are the backup service of a drawn
	// service (internal/service BackupRelation): the picture holds their path up to the backup input. Absent when none.
	Backups []SharedBackup `json:"backups,omitempty"`
	// BackupsOmitted counts backup services that are not drawn because of the cap (MaxBackupChains). Absent when none.
	BackupsOmitted int `json:"backupsOmitted,omitempty"`
}

// SharedSkipped is a Skipped with the service's name.
type SharedSkipped struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Reason string `json:"reason"`
}

func healthRankOf(h string) int { return healthRank(h) }

// members lists the live services of the merged service the id belongs to, worst health first, then by name; label is
// the input service they share. A service that stands alone is its own merged service.
func (s *Store) members(ctx context.Context, id string) (gid string, list []SharedService, label string, err error) {
	mm, err := servicegroup.Load(ctx, s.Pool)
	if err != nil {
		return "", nil, "", err
	}
	gid = mm.GroupOf(id)
	ids := mm.Members(id)
	rows, err := s.Pool.Query(ctx, `SELECT id::text, name, functions, health FROM service WHERE id = ANY($1::uuid[]) AND retired_at IS NULL`, ids)
	if err != nil {
		return "", nil, "", err
	}
	defer rows.Close()
	for rows.Next() {
		var x SharedService
		if err = rows.Scan(&x.ID, &x.Name, &x.Functions, &x.Health); err != nil {
			return "", nil, "", err
		}
		if x.Functions == nil {
			x.Functions = []string{}
		}
		list = append(list, x)
	}
	if err = rows.Err(); err != nil {
		return "", nil, "", err
	}
	if len(list) == 0 {
		return "", nil, "", pgx.ErrNoRows
	}
	sort.SliceStable(list, func(i, j int) bool {
		if a, b := healthRankOf(list[i].Health), healthRankOf(list[j].Health); a != b {
			return a < b
		}
		if a, b := strings.ToLower(list[i].Name), strings.ToLower(list[j].Name); a != b {
			return a < b
		}
		return list[i].ID < list[j].ID
	})
	if len(list) > 1 {
		if label, err = s.sharedInputs(ctx, ids); err != nil {
			return "", nil, "", err
		}
	}
	return gid, list, label, nil
}

// maxLabelNames is the most input names the label of a merged service names; more are counted.
const maxLabelNames = 3

// sharedInputs names the input services that link the services: every distinct name, in the order of the devices (by name)
// that hold them, "+N more" past maxLabelNames. Two devices of a pair each have their own input service, and each may name it
// differently: naming one of them, chosen by its id, said "fed by" a name that one installation picked and the other did not.
func (s *Store) sharedInputs(ctx context.Context, ids []string) (string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT coalesce(nullif(e.name,''), e.sw_ref), v.name, e.sw_ref
			FROM service_member m JOIN entity e ON e.id = m.entity_id AND e.kind = 'input_service' AND e.removed_at IS NULL
			JOIN vdcm v ON v.id = e.vdcm_id
			WHERE m.service_id = ANY($1::uuid[]) AND `+servicegroup.LinkingMemberSQL+`
			GROUP BY e.id, e.name, e.sw_ref, v.name HAVING count(DISTINCT m.service_id) > 1`, ids)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var in []sharedInput
	for rows.Next() {
		var x sharedInput
		if err := rows.Scan(&x.name, &x.device, &x.ref); err != nil {
			return "", err
		}
		in = append(in, x)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	return inputLabel(in), nil
}

// sharedInput is an input service that links services: its name, the name of its device and its sw_ref.
type sharedInput struct{ name, device, ref string }

// inputLabel is the label of the shared inputs (sharedInputs), whatever order they come in.
func inputLabel(in []sharedInput) string {
	in = append([]sharedInput(nil), in...)
	sort.Slice(in, func(i, j int) bool {
		a, b := in[i], in[j]
		if x, y := strings.ToLower(a.device), strings.ToLower(b.device); x != y {
			return x < y
		}
		if a.device != b.device {
			return a.device < b.device
		}
		if a.ref != b.ref {
			return a.ref < b.ref
		}
		return a.name < b.name
	})
	var names []string
	seen := map[string]bool{}
	for _, x := range in {
		if k := strings.ToLower(strings.TrimSpace(x.name)); !seen[k] {
			seen[k] = true
			names = append(names, x.name)
		}
	}
	if len(names) > maxLabelNames {
		return strings.Join(names[:maxLabelNames], " / ") + " +" + itoa(len(names)-maxLabelNames) + " more"
	}
	return strings.Join(names, " / ")
}

// capMembers keeps at most room members of the list (worst health first, as members returns it), so an alarming
// branch is never the one left out; omitted counts the others.
func capMembers(list []SharedService, room int) (kept []SharedService, omitted int) {
	if len(list) <= room {
		return list, 0
	}
	return list[:room], len(list) - room
}

// Shared builds the picture of the merged service that the id belongs to. ErrNoService is returned when the service
// does not exist or is retired. A service that shares its input with nobody gets a picture of its own path. The chain of
// every backup service of a drawn service (at most MaxBackupChains) is drawn into the picture too (backup_chain.go).
func (s *Store) Shared(ctx context.Context, id string) (Shared, error) {
	gid, list, label, err := s.members(ctx, id)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Shared{}, ErrNoService
		}
		return Shared{}, err
	}
	out := Shared{ServiceID: gid, Label: label, Services: []SharedService{}, Skipped: []SharedSkipped{}}
	pick, omitted := capMembers(list, MaxSharedServices)
	out.Omitted = omitted

	var have []placed
	for _, m := range pick {
		st, err := s.Current(ctx, m.ID)
		if err != nil {
			if errors.Is(err, ErrNoService) {
				continue // retired between the two reads
			}
			return Shared{}, err
		}
		if len(st.Stages) == 0 {
			out.Skipped = append(out.Skipped, SharedSkipped{ID: m.ID, Name: m.Name, Reason: "it has no path yet"})
			continue
		}
		have = append(have, placed{m, st})
	}
	if len(have) == 0 {
		out.Graph = Graph{Stages: []Stage{}, Edges: []Edge{}, Unresolved: []Unresolved{}}
		return out, nil
	}
	ordered := orderShared(have)
	out.Version, out.ComputedAt = ordered[0].st.Version, ordered[0].st.ComputedAt

	parts := make([]sharedPart, 0, len(ordered))
	drawn := make([]string, 0, len(ordered))
	for _, p := range ordered {
		parts = append(parts, sharedPart{ID: p.ID, Graph: p.st.Graph})
		drawn = append(drawn, p.ID)
	}
	chains, backups, noPath, backupsOmitted, err := s.backups(ctx, drawn)
	if err != nil {
		return Shared{}, err
	}
	out.BackupsOmitted = backupsOmitted
	out.Skipped = append(out.Skipped, noPath...)
	g, skipped, via := UnionWithBackups(parts, chains)
	out.Graph = g
	why := map[string]string{}
	for _, k := range skipped {
		why[k.ID] = k.Reason
	}
	for _, p := range ordered {
		if r, bad := why[p.ID]; bad {
			out.Skipped = append(out.Skipped, SharedSkipped{ID: p.ID, Name: p.Name, Reason: r})
			continue
		}
		out.Services = append(out.Services, p.SharedService)
	}
	for _, c := range chains {
		b := backups[c.ID]
		if r, bad := why[c.ID]; bad {
			out.Skipped = append(out.Skipped, SharedSkipped{ID: c.ID, Name: b.Name, Reason: r})
			continue
		}
		b.ViaEntityID = via[c.ID]
		out.Backups = append(out.Backups, b)
	}
	out.Branches = Branches(g)
	return out, nil
}

// placed is a member of a merged service with its current stored path.
type placed struct {
	SharedService
	st Stored
}

// orderShared puts the members in the order they join the picture (Union): the anchor first, then the others.
func orderShared(have []placed) []placed {
	// The anchor keeps its place and its stage numbers in the picture. It must not move when a health changes, so it
	// is the member with the most stages (the longest path); the others join by name. Equals are told apart by what the
	// devices say (the name, then the content of the path), never first by id: a service id is made by the installation, so
	// two installations that watch the same devices would draw two pictures (an internal note that is not part of this repository).
	keys := make(map[string]string, len(have))
	for _, p := range have {
		keys[p.ID] = graphKey(p.st.Graph)
	}
	before := func(x, y placed) bool {
		if a, b := strings.ToLower(x.Name), strings.ToLower(y.Name); a != b {
			return a < b
		}
		if a, b := keys[x.ID], keys[y.ID]; a != b {
			return a < b
		}
		return x.ID < y.ID
	}
	anchor := 0
	for i, p := range have {
		if n, m := len(p.st.Stages), len(have[anchor].st.Stages); n > m || (n == m && before(p, have[anchor])) {
			anchor = i
		}
	}
	rest := make([]placed, 0, len(have)-1)
	for i, p := range have {
		if i != anchor {
			rest = append(rest, p)
		}
	}
	sort.SliceStable(rest, func(i, j int) bool { return before(rest[i], rest[j]) })
	return append([]placed{have[anchor]}, rest...)
}
