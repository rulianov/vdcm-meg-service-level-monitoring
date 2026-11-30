package upgrade

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/registry"
)

// Audit-log actions.
const (
	AuditPackageUpload = "upgrade.package_upload"
	AuditPackageDelete = "upgrade.package_delete"
	AuditJobCreate     = "upgrade.job_create"
	AuditPreflight     = "upgrade.preflight"
	AuditJobStart      = "upgrade.job_start"
	AuditJobContinue   = "upgrade.job_continue"
	AuditJobCancel     = "upgrade.job_cancel"
	AuditJobFinish     = "upgrade.job_finish"
	AuditDevice        = "upgrade.device"
	AuditBackup        = "upgrade.backup"
	AuditBackupGet     = "upgrade.backup_download"
)

// DeviceUpgrader is the privileged session with one device (vdcm.Upgrader implements it).
type DeviceUpgrader interface {
	Versions(ctx context.Context) (vdcm.Versions, error)
	AppState(ctx context.Context) (string, error)
	NodeStatus(ctx context.Context) (vdcm.NodeStatus, error)
	SettingsBackup(ctx context.Context, includeIdentity bool) ([]byte, error)
	Installers(ctx context.Context) ([]vdcm.Installer, error)
	DeleteInstaller(ctx context.Context, id string) error
	UploadInstaller(ctx context.Context, name string, body io.Reader, size int64) (vdcm.UploadResult, error)
	StartInstall(ctx context.Context, in vdcm.Installer, osUpdate bool) (string, error)
	FollowURLFor(raw string) (string, error)
	FollowStatus(ctx context.Context, url string) (vdcm.InstallStatus, error)
	Close()
}

// UpgraderSource opens the privileged session of a device; it fails when no privileged credential
// is stored (nothing then falls back to the read credential).
type UpgraderSource func(ctx context.Context, v *registry.VDCM) (DeviceUpgrader, error)

// Windows creates and ends the maintenance window that mutes the alarms of a running job.
type Windows interface {
	Create(ctx context.Context, w maintenance.Window) (maintenance.Window, error)
	Get(ctx context.Context, id string) (maintenance.Window, error)
	Update(ctx context.Context, w maintenance.Window) (maintenance.Window, error)
}

// Service is the upgrade feature: packages, plans, pre-flight, jobs and the engine (engine.go).
type Service struct {
	Store     Store
	Files     *Files
	Registry  Registry
	Facts     Facts
	Upgraders UpgraderSource
	Windows   Windows // nil: no alarm muting
	// Record writes an audit-log entry (auth.Service.Audit); nil disables it.
	Record func(ctx context.Context, p *auth.Principal, action, target string, before, after any)
	Clock  clock.Clock
	Log    *slog.Logger

	// Poll paces the reads of a device during the restart and the soak (default 10 s); FollowPoll the
	// reads of the installer's progress (default 2 s). Tests shorten them.
	Poll       time.Duration
	FollowPoll time.Duration
	// FollowSilence is how long the progress URL may stay silent before the engine stops reading it
	// and watches the device instead (default 3 min; the documentation allows two minutes).
	FollowSilence time.Duration
	// VersionGrace is how long a device may be back with the old version before the upgrade is
	// called failed (default 10 min).
	VersionGrace time.Duration
	// PreflightMaxAge is how old a pre-flight may be when the job starts (default 30 min).
	PreflightMaxAge time.Duration
	// KeepBackups is how many settings backups are kept per device (default 20).
	KeepBackups int
	// Owner names this process in the job lease (default a random id).
	Owner string

	once    sync.Once
	running sync.Map // job id -> struct{}: the jobs this process drives
}

func (s *Service) now() time.Time {
	if s.Clock != nil {
		return s.Clock.Now()
	}
	return time.Now()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Service) poll() time.Duration       { return durOr(s.Poll, 10*time.Second) }
func (s *Service) followPoll() time.Duration { return durOr(s.FollowPoll, 2*time.Second) }
func (s *Service) followSilence() time.Duration {
	return durOr(s.FollowSilence, 3*time.Minute)
}
func (s *Service) versionGrace() time.Duration    { return durOr(s.VersionGrace, 10*time.Minute) }
func (s *Service) preflightMaxAge() time.Duration { return durOr(s.PreflightMaxAge, 30*time.Minute) }

func durOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

func (s *Service) record(ctx context.Context, p *auth.Principal, action, target string, before, after any) {
	if s.Record != nil {
		s.Record(ctx, p, action, target, before, after)
	}
}

