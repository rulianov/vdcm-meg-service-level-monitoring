package upgrade

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/registry"
)

// The engine drives running jobs (docs/DESIGN_VDCM_UPGRADE.md §4). Every step is written to the
// database before and after it, so that a monitor that restarts picks a job up where it stopped:
// Run claims running jobs whose lease has expired. A device is a state machine over the phases of
// model.go; a job runs its waves in order, the devices of one wave at the same time.

const (
	leaseFor      = 2 * time.Minute
	claimEvery    = 5 * time.Second
	maxUploadTry  = 3
	uploadTimeout = 3 * time.Hour
)

func (s *Service) owner() string {
	s.once.Do(func() {
		if s.Owner == "" {
			b := make([]byte, 6)
			_, _ = rand.Read(b)
			s.Owner = "monitor-" + hex.EncodeToString(b)
		}
	})
	return s.Owner
}

// Run drives the jobs until ctx ends.
func (s *Service) Run(ctx context.Context) {
	t := time.NewTicker(claimEvery)
	defer t.Stop()
	for {
		s.claimOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// claimOnce takes the jobs that should run now and starts the ones this process does not drive yet.
func (s *Service) claimOnce(ctx context.Context) {
	ids, err := s.Store.Claim(ctx, s.owner(), s.now(), leaseFor)
	if err != nil {
		if ctx.Err() == nil {
			s.log().Warn("upgrade: claiming jobs failed", "error", err.Error())
		}
		return
	}
	for _, id := range ids {
		if _, busy := s.running.LoadOrStore(id, struct{}{}); busy {
			continue
		}
		go func() {
			defer s.running.Delete(id)
			s.Drive(ctx, id)
		}()
	}
}

// Drive runs one job until it finishes, pauses or ctx ends. It is exported for tests; Run calls it.
func (s *Service) Drive(ctx context.Context, id string) {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	go s.keepLease(ctx, id, stop)
	defer func() { _ = s.Store.Release(context.WithoutCancel(ctx), id, s.owner()) }()

	j, err := s.Job(ctx, id)
	if err != nil {
		s.log().Warn("upgrade: job cannot be read", "job", id, "error", err.Error())
		return
	}
	if j.State != JobRunning {
		return
	}
	if j.StartedAt == nil {
		now := s.now()
		j.StartedAt = &now
		_ = s.Store.SaveJob(ctx, j)
		s.event(ctx, j.ID, "", "info", "Running.")
		s.startMute(ctx, j)
	} else if j.CurrentWave > 0 || anyStarted(j) {
		s.event(ctx, j.ID, "", "info", "Resumed by "+s.owner()+".")
	}
	waves := 0
	for _, t := range j.Targets {
		waves = max(waves, t.Wave+1)
	}
	for wave := j.CurrentWave; wave < waves; wave++ {
		if ctx.Err() != nil {
			return
		}
		if cancelled, _ := s.Store.CancelRequested(ctx, j.ID); cancelled && !waveStarted(j, wave) {
			s.cancelRest(ctx, &j, "Cancelled before this device was started.")
			s.event(ctx, j.ID, "", "warning", "Cancelled.")
			s.finish(ctx, j)
			return
		}
		if paused := s.gate(ctx, &j, wave); paused {
			return
		}
		s.runWave(ctx, &j, wave)
		if ctx.Err() != nil {
			return // the lease is lost or the monitor stops: another run resumes the wave
		}
		j, err = s.Job(ctx, id)
		if err != nil {
			return
		}
		if s.afterWave(ctx, &j, wave) {
			s.finish(ctx, j)
			return
		}
		j.CurrentWave = wave + 1
		if err := s.Store.SaveJob(ctx, j); err != nil {
			return
		}
	}
	s.finish(ctx, j)
}

func anyStarted(j Job) bool {
	for _, t := range j.Targets {
		if t.Phase != PhasePending {
			return true
		}
	}
	return false
}

func waveStarted(j Job, wave int) bool {
	for _, t := range j.Targets {
		if t.Wave == wave && t.Phase != PhasePending {
			return true
		}
	}
	return false
}

func (s *Service) keepLease(ctx context.Context, id string, stop context.CancelFunc) {
	t := time.NewTicker(leaseFor / 3)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			ok, err := s.Store.Renew(ctx, id, s.owner(), s.now().Add(leaseFor))
			if err == nil && !ok {
				s.log().Warn("upgrade: lease of the job lost; stopping here", "job", id)
				stop()
				return
			}
		}
	}
}

