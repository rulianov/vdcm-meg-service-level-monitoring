package incident

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/service"
)

// A service that is the backup of another one (docs/PROPOSAL_BACKUP_SERVICE.md section 5). While the backup is the
// one on air, the main service is on air with the backup service's chain, so an alarm in that chain hits the main
// too. It is done with derived positions: the alarm engine gives the alarmed entity one more Position, in the main,
// and Compute (a pure function of the positions) does the rest. Nothing is stored for it besides what Compute's
// result already makes: alarm_impact and incident_service rows, with the existing impact 'service'.

// backupHold is how long a backup relation keeps counting as active after the edge went back to standby, so that a
// failover that flaps does not add and remove the main service from alarm_impact and incident_service at every flip,
// escalating the incident each time. The hold is in memory (a restart loses it) and a tunable.
const backupHold = 30 * time.Second

// relKey identifies one relation: the main, the backup service, the backup input and the redundancy group behind it
// ("" for a legacy ts_backup row with no group): the same backup input can back a main up in two groups.
type relKey struct{ main, backup, entity, group string }

func keyOf(r service.BackupRelation) relKey {
	return relKey{r.MainID, r.BackupID, r.BackupEntity, r.GroupID}
}

// heldRelations updates seen (when each relation was last really active) and returns the relations that count as
// active now: the edge is active and carries (carries holds the relations for which the main's path agrees), or it
// was in the last hold. Relations that no longer exist (the edge removed, a service retired) are dropped from seen
// at once, so that nothing outlives them.
func heldRelations(seen map[relKey]time.Time, rels []service.BackupRelation, carries map[relKey]bool, now time.Time, hold time.Duration) []service.BackupRelation {
	live := map[relKey]bool{}
	var out []service.BackupRelation
	for _, r := range rels {
		k := keyOf(r)
		live[k] = true
		if r.Active && carries[k] {
			seen[k] = now
		}
		if t, ok := seen[k]; ok && now.Sub(t) <= hold {
			out = append(out, r)
		}
	}
	for k := range seen {
		if !live[k] {
			delete(seen, k)
		}
	}
	return out
}

// activeRelations reads the backup relations and returns those that count as active, with the hold-down applied.
// The edge flag alone is not enough: the main's stored path must also place the backup input on the active part (the
// device carries it), as the doc says, because the flag can be ahead of the device.
//
// In model groups every relation kind counts (ts_backup, svc_alternate, svc_backup, out_alternate; the leg roles backup,
// alternate and merged), each with the hold-down. In any other model only the ts_backup rows do, as before the rebuild.
func (e *Engine) activeRelations(ctx context.Context, tx pgx.Tx, now time.Time) ([]service.BackupRelation, error) {
	rels, err := service.LoadBackupRelations(ctx, tx)
	if err != nil {
		return nil, err
	}
	if !e.groupsMode(ctx) {
		rels = tsBackupOnly(rels)
	}
	if len(rels) == 0 {
		e.backupSeen = nil
		return nil, nil
	}
	if e.backupSeen == nil {
		e.backupSeen = map[relKey]time.Time{}
	}
	var mains []string
	seenMain := map[string]bool{}
	for _, r := range rels {
		if r.Active && !seenMain[r.MainID] {
			seenMain[r.MainID] = true
			mains = append(mains, r.MainID)
		}
	}
	graphs, err := loadGraphs(ctx, tx, mains)
	if err != nil {
		return nil, err
	}
	carries := map[relKey]bool{}
	for _, r := range rels {
		if g := graphs[r.MainID]; r.Active && g != nil {
			carries[keyOf(r)] = ActiveInGraph(g, r.BackupEntity, r.VDCMID)
		}
	}
	return heldRelations(e.backupSeen, rels, carries, now, backupHold), nil
}

// tsBackupOnly keeps the relations of kind ts_backup (and the legacy rows with no kind): the only ones the legacy model
// derives impact from.
func tsBackupOnly(rels []service.BackupRelation) []service.BackupRelation {
	var out []service.BackupRelation
	for _, r := range rels {
		if r.Kind == "" || r.Kind == service.RelKindTSBackup {
			out = append(out, r)
		}
	}
	return out
}

// loadGraphs reads the latest stored path of each service.
func loadGraphs(ctx context.Context, tx pgx.Tx, ids []string) (map[string]*path.Graph, error) {
	graphs := map[string]*path.Graph{}
	if len(ids) == 0 {
		return graphs, nil
	}
	rows, err := tx.Query(ctx, `SELECT DISTINCT ON (service_id) service_id::text, graph FROM service_path
		WHERE service_id = ANY($1::uuid[]) ORDER BY service_id, version DESC`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var g path.Graph
		if json.Unmarshal(raw, &g) == nil {
			graphs[id] = &g
		}
	}
	return graphs, rows.Err()
}

