// Package impactfixture fills a test database with random alarms, services and alarm_impact rows, for the
// differential tests that run the old and the new form of a query that reads service.DerivedImpactSQL and compare
// the answers (audit P-1). Test support only: nothing in the program imports it.
package impactfixture

import (
	"context"
	"fmt"
	"math/rand"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// OldDerivedImpactSQL is service.DerivedImpactSQL as it was before audit P-1: the three columns as text only. The
// differential tests of the readers keep their old queries built on it as the oracle.
const OldDerivedImpactSQL = `
SELECT ai.alarm_id::text AS alarm_id, a.entity_id::text AS entity_id, ai.service_id::text AS service_id
  FROM alarm_impact ai
  JOIN alarm a ON a.id = ai.alarm_id
 WHERE ai.impact = 'service'
   AND ((a.entity_id IS NOT NULL
         AND NOT EXISTS (SELECT 1 FROM service_member m WHERE m.service_id = ai.service_id AND m.entity_id = a.entity_id))
     OR (a.entity_id IS NULL
         AND NOT EXISTS (SELECT 1 FROM service_member m JOIN entity en ON en.id = m.entity_id
                          WHERE m.service_id = ai.service_id AND en.vdcm_id = a.vdcm_id)))`

// Fixture is what Seed inserted. Every row carries the tag in a name, an anchor key or an identity key, so Remove
// deletes exactly these rows.
type Fixture struct {
	Tag      string
	VDCMs    []string
	Entities []string
	Services []string // includes retired ones
	Alarms   []string
	Events   []int64 // alarm_event ids, one per alarm
	// Derived is the number of derived impact rows (impact 'service', no service_member) among the alarms: a test
	// that compares empty answers proves nothing.
	Derived int
}

var (
	severities = []string{"critical", "major", "minor", "warning", "info"}
	categories = []string{"loss", "etr290_p1", "av", "equipment", "packager", "timing", "quality", "other"}
	// soaking is not live; cleared is history. Most alarms are live so that the health and the lists have work to do.
	states  = []string{"open", "open", "open", "flapping", "clearing", "soaking", "cleared", "cleared"}
	impacts = []string{"service", "service", "redundancy", "none"}
)

// Seed inserts 16 services, 120 entities on 3 devices (few of them members of a service, so that most alarms are on
// non-members and a service's health depends on the derived rows) and 150 alarms with random impact rows, from seed. The
// data covers: alarms on an entity and on a device (no entity), members and non-members, retired services,
// receiver-role members, every impact and alarms without any impact row.
func Seed(ctx context.Context, pool *pgxpool.Pool, seed int64) (*Fixture, error) {
	rng := rand.New(rand.NewSource(seed))
	f := &Fixture{Tag: fmt.Sprintf("impfx-%d-%06x", seed, rng.Intn(1<<24))}
	pick := func(s []string) string { return s[rng.Intn(len(s))] }
	exec := func(q string, args ...any) error {
		_, err := pool.Exec(ctx, q, args...)
		return err
	}
	fail := func(what string, err error) (*Fixture, error) {
		_ = f.Remove(context.WithoutCancel(ctx), pool)
		return nil, fmt.Errorf("impactfixture: %s: %w", what, err)
	}

	for i := 0; i < 3; i++ {
		var id string
		err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, rest_state, svc_metrics_state)
			VALUES ($1, $2, 8443, $3, $4) RETURNING id::text`,
			fmt.Sprintf("%s-v%d", f.Tag, i), fmt.Sprintf("%s-h%d", f.Tag, i),
			pick([]string{"up", "up", "up", "up", "up", "up", "up", "up", "up", "down"}), pick([]string{"up", "up", "up", "up", "up", "up", "up", "up", "up", "down"})).Scan(&id)
		if err != nil {
			return fail("vdcm", err)
		}
		f.VDCMs = append(f.VDCMs, id)
	}
	entityVDCM := map[string]string{}
	for i := 0; i < 120; i++ {
		v := f.VDCMs[i%len(f.VDCMs)]
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO entity (vdcm_id, kind, native_id, name) VALUES ($1::uuid, 'output_service', $2, $3) RETURNING id::text`,
			v, fmt.Sprintf("%s-n%d", f.Tag, i), fmt.Sprintf("e%d", i)).Scan(&id); err != nil {
			return fail("entity", err)
		}
		f.Entities = append(f.Entities, id)
		entityVDCM[id] = v
	}
	members := map[string]map[string]bool{} // service -> entity
	for i := 0; i < 16; i++ {
		var id string
		retired := rng.Intn(6) == 0
		if err := pool.QueryRow(ctx, `INSERT INTO service (name, health, anchor_key, channel_id, retired_at)
			VALUES ($1, 'OK', $2, $3, CASE WHEN $4 THEN now() END) RETURNING id::text`,
			fmt.Sprintf("%s-s%d", f.Tag, i), fmt.Sprintf("%s:%d", f.Tag, i), fmt.Sprintf("ch%d", i), retired).Scan(&id); err != nil {
			return fail("service", err)
		}
		f.Services = append(f.Services, id)
		members[id] = map[string]bool{}
		for k, n := 0, 1+rng.Intn(2); k < n; k++ {
			e := pick(f.Entities)
			if members[id][e] {
				continue
			}
			members[id][e] = true
			role := pick([]string{"", "", "", "receiver"})
			if err := exec(`INSERT INTO service_member (service_id, entity_id, role) VALUES ($1::uuid, $2::uuid, $3)`, id, e, role); err != nil {
				return fail("service_member", err)
			}
		}
	}
	now := time.Now()
	for i := 0; i < 150; i++ {
		state := pick(states)
		var entity any
		vdcm := pick(f.VDCMs)
		if rng.Intn(100) >= 20 { // 20 % are alarms on the device itself
			e := pick(f.Entities)
			entity, vdcm = e, entityVDCM[e]
		}
		opened := now.Add(-time.Duration(1+rng.Intn(3000)) * time.Minute)
		var cleared any
		if state == "cleared" {
			cleared = opened.Add(time.Duration(1+rng.Intn(30)) * time.Minute)
		}
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO alarm (vdcm_id, origin, identity_key, name, severity, category, entity_id, opened_at, cleared_at, state)
			VALUES ($1::uuid, 'vdcm', $2, $3, $4, $5, $6::uuid, $7, $8, $9) RETURNING id::text`,
			vdcm, fmt.Sprintf("%s-a%d", f.Tag, i), fmt.Sprintf("%s alarm %d", f.Tag, i), pick(severities), pick(categories),
			entity, opened, cleared, state).Scan(&id); err != nil {
			return fail("alarm", err)
		}
		f.Alarms = append(f.Alarms, id)
		var ev int64
		if err := pool.QueryRow(ctx, `INSERT INTO alarm_event (alarm_id, at, kind, source) VALUES ($1::uuid, $2, 'raised', 'history') RETURNING id`, id, opened).Scan(&ev); err != nil {
			return fail("alarm_event", err)
		}
		f.Events = append(f.Events, ev)
		if rng.Intn(100) < 25 { // no impact row yet: the engine has not looked
			continue
		}
		seen := map[string]bool{}
		for k, n := 0, 1+rng.Intn(3); k < n; k++ {
			s := pick(f.Services)
			if seen[s] {
				continue
			}
			seen[s] = true
			imp := pick(impacts)
			if err := exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid, $2::uuid, $3)`, id, s, imp); err != nil {
				return fail("alarm_impact", err)
			}
		}
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM alarm_impact ai JOIN alarm a ON a.id = ai.alarm_id
		WHERE a.identity_key LIKE $1 AND ai.impact = 'service'
		  AND ((a.entity_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM service_member m WHERE m.service_id = ai.service_id AND m.entity_id = a.entity_id))
		    OR (a.entity_id IS NULL AND NOT EXISTS (SELECT 1 FROM service_member m JOIN entity en ON en.id = m.entity_id
		                                              WHERE m.service_id = ai.service_id AND en.vdcm_id = a.vdcm_id)))`, f.Tag+"-%").Scan(&f.Derived); err != nil {
		return fail("count", err)
	}
	return f, nil
}

// Remove deletes the fixture's rows. The devices go last: their alarms, entities and members cascade.
func (f *Fixture) Remove(ctx context.Context, pool *pgxpool.Pool) error {
	if f == nil || f.Tag == "" {
		return nil
	}
	for _, q := range []string{
		`DELETE FROM alarm_event WHERE alarm_id IN (SELECT id FROM alarm WHERE identity_key LIKE $1)`,
		`DELETE FROM service WHERE anchor_key LIKE $1`,
		`DELETE FROM vdcm WHERE name LIKE $1`,
	} {
		arg := f.Tag + "%"
		if _, err := pool.Exec(ctx, q, arg); err != nil {
			return err
		}
	}
	return nil
}
