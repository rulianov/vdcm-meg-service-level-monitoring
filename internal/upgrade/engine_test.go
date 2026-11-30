package upgrade

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/upgrade/fakevdcm"
)

// The engine against fake vDCMs (fakevdcm): every device call goes through the real adapter
// (vdcm.Upgrader) over TLS to a fake that implements the documented calls.

type fakeReg struct{ devs map[string]*registry.VDCM }

func (r *fakeReg) Get(_ context.Context, id string) (*registry.VDCM, error) {
	v, ok := r.devs[id]
	if !ok {
		return nil, errors.New("no such device")
	}
	c := *v
	return &c, nil
}

func (r *fakeReg) List(_ context.Context, f registry.Filter) ([]registry.VDCM, error) {
	var out []registry.VDCM
	for _, v := range r.devs {
		if f.HAGroupID == "" || (v.HAGroupID != nil && *v.HAGroupID == f.HAGroupID) {
			out = append(out, *v)
		}
	}
	return out, nil
}

type stubFacts struct {
	critical int
	diskFree int64
}

func (f stubFacts) OpenAlarms(context.Context, string) (int, int, error) { return f.critical, 0, nil }
func (stubFacts) Services(context.Context, string) (int, error)          { return 3, nil }
func (stubFacts) GroupMode(context.Context, string) (string, error)      { return "active_standby", nil }
func (stubFacts) InMaintenance(context.Context, string, string, time.Time) (bool, error) {
	return true, nil
}
func (f stubFacts) DeviceDisk(context.Context, string) (DiskFact, bool, error) {
	if f.diskFree == 0 {
		return DiskFact{}, false, nil
	}
	return DiskFact{Mountpoint: "/", AvailBytes: f.diskFree, At: time.Now()}, true, nil
}

type rig struct {
	t     *testing.T
	s     *Service
	store Store
	reg   *fakeReg
	devs  map[string]*fakevdcm.Device
	pkg   Package
	admin *auth.Principal
	mu    sync.Mutex
	audit []string
}

const (
	idA = "11111111-1111-1111-1111-111111111111"
	idB = "22222222-2222-2222-2222-222222222222"
	idC = "33333333-3333-3333-3333-333333333333"
)

func newRig(t *testing.T, pkgVersion string) *rig { return newRigOn(t, pkgVersion, newMemStore()) }

func newRigOn(t *testing.T, pkgVersion string, store Store) *rig {
	t.Helper()
	r := &rig{t: t, store: store, reg: &fakeReg{devs: map[string]*registry.VDCM{}}, devs: map[string]*fakevdcm.Device{},
		admin: &auth.Principal{Username: "admin", Role: auth.RoleAdmin}}
	r.s = &Service{
		Store: r.store, Files: &Files{Dir: t.TempDir(), MinFreeBytes: 1, Stat: roomy(50 << 30)}, Registry: r.reg, Facts: stubFacts{},
		Upgraders: func(_ context.Context, v *registry.VDCM) (DeviceUpgrader, error) {
			if !v.HasPrivPass {
				return nil, vdcm.ErrNoPrivilegedCredential
			}
			return vdcm.NewUpgrader(vdcm.Config{Host: v.MgmtHost, Port: v.RESTPort, Login: "rest", Password: "x", TLS: vdcm.TLSInsecure, Timeout: 5 * time.Second})
		},
		Record: func(_ context.Context, _ *auth.Principal, action, _ string, _, _ any) {
			r.mu.Lock()
			r.audit = append(r.audit, action)
			r.mu.Unlock()
		},
		Poll: 20 * time.Millisecond, FollowPoll: 10 * time.Millisecond, FollowSilence: 300 * time.Millisecond, VersionGrace: 200 * time.Millisecond,
	}
	data := bytes.Repeat([]byte("PK-fake-installer-"), 4000)
	p, err := r.s.CreatePackage(context.Background(), r.admin, PackageRequest{FileName: "vdcm-installer-online-26.1.3-100.el9.zip", Size: int64(len(data)), SHA256: shaHex(data), Version: pkgVersion})
	if err != nil {
		t.Fatal(err)
	}
	half := int64(len(data) / 2)
	if _, err := r.s.AppendChunk(context.Background(), r.admin, p.ID, 0, bytes.NewReader(data[:half]), ""); err != nil {
		t.Fatal(err)
	}
	if p, err = r.s.AppendChunk(context.Background(), r.admin, p.ID, half, bytes.NewReader(data[half:]), ""); err != nil || p.State != PackageReady {
		t.Fatalf("package: %+v %v", p, err)
	}
	r.pkg = p
	t.Cleanup(func() {
		for _, d := range r.devs {
			d.Close()
		}
	})
	return r
}

