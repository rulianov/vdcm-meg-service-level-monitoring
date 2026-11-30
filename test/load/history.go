//go:build load

package load

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"
	"math/rand"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/alarm"
)

// LoadSubjects maps the generated alarm-capable entities to their database ids.
func LoadSubjects(ctx context.Context, pool *pgxpool.Pool, top *Topology) ([]Subject, error) {
	rows, err := pool.Query(ctx, `SELECT id::text, vdcm_id::text, kind, sw_ref FROM entity WHERE sw_ref <> ''`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[string]string{}
	for rows.Next() {
		var id, v, kind, ref string
		if err := rows.Scan(&id, &v, &kind, &ref); err != nil {
			return nil, err
		}
		ids[v+"|"+kind+"|"+ref] = id
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var out []Subject
	for _, d := range top.Devices {
		for _, b := range d.Bindable {
			if id := ids[d.ID+"|"+string(b.Kind)+"|"+sw(b.Board, b.Port, b.TSRef, b.Sub1)]; id != "" {
				out = append(out, Subject{Dev: d, B: b, EntityID: id})
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no alarm subjects found: has the topology been discovered?")
	}
	return out, nil
}

func uuidFrom(r *rand.Rand) [16]byte {
	var u [16]byte
	binary.BigEndian.PutUint64(u[:8], r.Uint64())
	binary.BigEndian.PutUint64(u[8:], r.Uint64())
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	return u
}

func uuidString(u [16]byte) string {
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:])
}

// BackfillStats counts what Backfill wrote.
type BackfillStats struct {
	Alarms, Events, Incidents, IncidentServices, Intervals, TimelineEvents, Audit int
	Took                                                                          time.Duration
}

// EnsurePartitions creates the monthly partitions of the partitioned tables for the months the history covers.
func EnsurePartitions(ctx context.Context, pool *pgxpool.Pool, monthsBack int) error {
	for _, t := range []string{"alarm_event", "event", "state_interval", "audit_log", "notification_delivery"} {
		if _, err := pool.Exec(ctx, `SELECT ensure_month_partitions($1::regclass, $2, 3)`, t, monthsBack); err != nil {
			return err
		}
	}
	return nil
}

// Backfill writes HistoryDays of cleared alarms and their events, resolved incidents, service and vDCM health
// intervals, timeline events and audit-log records. It uses COPY directly (the real ingestor path costs a transaction
// per poll, which is measured separately in IngestBench): a million alarms through ApplyHistory would take hours.
// Everything ends at `now` minus one minute so the health refresh and the live alarms continue from there.
func Backfill(ctx context.Context, pool *pgxpool.Pool, top *Topology, subjects []Subject, now time.Time, logf Logf) (BackfillStats, error) {
	var st BackfillStats
	started := time.Now()
	cfg := top.Cfg
	if err := EnsurePartitions(ctx, pool, cfg.HistoryDays/28+2); err != nil {
		return st, err
	}
	// Services of each entity, for incident impact.
	svcOf := map[string][]string{}
	rows, err := pool.Query(ctx, `SELECT m.entity_id::text, m.service_id::text FROM service_member m JOIN service s ON s.id = m.service_id WHERE s.retired_at IS NULL`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var e, s string
		if err := rows.Scan(&e, &s); err != nil {
			rows.Close()
			return st, err
		}
		svcOf[e] = append(svcOf[e], s)
	}
	rows.Close()

	stream := NewStream(cfg.Seed+7, subjects)
	r := rand.New(rand.NewSource(cfg.Seed + 11))
	end := now.Add(-time.Minute)
	for d := cfg.HistoryDays; d >= 1; d-- {
		dayStart := now.Add(-time.Duration(d) * 24 * time.Hour)
		occ := stream.Day(dayStart, cfg.AlarmsPerDay)

		var alarmRows, eventRows, incRows, incAlarmRows, incSvcRows [][]any
		type incident struct {
			id        [16]byte
			root      [16]byte
			rootEnt   string
			rootVDCM  string
			opened    time.Time
			resolved  time.Time
			sev       string
			alarms    int
			services  map[string]bool
			alarmRefs [][2]any
		}
		incs := map[int]*incident{}
		sinceInc := 0
		var single *incident
		for _, o := range occ {
			id := uuidFrom(r)
			cl := o.Classify()
			cleared := o.Open.Add(o.Duration)
			if cleared.After(end) {
				cleared = end
			}
			impact := "none"
			if cl.ServiceAffecting && (cl.Severity == alarm.SevCritical || cl.Severity == alarm.SevMajor) {
				impact = "service"
			}
			var ent any
			if !o.Type.vdcmWide {
				ent = o.Subject.EntityID
			}
			var incID any
			role := "standalone"
			// Incidents: every storm is one, and every 40th service-affecting alarm opens a single-alarm incident.
			var in *incident
			switch {
			case o.Group > 0:
				in = incs[o.Group]
				if in == nil {
					in = &incident{id: uuidFrom(r), root: id, rootEnt: o.Subject.EntityID, rootVDCM: o.Subject.Dev.ID, opened: o.Open, sev: string(cl.Severity), services: map[string]bool{}}
					incs[o.Group] = in
					role = "root"
				} else {
					role = "consequential"
				}
			case impact == "service":
				sinceInc++
				if sinceInc%40 == 0 {
					single = &incident{id: uuidFrom(r), root: id, rootEnt: o.Subject.EntityID, rootVDCM: o.Subject.Dev.ID, opened: o.Open, sev: string(cl.Severity), services: map[string]bool{}}
					in, role = single, "root"
				}
			}
			if in != nil {
				incID = uuidString(in.id)
				in.alarms++
				if cleared.After(in.resolved) {
					in.resolved = cleared
				}
				for _, s := range svcOf[o.Subject.EntityID] {
					in.services[s] = true
				}
				incAlarmRows = append(incAlarmRows, []any{uuidString(in.id), uuidString(id), map[string]string{"root": "root", "consequential": "consequential"}[role], o.Open})
				if in == single {
					incs[-sinceInc] = single
					single = nil
				}
			}
			detail, _ := json.Marshal(o.Raw.Detail)
			alarmRows = append(alarmRows, []any{uuidString(id), o.Subject.Dev.ID, "vdcm", o.Raw.IdentityKey(), o.Raw.Text, o.Raw.TypeID, o.Raw.App, o.Raw.Severity,
				string(cl.Severity), string(cl.Category), ent, o.Raw.Subject, string(detail), o.Open, cleared, "cleared", 0, impact, role,
				string(o.Raw.Raw), cleared, o.Raw.DeviceTime, false, cleared, cleared, "device_clear", incID})
			eventRows = append(eventRows,
				[]any{uuidString(id), o.Open, "raised", "history", "{}"},
				[]any{uuidString(id), cleared, "cleared", "history", "{}"})
		}
		for _, in := range incs {
			sev := in.sev
			incRows = append(incRows, []any{uuidString(in.id), fmt.Sprintf("%s on %d alarms", sev, in.alarms), uuidString(in.root), in.rootEnt, sev, "resolved",
				in.opened, in.resolved, "alarm", in.resolved, sev, in.rootVDCM})
			for s := range in.services {
				incSvcRows = append(incSvcRows, []any{uuidString(in.id), s, "service", in.opened, in.resolved})
			}
		}
		// Incidents first (alarm.incident_id and incident_alarm reference them), then alarms, links, events.
		copyAll := func(table string, cols []string, rows [][]any) error {
			if len(rows) == 0 {
				return nil
			}
			_, err := pool.CopyFrom(ctx, pgx.Identifier{table}, cols, pgx.CopyFromRows(rows))
			return err
		}
		if err := copyAll("incident", []string{"id", "title", "root_alarm_id", "root_entity_id", "severity", "state", "opened_at", "resolved_at", "kind", "updated_at", "peak_severity", "root_vdcm_id"}, incRows); err != nil {
			return st, fmt.Errorf("incidents: %w", err)
		}
		if err := copyAll("alarm", []string{"id", "vdcm_id", "origin", "identity_key", "name", "type_id", "app", "vdcm_severity", "severity", "category", "entity_id", "subject",
			"detail", "opened_at", "cleared_at", "state", "flap_count", "impact", "role", "raw", "updated_at", "device_time", "cond_active", "cond_changed_at", "state_since", "clear_reason", "incident_id"}, alarmRows); err != nil {
			return st, fmt.Errorf("alarms: %w", err)
		}
		if err := copyAll("alarm_event", []string{"alarm_id", "at", "kind", "source", "payload"}, eventRows); err != nil {
			return st, fmt.Errorf("alarm events: %w", err)
		}
		if err := copyAll("incident_alarm", []string{"incident_id", "alarm_id", "role", "added_at"}, incAlarmRows); err != nil {
			return st, fmt.Errorf("incident alarms: %w", err)
		}
		if err := copyAll("incident_service", []string{"incident_id", "service_id", "impact", "since", "until"}, incSvcRows); err != nil {
			return st, fmt.Errorf("incident services: %w", err)
		}
		st.Alarms += len(alarmRows)
		st.Events += len(eventRows)
		st.Incidents += len(incRows)
		st.IncidentServices += len(incSvcRows)
		logf("history day -%d: %d alarms, %d incidents", d, len(alarmRows), len(incRows))
	}

	// Health intervals: every service and vDCM starts OK at the beginning of the history and now and then has a
	// WARNING or ALARM interval; the last interval is closed at `end`.
	svcIDs, err := idsOf(ctx, pool, `SELECT id::text FROM service WHERE retired_at IS NULL ORDER BY id`)
	if err != nil {
		return st, err
	}
	vdcmIDs := make([]string, len(top.Devices))
	for i, d := range top.Devices {
		vdcmIDs[i] = d.ID
	}
	begin := now.Add(-time.Duration(cfg.HistoryDays) * 24 * time.Hour)
	var ivs [][]any
	for _, sub := range []struct {
		typ string
		ids []string
	}{{"service", svcIDs}, {"vdcm", vdcmIDs}} {
		meanOK := 4 * 24 * time.Hour
		if sub.typ == "vdcm" {
			meanOK = 10 * 24 * time.Hour
		}
		for _, id := range sub.ids {
			t := begin
			state := "OK"
			for t.Before(end) {
				var dur time.Duration
				if state == "OK" {
					dur = time.Duration(r.ExpFloat64() * float64(meanOK))
				} else {
					dur = time.Duration(60*math.Exp(r.NormFloat64()*1.2)) * time.Second * 4
				}
				if dur < 5*time.Second {
					dur = 5 * time.Second
				}
				to := t.Add(dur)
				if to.After(end) {
					to = end
				}
				ivs = append(ivs, []any{sub.typ, id, state, t, to})
				t = to
				if state == "OK" {
					state = []string{"ALARM", "WARNING", "ALARM", "UNKNOWN"}[r.Intn(4)]
				} else {
					state = "OK"
				}
			}
		}
	}
	if _, err := pool.CopyFrom(ctx, pgx.Identifier{"state_interval"}, []string{"subject_type", "subject_id", "state", "from_at", "to_at"}, pgx.CopyFromRows(ivs)); err != nil {
		return st, fmt.Errorf("state intervals: %w", err)
	}
	st.Intervals = len(ivs)
	if _, err := pool.Exec(ctx, `INSERT INTO sla_coverage (from_at, to_at) VALUES ($1,$2)`, begin, end); err != nil {
		return st, err
	}

	// Timeline events (failovers, config changes, acknowledgements) and audit-log records.
	var evs, aud [][]any
	kinds := []string{"failover", "switch_back", "config_change", "ack", "comment", "discovery"}
	days := cfg.HistoryDays
	for i := 0; i < days*len(svcIDs)/3; i++ {
		at := begin.Add(time.Duration(r.Int63n(int64(end.Sub(begin)))))
		s := svcIDs[r.Intn(len(svcIDs))]
		evs = append(evs, []any{uuidString(uuidFrom(r)), at, kinds[r.Intn(len(kinds))], s, "system", "{}"})
	}
	if _, err := pool.CopyFrom(ctx, pgx.Identifier{"event"}, []string{"id", "at", "kind", "service_id", "actor", "payload"}, pgx.CopyFromRows(evs)); err != nil {
		return st, fmt.Errorf("events: %w", err)
	}
	st.TimelineEvents = len(evs)
	actions := []string{"vdcm.update", "alarm_settings.patch", "incident.ack", "alarm_mask.create", "service.rename", "auth.login"}
	for i := 0; i < days*300; i++ {
		at := begin.Add(time.Duration(r.Int63n(int64(end.Sub(begin)))))
		aud = append(aud, []any{uuidString(uuidFrom(r)), at, fmt.Sprintf("user%02d", r.Intn(40)), "10.1.2.3", actions[r.Intn(len(actions))], "x", "{}"})
	}
	if _, err := pool.CopyFrom(ctx, pgx.Identifier{"audit_log"}, []string{"id", "at", "actor", "actor_ip", "action", "target", "after"}, pgx.CopyFromRows(aud)); err != nil {
		return st, fmt.Errorf("audit: %w", err)
	}
	st.Audit = len(aud)
	st.Took = time.Since(started)
	if _, err := pool.Exec(ctx, `ANALYZE`); err != nil {
		return st, err
	}
	return st, nil
}

func idsOf(ctx context.Context, pool *pgxpool.Pool, q string) ([]string, error) {
	rows, err := pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