func actor(p *auth.Principal) string {
	if p == nil {
		return "system"
	}
	return p.Username
}

// ---- packages -----------------------------------------------------------------

// PackageRequest is the body of POST /upgrade/packages.
type PackageRequest struct {
	FileName string `json:"fileName"`
	Size     int64  `json:"sizeBytes"`
	SHA256   string `json:"sha256"`
	Version  string `json:"version"`
}

var hexSHA = regexp.MustCompile(`^[0-9a-f]{64}$`)

// CreatePackage registers a new upload and makes its empty files.
func (s *Service) CreatePackage(ctx context.Context, p *auth.Principal, req PackageRequest) (Package, error) {
	req.FileName = strings.TrimSpace(req.FileName)
	req.SHA256 = strings.ToLower(strings.TrimSpace(req.SHA256))
	req.Version = strings.TrimSpace(req.Version)
	switch {
	case !vdcm.ValidInstallerName(req.FileName):
		return Package{}, &InvalidError{"fileName", "the device takes a .zip installer with a plain file name (letters, digits, . _ + -)"}
	case req.Size <= 0:
		return Package{}, &InvalidError{"sizeBytes", "the size must be positive"}
	case req.SHA256 != "" && !hexSHA.MatchString(req.SHA256):
		return Package{}, &InvalidError{"sha256", "a SHA-256 is 64 hexadecimal characters"}
	case len(req.Version) > 64:
		return Package{}, &InvalidError{"version", "at most 64 characters"}
	}
	if err := s.Files.CheckRoom(req.Size, 0); err != nil {
		if errors.Is(err, ErrTooLarge) {
			return Package{}, &InvalidError{"sizeBytes", err.Error()}
		}
		return Package{}, err
	}
	pkg, err := s.Store.CreatePackage(ctx, Package{FileName: req.FileName, Size: req.Size, ExpectedSHA256: req.SHA256, Version: req.Version, CreatedBy: actor(p)})
	if err != nil {
		return pkg, err
	}
	if err := s.Files.Create(pkg.ID); err != nil {
		_ = s.Store.DeletePackage(ctx, pkg.ID)
		return Package{}, err
	}
	return pkg, nil
}

// PackageStatus returns a package with the received offset read from disk (the resume point).
func (s *Service) PackageStatus(ctx context.Context, id string) (Package, error) {
	pkg, err := s.Store.Package(ctx, id)
	if err != nil || pkg.State != PackageUploading {
		return pkg, err
	}
	if n, err := s.Files.Received(id); err == nil && n != pkg.Received {
		pkg.Received = n
		_ = s.Store.SavePackage(ctx, pkg)
	}
	return pkg, nil
}

// AppendChunk stores one chunk of an upload.
func (s *Service) AppendChunk(ctx context.Context, p *auth.Principal, id string, offset int64, body io.Reader, chunkSHA string) (Package, error) {
	pkg, err := s.Store.Package(ctx, id)
	if err != nil {
		return pkg, err
	}
	if pkg.State != PackageUploading {
		return pkg, fmt.Errorf("%w: the package is %s", ErrConflict, pkg.State)
	}
	res, err := s.Files.Append(id, offset, pkg.Size, body, strings.ToLower(chunkSHA), pkg.ExpectedSHA256)
	pkg.Received = res.Received
	switch {
	case errors.Is(err, ErrChecksum):
		pkg.State, pkg.SHA256 = PackageFailed, res.SHA256
		pkg.Error = "the SHA-256 of the received file (" + res.SHA256 + ") is not the one given (" + pkg.ExpectedSHA256 + "); upload it again"
		_ = s.Files.Remove(id)
		_ = s.Store.SavePackage(ctx, pkg)
		return pkg, err
	case err != nil:
		_ = s.Store.SavePackage(ctx, pkg)
		return pkg, err
	}
	if res.Complete {
		t := s.now()
		pkg.State, pkg.SHA256, pkg.CompletedAt = PackageReady, res.SHA256, &t
		s.record(ctx, p, AuditPackageUpload, pkg.FileName, nil, map[string]any{"id": pkg.ID, "sizeBytes": pkg.Size, "sha256": pkg.SHA256, "version": pkg.Version})
	}
	return pkg, s.Store.SavePackage(ctx, pkg)
}

