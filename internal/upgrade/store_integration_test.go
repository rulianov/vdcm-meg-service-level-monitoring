//go:build integration

package upgrade

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/health"
	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/store"
)

// The upgrade on PostgreSQL (migration 00035): the engine against fake vDCMs with the real store, the
// lease, the maintenance window that mutes the alarms, and the facts of the pre-flight.
// Run with: VDCM_TEST_DATABASE_URL=postgres://... go test -tags=integration ./internal/upgrade
func pgPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("VDCM_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, dsn); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestPGUpgradeHAPairWithMuteAndResume(t *testing.T) {
	pool := pgPool(t)
	ctx := context.Background()
	r := newRigOn(t, "V26.01.03", PGStore{Pool: pool})
	windows := &maintenance.Store{Pool: pool}
	r.s.Windows = windows
	r.s.Facts = PGFacts{Pool: pool, Windows: windows}
	main := r.device(idA, "main", "g1", "main", true)
	backup := r.device(idB, "backup", "g1", "backup", false)

	j := r.job(Options{Strategy: StrategyHARolling}, idA, idB)
	j, err := r.s.RunPreflight(ctx, r.admin, j.ID)
	if err != nil || !j.Preflight.OK {
		t.Fatalf("pre-flight: %v %+v", err, j.Preflight)
	}
	if _, err := r.s.Start(ctx, r.admin, j.ID, StartRequest{Confirm: true, MuteAlarms: true}); err != nil {
		t.Fatal(err)
	}
	// A second process cannot take the job while the first holds the lease.
	if ids, _ := r.store.Claim(ctx, r.s.owner(), time.Now(), time.Minute); len(ids) != 1 {
		t.Fatalf("claim = %v", ids)
	}
	if ids, _ := r.store.Claim(ctx, "other-process", time.Now(), time.Minute); len(ids) != 0 {
		t.Fatalf("another process took a leased job: %v", ids)
	}
	r.s.Drive(ctx, j.ID)
	j, _ = r.s.Job(ctx, j.ID)
	if j.State != JobPaused {
		t.Fatalf("job %s %s\n%s", j.State, j.Message, r.events(j.ID))
	}
	mute, win, err := r.store.Mute(ctx, j.ID)
	if err != nil || !mute || win == "" {
		t.Fatalf("mute = %v %q %v", mute, win, err)
	}
	w, err := windows.Get(ctx, win)
	if err != nil || !w.Scope.CoversVDCM(idA, "") || !w.ActiveAt(time.Now()) {
		t.Fatalf("window %+v %v", w, err)
	}
	// The pre-flight of another job now sees the window and the open job.
	if in, _ := r.s.Facts.InMaintenance(ctx, idA, "", time.Now()); !in {
		t.Fatal("the job's window does not cover the device")
	}
	if others, _ := r.store.OpenJobsOf(ctx, idA, ""); len(others) != 1 {
		t.Fatalf("open jobs = %v", others)
	}

	main.SetActive(false)
	backup.SetActive(true)
	if _, err := r.s.Continue(ctx, r.admin, j.ID, ContinueRequest{}); err != nil {
		t.Fatal(err)
	}
	j = r.drive(j.ID)
	if j.State != JobSucceeded {
		t.Fatalf("job %s %s\n%s", j.State, j.Message, r.events(j.ID))
	}
	w, _ = windows.Get(ctx, win)
	if w.End.After(time.Now().Add(6 * time.Minute)) {
		t.Fatalf("the window was not ended with the job: ends %s", w.End)
	}
	for _, tg := range j.Targets {
		if tg.VersionAfter != "V26.01.03" || tg.BackupID == "" || tg.FinishedAt == nil {
			t.Fatalf("target %+v", tg)
		}
		b, content, err := r.store.Backup(ctx, tg.BackupID)
		if err != nil || len(content) == 0 || b.JobID != j.ID {
			t.Fatalf("backup %+v %v", b, err)
		}
	}
	jobs, err := r.store.Jobs(ctx, idB, 10)
	if err != nil || len(jobs) == 0 {
		t.Fatalf("jobs of a device: %v %v", jobs, err)
	}
	ev, _ := r.store.Events(ctx, j.ID, 0)
	if len(ev) < 10 {
		t.Fatalf("events = %d", len(ev))
	}
	// The package is in use by a finished job: deleting it keeps the row and drops the bytes.
	if err := r.s.DeletePackage(ctx, r.admin, r.pkg.ID); err != nil {
		t.Fatal(err)
	}
	p, err := r.store.Package(ctx, r.pkg.ID)
	if err != nil || p.State != PackageFailed {
		t.Fatalf("package after delete: %+v %v", p, err)
	}
}

func TestPGPackageAndBackupRetention(t *testing.T) {
	pool := pgPool(t)
	ctx := context.Background()
	st := PGStore{Pool: pool}
	p, err := st.CreatePackage(ctx, Package{FileName: "x.zip", Size: 5, CreatedBy: "t"})
	if err != nil || p.State != PackageUploading || p.InUse != nil {
		t.Fatalf("create: %+v %v", p, err)
	}
	if err := st.DeletePackage(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Package(ctx, p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("deleted package: %v", err)
	}
	dev := "44444444-4444-4444-4444-444444444444"
	for i := 0; i < 4; i++ {
		if _, err := st.SaveBackup(ctx, Backup{VDCMID: dev, FileName: "b.tgz", Size: 1, SHA256: "x", CreatedBy: "t"}, []byte{byte(i)}, 2); err != nil {
			t.Fatal(err)
		}
	}
	bs, err := st.Backups(ctx, dev, 10)
	if err != nil || len(bs) != 2 {
		t.Fatalf("kept backups = %d %v", len(bs), err)
	}
}

func TestPGFactsDeviceDisk(t *testing.T) {
	pool := pgPool(t)
	ctx := context.Background()
	var id string
	if err := pool.QueryRow(ctx, `INSERT INTO vdcm (name, mgmt_host, rest_port) VALUES ('disk-test', '192.0.2.77', 18443) RETURNING id::text`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM vdcm WHERE id = $1::uuid`, id) })
	f := PGFacts{Pool: pool}
	if _, ok, err := f.DeviceDisk(ctx, id); ok || err != nil {
		t.Fatalf("no host metrics: ok=%v err=%v", ok, err)
	}
	// The shape internal/health stores (health.Store.SaveHost).
	snap, _ := json.Marshal(health.Snapshot{Host: health.HostView{Disks: []health.DiskView{
		{Mountpoint: "/data", AvailBytes: 9e10}, {Mountpoint: "/", AvailBytes: 5.73e10}}}})
	if _, err := pool.Exec(ctx, `INSERT INTO vdcm_health_state (vdcm_id, host, host_at) VALUES ($1::uuid, $2::jsonb, now())`, id, string(snap)); err != nil {
		t.Fatal(err)
	}
	d, ok, err := f.DeviceDisk(ctx, id)
	if err != nil || !ok || d.Mountpoint != "/" || d.AvailBytes != 57_300_000_000 {
		t.Fatalf("disk = %+v %v %v", d, ok, err)
	}
	if c, m, err := f.OpenAlarms(ctx, id); err != nil || c+m != 0 {
		t.Fatalf("alarms %d %d %v", c, m, err)
	}
	if n, err := f.Services(ctx, id); err != nil || n != 0 {
		t.Fatalf("services %d %v", n, err)
	}
}