// gate pauses the job before a wave whose devices are still the active ones of their pair (the
// switch-over gate). It reads each gated device live; a device that cannot be read counts as active.
func (s *Service) gate(ctx context.Context, j *Job, wave int) bool {
	var blocked []string
	for i := range j.Targets {
		t := &j.Targets[i]
		if t.Wave != wave || !t.NeedsSwitchover || t.Phase != PhasePending || t.State.final() {
			continue
		}
		run, err := s.Store.TargetRun(ctx, j.ID, t.VDCMID)
		if err == nil && run.GateOverride {
			s.event(ctx, j.ID, t.VDCMID, "warning", t.Name+": upgraded while active (forced); its services go through a failover.")
			continue
		}
		active, why := s.isActive(ctx, t.VDCMID)
		if !active {
			if t.State == TargetGate {
				t.State, t.Message = TargetWaiting, ""
				_ = s.Store.SaveTarget(ctx, j.ID, *t)
			}
			s.event(ctx, j.ID, t.VDCMID, "info", t.Name+" is standby now; switch-over confirmed.")
			continue
		}
		t.State, t.Message = TargetGate, why
		_ = s.Store.SaveTarget(ctx, j.ID, *t)
		blocked = append(blocked, t.Name)
	}
	if len(blocked) == 0 {
		return false
	}
	j.State = JobPaused
	j.Message = "Waiting for the switch-over: " + strings.Join(blocked, ", ") + " still carry the services. Switch them to the partner (already upgraded), then press Continue."
	_ = s.Store.SaveJob(ctx, *j)
	s.event(ctx, j.ID, "", "warning", j.Message)
	return true
}

func (s *Service) isActive(ctx context.Context, vdcmID string) (bool, string) {
	v, err := s.Registry.Get(ctx, vdcmID)
	if err != nil || v == nil {
		return true, "The device is not in the registry."
	}
	up, err := s.Upgraders(ctx, v)
	if err != nil {
		return true, "The privileged session cannot be opened: " + err.Error()
	}
	defer up.Close()
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ns, err := up.NodeStatus(rctx)
	if err != nil {
		return true, "Its HA state cannot be read (" + errText(err) + "), so it is treated as active."
	}
	if ns.Active {
		return true, "The device is ACTIVE (nodeActiveState " + ns.ActiveState + ")."
	}
	return false, ""
}

// runWave runs the unfinished devices of a wave at the same time and waits for all of them.
func (s *Service) runWave(ctx context.Context, j *Job, wave int) {
	var wg sync.WaitGroup
	for _, t := range j.Targets {
		if t.Wave != wave || t.State.final() {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.runTarget(ctx, *j, t)
		}()
	}
	wg.Wait()
}

// afterWave applies the failure policy; it returns true when the job ends here.
func (s *Service) afterWave(ctx context.Context, j *Job, wave int) bool {
	failedGroups := map[string]bool{}
	failed := 0
	for _, t := range j.Targets {
		if t.Wave <= wave && t.State == TargetFailed {
			failed++
			if t.HAGroupID != "" {
				failedGroups[t.HAGroupID] = true
			}
		}
	}
	if cancelled, _ := s.Store.CancelRequested(ctx, j.ID); cancelled {
		s.cancelRest(ctx, j, "Cancelled.")
		s.event(ctx, j.ID, "", "warning", "Cancelled.")
		return true
	}
	if failed == 0 {
		return false
	}
	now := s.now()
	if j.Options.OnFailure != FailContinue {
		for i := range j.Targets {
			t := &j.Targets[i]
			if !t.State.final() {
				t.State, t.Message, t.FinishedAt = TargetSkipped, "Not started: the job stopped at the first failed device.", &now
				_ = s.Store.SaveTarget(ctx, j.ID, *t)
			}
		}
		return true
	}
	// Continue with the others, but never upgrade the partner of a device that failed: it carries
	// the services now.
	for i := range j.Targets {
		t := &j.Targets[i]
		if t.Wave > wave && !t.State.final() && failedGroups[t.HAGroupID] {
			t.State, t.Message, t.FinishedAt = TargetSkipped, "Not started: the other device of its pair failed its upgrade and keeps the services.", &now
			_ = s.Store.SaveTarget(ctx, j.ID, *t)
			s.event(ctx, j.ID, t.VDCMID, "warning", t.Name+" skipped: its partner failed.")
		}
	}
	return false
}