// DeletePackage removes a package that no open job uses.
func (s *Service) DeletePackage(ctx context.Context, p *auth.Principal, id string) error {
	pkg, err := s.Store.Package(ctx, id)
	if err != nil {
		return err
	}
	if len(pkg.InUse) > 0 {
		return fmt.Errorf("%w: job %s still uses the package", ErrConflict, pkg.InUse[0])
	}
	if err := s.Store.DeletePackage(ctx, id); err != nil {
		if errors.Is(err, ErrConflict) {
			// A finished job still refers to it: keep the row (history), drop the bytes.
			pkg.State, pkg.Error = PackageFailed, "deleted from the monitor's disk"
			if err := s.Files.Remove(id); err != nil {
				return err
			}
			s.record(ctx, p, AuditPackageDelete, pkg.FileName, map[string]any{"id": id}, nil)
			return s.Store.SavePackage(ctx, pkg)
		}
		return err
	}
	s.record(ctx, p, AuditPackageDelete, pkg.FileName, map[string]any{"id": id}, nil)
	return s.Files.Remove(id)
}

// ---- plan and jobs ------------------------------------------------------------

// JobRequest is the body of POST /upgrade/plan and POST /upgrade/jobs.
type JobRequest struct {
	Name      string   `json:"name"`
	PackageID string   `json:"packageId"`
	VDCMIDs   []string `json:"vdcmIds"`
	Options   Options  `json:"options"`
	Reason    string   `json:"reason"`
}

func (s *Service) devices(ctx context.Context, ids []string) ([]Device, error) {
	out := make([]Device, 0, len(ids))
	for _, id := range ids {
		v, err := s.Registry.Get(ctx, id)
		if err != nil || v == nil {
			return nil, &InvalidError{"vdcmIds", "no such device: " + id}
		}
		d := Device{ID: v.ID, Name: v.Name, MgmtHost: v.MgmtHost, HARole: v.HARole, NodeActive: v.NodeActive, SWVersion: v.SWVersion}
		if d.Name == "" {
			d.Name = v.DeviceName
		}
		if v.HAGroupID != nil && *v.HAGroupID != "" {
			d.HAGroupID, d.HAGroupName = *v.HAGroupID, v.HAGroupName
			if s.Facts != nil {
				if mode, err := s.Facts.GroupMode(ctx, d.HAGroupID); err == nil {
					d.HAGroupMode = mode
				}
			}
			if d.HAGroupMode == "" {
				d.HAGroupMode = "active_standby"
			}
		}
		out = append(out, d)
	}
	return out, nil
}

// Plan builds the order of a job from stored facts only (the preview; nothing is read live).
func (s *Service) Plan(ctx context.Context, req JobRequest) (Plan, error) {
	devs, err := s.devices(ctx, req.VDCMIDs)
	if err != nil {
		return Plan{Targets: []Target{}, Warnings: []string{}}, err
	}
	return BuildPlan(devs, req.Options)
}