// device adds a fake device to the registry.
func (r *rig) device(id, name, group, role string, active bool) *fakevdcm.Device {
	d := fakevdcm.New("V26.01.01", "V26.01.03")
	d.SetActive(active)
	r.devs[id] = d
	v := &registry.VDCM{ID: id, Name: name, MgmtHost: d.Host(), RESTPort: d.Port(), Enabled: true, RESTState: "up", HARole: role,
		HasPrivPass: true, SWVersion: "V26.01.01", NodeActive: &active, Health: "OK"}
	if group != "" {
		g := group
		v.HAGroupID, v.HAGroupName = &g, "pair-"+group
	}
	r.reg.devs[id] = v
	return d
}

func soak(n int) *int { return &n }

func (r *rig) job(opts Options, ids ...string) Job {
	r.t.Helper()
	if opts.SoakSeconds == nil {
		opts.SoakSeconds = soak(0)
	}
	if opts.RebootTimeoutSeconds == 0 {
		opts.RebootTimeoutSeconds = 2
	}
	j, err := r.s.CreateJob(context.Background(), r.admin, JobRequest{PackageID: r.pkg.ID, VDCMIDs: ids, Options: opts, Reason: "test"})
	if err != nil {
		r.t.Fatal(err)
	}
	return j
}

func (r *rig) startAndDrive(j Job) Job {
	r.t.Helper()
	ctx := context.Background()
	j, err := r.s.RunPreflight(ctx, r.admin, j.ID)
	if err != nil {
		r.t.Fatal(err)
	}
	if !j.Preflight.OK {
		r.t.Fatalf("pre-flight failed: %+v", j.Preflight)
	}
	if _, err := r.s.Start(ctx, r.admin, j.ID, StartRequest{Confirm: true}); err != nil {
		r.t.Fatal(err)
	}
	return r.drive(j.ID)
}

func (r *rig) drive(id string) Job {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := r.store.Claim(ctx, r.s.owner(), time.Now(), time.Minute); err != nil {
		r.t.Fatal(err)
	}
	r.s.Drive(ctx, id)
	j, err := r.s.Job(context.Background(), id)
	if err != nil {
		r.t.Fatal(err)
	}
	return j
}

func (r *rig) events(id string) string {
	ev, _ := r.store.Events(context.Background(), id, 0)
	var b strings.Builder
	for _, e := range ev {
		b.WriteString(e.Level + " " + e.Message + "\n")
	}
	return b.String()
}

func TestSingleUpgradeSucceeds(t *testing.T) {
	r := newRig(t, "V26.01.03")
	d := r.device(idA, "xcoder-1", "", "standalone", true)
	d.AddInstaller("old-installer.zip")
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle}, idA))
	if j.State != JobSucceeded {
		t.Fatalf("job %s: %s\n%s", j.State, j.Message, r.events(j.ID))
	}
	tg := j.Targets[0]
	if tg.State != TargetSucceeded || tg.VersionBefore != "V26.01.01" || tg.VersionAfter != "V26.01.03" || tg.BackupID == "" {
		t.Fatalf("target = %+v", tg)
	}
	if up, inst := d.Counts(); up != 1 || inst != 1 {
		t.Fatalf("uploads %d installs %d", up, inst)
	}
	if left := d.Installers(); len(left) != 0 {
		t.Fatalf("installers left on the device: %+v", left)
	}
	b, content, err := r.store.Backup(context.Background(), tg.BackupID)
	if err != nil || !bytes.Equal(content, d.BackupBytes) || b.Version != "V26.01.01" || !strings.HasSuffix(b.FileName, ".tgz") {
		t.Fatalf("backup %+v %v", b, err)
	}
	if d.LastOSUpdate {
		t.Fatal("os_update was sent")
	}
	for _, want := range []string{AuditJobCreate, AuditPreflight, AuditJobStart, AuditDevice, AuditJobFinish} {
		if !strings.Contains(strings.Join(r.audit, ","), want) {
			t.Fatalf("audit %v lacks %s", r.audit, want)
		}
	}
}