func (s *Service) finish(ctx context.Context, j Job) {
	if j.State.Final() {
		s.endMute(ctx, j.ID)
		return
	}
	var ok, failed, skipped int
	for _, t := range j.Targets {
		switch t.State {
		case TargetSucceeded:
			ok++
		case TargetFailed:
			failed++
		case TargetSkipped, TargetCancelled:
			skipped++
		}
	}
	now := s.now()
	j.FinishedAt = &now
	switch {
	case failed > 0:
		j.State = JobFailed
		j.Message = fmt.Sprintf("%d of %d device(s) failed, %d upgraded, %d not done.", failed, len(j.Targets), ok, skipped)
	default:
		j.State = JobSucceeded
		j.Message = fmt.Sprintf("%d device(s) upgraded.", ok)
		if skipped > 0 {
			j.Message += fmt.Sprintf(" %d not done.", skipped)
		}
	}
	_ = s.Store.SaveJob(ctx, j)
	level := "info"
	if j.State == JobFailed {
		level = "error"
	}
	s.event(ctx, j.ID, "", level, "Finished: "+j.Message)
	s.record(ctx, nil, AuditJobFinish, j.ID, nil, map[string]any{"state": j.State, "message": j.Message})
	s.endMute(ctx, j.ID)
}

// ---- one device ------------------------------------------------------------------

type targetRun struct {
	s   *Service
	j   Job
	t   Target
	run TargetRun
	up  DeviceUpgrader
}

func (r *targetRun) save(ctx context.Context) {
	if err := r.s.Store.SaveTarget(context.WithoutCancel(ctx), r.j.ID, r.t); err != nil {
		r.s.log().Warn("upgrade: target not saved", "job", r.j.ID, "vdcm", r.t.VDCMID, "error", err.Error())
	}
}

func (r *targetRun) saveRun(ctx context.Context) error {
	return r.s.Store.SaveTargetRun(context.WithoutCancel(ctx), r.j.ID, r.t.VDCMID, r.run)
}

func (r *targetRun) phase(ctx context.Context, p Phase, msg string) {
	now := r.s.now()
	r.t.Phase, r.t.PhaseSince, r.t.Progress, r.t.Message = p, &now, 0, msg
	r.save(ctx)
	if msg != "" {
		r.event(ctx, "info", msg)
	}
}

func (r *targetRun) event(ctx context.Context, level, msg string) {
	r.s.event(context.WithoutCancel(ctx), r.j.ID, r.t.VDCMID, level, r.t.Name+": "+msg)
}

func (r *targetRun) end(ctx context.Context, st TargetState, msg string) {
	now := r.s.now()
	r.t.State, r.t.Message, r.t.FinishedAt = st, msg, &now
	r.save(ctx)
	level := "info"
	switch st {
	case TargetFailed:
		level = "error"
	case TargetCancelled, TargetSkipped:
		level = "warning"
	}
	r.event(ctx, level, msg)
	r.s.record(context.WithoutCancel(ctx), nil, AuditDevice, r.t.MgmtHost,
		map[string]any{"job": r.j.ID, "version": r.t.VersionBefore},
		map[string]any{"job": r.j.ID, "state": st, "phase": r.t.Phase, "version": r.t.VersionAfter, "message": msg})
}

func (r *targetRun) fail(ctx context.Context, msg string) { r.end(ctx, TargetFailed, msg) }