// CreateJob stores a planned job. It contacts no device.
func (s *Service) CreateJob(ctx context.Context, p *auth.Principal, req JobRequest) (Job, error) {
	pkg, err := s.Store.Package(ctx, req.PackageID)
	if err != nil {
		return Job{}, &InvalidError{"packageId", "no such package"}
	}
	if pkg.State != PackageReady {
		return Job{}, &InvalidError{"packageId", "the package is not completely uploaded"}
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || len(reason) > 500 {
		return Job{}, &InvalidError{"reason", "say why (1 to 500 characters); it goes to the audit log"}
	}
	plan, err := s.Plan(ctx, req)
	if err != nil {
		return Job{}, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = pkg.FileName
	}
	if len(name) > 120 {
		name = name[:120]
	}
	j := Job{Name: name, PackageID: pkg.ID, Options: req.Options.withDefaults(), State: JobPlanned, Reason: reason, CreatedBy: actor(p), Targets: plan.Targets}
	j, err = s.Store.CreateJob(ctx, j)
	if err != nil {
		return j, err
	}
	s.event(ctx, j.ID, "", "info", fmt.Sprintf("Planned by %s: %s, %d device(s) in %d wave(s), package %s.", actor(p), j.Options.Strategy, len(j.Targets), plan.Waves, pkg.FileName))
	for _, w := range plan.Warnings {
		s.event(ctx, j.ID, "", "warning", w)
	}
	s.record(ctx, p, AuditJobCreate, j.ID, nil, map[string]any{"name": j.Name, "package": pkg.FileName, "strategy": j.Options.Strategy, "vdcmIds": req.VDCMIDs, "reason": reason})
	return s.Job(ctx, j.ID)
}

// Job returns a job with its package.
func (s *Service) Job(ctx context.Context, id string) (Job, error) {
	j, err := s.Store.Job(ctx, id)
	if err != nil {
		return j, err
	}
	if pkg, err := s.Store.Package(ctx, j.PackageID); err == nil {
		j.Package = &pkg
	}
	return j, nil
}

func (s *Service) event(ctx context.Context, jobID, vdcmID, level, msg string) {
	if err := s.Store.AddEvent(ctx, jobID, Event{At: s.now(), VDCMID: vdcmID, Level: level, Message: msg}); err != nil {
		s.log().Warn("upgrade: event not stored", "job", jobID, "error", err.Error())
	}
}

// ---- pre-flight (the dry run) ---------------------------------------------------

// RunPreflight checks every device of a planned job live, with the privileged credential, and
// writes nothing to any device. The result is stored on the job.
func (s *Service) RunPreflight(ctx context.Context, p *auth.Principal, id string) (Job, error) {
	j, err := s.Job(ctx, id)
	if err != nil {
		return j, err
	}
	if j.State != JobPlanned {
		return j, fmt.Errorf("%w: the pre-flight runs on a planned job; this one is %s", ErrConflict, j.State)
	}
	pf := Preflight{At: s.now(), OK: true, Devices: make([]DevicePreflight, len(j.Targets))}
	var wg sync.WaitGroup
	for i, t := range j.Targets {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pf.Devices[i] = s.preflightDevice(ctx, j, t)
		}()
	}
	wg.Wait()
	for _, d := range pf.Devices {
		if !d.OK {
			pf.OK = false
		}
	}
	j.Preflight = &pf
	if err := s.Store.SaveJob(ctx, j); err != nil {
		return j, err
	}
	failed := 0
	for _, d := range pf.Devices {
		if !d.OK {
			failed++
		}
	}
	s.event(ctx, j.ID, "", "info", fmt.Sprintf("Pre-flight (dry run) by %s: %d of %d device(s) ready.", actor(p), len(pf.Devices)-failed, len(pf.Devices)))
	s.record(ctx, p, AuditPreflight, j.ID, nil, map[string]any{"ok": pf.OK, "failed": failed})
	return j, nil
}

func gb(n int64) string { return fmt.Sprintf("%.2f GB", float64(n)/1e9) }

