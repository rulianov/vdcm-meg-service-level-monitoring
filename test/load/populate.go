//go:build load

package load

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/discovery"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// Logf prints progress.
type Logf func(format string, args ...any)

// DatabaseName returns the database of a DSN.
func DatabaseName(dsn string) string {
	u, err := url.Parse(dsn)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(u.Path, "/")
}

// CheckSafe refuses a database that is not a scratch load database: Reset drops everything in it.
func CheckSafe(dsn string) error {
	if n := DatabaseName(dsn); !strings.HasPrefix(n, "monitor_test_load") {
		return fmt.Errorf("refusing to use database %q: the load tools only touch databases named monitor_test_load*", n)
	}
	return nil
}

// Reset empties the database and applies every migration.
func Reset(ctx context.Context, dsn string) error {
	if err := CheckSafe(dsn); err != nil {
		return err
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, `DROP SCHEMA public CASCADE; CREATE SCHEMA public;`); err != nil {
		return err
	}
	return store.Migrate(ctx, dsn)
}

// Report is what Populate measured.
type Report struct {
	Devices, Entities, Edges int
	Services, ActiveServices int
	Links                    int
	Apply, Sync              Durations
	DiscoveryWall            time.Duration // cold-start discovery of every vDCM, 8 in parallel
	Correlation              time.Duration
	CorrelationRes           correlation.ApplyResult
	Paths                    time.Duration
	PathRes                  path.Result
}

// Durations collects per-call timings.
type Durations struct {
	mu sync.Mutex
	D  []time.Duration
}

func (d *Durations) Add(x time.Duration) { d.mu.Lock(); d.D = append(d.D, x); d.mu.Unlock() }

// HashToken is the session id the auth service stores for a cookie value.
func HashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// InsertDevices registers the vDCMs and HA groups with direct SQL (the registry API needs the master key and
// does a connection test per device) and records their database ids in t.
func (t *Topology) InsertDevices(ctx context.Context, pool *pgxpool.Pool) error {
	groups := map[string]string{}
	for _, d := range t.Devices {
		if d.HAGroup == "" || groups[d.HAGroup] != "" {
			continue
		}
		typ := "pair"
		if strings.Contains(d.HAGroup, "pool") {
			typ = "pool"
		}
		var id string
		if err := pool.QueryRow(ctx, `INSERT INTO ha_group (name, type) VALUES ($1,$2) RETURNING id::text`, d.HAGroup, typ).Scan(&id); err != nil {
			return err
		}
		groups[d.HAGroup] = id
	}
	offsets := []int{0, 3600, -18000, 7200, 19800}
	for _, d := range t.Devices {
		var grp any
		if g := groups[d.HAGroup]; g != "" {
			grp = g
		}
		if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port, device_name, ha_group_id, ha_role, tz_offset_s,
			rest_state, svc_metrics_state, host_metrics_state, reachability_since, node_active, sw_version)
			VALUES ($1,$2,8443,$1,$3::uuid,$4,$5,'up','up','up',now() - interval '3 days',true,'V26.01.02') RETURNING id::text`,
			d.Name, d.Mgmt, grp, d.HARole, offsets[d.Index%len(offsets)]).Scan(&d.ID); err != nil {
			return err
		}
	}
	return nil
}

// Discover runs the real cold-start path for every vDCM: Applier.Apply (entities, edges, keys, events) followed by
// Syncer.Sync (services and members). Applies run on `workers` goroutines like the collector's discovery loops;
// the Syncer serialises itself on the services advisory lock.
func (t *Topology) Discover(ctx context.Context, pool *pgxpool.Pool, workers int, clk clock.Clock, logf Logf, rep *Report) error {
	app := &discovery.Applier{Pool: pool, Clock: clk}
	syn := &service.Syncer{Pool: pool, Clock: clk}
	jobs := make(chan *Device)
	var wg sync.WaitGroup
	var firstErr error
	var emu sync.Mutex
	started := time.Now()
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for d := range jobs {
				info := &vdcm.DeviceInfo{Name: d.Name, Version: "V26.01.02", Interfaces: []vdcm.Interface{{Name: "Data1", Addrs: []string{d.Data}, Kind: vdcm.InterfaceData}}}
				t0 := time.Now()
				_, err := app.Apply(ctx, d.ID, d.Inv, info)
				rep.Apply.Add(time.Since(t0))
				if err == nil {
					t1 := time.Now()
					_, err = syn.Sync(ctx, d.ID)
					rep.Sync.Add(time.Since(t1))
				}
				if err != nil {
					emu.Lock()
					if firstErr == nil {
						firstErr = fmt.Errorf("%s: %w", d.Name, err)
					}
					emu.Unlock()
				}
			}
		}()
	}
	for _, d := range t.Devices {
		jobs <- d
	}
	close(jobs)
	wg.Wait()
	rep.DiscoveryWall = time.Since(started)
	rep.Devices = len(t.Devices)
	logf("cold-start discovery of %d vDCMs: %v wall (apply p50 %v, sync p50 %v)", rep.Devices, rep.DiscoveryWall.Round(time.Millisecond),
		Quantile(rep.Apply.D, 0.5).Round(time.Millisecond), Quantile(rep.Sync.D, 0.5).Round(time.Millisecond))
	return firstErr
}

// Correlate runs one forced correlation pass and then computes every service path.
func Correlate(ctx context.Context, pool *pgxpool.Pool, clk clock.Clock, rep *Report, logf Logf) error {
	eng := &correlation.Engine{Pool: pool, Clock: clk}
	t0 := time.Now()
	res, err := eng.RunOnce(ctx, true)
	rep.Correlation, rep.CorrelationRes = time.Since(t0), res
	if err != nil {
		return err
	}
	logf("correlation: %v (%+v)", rep.Correlation.Round(time.Millisecond), res)
	ps := &path.Store{Pool: pool, Clock: clk}
	t0 = time.Now()
	pr, err := ps.Refresh(ctx, nil)
	rep.Paths, rep.PathRes = time.Since(t0), pr
	if err != nil {
		return err
	}
	logf("service paths: %v (%+v)", rep.Paths.Round(time.Millisecond), pr)
	return nil
}

// Counts fills the table sizes.
func Counts(ctx context.Context, pool *pgxpool.Pool, rep *Report) error {
	return pool.QueryRow(ctx, `SELECT (SELECT count(*) FROM entity), (SELECT count(*) FROM entity_edge), (SELECT count(*) FROM service),
		(SELECT count(*) FROM service WHERE retired_at IS NULL), (SELECT count(*) FROM link)`).
		Scan(&rep.Entities, &rep.Edges, &rep.Services, &rep.ActiveServices, &rep.Links)
}

// AttachIDs reads the database ids of already registered vDCMs (by name), for runs against an existing dataset.
func (t *Topology) AttachIDs(ctx context.Context, pool *pgxpool.Pool) error {
	rows, err := pool.Query(ctx, `SELECT name, id::text FROM vdcm`)
	if err != nil {
		return err
	}
	defer rows.Close()
	ids := map[string]string{}
	for rows.Next() {
		var n, id string
		if err := rows.Scan(&n, &id); err != nil {
			return err
		}
		ids[n] = id
	}
	for _, d := range t.Devices {
		if d.ID = ids[d.Name]; d.ID == "" {
			return fmt.Errorf("vDCM %s is not in the database: build the dataset with the same configuration", d.Name)
		}
	}
	return rows.Err()
}