func (s *Service) runTarget(ctx context.Context, j Job, t Target) {
	r := &targetRun{s: s, j: j, t: t}
	run, err := s.Store.TargetRun(ctx, j.ID, t.VDCMID)
	if err != nil {
		return
	}
	r.run = run
	v, err := s.Registry.Get(ctx, t.VDCMID)
	if err != nil || v == nil {
		r.fail(ctx, "The device is no longer in the registry.")
		return
	}
	up, err := s.Upgraders(ctx, v)
	if err != nil {
		r.fail(ctx, "The privileged session cannot be opened: "+err.Error())
		return
	}
	defer up.Close()
	r.up = up
	if r.t.State != TargetRunning {
		now := s.now()
		r.t.State, r.t.StartedAt = TargetRunning, &now
		r.save(ctx)
	}
	for !r.t.State.final() {
		if ctx.Err() != nil {
			return
		}
		if cancelled, _ := s.Store.CancelRequested(ctx, j.ID); cancelled && !r.run.InstallRequested {
			r.cleanupDevice(ctx)
			r.end(ctx, TargetCancelled, "Cancelled before the installation started; the device was not changed (any uploaded installer was deleted).")
			return
		}
		switch r.t.Phase {
		case PhasePending:
			r.phase(ctx, PhasePreflight, "Starting.")
		case PhasePreflight:
			r.stepPreflight(ctx)
		case PhaseBackup:
			r.stepBackup(ctx, v)
		case PhaseUpload:
			r.stepUpload(ctx)
		case PhaseInstall:
			r.stepInstall(ctx)
		case PhaseRestart:
			r.stepRestart(ctx)
		case PhaseVerify:
			r.stepVerify(ctx)
		case PhaseSoak:
			r.stepSoak(ctx)
		case PhaseCleanup:
			r.stepCleanup(ctx)
		case PhaseDone:
			r.end(ctx, TargetSucceeded, fmt.Sprintf("Upgraded %s → %s.", r.t.VersionBefore, r.t.VersionAfter))
		default:
			r.fail(ctx, "Unknown phase "+string(r.t.Phase)+".")
		}
	}
}

func (r *targetRun) pkg() *Package { return r.j.Package }

func (r *targetRun) stepPreflight(ctx context.Context) {
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	state, err := r.up.AppState(rctx)
	if err != nil || state != "Ready" {
		r.fail(ctx, "The device is not Ready before the upgrade ("+orText(state, err)+"); nothing was changed.")
		return
	}
	ver, err := r.up.Versions(rctx)
	if err != nil {
		r.fail(ctx, "The version cannot be read: "+errText(err)+"; nothing was changed.")
		return
	}
	r.t.VersionBefore = ver.Package
	if p := r.pkg(); p != nil && p.Version != "" && SameVersion(ver.Package, p.Version) {
		r.t.VersionAfter = ver.Package
		r.end(ctx, TargetSkipped, "Already runs "+ver.Package+"; nothing to do.")
		return
	}
	r.phase(ctx, PhaseBackup, "Version "+ver.Package+"; pulling the settings backup.")
}

func orText(state string, err error) string {
	if err != nil {
		return errText(err)
	}
	return "appState " + state
}

// stepBackup pulls the settings backup; no upgrade goes ahead without one.
func (r *targetRun) stepBackup(ctx context.Context, v *registry.VDCM) {
	b, err := r.s.pullBackup(ctx, r.up, v, r.j.ID, "upgrade:"+r.j.StartedBy)
	if err != nil {
		r.fail(ctx, err.Error()+"; the upgrade does not go ahead without a backup. Nothing was changed.")
		return
	}
	r.t.BackupID = b.ID
	r.phase(ctx, PhaseUpload, fmt.Sprintf("Settings backup %s stored (%d bytes, SHA-256 %s…).", b.FileName, b.Size, b.SHA256[:12]))
}