// derivedPositions returns, by alarmed entity, the positions that the active backup relations add: the entity is a
// non-receiver member of the backup service, on the active part of its path, lies in the ancestors of the backup
// input (the chain that feeds it) and is not a member of the main already. The position is the main's, active, so
// Compute gives it the impact 'service'. A backup that is on standby is not in rels, so it adds nothing and the real
// membership of the backup input in the main stays as it is (a lost backup input still gives 'redundancy').
func derivedPositions(rels []service.BackupRelation, ents []string, memberOf map[string][]string, receiverOf map[[2]string]bool,
	graphs map[string]*path.Graph, vdcmOfAlarm map[string]string) map[string][]Position {
	out := map[string][]Position{}
	chains := map[[2]string]map[string]bool{}
	for _, r := range rels {
		g := graphs[r.BackupID]
		if g == nil {
			continue
		}
		ck := [2]string{r.BackupID, r.BackupEntity}
		chain, ok := chains[ck]
		if !ok {
			chain = path.AncestorsOf(*g, r.BackupEntity)
			chains[ck] = chain
		}
		for _, en := range ents {
			if !chain[en] || receiverOf[[2]string{en, r.BackupID}] || hasService(memberOf[en], r.MainID) {
				continue
			}
			if !hasService(memberOf[en], r.BackupID) || hasPosition(out[en], r.MainID) {
				continue
			}
			// An alarm on the backup's own standby leg does not hit the backup service, so it does not hit the main.
			if !ActiveInGraph(g, en, vdcmOfAlarm[en]) {
				continue
			}
			out[en] = append(out[en], Position{ServiceID: r.MainID, Active: true})
		}
	}
	return out
}

// derivedKey identifies what snapshot.derived marks: an alarmed entity, or the device for an alarm on the device
// itself (entityID ""), and the service that was derived for it.
func derivedKey(entityID, vdcmID, serviceID string) [2]string {
	if entityID == "" {
		return [2]string{"vdcm:" + vdcmID, serviceID}
	}
	return [2]string{entityID, serviceID}
}

// chainDevices returns the devices that carry a part of the chain in the backup service's path, sorted: the hops
// that are active and hold an active input or output of the chain, or a block of it. As for an entity, a part on the
// backup service's own standby leg does not count (ActiveInGraph).
func chainDevices(g *path.Graph, chain map[string]bool) []string {
	seen := map[string]bool{}
	var out []string
	for _, st := range g.Stages {
		for _, h := range st.Hops {
			if !h.Active || seen[h.VDCM.ID] {
				continue
			}
			on := false
			for _, n := range h.Inputs {
				on = on || chain[n.Entity.EntityID] && n.Active
			}
			for _, n := range h.Outputs {
				on = on || chain[n.Entity.EntityID] && n.Active
			}
			for _, b := range h.Blocks {
				on = on || chain[b.ID]
			}
			if on {
				seen[h.VDCM.ID] = true
				out = append(out, h.VDCM.ID)
			}
		}
	}
	sort.Strings(out)
	return out
}

// derivedDevices returns, by device, the main services that the active backup relations add to an alarm on the device
// itself (the device cannot be reached): the device carries a part of the backup service's chain (chainDevices), the
// backup service has a live member there (so the alarm hits the backup service itself) and the main has no member on
// it (a main that has one is hit already, or only warned as a receiver, and keeps that). vdcmServices and
// vdcmReceivers are Input.VDCMServices and Input.VDCMReceivers, loaded for the devices that carry such an alarm.
// Compute then gives the added service the impact 'service', like any other live member of the device.
func derivedDevices(rels []service.BackupRelation, graphs map[string]*path.Graph, vdcmServices, vdcmReceivers map[string][]string) map[string][]string {
	out := map[string][]string{}
	chains := map[[2]string][]string{}
	for _, r := range rels {
		g := graphs[r.BackupID]
		if g == nil {
			continue
		}
		ck := [2]string{r.BackupID, r.BackupEntity}
		devs, ok := chains[ck]
		if !ok {
			devs = chainDevices(g, path.AncestorsOf(*g, r.BackupEntity))
			chains[ck] = devs
		}
		for _, d := range devs {
			if !hasService(vdcmServices[d], r.BackupID) || hasService(vdcmServices[d], r.MainID) ||
				hasService(vdcmReceivers[d], r.MainID) || hasService(out[d], r.MainID) {
				continue
			}
			out[d] = append(out[d], r.MainID)
		}
	}
	return out
}

// deriveDevices adds the main services of the active relations to the services of the devices that carry an alarm on
// the device itself (snap.in.VDCMServices, loaded by the caller). It reads the backup services' paths, and only when
// there is such a device and an active relation.
func (e *Engine) deriveDevices(ctx context.Context, tx pgx.Tx, snap *snapshot, rels []service.BackupRelation) error {
	if len(rels) == 0 || len(snap.in.VDCMServices) == 0 {
		return nil
	}
	var ids []string
	seen := map[string]bool{}
	for _, r := range rels {
		if !seen[r.BackupID] {
			seen[r.BackupID] = true
			ids = append(ids, r.BackupID)
		}
	}
	graphs, err := loadGraphs(ctx, tx, ids)
	if err != nil {
		return err
	}
	for d, mains := range derivedDevices(rels, graphs, snap.in.VDCMServices, snap.in.VDCMReceivers) {
		for _, m := range mains {
			snap.in.VDCMServices[d] = append(snap.in.VDCMServices[d], m)
			snap.derived[derivedKey("", d, m)] = true
		}
	}
	return nil
}

func hasService(list []string, id string) bool {
	for _, s := range list {
		if s == id {
			return true
		}
	}
	return false
}

func hasPosition(list []Position, id string) bool {
	for _, p := range list {
		if p.ServiceID == id {
			return true
		}
	}
	return false
}