func (s *Service) preflightDevice(ctx context.Context, j Job, t Target) (d DevicePreflight) {
	d = DevicePreflight{VDCMID: t.VDCMID, Name: t.Name, Checks: []Check{}}
	defer func() { d.finish() }() // on every return, with the result
	v, err := s.Registry.Get(ctx, t.VDCMID)
	if err != nil || v == nil {
		d.add(CheckEnabled, "Device", CheckFail, "The device is no longer in the registry.")
		return d
	}
	if !v.Enabled {
		d.add(CheckEnabled, "Device", CheckFail, "The device is disabled in the registry.")
		return d
	}
	if !v.HasPrivPass {
		d.add(CheckCredential, "Privileged credential", CheckFail, "No privileged (Rest user) credential is stored for this device; the read account is never used for an upgrade.")
		return d
	}
	if others, err := s.Store.OpenJobsOf(ctx, t.VDCMID, j.ID); err == nil && len(others) > 0 {
		d.add(CheckBusy, "Other upgrades", CheckFail, "Another upgrade job that includes this device is not finished ("+others[0]+").")
	}
	// Package.
	if j.Package == nil || j.Package.State != PackageReady {
		d.add(CheckPackage, "Package", CheckFail, "The package is not completely uploaded.")
	} else if j.Package.ExpectedSHA256 == "" {
		d.add(CheckPackage, "Package", CheckWarn, "No checksum was given with the package, so its integrity is not proven. SHA-256 of the file: "+j.Package.SHA256+".")
	} else {
		d.add(CheckPackage, "Package", CheckPass, "SHA-256 matches the checksum given ("+j.Package.SHA256[:12]+"…).")
	}

	up, err := s.Upgraders(ctx, v)
	if err != nil {
		d.add(CheckCredential, "Privileged credential", CheckFail, "The privileged session cannot be opened: "+err.Error())
		return d
	}
	defer up.Close()
	rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	state, err := up.AppState(rctx)
	if err != nil {
		d.add(CheckReachable, "Reachable", CheckFail, "The device does not answer: "+errText(err))
		return d
	}
	if state != "Ready" {
		d.add(CheckReachable, "Reachable", CheckFail, "The device answers but is not Ready (appState "+state+").")
		return d
	}
	ver, err := up.Versions(rctx)
	if err != nil {
		d.add(CheckReachable, "Reachable", CheckFail, "The privileged account cannot read the version: "+errText(err))
		return d
	}
	d.add(CheckReachable, "Reachable", CheckPass, "Ready; the privileged account signs in.")
	d.SoftwareVersion, d.OSVersion = ver.Package, strings.TrimSpace(ver.OSName+" "+ver.OS)
	switch {
	case j.Package != nil && j.Package.Version != "" && SameVersion(ver.Package, j.Package.Version):
		d.add(CheckVersion, "Version", CheckWarn, "The device already runs "+ver.Package+"; it will be skipped.")
	case j.Package != nil && j.Package.Version != "":
		d.add(CheckVersion, "Version", CheckPass, ver.Package+" → "+j.Package.Version+".")
	default:
		d.add(CheckVersion, "Version", CheckWarn, "Now "+ver.Package+". The package's version was not given, so the monitor can only check that the version changes.")
	}
	// The REST API has no free-disk call (docs/DESIGN_VDCM_UPGRADE.md §2); the host metrics may have one.
	if j.Package != nil {
		s.diskCheck(ctx, &d, t.VDCMID, j.Package.Size)
	}
	if ins, err := up.Installers(rctx); err == nil && len(ins) > 0 {
		names := make([]string, 0, len(ins))
		for _, in := range ins {
			names = append(names, in.Name)
		}
		d.add(CheckPackage+"_device", "Installer repository", CheckWarn, fmt.Sprintf("The device holds %d installer file(s) (%s); the repository takes one file, so they are deleted before the upload.", len(ins), strings.Join(names, ", ")))
	}
	// Alarms and services (stored facts).
	if s.Facts != nil {
		if crit, major, err := s.Facts.OpenAlarms(ctx, t.VDCMID); err == nil {
			switch {
			case crit > 0 && !j.Options.AllowOpenAlarms:
				d.add(CheckAlarms, "Open alarms", CheckFail, fmt.Sprintf("%d critical alarm(s) are open. Clear them first, or allow open alarms in the options.", crit))
			case crit+major > 0:
				d.add(CheckAlarms, "Open alarms", CheckWarn, fmt.Sprintf("%d critical and %d major alarm(s) are open; a problem after the upgrade will be harder to see.", crit, major))
			default:
				d.add(CheckAlarms, "Open alarms", CheckPass, "No critical or major alarm is open.")
			}
		}
		if n, err := s.Facts.Services(ctx, t.VDCMID); err == nil {
			msg := fmt.Sprintf("%d service(s) run through this device.", n)
			st := CheckPass
			if n > 0 && (t.HAGroupID == "" || j.Options.Strategy == StrategyBulk) {
				st, msg = CheckWarn, msg+" They are interrupted while it restarts."
			}
			d.add(CheckServices, "Services on air", st, msg)
		}
		haID := t.HAGroupID
		if in, err := s.Facts.InMaintenance(ctx, t.VDCMID, haID, s.now()); err == nil {
			if in {
				d.add(CheckMaintenance, "Maintenance window", CheckPass, "A maintenance window covers the device now.")
			} else {
				d.add(CheckMaintenance, "Maintenance window", CheckWarn, "No maintenance window covers the device now; alarms raised by the upgrade will notify, unless the job mutes them.")
			}
		}
	}
	// HA state.
	if t.HAGroupID != "" {
		ns, err := up.NodeStatus(rctx)
		switch {
		case err != nil:
			d.add(CheckHA, "HA state", CheckWarn, "nodeActiveState cannot be read: "+errText(err))
		case ns.Active && t.NeedsSwitchover:
			d.add(CheckHA, "HA state", CheckWarn, "This device is ACTIVE now. The job waits before it for the services to be switched to the partner.")
		case ns.Active:
			d.add(CheckHA, "HA state", CheckWarn, "This device is ACTIVE now; its upgrade takes its services through a failover.")
		default:
			d.add(CheckHA, "HA state", CheckPass, "This device is standby ("+ns.ActiveState+").")
		}
		s.partnerCheck(ctx, &d, v, t, j)
	}
	return d
}