func (r *targetRun) stepUpload(ctx context.Context) {
	p := r.pkg()
	if p == nil || p.State != PackageReady {
		r.fail(ctx, "The package is not available on the monitor any more.")
		return
	}
	// The repository holds one installer: delete what is there (and a partial upload of an earlier try).
	lctx, cancel := context.WithTimeout(ctx, time.Minute)
	ins, err := r.up.Installers(lctx)
	cancel()
	if err != nil {
		r.fail(ctx, "The installer repository cannot be read: "+errText(err))
		return
	}
	for _, in := range ins {
		dctx, cancel := context.WithTimeout(ctx, time.Minute)
		err := r.up.DeleteInstaller(dctx, in.ID)
		cancel()
		if err != nil {
			r.fail(ctx, "The old installer "+in.Name+" cannot be deleted: "+errText(err))
			return
		}
		r.event(ctx, "info", "Deleted the installer "+in.Name+" from the device.")
	}
	if r.run.UploadAttempts >= maxUploadTry {
		r.fail(ctx, fmt.Sprintf("The upload failed %d times; the device holds no partial file.", r.run.UploadAttempts))
		return
	}
	r.run.UploadAttempts++
	if err := r.saveRun(ctx); err != nil {
		return
	}
	fh, err := r.s.Files.Open(p.ID)
	if err != nil {
		r.fail(ctx, "The package file cannot be opened on the monitor: "+err.Error())
		return
	}
	defer fh.Close()
	r.t.Message = fmt.Sprintf("Uploading %s (%s), attempt %d of %d.", p.FileName, gb(p.Size), r.run.UploadAttempts, maxUploadTry)
	r.save(ctx)
	r.event(ctx, "info", r.t.Message)

	var sent atomic.Int64
	body := &countingReader{r: fh, n: &sent}
	done := make(chan struct{})
	var progress sync.WaitGroup
	progress.Add(1)
	go func() { // progress, every few seconds
		defer progress.Done()
		tk := time.NewTicker(r.s.followPoll())
		defer tk.Stop()
		last := -1
		for {
			select {
			case <-done:
				return
			case <-tk.C:
				pct := int(sent.Load() * 100 / max(p.Size, 1))
				if pct != last {
					last = pct
					tt := r.t
					tt.Progress = pct
					_ = r.s.Store.SaveTarget(context.WithoutCancel(ctx), r.j.ID, tt)
				}
			}
		}
	}()
	uctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	res, err := r.up.UploadInstaller(uctx, p.FileName, body, p.Size)
	cancel()
	close(done)
	progress.Wait() // no stale progress write may land after the next state
	if err != nil {
		if ctx.Err() != nil {
			return
		}
		r.event(ctx, "warning", "The upload failed after "+gb(sent.Load())+": "+errText(err)+".")
		var se *vdcm.StatusError
		if errors.As(err, &se) && se.Status >= 400 && se.Status < 500 && se.Status != 401 {
			// The device refused the file (a full disk, a wrong product): sending it again does not help.
			r.removePartial(ctx, p.FileName)
			r.fail(ctx, "The device refused the upload: "+errText(err)+". The partial file was removed.")
			return
		}
		r.removePartial(ctx, p.FileName)
		sleep(ctx, r.s.poll())
		return // the loop comes back to the upload phase for the next attempt
	}
	r.t.DevicePackage, r.t.Progress = res.ID, 100
	r.phase(ctx, PhaseInstall, "Uploaded; starting the installation.")
}

func (r *targetRun) removePartial(ctx context.Context, name string) {
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	ins, err := r.up.Installers(dctx)
	if err != nil {
		return
	}
	for _, in := range ins {
		if in.Name == name {
			_ = r.up.DeleteInstaller(dctx, in.ID)
		}
	}
}

type countingReader struct {
	r interface{ Read([]byte) (int, error) }
	n *atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	k, err := c.r.Read(p)
	c.n.Add(int64(k))
	return k, err
}

func (r *targetRun) stepInstall(ctx context.Context) {
	if !r.run.InstallRequested {
		lctx, cancel := context.WithTimeout(ctx, time.Minute)
		ins, err := r.up.Installers(lctx)
		cancel()
		if err != nil {
			r.fail(ctx, "The installer repository cannot be read: "+errText(err)+". The installation was not started.")
			return
		}
		var in *vdcm.Installer
		for i := range ins {
			if ins[i].ID == r.t.DevicePackage {
				in = &ins[i]
			}
		}
		if in == nil {
			r.fail(ctx, "The uploaded installer is no longer on the device. The installation was not started.")
			return
		}
		// Written before the request: a monitor that restarts after this point never sends it again.
		r.run.InstallRequested = true
		if err := r.saveRun(ctx); err != nil {
			r.fail(ctx, "The job state cannot be saved; the installation was not started.")
			return
		}
		sctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		follow, err := r.up.StartInstall(sctx, *in, false)
		cancel()
		if err != nil {
			var se *vdcm.StatusError
			if errors.As(err, &se) {
				r.fail(ctx, "The device refused to start the installation: "+errText(err)+".")
				return
			}
			// No answer: the request may or may not have arrived. Watch the device instead.
			r.event(ctx, "warning", "No answer to the install request ("+errText(err)+"); watching the device.")
			r.phase(ctx, PhaseRestart, "Waiting for the device to restart with the new version.")
			return
		}
		r.event(ctx, "info", "Installation started.")
		if follow != "" {
			if u, err := r.up.FollowURLFor(follow); err == nil {
				r.run.FollowURL = u
			} else {
				r.event(ctx, "warning", "The device gave a progress URL the monitor does not call ("+follow+"); watching the device instead.")
			}
		}
		_ = r.saveRun(ctx)
	}
	if r.run.FollowURL == "" {
		r.phase(ctx, PhaseRestart, "Waiting for the device to restart with the new version.")
		return
	}
	r.follow(ctx)
}

