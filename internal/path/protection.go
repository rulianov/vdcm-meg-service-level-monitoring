package path

import "vdcm-monitor/internal/appsettings"

// The rule that says when a service counts as running on its backup (service.protected, the
// PROTECTED badge, the running_on_backup alarm) lives here and nowhere else:
//
//   - ProtectionReasons is the evaluation on a decoded graph (the notes of the Services list and
//     the redundancy alarms use it);
//   - ProtectedJSONPath is the same rule as a jsonpath over the stored graph (the SQL of the
//     alarm engine uses it).
//
// An integration test (protection_integration_test.go) runs both over generated graphs for every
// mode, so they cannot drift.

// ReasonKind says what made a hop count as running on its backup.
type ReasonKind string

const (
	// ReasonBackupLeg: the hop belongs to the backup leg of its stage and it is active.
	ReasonBackupLeg ReasonKind = "backup_leg"
	// ReasonBackupInput: the hop is active and takes its backup input.
	ReasonBackupInput ReasonKind = "backup_input"
)

// ProtectionReason is one hop (and for ReasonBackupInput one input) that makes a service protected.
type ProtectionReason struct {
	Kind  ReasonKind
	Stage int // index into Graph.Stages
	Hop   int // index into Stage.Hops
	Input int // index into Hop.Inputs for ReasonBackupInput, else -1
}

// NormalizeProtectionMode maps "" and anything unknown to the default (failover).
func NormalizeProtectionMode(mode string) string {
	switch mode {
	case appsettings.ProtectionAnyBackup, appsettings.ProtectionOff:
		return mode
	}
	return appsettings.ProtectionFailover
}

// Protected reports whether the graph makes its service protected under the mode.
func Protected(g Graph, mode string) bool { return len(ProtectionReasons(g, mode)) > 0 }

// ProtectionReasons lists what makes the service protected, in path order.
//
//   - failover (default): per stage the carrying hops are the active hops that are not on a backup
//     leg; only when there is none do the active backup-leg hops carry the stage. A carrying hop
//     on the backup leg counts, and so does an active backup input of a carrying hop. An active
//     backup-leg hop next to an active main hop is a hot standby and is ignored, with its inputs.
//   - any_backup: every active hop on a backup leg and every active backup input of an active hop.
//   - off: nothing.
//
// A stage that is an active/active pair (Stage.ActiveActive, ha_group.mode) has no backup leg in the sense of these
// rules: both devices carry the service all the time, so an active hop on the backup leg is the normal state and is
// never a ReasonBackupLeg, and a stage whose main device is down simply has one hop carrying. Backup inputs of the
// carrying hops still count, as everywhere.
//
// The end stage of receive-only hops (Stage.ReceiveOnly) is never looked at: a receiver that forwards nothing is
// not on the path of the service, so a pair of receiving devices switching over does not make it protected.
func ProtectionReasons(g Graph, mode string) []ProtectionReason {
	return ProtectionReasonsOpts(g, mode, ProtectionOpts{})
}

// ProtectionReasonsOpts is ProtectionReasons with options. With SkipInputs the backup-input reasons are not looked at
// (the redundancy groups decide whether a backup input is in use, docs/REDUNDANCY_REBUILD.md A.8): only a hop on a
// backup leg of its stage counts. In model groups service.protected is ProtectionReasonsOpts{SkipInputs: true} not empty,
// or any redgroup.GroupState.Protected. The zero ProtectionOpts is ProtectionReasons.
func ProtectionReasonsOpts(g Graph, mode string, o ProtectionOpts) []ProtectionReason {
	mode = NormalizeProtectionMode(mode)
	if mode == appsettings.ProtectionOff {
		return nil
	}
	var out []ProtectionReason
	for si, st := range g.Stages {
		if st.ReceiveOnly {
			continue
		}
		aa := st.ActiveActive()
		onBackupLeg := func(h Hop) bool { return h.Leg == LegBackup && !aa }
		carrying := carryingHops(st, mode == appsettings.ProtectionAnyBackup)
		for hi, h := range st.Hops {
			if !carrying[hi] {
				continue
			}
			if onBackupLeg(h) {
				out = append(out, ProtectionReason{Kind: ReasonBackupLeg, Stage: si, Hop: hi, Input: -1})
			}
			if o.SkipInputs {
				continue
			}
			for ii, n := range h.Inputs {
				if n.Role == RoleBackup && n.Active {
					out = append(out, ProtectionReason{Kind: ReasonBackupInput, Stage: si, Hop: hi, Input: ii})
				}
			}
		}
	}
	return out
}

