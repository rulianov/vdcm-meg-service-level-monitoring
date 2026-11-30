package rebuild

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
)

// Service plans and runs rebuilds.
type Service struct {
	Pool  *pgxpool.Pool
	Clock clock.Clock
	Log   *slog.Logger
	// Engine is the correlation engine of the process (the engine role's when it runs here, so that a run and the periodic loop are
	// serialised by its lock as well as by the advisory lock of the service writers).
	Engine *correlation.Engine
	// Paths is the path store of the process.
	Paths *path.Store
	// Syncer forms the single-device services of a device (configured like the collector's).
	Syncer *service.Syncer
	// Model reports the redundancy model (shown in the plan; the engine and the stores read their own).
	Model func(ctx context.Context) string
	// Discover reads one device again and stores the result: discovery.Service.Discover, which only reads the device (its client
	// is a discovery.Reader: device information and inventory, GET requests). nil when the collector role is not in this process:
	// the step is then skipped and the stored inventory is used.
	Discover func(ctx context.Context, vdcmID string) error
	// Record writes an audit entry (auth.Service.Audit).
	Record func(ctx context.Context, p *auth.Principal, action, target string, before, after any)
	// Base is the context runs live in (the server's): a run outlives the request that started it and stops with the server.
	Base context.Context
	// Stale is how long a running run may go without a heartbeat before it is marked interrupted (default 2 minutes).
	Stale time.Duration
	// Parallel is how many devices are read at once (default 3).
	Parallel int
	// BusyRetry and BusyWait bound the wait for a discovery that is already running on a device (default every 3 s for 3 minutes).
	BusyRetry, BusyWait time.Duration

	wg sync.WaitGroup // the runs started by this process (tests wait for them)
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) now() time.Time {
	if s.Clock != nil {
		return s.Clock.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) model(ctx context.Context) string {
	if s.Model == nil {
		return "legacy"
	}
	return s.Model(ctx)
}

// Wait blocks until the runs started by this process have ended.
func (s *Service) Wait() { s.wg.Wait() }

// Plan is the dry run: it computes, in a transaction that is rolled back, what a rebuild with the options does to the services and
// the paths of the stored inventory, and says what is kept. Nothing is written and no device is contacted.
//
// The grouping step is the real one (correlation.Engine.ApplyIn, the fresh round when Regroup is set) and the paths are computed on its
// result (path.Store.PendingIn) inside the same transaction; the transaction holds the advisory lock of the service writers while it
// runs, so the Syncers and the engine wait for it (seconds), and it gives up after lockTimeout.
func (s *Service) Plan(ctx context.Context, o Options) (Plan, error) {
	p := Plan{Options: o, ComputedAt: s.now(), Model: s.model(ctx), Kept: []Count{}, History: []Count{}, Notes: []string{}}
	p.Services = ServicesPlan{Changed: []ServiceChange{}, Created: []NewService{}, Retired: []RetiredRef{}}
	p.Paths.New = []PathRef{}
	if err := s.markStale(ctx); err != nil {
		return p, err
	}
	running, err := s.runningJob(ctx)
	if err != nil {
		return p, err
	}
	p.Running = running
	if err := s.inventory(ctx, &p); err != nil {
		return p, err
	}
	if err := s.counts(ctx, &p); err != nil {
		return p, err
	}

	err = s.trial(ctx, o.Regroup, func(tx pgx.Tx, res correlation.ApplyResult, snap correlation.Snapshot) error {
		after, err := loadServices(ctx, tx, snap.Services)
		if err != nil {
			return err
		}
		diffServices(&p.Services, snap, after, causes(snap, o.Regroup))
		p.Services.ForwardsMoved = res.ForwardsMoved
		changes, pr, err := s.Paths.PendingIn(ctx, tx, nil)
		if err != nil {
			return fmt.Errorf("computing the paths: %w", err)
		}
		p.Paths.Services, p.Paths.Unchanged, p.Paths.Empty = pr.Services, pr.Unchanged, pr.Empty
		before := map[string]bool{}
		for _, x := range snap.Services {
			before[x.ID] = true
		}
		for _, c := range changes {
			ref := PathRef{ServiceID: c.ServiceID, Name: after[c.ServiceID].name, Version: c.Version}
			if !before[c.ServiceID] {
				ref.ServiceID = "" // an ID of the rolled-back transaction: the service is created by the run, with another ID
			}
			p.Paths.New = append(p.Paths.New, ref)
		}
		return nil
	})
	if err != nil {
		return p, err
	}
	sort.Slice(p.Paths.New, func(i, j int) bool {
		a, b := p.Paths.New[i], p.Paths.New[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ServiceID < b.ServiceID
	})
	p.Digest = digest(o, p.Services)
	p.ConfirmWith = confirmWith(p.Services)
	p.Notes = notes(p, s.Discover != nil)
	return p, nil
}

// trial runs the grouping step (the fresh round when regroup is set) in a transaction that is rolled back, and calls fn inside it with
// what the round wrote and the snapshot it read: fn sees the services as the step would leave them. Nothing is committed.
func (s *Service) trial(ctx context.Context, regroup bool, fn func(tx pgx.Tx, res correlation.ApplyResult, snap correlation.Snapshot) error) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck // a trial: everything it wrote is thrown away
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '`+lockTimeout+`'`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SET LOCAL statement_timeout = '`+statementTimeout+`'`); err != nil {
		return err
	}
	res, snap, _, err := s.Engine.ApplyIn(ctx, tx, regroup)
	if err != nil {
		return fmt.Errorf("computing the services: %w", err)
	}
	return fn(tx, res, snap)
}