// follow reads the installer's progress until it reports an exit code or stays silent.
func (r *targetRun) follow(ctx context.Context) {
	next := r.run.FollowURL
	lastOK := r.s.now()
	var lastInfo string
	for ctx.Err() == nil {
		fctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		st, err := r.up.FollowStatus(fctx, next)
		cancel()
		switch {
		case err != nil:
			if r.s.now().Sub(lastOK) > r.s.followSilence() {
				r.event(ctx, "warning", "The progress URL does not answer ("+errText(err)+"); watching the device instead.")
				r.phase(ctx, PhaseRestart, "Waiting for the device to restart with the new version.")
				return
			}
		default:
			lastOK = r.s.now()
			for _, step := range st.Steps {
				if step.Info != "" && step.Info != lastInfo {
					lastInfo = step.Info
					r.event(ctx, "info", "installer: "+step.Info)
				}
			}
			if st.ExitCode != nil {
				if *st.ExitCode != 0 {
					r.fail(ctx, fmt.Sprintf("The installer ended with exit code %d: %s", *st.ExitCode, orDash(lastInfo)))
					return
				}
				r.t.Progress = 100
				r.phase(ctx, PhaseRestart, "Installer finished (exit code 0); waiting for the device to come back.")
				return
			}
			if st.Progress != r.t.Progress || st.RemainingSeconds > 0 {
				r.t.Progress = st.Progress
				if st.RemainingSeconds > 0 {
					r.t.Message = fmt.Sprintf("Installing, about %d s left.", st.RemainingSeconds)
				}
				r.save(ctx)
			}
			if st.Next == "" {
				r.phase(ctx, PhaseRestart, "The installer stopped reporting; waiting for the device to come back.")
				return
			}
			next = st.Next
			if u, err := r.up.FollowURLFor(next); err == nil {
				next = u
			}
		}
		if !sleep(ctx, r.s.followPoll()) {
			return
		}
	}
}