// carryingHops says, per hop of the stage, whether the hop carries the stage's signal. Failover rule (anyBackup false):
// the active hops that are not on a backup leg carry; only when there is none do the active backup-leg hops carry. An
// active backup-leg hop next to an active main hop is a hot standby and does not carry. With anyBackup every active hop
// carries. An active/active stage has no backup leg: its active hops all carry.
func carryingHops(st Stage, anyBackup bool) []bool {
	onBackupLeg := func(h Hop) bool { return h.Leg == LegBackup && !st.ActiveActive() }
	carrying := make([]bool, len(st.Hops))
	if anyBackup {
		for hi, h := range st.Hops {
			carrying[hi] = h.Active
		}
		return carrying
	}
	anyMain := false
	for hi, h := range st.Hops {
		if h.Active && !onBackupLeg(h) {
			carrying[hi], anyMain = true, true
		}
	}
	if !anyMain {
		for hi, h := range st.Hops {
			carrying[hi] = h.Active && onBackupLeg(h)
		}
	}
	return carrying
}

// ProtectedJSONPath is ProtectionReasons != empty as a jsonpath for jsonb_path_exists over a stored
// graph. It is "" for the mode off: nothing is ever protected, no query is needed. The strings are
// constants (the mode is never interpolated), so they are safe to pass as a parameter.
func ProtectedJSONPath(mode string) string { return ProtectedJSONPathOpts(mode, ProtectionOpts{}) }

// ProtectedJSONPathOpts is ProtectedJSONPath for ProtectionReasonsOpts: the same rule with the same options, as a
// jsonpath. With SkipInputs the backup-input clauses are left out.
func ProtectedJSONPathOpts(mode string, o ProtectionOpts) string {
	switch NormalizeProtectionMode(mode) {
	case appsettings.ProtectionOff:
		return ""
	case appsettings.ProtectionAnyBackup:
		if o.SkipInputs {
			return protectedAnyBackupNoInputsPath
		}
		return protectedAnyBackupPath
	}
	if o.SkipInputs {
		return protectedFailoverNoInputsPath
	}
	return protectedFailoverPath
}

const (
	// An active/active stage (haGroup.mode) has no backup leg: its hops never count by their leg, only by their
	// backup inputs. A stage without that key is judged as before.
	aaStage = `exists(@.haGroup.mode ? (@ == "active_active"))`
	// backupInputHop: an active hop that takes a backup input.
	backupInputHop = `@.active == true && exists(@.inputs[*] ? (@.role == "backup" && @.active == true))`

	protectedAnyBackupPath = `$.stages[*] ? (!exists(@.receiveOnly) && (` +
		`exists(@.hops[*] ? (` + backupInputHop + `)) || (!` + aaStage + ` && exists(@.hops[*] ? (@.active == true && @.leg == "backup")))))`

	// A stage counts when an active non-backup hop takes a backup input, or when no non-backup hop is
	// active and an active backup-leg hop is (a failover: that hop carries the stage, which is also its
	// backup leg). Written with "!= \"backup\"" for the non-backup hops, as the Go code does. In an active/active
	// stage every active hop is a carrying hop whatever its leg: only a backup input counts, never the leg.
	// The same two rules without the backup-input clauses (ProtectionOpts.SkipInputs): only the backup-leg hops count.
	protectedAnyBackupNoInputsPath = `$.stages[*] ? (!exists(@.receiveOnly) && ` +
		`!` + aaStage + ` && exists(@.hops[*] ? (@.active == true && @.leg == "backup")))`

	protectedFailoverNoInputsPath = `$.stages[*] ? (!exists(@.receiveOnly) && !` + aaStage + ` && ` +
		`!exists(@.hops[*] ? (@.active == true && @.leg != "backup")) && exists(@.hops[*] ? (@.active == true && @.leg == "backup")))`

	protectedFailoverPath = `$.stages[*] ? (!exists(@.receiveOnly) && (` +
		`(` + aaStage + ` && exists(@.hops[*] ? (` + backupInputHop + `)))` +
		` || (!` + aaStage + ` && (` +
		`exists(@.hops[*] ? (@.leg != "backup" && ` + backupInputHop + `))` +
		` || (!exists(@.hops[*] ? (@.active == true && @.leg != "backup")) && exists(@.hops[*] ? (@.active == true && @.leg == "backup")))))))`
)