func TestUploadInterruptedIsRetriedAndCleaned(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	d.SetFaults(fakevdcm.Faults{CutUploadAfter: 1000, CutUploads: 1})
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle}, idA))
	if j.State != JobSucceeded {
		t.Fatalf("job %s: %s\n%s", j.State, j.Message, r.events(j.ID))
	}
	if up, _ := d.Counts(); up != 2 {
		t.Fatalf("uploads = %d, want 2", up)
	}
	if !strings.Contains(r.events(j.ID), "The upload failed") {
		t.Fatal("the failed attempt is not in the log")
	}
}

func TestUploadInterruptedEveryTimeFails(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	d.SetFaults(fakevdcm.Faults{CutUploadAfter: 1000, CutUploads: 10})
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle}, idA))
	if j.State != JobFailed || j.Targets[0].Phase != PhaseUpload {
		t.Fatalf("job %s %+v", j.State, j.Targets[0])
	}
	if up, inst := d.Counts(); up != maxUploadTry || inst != 0 {
		t.Fatalf("uploads %d installs %d", up, inst)
	}
	if left := d.Installers(); len(left) != 0 {
		t.Fatalf("partial files left: %+v", left)
	}
}

func TestDiskFullIsNotRetried(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	d.SetFaults(fakevdcm.Faults{DiskFull: true})
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle}, idA))
	if j.State != JobFailed || !strings.Contains(j.Targets[0].Message, "refused the upload") {
		t.Fatalf("job %s %+v", j.State, j.Targets[0])
	}
	if up, _ := d.Counts(); up != 1 {
		t.Fatalf("uploads = %d", up)
	}
	if left := d.Installers(); len(left) != 0 {
		t.Fatalf("partial files left: %+v", left)
	}
}

func TestInstallFailureStopsWithExitCode(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	d.SetFaults(fakevdcm.Faults{InstallExitCode: 3})
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle}, idA))
	tg := j.Targets[0]
	if j.State != JobFailed || tg.Phase != PhaseInstall || !strings.Contains(tg.Message, "exit code 3") || !strings.Contains(tg.Message, "license") {
		t.Fatalf("job %s %+v", j.State, tg)
	}
}

func TestVersionUnchangedFails(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	d.SetFaults(fakevdcm.Faults{VersionUnchanged: true})
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle}, idA))
	if j.State != JobFailed || !strings.Contains(j.Targets[0].Message, "did not change") {
		t.Fatalf("job %s %+v\n%s", j.State, j.Targets[0], r.events(j.ID))
	}
}

func TestDeviceNotBackFails(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	d.SetFaults(fakevdcm.Faults{NeverBack: true})
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle, RebootTimeoutSeconds: 1}, idA))
	if j.State != JobFailed || !strings.Contains(j.Targets[0].Message, "did not come back") {
		t.Fatalf("job %s %+v", j.State, j.Targets[0])
	}
}

func TestWrongVersionAgainstPackageFails(t *testing.T) {
	r := newRig(t, "V27.00.00")
	r.device(idA, "a", "", "standalone", true)
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle}, idA))
	if j.State != JobFailed || j.Targets[0].Phase != PhaseVerify {
		t.Fatalf("job %s %+v", j.State, j.Targets[0])
	}
}

func TestBackupFailureChangesNothing(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	d.SetFaults(fakevdcm.Faults{BackupFails: true})
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle}, idA))
	if j.State != JobFailed || j.Targets[0].Phase != PhaseBackup {
		t.Fatalf("job %s %+v", j.State, j.Targets[0])
	}
	if up, inst := d.Counts(); up+inst != 0 {
		t.Fatalf("the device was changed without a backup: uploads %d installs %d", up, inst)
	}
}

func TestProgressURLDownFallsBackToWatchingTheDevice(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	d.SetFaults(fakevdcm.Faults{FollowDown: true})
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle}, idA))
	if j.State != JobSucceeded {
		t.Fatalf("job %s %s\n%s", j.State, j.Message, r.events(j.ID))
	}
	if !strings.Contains(r.events(j.ID), "watching the device") {
		t.Fatal("the fallback is not in the log")
	}
}