func orDash(s string) string {
	if s == "" {
		return "no detail given"
	}
	return s
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// stepRestart waits until the device is Ready with a version other than before.
func (r *targetRun) stepRestart(ctx context.Context) {
	since := r.s.now()
	if r.t.PhaseSince != nil {
		since = *r.t.PhaseSince
	}
	deadline := since.Add(r.j.Options.rebootTimeout())
	var (
		sawDown    bool
		readySince time.Time
		lastErr    string
	)
	for ctx.Err() == nil {
		rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		state, err := r.up.AppState(rctx)
		var ver vdcm.Versions
		if err == nil && state == "Ready" {
			ver, err = r.up.Versions(rctx)
		}
		cancel()
		now := r.s.now()
		switch {
		case err != nil || state != "Ready":
			sawDown, readySince = true, time.Time{}
			lastErr = orText(state, err)
		case !SameVersion(ver.Package, r.t.VersionBefore):
			r.t.VersionAfter = ver.Package
			r.phase(ctx, PhaseVerify, "Back and Ready with "+ver.Package+".")
			return
		default:
			if readySince.IsZero() {
				readySince = now
			}
			if sawDown || now.Sub(readySince) >= r.s.versionGrace() {
				r.t.VersionAfter = ver.Package
				r.fail(ctx, "The device is Ready but still runs "+ver.Package+": the version did not change. Settings backup "+r.t.BackupID+" is kept.")
				return
			}
		}
		if now.After(deadline) {
			r.fail(ctx, fmt.Sprintf("The device did not come back within %s (last: %s). Check it on its console; the settings backup is kept.", r.j.Options.rebootTimeout(), orDash(lastErr)))
			return
		}
		if !sleep(ctx, r.s.poll()) {
			return
		}
	}
}

func (r *targetRun) stepVerify(ctx context.Context) {
	if p := r.pkg(); p != nil && p.Version != "" && !SameVersion(r.t.VersionAfter, p.Version) {
		r.fail(ctx, "The device runs "+r.t.VersionAfter+", but the package was given as "+p.Version+".")
		return
	}
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	_, err := r.up.NodeStatus(rctx)
	cancel()
	if err != nil {
		r.fail(ctx, "The device is back but its node status cannot be read: "+errText(err)+".")
		return
	}
	soak := r.j.Options.soak()
	r.phase(ctx, PhaseSoak, fmt.Sprintf("Version verified; watching it for %s.", soak))
}

// stepSoak keeps reading the device for the soak time; two failed reads in a row fail the device.
func (r *targetRun) stepSoak(ctx context.Context) {
	since := r.s.now()
	if r.t.PhaseSince != nil {
		since = *r.t.PhaseSince
	}
	until := since.Add(r.j.Options.soak())
	misses := 0
	for ctx.Err() == nil && r.s.now().Before(until) {
		rctx, cancel := context.WithTimeout(ctx, 20*time.Second)
		state, err := r.up.AppState(rctx)
		cancel()
		if err != nil || state != "Ready" {
			misses++
			if misses >= 2 {
				r.fail(ctx, "The device became unhealthy during the soak ("+orText(state, err)+").")
				return
			}
		} else {
			misses = 0
		}
		if !sleep(ctx, min(r.s.poll(), max(until.Sub(r.s.now()), time.Millisecond))) {
			return
		}
	}
	if ctx.Err() != nil {
		return
	}
	r.phase(ctx, PhaseCleanup, "Soak passed.")
}

func (r *targetRun) stepCleanup(ctx context.Context) {
	if r.j.Options.cleanupDevice() {
		r.cleanupDevice(ctx)
	}
	r.t.Progress = 100
	r.t.Phase = PhaseDone
	r.save(ctx)
}

// cleanupDevice deletes the installer this job uploaded; a failure is only a warning.
func (r *targetRun) cleanupDevice(ctx context.Context) {
	if r.t.DevicePackage == "" {
		return
	}
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
	defer cancel()
	if err := r.up.DeleteInstaller(dctx, r.t.DevicePackage); err != nil {
		r.event(ctx, "warning", "The installer could not be deleted from the device: "+errText(err)+". Delete it from the Upgrade tab.")
		return
	}
	r.event(ctx, "info", "Deleted the installer from the device.")
	r.t.DevicePackage = ""
	r.save(ctx)
}

// ---- alarm muting -------------------------------------------------------------------

func (s *Service) setMute(ctx context.Context, jobID string, mute bool) error {
	return s.Store.SaveMute(ctx, jobID, mute, "")
}

// startMute opens a maintenance window over the job's devices when the job asked for it.
func (s *Service) startMute(ctx context.Context, j Job) {
	mute, win, err := s.Store.Mute(ctx, j.ID)
	if err != nil || !mute || win != "" || s.Windows == nil {
		return
	}
	ids := make([]string, 0, len(j.Targets))
	for _, t := range j.Targets {
		ids = append(ids, t.VDCMID)
	}
	waves := 0
	for _, t := range j.Targets {
		waves = max(waves, t.Wave+1)
	}
	// Long enough for every wave at its worst; ended when the job ends.
	per := j.Options.rebootTimeout() + j.Options.soak() + uploadTimeout/3
	now := s.now()
	w, err := s.Windows.Create(ctx, maintenance.Window{
		Scope: maintenance.Scope{VDCMIDs: ids, ServiceIDs: []string{}, HAGroupIDs: []string{}, Tags: []string{}},
		Start: now, End: now.Add(time.Duration(waves) * per), TZ: "UTC",
		Reason: "Software upgrade " + j.Name + " (job " + j.ID + ")", CreatedBy: "upgrade:" + j.StartedBy,
	})
	if err != nil {
		s.event(ctx, j.ID, "", "warning", "The maintenance window that mutes the alarms could not be created: "+err.Error())
		return
	}
	_ = s.Store.SaveMute(ctx, j.ID, true, w.ID)
	s.event(ctx, j.ID, "", "info", "Alarms of the job's devices are muted by maintenance window "+w.ID+" until the job ends.")
}

// endMute closes the job's maintenance window five minutes from now (alarms of the restart settle).
func (s *Service) endMute(ctx context.Context, jobID string) {
	ctx = context.WithoutCancel(ctx)
	_, win, err := s.Store.Mute(ctx, jobID)
	if err != nil || win == "" || s.Windows == nil {
		return
	}
	w, err := s.Windows.Get(ctx, win)
	if err != nil {
		return
	}
	end := s.now().Add(5 * time.Minute)
	if w.End.After(end) {
		w.End = end
		if _, err := s.Windows.Update(ctx, w); err == nil {
			s.event(ctx, jobID, "", "info", "The maintenance window ends at "+end.UTC().Format(time.RFC3339)+".")
		}
	}
}