// lockTimeout and statementTimeout bound the dry run's transaction.
const (
	lockTimeout      = "15s"
	statementTimeout = "120s"
)

// confirmWith is the exact text a run must send: "rebuild" when no service changes, else it names how many do.
func confirmWith(sp ServicesPlan) string {
	n := len(sp.Changed) + len(sp.Created) + len(sp.Retired)
	if n == 0 {
		return "rebuild"
	}
	return fmt.Sprintf("rebuild and change %d services", n)
}

// digest identifies the service changes of a plan and its options. Path changes are left out: they follow the live state (a switch
// between the dry run and the run adds or removes one) and are no reason to review again.
func digest(o Options, sp ServicesPlan) string {
	var lines []string
	lines = append(lines, fmt.Sprintf("opt|%t|%t", o.Rediscover, o.Regroup))
	for _, c := range sp.Changed {
		lines = append(lines, fmt.Sprintf("chg|%s|%s|%d|%d|%s", c.ID, c.NewName, c.Added, c.Removed, strings.Join(c.Devices, ",")))
	}
	for _, c := range sp.Created {
		var from []string
		for _, f := range c.From {
			from = append(from, f.ID)
		}
		lines = append(lines, fmt.Sprintf("new|%s|%d|%s|%s", c.Name, c.Members, strings.Join(c.Devices, ","), strings.Join(from, ",")))
	}
	for _, r := range sp.Retired {
		fwd := ""
		if r.ForwardTo != nil {
			fwd = r.ForwardTo.ID + "/" + r.ForwardTo.Name
		}
		lines = append(lines, fmt.Sprintf("ret|%s|%s", r.ID, fwd))
	}
	sort.Strings(lines)
	h := sha256.Sum256([]byte(strings.Join(lines, "\n")))
	return hex.EncodeToString(h[:12])
}

func notes(p Plan, canDiscover bool) []string {
	out := []string{}
	if p.Options.Rediscover {
		if canDiscover {
			when := "never"
			if p.Inventory.OldestDiscovery != nil {
				when = p.Inventory.OldestDiscovery.Format(time.RFC3339)
			}
			out = append(out, "The devices are read only when the rebuild runs (read-only requests): a change a device made since its last "+
				"discovery (the oldest: "+when+") is not in this plan and is applied by the run.")
		} else {
			out = append(out, "This process does not run the collector role: the devices are not read again; the stored inventory is used.")
		}
	}
	if !p.Options.Regroup {
		out = append(out, "Without regrouping the services are formed by the regular round, which keeps the groupings its sticky rules hold: "+
			"the result can differ from what a fresh installation computes.")
	}
	if len(p.Services.Retired) > 0 {
		out = append(out, "A retired service keeps its history (alarms, incidents, SLA, path versions) under its ID; its masks, silences and "+
			"maintenance windows move to the service it is forwarded to and its tags are carried over, as for every retirement.")
	}
	if p.Model == "groups" {
		out = append(out, "Path versions are compared with the live state of this moment: a switch of a redundancy group before the run can "+
			"add or remove one.")
	}
	return out
}