func TestRefusedInstallFails(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	d.SetFaults(fakevdcm.Faults{RefuseInstall: true})
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle}, idA))
	if j.State != JobFailed || !strings.Contains(j.Targets[0].Message, "refused to start") {
		t.Fatalf("job %s %+v", j.State, j.Targets[0])
	}
}

func TestSoakCatchesUnhealthyDevice(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	d.SetFaults(fakevdcm.Faults{UnhealthyAfterUpgrade: true})
	j := r.startAndDrive(r.job(Options{Strategy: StrategySingle, SoakSeconds: soak(1)}, idA))
	// NotReady with the new version: the restart phase keeps waiting until the timeout, or the soak fails.
	if j.State != JobFailed {
		t.Fatalf("job %s %+v", j.State, j.Targets[0])
	}
}

func TestHARollingBackupFirstThenGateThenMain(t *testing.T) {
	r := newRig(t, "V26.01.03")
	main := r.device(idA, "main", "g1", "main", true)
	backup := r.device(idB, "backup", "g1", "backup", false)
	j := r.startAndDrive(r.job(Options{Strategy: StrategyHARolling}, idA, idB))
	if j.State != JobPaused {
		t.Fatalf("job %s %s\n%s", j.State, j.Message, r.events(j.ID))
	}
	byID := map[string]Target{}
	for _, tg := range j.Targets {
		byID[tg.VDCMID] = tg
	}
	if byID[idB].State != TargetSucceeded || byID[idA].State != TargetGate || byID[idA].Phase != PhasePending {
		t.Fatalf("targets = %+v", j.Targets)
	}
	if _, inst := main.Counts(); inst != 0 {
		t.Fatal("the active main was touched before the switch-over")
	}

	// The switch-over fails: the main is still active. Continue checks again and pauses again.
	if _, err := r.s.Continue(context.Background(), r.admin, j.ID, ContinueRequest{}); err != nil {
		t.Fatal(err)
	}
	if j = r.drive(j.ID); j.State != JobPaused {
		t.Fatalf("after a failed switch-over the job is %s", j.State)
	}
	// Forcing needs the acknowledgement.
	if _, err := r.s.Continue(context.Background(), r.admin, j.ID, ContinueRequest{Force: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("force without acknowledgement: %v", err)
	}

	// The operator switches over: backup active, main standby.
	main.SetActive(false)
	backup.SetActive(true)
	if _, err := r.s.Continue(context.Background(), r.admin, j.ID, ContinueRequest{}); err != nil {
		t.Fatal(err)
	}
	j = r.drive(j.ID)
	if j.State != JobSucceeded || main.CurrentVersion() != "V26.01.03" || backup.CurrentVersion() != "V26.01.03" {
		t.Fatalf("job %s %s\n%s", j.State, j.Message, r.events(j.ID))
	}
}

func TestHAForcedContinueUpgradesActiveDevice(t *testing.T) {
	r := newRig(t, "")
	main := r.device(idA, "main", "g1", "main", true)
	r.device(idB, "backup", "g1", "backup", false)
	j := r.startAndDrive(r.job(Options{Strategy: StrategyHARolling}, idA, idB))
	if j.State != JobPaused {
		t.Fatalf("job %s", j.State)
	}
	if _, err := r.s.Continue(context.Background(), r.admin, j.ID, ContinueRequest{Force: true, AcknowledgeOnAir: true}); err != nil {
		t.Fatal(err)
	}
	if j = r.drive(j.ID); j.State != JobSucceeded || main.CurrentVersion() != "V26.01.03" {
		t.Fatalf("job %s %s", j.State, j.Message)
	}
	if !strings.Contains(r.events(j.ID), "forced") {
		t.Fatal("the forced upgrade is not in the log")
	}
}

func TestStopPolicySkipsTheRest(t *testing.T) {
	r := newRig(t, "")
	a := r.device(idA, "a", "", "standalone", true)
	b := r.device(idB, "b", "", "standalone", true)
	a.SetFaults(fakevdcm.Faults{InstallExitCode: 1})
	j := r.startAndDrive(r.job(Options{Strategy: StrategyRolling}, idA, idB))
	if j.State != JobFailed || j.Targets[1].State != TargetSkipped {
		t.Fatalf("job %s %+v", j.State, j.Targets)
	}
	if up, _ := b.Counts(); up != 0 {
		t.Fatal("the second device was touched after the first failed")
	}
}

func TestContinuePolicyGoesOnButSparesThePartner(t *testing.T) {
	r := newRig(t, "")
	r.device(idA, "main", "g1", "main", false) // standby main goes first
	bk := r.device(idB, "backup", "g1", "backup", true)
	r.device(idC, "solo", "", "standalone", true)
	r.devs[idA].SetFaults(fakevdcm.Faults{InstallExitCode: 2})
	j := r.startAndDrive(r.job(Options{Strategy: StrategyRolling, OnFailure: FailContinue}, idA, idB, idC))
	st := map[string]TargetState{}
	for _, tg := range j.Targets {
		st[tg.VDCMID] = tg.State
	}
	if j.State != JobFailed || st[idA] != TargetFailed || st[idB] != TargetSkipped || st[idC] != TargetSucceeded {
		t.Fatalf("job %s %v\n%s", j.State, st, r.events(j.ID))
	}
	if up, _ := bk.Counts(); up != 0 {
		t.Fatal("the partner of a failed device was upgraded")
	}
}

func TestBulkRunsAllAtOnce(t *testing.T) {
	r := newRig(t, "")
	r.device(idA, "a", "g1", "main", true)
	r.device(idB, "b", "g1", "backup", false)
	r.device(idC, "c", "", "standalone", true)
	j := r.startAndDrive(r.job(Options{Strategy: StrategyBulk, AcknowledgeOnAir: true}, idA, idB, idC))
	if j.State != JobSucceeded {
		t.Fatalf("job %s %s\n%s", j.State, j.Message, r.events(j.ID))
	}
	for _, tg := range j.Targets {
		if tg.Wave != 0 {
			t.Fatalf("bulk wave %d", tg.Wave)
		}
	}
}

func TestResumeNeverSendsTheInstallTwice(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	j := r.job(Options{Strategy: StrategySingle}, idA)
	ctx := context.Background()
	if _, err := r.s.RunPreflight(ctx, r.admin, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Start(ctx, r.admin, j.ID, StartRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	// A monitor crashed right after it recorded the install request (the device got it and is upgraded).
	j, _ = r.s.Job(ctx, j.ID)
	tg := j.Targets[0]
	now := time.Now()
	tg.Phase, tg.State, tg.PhaseSince, tg.VersionBefore, tg.StartedAt = PhaseInstall, TargetRunning, &now, "V26.01.01", &now
	_ = r.store.SaveTarget(ctx, j.ID, tg)
	_ = r.store.SaveTargetRun(ctx, j.ID, idA, TargetRun{InstallRequested: true})
	d.Version = "V26.01.03"
	started := time.Now()
	j.StartedAt = &started
	_ = r.store.SaveJob(ctx, j)

	j = r.drive(j.ID)
	if j.State != JobSucceeded {
		t.Fatalf("job %s %s\n%s", j.State, j.Message, r.events(j.ID))
	}
	if _, inst := d.Counts(); inst != 0 {
		t.Fatalf("the install request was sent again (%d)", inst)
	}
	if !strings.Contains(r.events(j.ID), "Resumed") {
		t.Fatal("the resume is not in the log")
	}
}

func TestCancelBeforeInstallLeavesDeviceUnchanged(t *testing.T) {
	r := newRig(t, "")
	d := r.device(idA, "a", "", "standalone", true)
	j := r.job(Options{Strategy: StrategySingle}, idA)
	ctx := context.Background()
	if _, err := r.s.RunPreflight(ctx, r.admin, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Start(ctx, r.admin, j.ID, StartRequest{Confirm: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Cancel(ctx, r.admin, j.ID); err != nil {
		t.Fatal(err)
	}
	j = r.drive(j.ID)
	if j.State != JobCancelled || j.Targets[0].State != TargetCancelled {
		t.Fatalf("job %s %+v", j.State, j.Targets[0])
	}
	if up, inst := d.Counts(); up+inst != 0 {
		t.Fatal("a cancelled job changed the device")
	}
}

func TestStartNeedsConfirmAndPassingPreflight(t *testing.T) {
	r := newRig(t, "")
	r.device(idA, "a", "", "standalone", true)
	ctx := context.Background()
	j := r.job(Options{Strategy: StrategySingle}, idA)
	if _, err := r.s.Start(ctx, r.admin, j.ID, StartRequest{Confirm: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("start without pre-flight: %v", err)
	}
	if _, err := r.s.RunPreflight(ctx, r.admin, j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.Start(ctx, r.admin, j.ID, StartRequest{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("start without confirm: %v", err)
	}
	// No privileged credential: the pre-flight blocks.
	r.reg.devs[idA].HasPrivPass = false
	j, _ = r.s.RunPreflight(ctx, r.admin, j.ID)
	if j.Preflight.OK {
		t.Fatal("pre-flight passed without a privileged credential")
	}
	if _, err := r.s.Start(ctx, r.admin, j.ID, StartRequest{Confirm: true}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("start with a failed pre-flight: %v", err)
	}
	if up, inst := r.devs[idA].Counts(); up+inst != 0 {
		t.Fatal("the pre-flight changed the device")
	}
}

func TestPreflightBlocksOnCriticalAlarmsAndDownPartner(t *testing.T) {
	r := newRig(t, "")
	r.device(idA, "main", "g1", "main", false)
	r.device(idB, "backup", "g1", "backup", true)
	r.reg.devs[idB].RESTState = "down"
	r.s.Facts = stubFacts{critical: 2}
	j := r.job(Options{Strategy: StrategyHARolling}, idA)
	j, err := r.s.RunPreflight(context.Background(), r.admin, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	fails := map[string]bool{}
	for _, c := range j.Preflight.Devices[0].Checks {
		if c.Status == CheckFail {
			fails[c.ID] = true
		}
	}
	if j.Preflight.OK || !fails[CheckAlarms] || !fails[CheckPartner] {
		t.Fatalf("pre-flight = %+v", j.Preflight.Devices[0].Checks)
	}
}

func TestSchedule(t *testing.T) {
	r := newRig(t, "")
	r.device(idA, "a", "", "standalone", true)
	ctx := context.Background()
	j := r.job(Options{Strategy: StrategySingle}, idA)
	_, _ = r.s.RunPreflight(ctx, r.admin, j.ID)
	at := time.Now().Add(time.Hour)
	j, err := r.s.Start(ctx, r.admin, j.ID, StartRequest{Confirm: true, StartAt: &at})
	if err != nil || j.State != JobScheduled {
		t.Fatalf("schedule: %s %v", j.State, err)
	}
	if ids, _ := r.store.Claim(ctx, "x", time.Now(), time.Minute); len(ids) != 0 {
		t.Fatal("a scheduled job was claimed before its time")
	}
	if ids, _ := r.store.Claim(ctx, "x", at.Add(time.Second), time.Minute); len(ids) != 1 {
		t.Fatal("a scheduled job was not claimed at its time")
	}
}

func TestSameVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"V26.01.02", "26.1.2", true}, {"V26.01.02", "26_01_02", true}, {"26.1.2-93", "V26.01.02", true},
		{"26.1.2-93", "26.1.2-90", false}, {"V26.01.01", "V26.01.02", false}, {"", "", false},
	} {
		if got := SameVersion(c.a, c.b); got != c.want {
			t.Errorf("SameVersion(%q,%q) = %v", c.a, c.b, got)
		}
	}
}

func TestPreflightDiskFromHostMetrics(t *testing.T) {
	r := newRig(t, "")
	r.device(idA, "a", "", "standalone", true)
	size := r.pkg.Size
	for _, c := range []struct {
		free int64
		want CheckStatus
	}{{0, CheckUnknown}, {size - 1, CheckFail}, {size + 1, CheckWarn}, {3 * size, CheckPass}} {
		r.s.Facts = stubFacts{diskFree: c.free}
		j := r.job(Options{Strategy: StrategySingle}, idA)
		j, err := r.s.RunPreflight(context.Background(), r.admin, j.ID)
		if err != nil {
			t.Fatal(err)
		}
		var got CheckStatus
		for _, ck := range j.Preflight.Devices[0].Checks {
			if ck.ID == CheckDisk {
				got = ck.Status
			}
		}
		if got != c.want {
			t.Errorf("free %d: disk check %s, want %s", c.free, got, c.want)
		}
		_, _ = r.s.Cancel(context.Background(), r.admin, j.ID)
	}
}