// diskCheck judges the free space of the device from its last host-metrics read: the package must fit
// (it fails below the package size) and should fit twice (the installer unpacks it; warning below).
func (s *Service) diskCheck(ctx context.Context, d *DevicePreflight, vdcmID string, size int64) {
	const label = "Free disk on the device"
	unknown := "The REST API does not report free disk and the monitor has no recent host metrics of this device. Check that it has at least " + gb(2*size) + " free (twice the package); an upload to a full disk fails and is cleaned up."
	if s.Facts == nil {
		d.add(CheckDisk, label, CheckUnknown, unknown)
		return
	}
	df, ok, err := s.Facts.DeviceDisk(ctx, vdcmID)
	if err != nil || !ok || s.now().Sub(df.At) > 30*time.Minute {
		d.add(CheckDisk, label, CheckUnknown, unknown)
		return
	}
	free := df.AvailBytes
	d.FreeDiskBytes = &free
	where := fmt.Sprintf("%s free on %s (host metrics, %s ago; the installer's target filesystem is not documented)", gb(free), df.Mountpoint, s.now().Sub(df.At).Round(time.Minute))
	switch {
	case free < size:
		d.add(CheckDisk, label, CheckFail, where+": the "+gb(size)+" package does not fit.")
	case free < 2*size:
		d.add(CheckDisk, label, CheckWarn, where+": less than twice the package; the installation may run out of space.")
	default:
		d.add(CheckDisk, label, CheckPass, where+".")
	}
}

func (s *Service) partnerCheck(ctx context.Context, d *DevicePreflight, v *registry.VDCM, t Target, j Job) {
	members, err := s.Registry.List(ctx, registry.Filter{HAGroupID: t.HAGroupID})
	if err != nil {
		return
	}
	for _, m := range members {
		if m.ID == v.ID {
			continue
		}
		name := m.Name
		if name == "" {
			name = m.MgmtHost
		}
		inJobSameWave := false
		for _, o := range j.Targets {
			if o.VDCMID == m.ID && o.Wave == t.Wave {
				inJobSameWave = true
			}
		}
		switch {
		case inJobSameWave:
			d.add(CheckPartner, "Partner", CheckWarn, name+" restarts at the same time: the pair gives no protection.")
		case !m.Enabled || m.RESTState != "up":
			d.add(CheckPartner, "Partner", CheckFail, name+" is not reachable (REST "+m.RESTState+"), so it cannot carry the services while this device restarts.")
		case strings.EqualFold(m.Health, "CRITICAL"):
			d.add(CheckPartner, "Partner", CheckWarn, name+" is reachable but its health is CRITICAL.")
		default:
			d.add(CheckPartner, "Partner", CheckPass, name+" is reachable and can carry the services.")
		}
	}
}

func errText(err error) string {
	switch {
	case errors.Is(err, vdcm.ErrAuth):
		return "the device rejected the privileged account"
	case errors.Is(err, vdcm.ErrForbidden):
		return "the privileged account is not allowed to do this"
	case errors.Is(err, vdcm.ErrUnreachable), errors.Is(err, vdcm.ErrTLS):
		return "the device cannot be reached"
	case errors.Is(err, context.DeadlineExceeded):
		return "the device did not answer in time"
	}
	var se *vdcm.StatusError
	if errors.As(err, &se) {
		return fmt.Sprintf("HTTP %d %s", se.Status, strings.TrimSpace(se.Body))
	}
	return err.Error()
}

// ---- start, continue, cancel -----------------------------------------------------

// StartRequest is the body of POST /upgrade/jobs/{id}/start.
type StartRequest struct {
	Confirm bool   `json:"confirm"`
	Reason  string `json:"reason"`
	// StartAt schedules the job; MaintenanceWindowID starts it at that window's next start.
	StartAt             *time.Time `json:"startAt,omitempty"`
	MaintenanceWindowID string     `json:"maintenanceWindowId,omitempty"`
	// MuteAlarms creates a maintenance window over the job's devices while it runs.
	MuteAlarms bool `json:"muteAlarms"`
}

