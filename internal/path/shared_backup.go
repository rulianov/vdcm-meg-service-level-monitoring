package path

import (
	"context"
	"errors"
	"sort"

	"vdcm-monitor/internal/service"
)

// SharedBackup is a backup service whose chain is drawn into the picture (docs/PROPOSAL_BACKUP_SERVICE.md section 4): the
// service the backup input of a drawn service belongs to. Name and Health are the service's own; Active says that the
// device takes the backup input (the chain is on air, not on standby); ViaEntityID is the backup input the chain hangs on.
type SharedBackup struct {
	ServiceID   string `json:"serviceId"`
	Name        string `json:"name"`
	Health      string `json:"health"`
	Active      bool   `json:"active"`
	ViaEntityID string `json:"viaEntityId"`
}

// backupPlan is one backup service to draw: every backup input of the drawn services it feeds.
type backupPlan struct {
	ID     string
	Vias   []string
	Active bool
}

// planBackups turns the relations of the drawn services into the chains to draw: one per backup service, ordered by the
// backup index (then by the order of the services in the picture, so the anchor's come first), at most limit of them;
// omitted counts the others. A service that is itself in the picture is not drawn twice.
func planBackups(rels []service.BackupRelation, drawn []string, limit int) (plans []backupPlan, omitted int) {
	pos := map[string]int{}
	for i, id := range drawn {
		pos[id] = i
	}
	var list []service.BackupRelation
	for _, r := range rels {
		if _, main := pos[r.MainID]; !main {
			continue
		}
		if _, in := pos[r.BackupID]; in {
			continue
		}
		list = append(list, r)
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if a.Index != b.Index {
			return a.Index < b.Index
		}
		if pos[a.MainID] != pos[b.MainID] {
			return pos[a.MainID] < pos[b.MainID]
		}
		if a.BackupID != b.BackupID {
			return a.BackupID < b.BackupID
		}
		return a.BackupEntity < b.BackupEntity
	})
	at := map[string]int{}
	for _, r := range list {
		i, ok := at[r.BackupID]
		if !ok {
			i = len(plans)
			at[r.BackupID] = i
			plans = append(plans, backupPlan{ID: r.BackupID})
		}
		p := &plans[i]
		p.Vias = addUnique(p.Vias, r.BackupEntity)
		p.Active = p.Active || r.Active
	}
	if len(plans) > limit {
		omitted = len(plans) - limit
		plans = plans[:limit]
	}
	return plans, omitted
}

// backups reads what the picture of the services needs to draw their backup services: the plan, each backup service's
// current stored path, and its row (name, health). A backup service that is retired meanwhile, or has no path, is
// not drawn; the second only is reported.
func (s *Store) backups(ctx context.Context, drawn []string) (chains []backupChain, info map[string]SharedBackup, skipped []SharedSkipped, omitted int, err error) {
	rels, err := service.LoadBackupRelations(ctx, s.Pool, drawn...)
	if err != nil || len(rels) == 0 {
		return nil, nil, nil, 0, err
	}
	plans, omitted := planBackups(rels, drawn, MaxBackupChains)
	if len(plans) == 0 {
		return nil, nil, nil, omitted, nil
	}
	ids := make([]string, 0, len(plans))
	for _, p := range plans {
		ids = append(ids, p.ID)
	}
	rows, err := s.Pool.Query(ctx, `SELECT id::text, name, health FROM service WHERE id = ANY($1::uuid[]) AND retired_at IS NULL`, ids)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	defer rows.Close()
	rowOf := map[string]SharedBackup{}
	for rows.Next() {
		var b SharedBackup
		if err = rows.Scan(&b.ServiceID, &b.Name, &b.Health); err != nil {
			return nil, nil, nil, 0, err
		}
		rowOf[b.ServiceID] = b
	}
	if err = rows.Err(); err != nil {
		return nil, nil, nil, 0, err
	}
	info = map[string]SharedBackup{}
	for _, p := range plans {
		b, live := rowOf[p.ID]
		if !live {
			continue // retired between the two reads
		}
		st, cerr := s.Current(ctx, p.ID)
		if cerr != nil {
			if errors.Is(cerr, ErrNoService) {
				continue
			}
			return nil, nil, nil, 0, cerr
		}
		if len(st.Stages) == 0 {
			skipped = append(skipped, SharedSkipped{ID: p.ID, Name: b.Name, Reason: "it has no path yet"})
			continue
		}
		b.Active, b.ViaEntityID = p.Active, p.Vias[0]
		info[p.ID] = b
		chains = append(chains, backupChain{ID: p.ID, Graph: st.Graph, Via: p.Vias, Active: p.Active})
	}
	return chains, info, skipped, omitted, nil
}
