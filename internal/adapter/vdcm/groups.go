// Owner: WP1 (wave-0 stub by WP9, updated in wave 0b). The C1 types of docs/REDUNDANCY_REBUILD.md A.1 with the deltas of
// docs/REDUNDANCY_DELTAS.md 2.3. The builders that fill Inventory.Groups and RedundancyState.Groups are WP1's.
//
// Rules added by the deltas (WP1 implements them):
//   - GroupLeg.Role may be redgroup.RoleVirtual. A virtual leg has a zero Entity, RawID = the zero UUID or "", and
//     AlternateID set. An alternateSources[] entry whose sourceServiceId is empty or the zero UUID becomes a virtual leg:
//     it is no longer skipped and no longer counted in b.unresolved.
//   - Parent rule: every backup leg has Parent = the position of the root it backs up. For TS groups that is 0. A leg
//     from backupServices[] of an alternate entry has Parent = the position of that alternate leg. A leg from
//     mergedServices[].backupServices[] has Parent = the position of the merged leg. Parent = -1 only for roots.
//   - Role rule: main for the configured main input; alternate for the other entries of alternateSources[]; backup for
//     backupServices[] and mergedBackupServiceId; merged for mergedServices[].
//   - Policy sources: input_ts: tsBackup{tsBackupMode, backupActivationMode, delayMainToBackup, delayBackupToMain};
//     svc_alternate: processing.serviceBackup{serviceBackupMode, delayMainToBackup, delayBackupToMain}; out_alternate: the
//     output service's own serviceBackup{serviceBackupMode, delayMainToBackup, delayBackupToMain} (GET OutputServices;
//     not in the routing list, not in BulkAlternates), only for a group that has a backup service; alternates alone are
//     program switching and keep Policy{} (also when the device cannot be asked: mode unknown). Activation for
//     svc_alternate and out_alternate is "".
//   - RedundancyState.Groups (fast loop) uses the same shape with Entity zero and RawID set. Virtual legs there have
//     RawID = the zero UUID and AlternateID identifies them.
package vdcm

import "vdcm-monitor/internal/redgroup"

// GroupLeg is one leg of a Group as the device reports it.
type GroupLeg struct {
	// Entity is what the leg points at, resolved by the inventory's rules (resolveUpstream): a Source for TS
	// legs and merge/URL legs, an InputService, Profile or processing-service Ref for alternates (a descrambled
	// service is mapped to its InputService, as the edges do). The zero Ref means "not resolved" (fast loop, or an
	// ID the inventory does not know); such a leg is matched by RawID.
	Entity Ref
	// RawID is the identifier the device gave (sourceServiceId, backupServiceId, mergedServiceId, mergedBackupServiceId,
	// a Sources/Backup id). Never empty for a leg read from a device.
	RawID string
	// Sub is "" for an entity leg, "backup_socket" (input_merge/out_merge second socket),
	// "url:main" | "url:backup" | "url:secondary_main" | "url:secondary_backup" (input_url: only a URL that is set and not
	// a duplicate of an earlier one is a leg).
	Sub string
	// Role is main, backup, alternate, merged or redgroup.RoleVirtual (an alternate with no input: zero Entity, RawID the
	// zero UUID or "", AlternateID set).
	Role redgroup.Role
	// Index: TS legs: 0 main, k = the device's backup index (1-based). Alternate legs (main|alternate): position i in
	// alternateSources[]. Backup legs: 1-based ordinal among the backups of their parent. Merged legs: position among mergedServices.
	Index int
	// Parent is the position in Group.Legs of the leg this one backs up or belongs to; -1 only for roots (a main, an
	// alternate, a virtual leg or a merged leg). Every backup leg has a Parent: 0 in a TS group, the alternate's position
	// for backupServices[] of an alternate, the merged leg's position for mergedServices[].backupServices[].
	Parent int
	// AlternateID is alternateSourceId; -1 when the device gave none.
	AlternateID int
	Name        string // alternateSourceName, "" when none; the URL as it may be shown (displayURL) for an input_url leg
	// Active is the device's statement (activeState Active/Inactive; for TS groups activeBackupTS == Index).
	// nil when the device says nothing.
	Active *bool
	State  string // the raw activeState text, "" when none
}

// Group is a redundancy group of one device.
type Group struct {
	Owner     Ref // the protected entity: Source (input_*), ProcessingService, OutputService, OutputTS (out_merge)
	Level     redgroup.Level
	Selection redgroup.Selection
	Policy    redgroup.Policy
	Legs      []GroupLeg // main first; at least 2 (a group with one leg is never emitted)
}