// Start runs a planned job now or at a time. It needs a fresh, passing pre-flight.
func (s *Service) Start(ctx context.Context, p *auth.Principal, id string, req StartRequest) (Job, error) {
	j, err := s.Job(ctx, id)
	if err != nil {
		return j, err
	}
	if j.State != JobPlanned {
		return j, fmt.Errorf("%w: the job is %s", ErrConflict, j.State)
	}
	if !req.Confirm {
		return j, &InvalidError{"confirm", "send confirm: true to upgrade the devices"}
	}
	switch {
	case j.Preflight == nil:
		return j, &InvalidError{"preflight", "run the pre-flight (dry run) first"}
	case s.now().Sub(j.Preflight.At) > s.preflightMaxAge():
		return j, &InvalidError{"preflight", "the pre-flight is older than " + s.preflightMaxAge().String() + "; run it again"}
	case !j.Preflight.OK:
		return j, &InvalidError{"preflight", "the pre-flight found blocking problems; fix them and run it again"}
	}
	for _, t := range j.Targets {
		v, err := s.Registry.Get(ctx, t.VDCMID)
		if err != nil || v == nil || !v.HasPrivPass {
			return j, &InvalidError{"vdcmIds", t.Name + " has no privileged credential (any more)"}
		}
	}
	now := s.now()
	if req.MaintenanceWindowID != "" && s.Windows != nil {
		w, err := s.Windows.Get(ctx, req.MaintenanceWindowID)
		if err != nil {
			return j, &InvalidError{"maintenanceWindowId", "no such maintenance window"}
		}
		at := now
		if !w.ActiveAt(now) {
			next, ok := w.NextStart(now)
			if !ok {
				return j, &InvalidError{"maintenanceWindowId", "the window has no future start"}
			}
			at = next
		}
		req.StartAt, j.WindowID = &at, w.ID
	}
	j.StartedBy = actor(p)
	if r := strings.TrimSpace(req.Reason); r != "" {
		j.Reason = r
	}
	if req.StartAt != nil && req.StartAt.After(now.Add(time.Minute)) {
		if req.StartAt.After(now.Add(30 * 24 * time.Hour)) {
			return j, &InvalidError{"startAt", "at most 30 days ahead"}
		}
		at := req.StartAt.UTC()
		j.State, j.StartAt = JobScheduled, &at
		j.Message = "Scheduled for " + at.Format(time.RFC3339) + "."
	} else {
		j.State, j.Message = JobRunning, ""
	}
	if err := s.Store.SaveJob(ctx, j); err != nil {
		return j, err
	}
	if err := s.setMute(ctx, j.ID, req.MuteAlarms); err != nil {
		return j, err
	}
	s.event(ctx, j.ID, "", "info", fmt.Sprintf("Started by %s (%s).", actor(p), j.State))
	s.record(ctx, p, AuditJobStart, j.ID, nil, map[string]any{"state": j.State, "startAt": j.StartAt, "muteAlarms": req.MuteAlarms, "reason": j.Reason})
	return s.Job(ctx, j.ID)
}

// ContinueRequest is the body of POST /upgrade/jobs/{id}/continue.
type ContinueRequest struct {
	// Force upgrades the gated devices even when they are still active (their services go through a
	// failover); it needs AcknowledgeOnAir.
	Force            bool `json:"force"`
	AcknowledgeOnAir bool `json:"acknowledgeOnAir"`
}

// Continue resumes a job paused at the switch-over gate. Without force the engine checks again that
// the devices of the next wave are no longer active, and pauses again if one still is.
func (s *Service) Continue(ctx context.Context, p *auth.Principal, id string, req ContinueRequest) (Job, error) {
	j, err := s.Job(ctx, id)
	if err != nil {
		return j, err
	}
	if j.State != JobPaused {
		return j, fmt.Errorf("%w: the job is %s, not paused", ErrConflict, j.State)
	}
	if req.Force && !req.AcknowledgeOnAir {
		return j, &InvalidError{"acknowledgeOnAir", "upgrading an active device takes its services through a failover; confirm that you accept it"}
	}
	for _, t := range j.Targets {
		if t.State == TargetGate {
			if req.Force {
				r, err := s.Store.TargetRun(ctx, j.ID, t.VDCMID)
				if err != nil {
					return j, err
				}
				r.GateOverride = true
				if err := s.Store.SaveTargetRun(ctx, j.ID, t.VDCMID, r); err != nil {
					return j, err
				}
			}
			t.State, t.Message = TargetWaiting, ""
			if err := s.Store.SaveTarget(ctx, j.ID, t); err != nil {
				return j, err
			}
		}
	}
	j.State, j.Message = JobRunning, ""
	if err := s.Store.SaveJob(ctx, j); err != nil {
		return j, err
	}
	how := "checking the switch-over again"
	if req.Force {
		how = "without waiting for the switch-over (forced)"
	}
	s.event(ctx, j.ID, "", "info", "Continued by "+actor(p)+", "+how+".")
	s.record(ctx, p, AuditJobContinue, j.ID, nil, map[string]any{"force": req.Force})
	return s.Job(ctx, j.ID)
}