// inventory fills the counts of the stored state.
func (s *Service) inventory(ctx context.Context, p *Plan) error {
	inv := &p.Inventory
	return s.Pool.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM vdcm WHERE removed_at IS NULL),
		(SELECT count(*) FROM vdcm WHERE removed_at IS NULL AND enabled),
		(SELECT count(*) FROM entity e JOIN vdcm v ON v.id = e.vdcm_id WHERE e.removed_at IS NULL AND v.removed_at IS NULL),
		(SELECT count(*) FROM service WHERE retired_at IS NULL),
		(SELECT count(*) FROM service WHERE retired_at IS NOT NULL),
		(SELECT count(*) FROM service_path),
		(SELECT CASE WHEN bool_or(last_discovery_at IS NULL) THEN NULL ELSE min(last_discovery_at) END FROM vdcm WHERE removed_at IS NULL AND enabled),
		(SELECT max(last_discovery_at) FROM vdcm WHERE removed_at IS NULL AND enabled)`).
		Scan(&inv.Devices, &inv.DevicesEnabled, &inv.Entities, &inv.ServicesLive, &inv.ServicesRetired, &inv.PathVersions,
			&inv.OldestDiscovery, &inv.NewestDiscovery)
}

// counts fills the kept settings and the history.
func (s *Service) counts(ctx context.Context, p *Plan) error {
	type q struct {
		list  *[]Count
		key   string
		label string
		sql   string
	}
	for _, c := range []q{
		{&p.Kept, "operatorNames", "Service names set by an operator", `SELECT count(*) FROM service WHERE retired_at IS NULL AND name_source = 'operator'`},
		{&p.Kept, "serviceTags", "Tagged services", `SELECT count(*) FROM service WHERE retired_at IS NULL AND tags <> '{}'`},
		{&p.Kept, "masks", "Alarm masks", `SELECT count(*) FROM alarm_mask`},
		{&p.Kept, "silences", "Silences", `SELECT count(*) FROM silence`},
		{&p.Kept, "windows", "Maintenance windows", `SELECT count(*) FROM maintenance_window`},
		{&p.Kept, "notificationRules", "Notification rules", `SELECT count(*) FROM notification_rule`},
		{&p.Kept, "overrides", "Programme and correlation overrides", `SELECT count(*) FROM correlation_override`},
		{&p.Kept, "linkDecisions", "Link decisions (pinned or rejected)", `SELECT count(*) FROM link WHERE status IN ('pinned','rejected')`},
		{&p.Kept, "haDismissals", "Dismissed HA suggestions", `SELECT count(*) FROM ha_suggestion_dismissal`},
		{&p.History, "retiredServices", "Retired services (history under their IDs)", `SELECT count(*) FROM service WHERE retired_at IS NOT NULL`},
		{&p.History, "pathVersions", "Path versions", `SELECT count(*) FROM service_path`},
		{&p.History, "alarmImpact", "Alarm-to-service links", `SELECT count(*) FROM alarm_impact`},
		{&p.History, "incidentServices", "Incident-to-service links", `SELECT count(*) FROM incident_service`},
		{&p.History, "incidentPaths", "Incident path snapshots", `SELECT count(*) FROM incident_path_state`},
		{&p.History, "slaDays", "SLA days of services", `SELECT count(*) FROM kpi_daily`},
		{&p.History, "serviceStates", "Service state intervals", `SELECT count(*) FROM state_interval WHERE subject_type = 'service'`},
	} {
		var n int
		if err := s.Pool.QueryRow(ctx, c.sql).Scan(&n); err != nil {
			return fmt.Errorf("%s: %w", c.key, err)
		}
		*c.list = append(*c.list, Count{Key: c.key, Label: c.label, Count: n})
	}
	return nil
}

// stored is a service as the transaction sees it after the grouping step.
type stored struct {
	name, anchor string
	retired      bool
	forwardTo    string
	members      map[string]string
}

// loadServices reads the live services and the services of before (which may have been retired) as tx sees them.
func loadServices(ctx context.Context, tx pgx.Tx, before []correlation.ExistingService) (map[string]stored, error) {
	ids := make([]string, 0, len(before))
	for _, x := range before {
		ids = append(ids, x.ID)
	}
	rows, err := tx.Query(ctx, `SELECT s.id::text, s.name, s.anchor_key, s.retired_at IS NOT NULL, coalesce(s.forwarded_to::text, ''),
		coalesce(array_agg(m.entity_id::text) FILTER (WHERE m.entity_id IS NOT NULL), '{}'),
		coalesce(array_agg(m.role) FILTER (WHERE m.entity_id IS NOT NULL), '{}')
		FROM service s LEFT JOIN service_member m ON m.service_id = s.id
		WHERE s.retired_at IS NULL OR s.id = ANY($1::uuid[])
		GROUP BY s.id`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]stored{}
	for rows.Next() {
		var id string
		var st stored
		var ents, roles []string
		if err := rows.Scan(&id, &st.name, &st.anchor, &st.retired, &st.forwardTo, &ents, &roles); err != nil {
			return nil, err
		}
		st.members = make(map[string]string, len(ents))
		for i, e := range ents {
			st.members[e] = roles[i]
		}
		out[id] = st
	}
	return out, rows.Err()
}

// touched is what the regular round would change, by stored service ID and by anchor of a created service.
type touched struct {
	changed, retired, created map[string]bool
}

// causes classifies the changes: with regroup off every change is the regular round's; with it on, the ones the regular round on
// the same snapshot would also make are pending, the others come from the history the sticky rules hold.
func causes(snap correlation.Snapshot, regroup bool) func(kind, key string) string {
	if !regroup {
		return func(string, string) string { return CausePending }
	}
	out := correlation.Run(snap)
	t := touched{changed: map[string]bool{}, retired: map[string]bool{}, created: map[string]bool{}}
	for _, u := range out.Plan.Keep {
		if !sameMembers(u.Existing.Members, u.Want.Members) || (u.Existing.NameSource != "operator" && u.Existing.Name != u.Want.Name) {
			t.changed[u.Existing.ID] = true
		}
	}
	for _, r := range out.Plan.Retire {
		t.retired[r.ID] = true
	}
	for _, c := range out.Plan.Create {
		t.created[c.Anchor] = true
	}
	return func(kind, key string) string {
		var m map[string]bool
		switch kind {
		case "changed":
			m = t.changed
		case "retired":
			m = t.retired
		default:
			m = t.created
		}
		if m[key] {
			return CausePending
		}
		return CauseHistory
	}
}

func sameMembers(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if r, ok := b[k]; !ok || r != v {
			return false
		}
	}
	return true
}

// diffServices compares the stored services of the snapshot with the services after the grouping step.
func diffServices(sp *ServicesPlan, snap correlation.Snapshot, after map[string]stored, cause func(kind, key string) string) {
	devName := map[string]string{}
	for _, d := range snap.Devices {
		devName[d.ID] = d.Name
	}
	entDev := map[string]string{}
	for _, e := range snap.Entities {
		entDev[e.ID] = devName[e.VDCMID]
	}
	devicesOf := func(members map[string]string) []string {
		set := map[string]bool{}
		for id := range members {
			if d := entDev[id]; d != "" {
				set[d] = true
			}
		}
		out := make([]string, 0, len(set))
		for d := range set {
			out = append(out, d)
		}
		sort.Strings(out)
		return out
	}
	holder := map[string][]string{} // entity -> live services before that hold it
	before := map[string]correlation.ExistingService{}
	for _, x := range snap.Services {
		before[x.ID] = x
		for id := range x.Members {
			holder[id] = append(holder[id], x.ID)
		}
	}
	sp.Live = len(snap.Services)
	ref := func(id string) *ServiceRef {
		if x, ok := before[id]; ok {
			return &ServiceRef{ID: id, Name: x.Name}
		}
		if a, ok := after[id]; ok {
			return &ServiceRef{Name: a.name} // created by the run: no ID yet
		}
		return nil
	}
	for _, x := range snap.Services {
		a, ok := after[x.ID]
		switch {
		case !ok || a.retired:
			r := RetiredRef{ID: x.ID, Name: x.Name, Cause: cause("retired", x.ID)}
			if ok && a.forwardTo != "" {
				r.ForwardTo = ref(a.forwardTo)
			}
			sp.Retired = append(sp.Retired, r)
		case !sameMembers(x.Members, a.members) || a.name != x.Name:
			c := ServiceChange{ID: x.ID, Name: x.Name, Devices: devicesOf(a.members), Cause: cause("changed", x.ID)}
			if a.name != x.Name {
				c.NewName = a.name
			}
			for id, role := range a.members {
				if r, ok := x.Members[id]; !ok || r != role {
					c.Added++
				}
			}
			for id, role := range x.Members {
				if r, ok := a.members[id]; !ok || r != role {
					c.Removed++
				}
			}
			sp.Changed = append(sp.Changed, c)
		default:
			sp.Unchanged++
		}
	}
	for id, a := range after {
		if a.retired {
			continue
		}
		sp.After++
		if _, ok := before[id]; ok {
			continue
		}
		n := NewService{Name: a.name, Members: len(a.members), Devices: devicesOf(a.members), From: []ServiceRef{}, Cause: cause("created", a.anchor)}
		seen := map[string]bool{}
		for e := range a.members {
			for _, h := range holder[e] {
				if !seen[h] {
					seen[h] = true
					n.From = append(n.From, ServiceRef{ID: h, Name: before[h].Name})
				}
			}
		}
		sort.Slice(n.From, func(i, j int) bool { return n.From[i].Name+n.From[i].ID < n.From[j].Name+n.From[j].ID })
		sp.Created = append(sp.Created, n)
	}
	sort.Slice(sp.Changed, func(i, j int) bool { return sp.Changed[i].Name+sp.Changed[i].ID < sp.Changed[j].Name+sp.Changed[j].ID })
	sort.Slice(sp.Retired, func(i, j int) bool { return sp.Retired[i].Name+sp.Retired[i].ID < sp.Retired[j].Name+sp.Retired[j].ID })
	sort.Slice(sp.Created, func(i, j int) bool {
		a, b := sp.Created[i], sp.Created[j]
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return strings.Join(a.Devices, ",") < strings.Join(b.Devices, ",")
	})
}