// Cancel stops a job. A planned, scheduled or paused job stops at once; a running one at the next
// safe point: a device whose installation has started is watched to its end, the others stop.
func (s *Service) Cancel(ctx context.Context, p *auth.Principal, id string) (Job, error) {
	j, err := s.Job(ctx, id)
	if err != nil {
		return j, err
	}
	if j.State.Final() {
		return j, fmt.Errorf("%w: the job is already %s", ErrConflict, j.State)
	}
	s.record(ctx, p, AuditJobCancel, j.ID, map[string]any{"state": j.State}, nil)
	if j.State == JobRunning {
		if err := s.Store.RequestCancel(ctx, j.ID); err != nil {
			return j, err
		}
		s.event(ctx, j.ID, "", "warning", "Cancel requested by "+actor(p)+"; the job stops at the next safe point.")
		return s.Job(ctx, j.ID)
	}
	if err := s.Store.RequestCancel(ctx, j.ID); err != nil {
		return j, err
	}
	s.cancelRest(ctx, &j, "Cancelled by "+actor(p)+".")
	s.event(ctx, j.ID, "", "warning", "Cancelled by "+actor(p)+".")
	s.endMute(ctx, j.ID)
	return s.Job(ctx, j.ID)
}

func (s *Service) cancelRest(ctx context.Context, j *Job, msg string) {
	now := s.now()
	for i := range j.Targets {
		t := &j.Targets[i]
		if !t.State.final() {
			t.State, t.Message, t.FinishedAt = TargetCancelled, msg, &now
			_ = s.Store.SaveTarget(ctx, j.ID, *t)
		}
	}
	j.State, j.Message, j.FinishedAt = JobCancelled, msg, &now
	_ = s.Store.SaveJob(ctx, *j)
}

// ---- backups ------------------------------------------------------------------------

// BackupNow pulls a settings backup from a device outside a job (a read; the privileged credential).
func (s *Service) BackupNow(ctx context.Context, p *auth.Principal, vdcmID string) (Backup, error) {
	v, err := s.Registry.Get(ctx, vdcmID)
	if err != nil || v == nil {
		return Backup{}, ErrNotFound
	}
	if !v.HasPrivPass {
		return Backup{}, &InvalidError{"vdcm", "no privileged credential is stored for this device"}
	}
	up, err := s.Upgraders(ctx, v)
	if err != nil {
		return Backup{}, err
	}
	defer up.Close()
	b, err := s.pullBackup(ctx, up, v, "", actor(p))
	if err == nil {
		s.record(ctx, p, AuditBackup, v.MgmtHost, nil, map[string]any{"backupId": b.ID, "sizeBytes": b.Size, "sha256": b.SHA256})
	}
	return b, err
}

func (s *Service) pullBackup(ctx context.Context, up DeviceUpgrader, v *registry.VDCM, jobID, by string) (Backup, error) {
	rctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	ver := ""
	if vs, err := up.Versions(rctx); err == nil {
		ver = vs.Package
	}
	data, err := up.SettingsBackup(rctx, false)
	if err != nil {
		return Backup{}, fmt.Errorf("the settings backup could not be pulled: %s", errText(err))
	}
	sum := sha256.Sum256(data)
	name := v.Name
	if name == "" {
		name = v.MgmtHost
	}
	file := fmt.Sprintf("%s_%s_%s.tgz", safeName(name), safeName(ver), s.now().UTC().Format("20060102T150405Z"))
	keep := s.KeepBackups
	if keep <= 0 {
		keep = 20
	}
	return s.Store.SaveBackup(ctx, Backup{VDCMID: v.ID, JobID: jobID, FileName: file, Size: int64(len(data)), SHA256: hex.EncodeToString(sum[:]), Version: ver, CreatedBy: by}, data, keep)
}

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

func safeName(s string) string {
	s = unsafeChars.ReplaceAllString(s, "_")
	if s == "" {
		return "unknown"
	}
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}

// SameVersion compares two version strings the way the device and people write them:
// "V26.01.02", "26.1.2", "26_01_02" and "26.1.2-93" are the same release (a build suffix after '-' is
// ignored only when one side has none).
func SameVersion(a, b string) bool {
	na, ba := normVersion(a)
	nb, bb := normVersion(b)
	if na == "" || na != nb {
		return false
	}
	return ba == "" || bb == "" || ba == bb
}

func normVersion(v string) (string, string) {
	v = strings.TrimSpace(v)
	v = strings.TrimLeft(v, "VvBb")
	build := ""
	if i := strings.IndexByte(v, '-'); i >= 0 {
		v, build = v[:i], strings.TrimLeft(v[i+1:], "0")
	}
	parts := strings.FieldsFunc(v, func(r rune) bool { return r == '.' || r == '_' })
	for i, p := range parts {
		p = strings.TrimLeft(p, "0")
		if p == "" {
			p = "0"
		}
		parts[i] = p
	}
	return strings.Join(parts, "."), build
}
