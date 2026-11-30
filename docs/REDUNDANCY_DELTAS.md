# Guide reviews folded in: decisions, contract deltas, work packages

**Status: built; every switch is off by default; not deployed.** The deltas of section 2 and the stubs of section 2.10 are applied and the work packages of section 6 are built, behind the settings of section 2.6 (all off by default). Rollout: [`REDUNDANCY_ROLLOUT.md`](REDUNDANCY_ROLLOUT.md).

Tags: [V] means I verified it in the guide text (`reference/dcm_user_guide.txt`, printed page numbers), the API doc, the lab data, the captures or the code. [A] means assumed. Four abbreviations: **svc** = service-affecting, **nb** = northbound, **HM** = hitless merge, **GS** = guide.

**What I re-read myself.** I read the three reviews and `docs/REDUNDANCY_DESIGN.md` in full. I then read the wave-0 files that are now in the repo: `redgroup/{types,rules,fromedges,shadow}.go`, `redstore/store.go`, `adapter/vdcm/groups.go`, `appsettings/redundancy_model.go`, migration 00029, `path/{model,model_v3}.go`, `service/{options,relations}.go`.

**Verifications that changed or confirmed the design:**
- **Mixed** has a fallback leg, which is the last-priority backup. All other legs behave as Floating. At least 2 backups are needed. [V GS p.969, p.1003]
- **GS p.1003, p.120, p.123:** Revertive or NonRevertive on a backup shows an exclamation mark, and "Revert to Main" exists for both. Floating shows one only when backups are missing. Mixed shows a red mark only when the fallback is active. Reviewer C is right about the guide. The owner rule overrides it, and the difference becomes an INFO note.
- **Auto activation** applies only to SRT, RIST and ABR2TS (HLS, DASH, HTTP). It is not allowed with Revertive or Mixed. [V GS p.971, API doc `backupActivationMode`]
- **Lab evidence for idle standbys:** [V] a source `receiveState: Inactive` with `receiveMode: Auto` or activation `Auto`.
  - MEG Gridcast backup `SRT caller 203.0.113.105:10004`: edge activation Auto, `receiveMode On`, `receiveState Inactive`.
  - MUX 02 (an HA backup node with `node_active=false`): its 3 SRT sources have `receiveMode Auto`, `receiveState Inactive`.
  - So the idle signal is the device's own `receiveState`, not an inference from the activation text.
- **`backupSwitching`** ("Don't switch to backup in loss") exists in REST only as an app default: `AppSettings/vMFP/Service` `creationDefaults.serviceBackupSettings` and `AppXgressOutput_serviceBackupSettings`. The lab per-service `serviceBackup` object has only `{delayBackupToMain, delayMainToBackup, serviceBackupMode}`, and the TS-level flag has no REST field. So the effective value per group is unknown.
- **Output-service policy:** the output service raw (`OutputServiceRoutings` item) has no `serviceBackup`. *Update 2026-11-12:* the setting is on the output service resource itself, `GET /api/v2/OutputServices` (`serviceBackup{serviceBackupMode, delayMainToBackup, delayBackupToMain}`, API doc `OutputService_serviceBackup`, guide p.1003-1004 "Output Service Backup" page); the adapter now reads it (see `REDUNDANCY_DESIGN.md` section 3, *Where the failover mode lives*). Only a device that does not answer it, or a group of alternates without a backup service, has an unknown mode, which the owner rule treats as "no judgement".
- **Alternates:** [V GS p.841-845] they are program switching, not redundancy. Backups can be assigned to the main, the merged and the alternate services, and to vMFP-processed services. Virtual alternates have no input. After an app restart the main is activated. REST `backupServices[]` are redundancy; `alternateSources[>0]` are switching.
- **DpiStatus:** [V API doc] `GET /OutputServices/{id}/Processing/DpiStatus` gives `source` (Primary, Insertion or Alternate), `nextSpliceInterval`, `error` and `adServers`. Splice configuration is in `OutputServices/{id}/Processing` as `dpi.mode` and `lss.mode`, not in the routing list. The `vdcm_dpi_*` and `vdcm_lss_stats_total` metric families have only HELP lines in the reference dump, so their series labels are unknown.
- **Northbound recovery:** [V] the capture on 203.0.113.103 shows `Xgress/Status?openAlarms=FromLevel` returning 21 alarms, including `TS Loss` and 8 "Destination IP Not Reachable Through ICMP". `AlarmHistory?type=open` holds only 12 and lacks those. The Status alarm shape equals the history shape (`identification{typeID,boardNr,portNr,tsRef,subID1,subID2}`, `behaviour`), and `app` strings are `XGRESS`, `VMFP` and `Node`. [V GS p.1105, p.1107] say disabled alarms remain on the Status pages. **But** `openAlarms` is optional with default `None`, and the adapter's `AppStatus` calls the three Status paths without it (`device.go` path constants), so the 30 s loop does not receive alarms today.
- **Policy:** [V] 322 distinct (app, id) pairs in the lab AlarmSettings, with exactly one id collision (994: Xgress "ECT Timeout" against Node "No EMMG Connection Available"). **180** Major or Critical pairs are not in `policy.go`, not "about 60". The packager name-prefix rule overrides device severity. `RawAlarm.App` already exists, so a key by (app, id) is direct.
- **Packager names:** [V lab] one packager's output services carry different names: AP-Bot has `AP_Bot [Video-1..3] (…)` (3 names), and `hbx+ (…)` has 2. A name-equality veto at the packager union would split ABR ladders falsely. I reject it as a behaviour change and keep it as a warning only.
- **SIDs:** [V lab] The Gold Plaza, Nova Tournament and Jackpot all have `serviceId 1`. SID alone cannot be a programme identity.
- **Loop-through MPTS:** [V lab] 7 live loop-through services have up to 5 programmes ("Syncast Sport" 5, "Multisport" 4, "Halcyon Channel" 4). G1 is real.
- **Licence:** [V GS p.94-95] Evaluation Period Expired disables output streaming. Authorization Expired blocks configuration only. Out Of Compliance is "fully functional". The lab state string is lowercase `authorized`; other spellings are [A].
- **Impact `none`:** [V] `alarm_impact.impact` already allows `'none'` (migration 00024) and `servicesSQL` treats it as "no warning". `incident_service` does not allow `none`. So an impact `none` for idle alternates needs no schema change, but `incident_service` rows must be skipped.

---

# 1. Decision table

Legend: **A** accept, **M** modify, **R** reject, **D** defer (goes to the backlog in §7). WP numbers are in §6.

## Review A (redundancy)

| # | Finding | Decision | Reason and evidence |
|---|---|---|---|
| A1 | Mixed is mishandled; fallback leg | **A** | [V GS p.969, p.1003, p.111]. `FallbackPos(g)` derives the fallback; Mixed on a regular leg is normal; on the fallback it is abnormal. No new stored field. |
| A2 | Auto activation too broad | **A, extended** | [V p.971, API doc]. `StandbyMayBeIdle(protocol)`, plus the device's `receiveState` as the primary idle signal (lab [V]). |
| A3 | Alternates are program switching | **A** | [V p.841-845]. `RoleAlternate` and `RoleVirtual` legs get state `n/a` when not on air and `switched` (INFO) when on air. Alarms on an idle alternate have impact `none`. |
| A4 | Splicing absent | **A** | [V API doc DpiStatus, p.838-839, p.1003]. WP12, not a redundancy group. |
| A5 | Name-based identity unstable (name follows active leg) | **M** | [V p.1003]. SID alone is not identity (lab SID 1 everywhere). Use sticky identity: a leg whose upstream output service is already a member of the service stays "same" while the SID is equal. WP13. |
| A6 | Manual versus automatic cannot be told | **M** | `GroupState.Cause` = `failure` / `other` / `unknown`, set by the engine from fact history, informational only. Revertive automatic revert also switches healthy to healthy, so "manual" cannot be claimed. |
| A7 | Limits (7 TS, 8 service backups), `backupSwitching` | **M** | Limits are validations in tests only. The flag has no per-object REST field [V], so no `Policy` field. State text for `carrying_lost` is neutral ("the device switches unless configured not to"). Cap of 5 backup chains stays (owner Q6); the count of omitted chains is shown. |
| A8 | HA details: split-brain, Live-Live `node_active`, N:1 inventory, settings-sync name | **D** | Split-brain is [V p.1015] and valuable (backlog rank 1). Live-Live node_active behaviour depends on Output Streaming Auto [A]. |
| A9 | Inactive HA node is idle by design | **A** | [V lab MUX 02]. `LegFacts.ReceiveState`, `NodeInactive` give state `n/a` or idle. |
| A10 | HM evidence richer (alarm 795, per-leg counters) | **A** | [V p.985, p.1049, lab alarm 795 nb on]. `GroupFacts.MergeLost` from 795, 1026, 1028. Fix the sentence "no per-leg status" in ARCHITECTURE §7.4. Per-leg counters: **D**. |
| A11 | Alarm id catalogue gaps | **A** | [V] ids 134, 136, 116, 57, 547 have nb off; 795, 1026, 1028, 551, 65, 115, 137, 256, 910, 887 have nb on. WP10 table. |
| A12 | Missing kinds: statmux, SDI alternates, anycast, synced backup, bonds | **D** | No lab evidence. |
| A-rec | `Seamless` on legs (CDN vs source) | **D** | Low value (p.244-245). |
| A-rec | `splice_insertion` as a leg kind | **R** | A splice is not a leg; WP12 is separate. |
| A-rec | Lift cap of 5 chains | **R** | Owner decided 5; legs are not chains. |

## Review B (alarms)

| # | Finding | Decision | Reason and evidence |
|---|---|---|---|
| B-A | Northbound-disabled alarms recoverable via Status | **A** | [V capture, p.1105, p.1107]. WP11. The loop must add `?openAlarms=FromLevel`; it is not made today. |
| B-B | Id 994 collision | **A** | [V]. Key by (app, id). ECT Timeout becomes `other`, device severity. |
| B-C | Packager prefix overrides device severity | **A** | [V code, lab ids 970, 995, 1015, 962]. Prefix rule: device severity, service-affecting only for Major or Critical. |
| B-D | Licence states | **M** | [V p.94-95]. Evaluation Period Expired is critical. Authorization Expired is major (streaming continues). Out Of Compliance is warning with `oocTimeLeft` escalation. Temporary: no alarm until little time left. Spellings [A]: match tokens. WP10. |
| B-E | Unmapped Major alarms (about 60) | **A** | [V: 180]. Explicit table by group (§4), no blanket rule. |
| B-F | `other` never service-affecting | **M** | [V p.1105]. A blanket "Major in `other` is service-affecting" would turn about 100 SCTE, VideoGuard, watermark and statmux alarms into service ALARMs. The override mechanism (`alarm_override`) already exists. Explicit list only. Owner decision Q4. |
| B-G | SRT/RIST/Zixi connection alarms are output-side | **D** | Needs a caller/listener split. |
| B-H | Mixed fallback stronger state | **A** | Covered by A1. |
| B-I | `behaviour` ignored; transient alarms | **D** | Low value. |
| B-J | Stale alarms on stopped streams; intentional stop | **D** | Medium effort, backlog rank 3. |
| B-K | Packager publish Auto/Paused | **D** | The REST enum is [A]. |
| B-L | DpiStatus, Sources/Statistics, metric families | **M** | DpiStatus **A** (WP12). Sources/Statistics and metrics **D**. |
| B-rec7 | Hardware alarms to equipment | **A** | DekTec 32788, 32789 `equipment`, not service-affecting. WP10. |
| B-rec6 | `scte` category | **R now** | A new category needs the override CHECK, UI lists and policy rows. Splice alarms go to `other`, pinned not service-affecting. |

## Review C (services)

| # | Finding | Decision | Reason and evidence |
|---|---|---|---|
| G1 | Loop-through MPTS is one service of N programmes | **A** | [V lab, p.282-283]. WP13 splits it per programme. |
| G2 | Packager union merges programmes | **M** | Name veto rejected [V lab names]. Report-only warning keyed on the base name (name without trailing `[...]` / `(...)`). |
| G3 | Merged services carry on air | **A** | [V p.370, p.1002]. Merged legs are always carrying. Alarms on them have impact `service`. |
| G4 | Alternates are switching | **A** | A3. |
| G5 | Name/SID matching | **M** | A5. |
| G6 | Weak keys zixi and rtmp | **D** | |
| G7 | Mirror, probe, UDP overrule, anycast | **D** | |
| G8 | 2110/2022-6/NDI keys | **D** | |
| G9 | FQDN on UDP outputs | **D** | |
| G10 | Statmux pools | **D** | |
| G11 | ABR syncUUID | **D** | |
| G12 | Source IP changes | **D** | |
| G13 | Dynamic population | note only | |
| G14 | One input to the vMFP several times | note only | |
| C-conf | NonRevertive on backup is an exception | **M** | Owner rule kept: OK with INFO. The INFO text says a manual "Revert to Main" is needed and that the DCM marks the state with an exclamation mark. |
| C-conf | Synced Service Backup couples two devices | **D** | |
| C-conf | Policy omits "Don't switch" | **M** | See A7. |
| C-conf | Level list lacks anycast, statmux, Zixi backup IP | **D** | No new `Level` values now. |

---

# 2. Exact deltas to the frozen wave-0 files

The wave-0b stub engineer (WP9) applies all of these in one commit before wave 1 restarts. Each file is named; the new text replaces or adds as stated.

## 2.1 `internal/redgroup/types.go`

**Add after the `Role` constants:**
```go
	// RoleVirtual is an alternate with no input (guide p.845): it has no entity, is never lost, and is only ever "on air" or not.
	RoleVirtual Role = "virtual"
```

**Add to `LegHealth`:**
```go
	// LegNA: not evaluated. A virtual alternate, an alternate (program-switching root) that is not on air, a leg whose
	// device is an inactive HA node. It is never lost and never counts as healthy or lost.
	LegNA LegHealth = "n/a"
```

**Add to `State`:**
```go
	// StateSwitched: a program-switching alternate is on air. Information only: never a warning, never protected.
	StateSwitched State = "switched"
```

**Add to `Impact`:**
```go
	// ImpactNone: the alarm does not count for the service (an idle alternate, a virtual leg). Written to alarm_impact as 'none'.
	ImpactNone Impact = "none"
```

**Replace the `Policy` rule methods** (delete `OnBackupIsAbnormal()` and `StandbyMayBeIdle()`):
```go
// OnBackupIsAbnormal is the owner rule, in one place. Revertive warns while on a backup. Floating and NonRevertive are
// normal on a backup. Mixed behaves like Floating on its regular legs and is abnormal only on its fallback leg
// (guide p.969, p.1003). A mode the device did not report is no judgement: the monitor never assumes a mode.
func (p Policy) OnBackupIsAbnormal(onFallback bool) bool {
	switch strings.ToLower(p.Mode) {
	case "revertive":
		return true
	case "mixed":
		return onFallback
	}
	return false
}

// NeedsManualRevert says the INFO note must tell the operator that only a manual "Revert to Main" returns the
// channel to its main (NonRevertive, guide p.1002-1003, p.123).
func (p Policy) NeedsManualRevert() bool { return strings.EqualFold(p.Mode, "NonRevertive") }

// StandbyMayBeIdle: Auto activation applies only to SRT, RIST and ABR2TS backups and is refused by the device with
// Revertive or Mixed (guide p.971, API doc backupActivationMode). false whatever the activation says when the
// master switch IdleStandbyIsNormalWhenAuto is off.
func (p Policy) StandbyMayBeIdle(legProtocol string) bool {
	if !IdleStandbyIsNormalWhenAuto || !strings.EqualFold(p.Activation, "Auto") {
		return false
	}
	if strings.EqualFold(p.Mode, "Revertive") || strings.EqualFold(p.Mode, "Mixed") {
		return false
	}
	return AutoCapable(legProtocol)
}

// AutoCapable: the transports whose backup can be inactive until needed.
func AutoCapable(protocol string) bool {
	switch strings.ToUpper(protocol) {
	case "SRT", "RIST", "HLS", "DASH", "HTTP":
		return true
	}
	return false
}

// FallbackPos is the position of the fallback leg of a Mixed group: the backup leg of the main chain with the
// highest Index (the lowest priority). -1 when the mode is not Mixed or the chain has fewer than two backups.
func FallbackPos(g Group) int
```

**Doc line on `Leg.EntityID`:** "empty only for `RoleVirtual`".

**Add fields:**
```go
// LegState gets:
	Chain int `json:"chain"` // position of the root of the chain the leg belongs to (== Pos for a root)
// GroupState gets:
	Program  int    `json:"program"`            // position of the program root on air (the main root unless switched)
	Switched bool   `json:"switched,omitempty"` // an alternate root is on air
	Fallback bool   `json:"fallback,omitempty"` // Mixed: the fallback leg carries
	Cause    string `json:"cause,omitempty"`    // "failure" | "other" | "unknown": set by the redundancy engine, never by Evaluate
// LegFacts gets:
	Protocol     string // entity.Protocol of the leg endpoint: SRT, RIST, HLS, DASH, HTTP, UDP ...
	ReceiveState string // entity attr receiveState: "Active", "Inactive" or "" (not reported)
	ReceiveMode  string // entity attr receiveMode: "On", "Auto", "Off" or ""
	NodeInactive bool   // the endpoint's device reports itself Inactive in a Main/Backup pair (not Live-Live)
// GroupFacts gets:
	InBackupFreshFor time.Duration // 0 means GaugeFreshFor; ProcessingFreshFor for svc_alternate (the status is polled in turn)
	MergeLost        bool          // an open alarm 795, 1026 or 1028 is bound to the owner (a merge leg is not received)
```
```go
const ProcessingFreshFor = 5 * time.Minute // processing status (serviceInBackup) is polled in turn, about every 2 minutes
```
No new `Level` values. [Backlog: `sdi_alternate`, `statmux`, `anycast`, `synced_service`.]

## 2.2 Rule text of A.3 (replaces the corresponding text in `docs/REDUNDANCY_REBUILD.md`; WP5 implements it)

**Definitions.** A *root* is a leg with `Parent == nil` and a role in {main, alternate, virtual, merged}. The *chain* of a root is the root plus every leg of role `backup` whose Parent path ends at it. A TS group (`input_ts`) is one chain: the main root with every backup's `Parent` = 0 (WP1 sets that); an `input_url` group has the same shape but is never evaluated (no state, no alarm). A `merge`-selection group (`input_merge`, `out_merge`) has no chains: all legs carry.

**`ActiveLegs`:**
1. `merge`: all positions, Known, basis "merge".
2. Otherwise compute the REST active set `S` (`g.ActiveSet()`), freshness as before (`RESTFreshFor`), and the gauge boolean `InBackup` with freshness `InBackupFreshFor` (default `GaugeFreshFor`).
3. The *program root* P is the root of the highest-position leg in `S` among roots of role main, alternate or virtual. If both a root and one of its backups are marked Active, the deepest leg carries. If `S` is empty or stale: P = the main root, Known=false, basis "inferred".
4. Merged roots are always on air.
5. The gauge decides only whether chain(P) is in backup, with the conflict rule of A.3 applied inside chain(P): the boolean comes from the newer sample; REST names the leg; if the boolean is true and chain(P) has exactly one backup, that backup; otherwise Known=false.
6. `Active.Pos` = the carrying leg of chain(P) plus the carrying leg of every merged chain. The carrying leg of a chain is its deepest Active leg, else its root.

**`LegHealthOf(g, pos, lf, carrying)`:**
- Virtual leg, or an alternate chain not on air: `LegNA`.
- `lf.NodeInactive`: `LegNA` ("device is an inactive HA node").
- Not reachable: `lost`.
- Any `lf.Alarms`: `lost`.
- `lf.Loss == true`:
  - If the leg is not carrying, reachable, has no alarms, and **either** `lf.ReceiveState=="Inactive"` and (`g.Policy.Activation=="Auto"` or `lf.ReceiveMode=="Auto"`) **or** (`g.Policy.StandbyMayBeIdle(lf.Protocol)` and `lf.ReceiveState==""`): health `ok`, `idle=true`, reason "standby idle (activation Auto)". The switch `IdleStandbyIsNormalWhenAuto` governs both clauses.
  - Otherwise `lost`.
- `lf.Loss == false` and no alarms: `ok`.
- No gauge, no alarms: `unknown` when `FlagsAt` is zero, else `ok`.

**`Evaluate`:**
1. Compute Active and the chain set E = chain(P) plus the merged chains. Chains of non-program alternates are not evaluated (all legs `LegNA`).
2. For each chain in E with at least 2 legs run the select rules: let `notLost` = legs with health ok, degraded or unknown.
   - `both_lost`: every leg lost.
   - `carrying_lost`: the carrying leg is lost and not both_lost.
   - `on_backup`: the carrying leg is not the chain root.
   - `redundancy_lost`: `notLost < 2` and at least one lost.
   - else `ok`.
   - `unknown` if every leg is unknown.
3. A chain with a single leg is not a redundancy statement: it contributes `ok` and is never part of `both_lost` or `redundancy_exhausted`. A loss on it is the service's own loss and is raised by the leg's own alarm.
4. Group state = the worst of the chain states by precedence `both_lost > carrying_lost > redundancy_lost > on_backup > switched > unknown > ok`. `switched` applies when P is not the main root.
5. `OnBackup` = chain(P) carries a non-root leg (or Known=false in backup). `Fallback` = the carrying leg is `FallbackPos`. `Redundancy` = any evaluated chain with at least 2 legs has `notLost < 2`.
6. `Protected = OnBackup && (policy.OnBackupIsAbnormal(Fallback) || Redundancy)`. `Switched` is never protected.
7. `Health`:
   - `both_lost` → ALARM.
   - `carrying_lost`, `redundancy_lost` → WARNING.
   - `on_backup` → WARNING iff `Protected`, else OK with `Note`.
   - `switched` → OK with `Note` "program switched to alternate #n; a deliberate switch".
   - `unknown` → UNKNOWN.
8. **`Note` texts (exact):**
   - Floating: "Floating: running on backup #<i>; that is how this mode works."
   - NonRevertive: "NonRevertive: running on backup #<i>; it returns to the main only by a manual 'Revert to Main' (the DCM itself marks this state with an exclamation mark)."
   - Mixed regular: "Mixed: running on regular backup #<i>."
   - Mode not reported: "Redundancy mode not reported by the device: running on backup #<i>."
   - `carrying_lost`: "The carrying leg is lost; the device switches unless it is configured not to switch to a lost backup."

**`LegImpact(g, st, pos)`:**
1. `ImpactNone` if the leg is `LegNA` and not carrying (idle alternate, virtual, inactive node).
2. `ImpactService` if the leg carries.
3. `ImpactService` if the leg is in a merged chain and has no other healthy leg in the chain.
4. Select: `ImpactService` if no other leg of its chain is `ok`, else `ImpactRedundancy`. Merge selection: the same test over all legs.
5. A leg not found: `ImpactService`.

## 2.3 `internal/adapter/vdcm/groups.go` (WP1 C1 deltas)

- `GroupLeg.Role` may be `redgroup.RoleVirtual`. A virtual leg has a zero `Entity`, `RawID` = the zero UUID or "", and `AlternateID` set.
  - An `alternateSources[]` entry whose `sourceServiceId` is empty or the zero UUID becomes a virtual leg. It is no longer skipped and no longer counted in `b.unresolved`.
- **Parent rule, exact:** every backup leg has `Parent` = the position of the root it backs up. For TS groups that is 0. A leg from `backupServices[]` of an alternate entry has `Parent` = the position of that alternate leg. A leg from `mergedServices[].backupServices[]` has `Parent` = the position of the merged leg. `Parent = -1` only for roots.
- **Role rule:**
  - `main` for the configured main input; `alternate` for the other entries of `alternateSources[]`.
  - `backup` for `backupServices[]` and `mergedBackupServiceId`.
  - `merged` for `mergedServices[]`.
- **Policy sources:**
  - `input_ts`: `tsBackup{tsBackupMode, backupActivationMode, delayMainToBackup, delayBackupToMain}`.
  - `svc_alternate`: `processing.serviceBackup{serviceBackupMode, delayMainToBackup, delayBackupToMain}` [V lab raw].
  - `out_alternate`: the output service's own `serviceBackup` from `GET /api/v2/OutputServices` (2026-11-12; not in the routing list, not in `BulkAlternates`), only for a group that has a backup service. `Policy{}` (mode unknown) for alternates alone and for a device that does not answer it.
  - `Activation` for `svc_alternate` / `out_alternate`: "".
- `RedundancyState.Groups` (fast loop) uses the same shape with `Entity` zero and `RawID` set. Virtual legs there have `RawID` = the zero UUID and `AlternateID` identifies them.

## 2.4 `internal/store/migrations/00029_redundancy_groups.sql` (WP2 owns; WP9 applies the edit)

In `redundancy_leg`, change two lines:
```sql
  entity_id    uuid REFERENCES entity(id) ON DELETE CASCADE,       -- NULL only for role 'virtual'
  role         text NOT NULL CHECK (role IN ('main','backup','alternate','merged','virtual')),
```
and add after the table:
```sql
ALTER TABLE redundancy_leg ADD CONSTRAINT redundancy_leg_entity_chk CHECK (entity_id IS NOT NULL OR role = 'virtual');
```
Nothing else changes. `redundancy_leg_entity_idx` stays. The `programme` column stays (the hook for sticky identity and a later declaration). No `alarm` column is added: the northbound recovery needs none (§4.2).

## 2.5 `internal/redstore/store.go` (WP2)

- `Load` returns `EntityID == ""` for virtual legs.
- `FromInventory` accepts virtual legs without an id.
- `ReplaceDevice` never touches `programme` of an unchanged leg (the programme value is excluded from `content_hash`).
- **New function:**
```go
// SetProgramme records the programme verdict of one leg ("same", "other" or ""); it is the only writer of redundancy_leg.programme.
func SetProgramme(ctx context.Context, q Queryer, groupID string, pos int, programme string) error
```

## 2.6 `internal/appsettings/redundancy_model.go` (WP9)

Add three booleans to `RedundancyModel`, all default false, none validated:
```go
	StatusAlarms  bool `json:"statusAlarms"`  // WP11: read Status?openAlarms=FromLevel and merge it with the open set
	SpliceMonitor bool `json:"spliceMonitor"` // WP12: discover splice channels and poll DpiStatus
	CatalogueV2   bool `json:"catalogueV2"`   // WP10: classify alarms by (app, id) with the new table
```
`DefaultRedundancyModel` returns them false. A stored value without the keys reads false. The existing GET and PUT routes carry them; the audit action stays `settings.redundancy_model.update`. With all three false, behaviour is unchanged.

## 2.7 `internal/path/model.go` and `model_v3.go` (WP4)

- Add to `Node`: `Splice []redgroup.SpliceState json:"splice,omitempty"` (live, set by the serving store).
- `TopologyHash` projection additionally zeroes `Node.Splice` (it is state, not topology).
- `RLeg.Role` may be `"virtual"`. `RLeg.Entity` is "" for a virtual leg; WP4 sets `Name` ("virtual alternate").
- `RGroup.State` stays the only place where `GroupState` lives.
- `RGroup.Legs` keeps the order of `Group.Legs`. A leg's chain is derivable from `Parent`, so no new field.
- **`MaxBackupChains`:** 5 (as already agreed).

## 2.8 `internal/service/options.go` and `build.go` (WP3a), `relations.go` (WP3b), `query/relations.go` (WP7)

- `Options` gains `SplitLoopThrough bool`. `Component` gains `Warnings []string` (one line each; WP13 fills them).
- `BackupRelation` gains `LegRole string` ("backup", "alternate" or "merged"; "" means "backup"). `BackupRelationSQL` gains a **10th column** `leg_role`:
  - Branch 1 (the ts_backup branch) returns `'backup'::text`.
  - Branch 2 returns `l.role`. For `merged` legs, `active` is `true` (a merged leg always carries): `CASE WHEN l.role = 'merged' THEN true ELSE COALESCE(l.active, false) END`.
  - Every existing consumer selects by name or by the first 9 columns, so none breaks.
- `BackupNotes` explains a WARNING, so it returns notes only for `leg_role IN ('backup','merged')`. A switched alternate has an INFO line in the service detail from the path state, not a protection note.
- `query/relations.go` `serviceRelation` gains `LegRole string json:"legRole,omitempty"` next to `Level`. `web/src/api/relations.ts` gains `legRole?: string`. The chip text is "Backup service: X" for `backup`/`merged` and "Alternate programme: X" for `alternate`.

## 2.9 New frozen type file `internal/redgroup/splice.go` (WP9 stub, final)
```go
package redgroup

import "time"

// SpliceState is the live state of one splice channel (an output service with DPI or LSS configured). It is not a redundancy group.
type SpliceState struct {
	ServiceEntityID string    `json:"serviceEntityId"` // the output service
	Name            string    `json:"name"`            // outputSpliceName, else the output service name
	Mode            string    `json:"mode"`            // dpi.mode as the device says it (e.g. AdInsertion); "" when only LSS is configured
	LSSMode         string    `json:"lssMode,omitempty"`
	State           string    `json:"state"`           // "primary" | "insertion" | "alternate" | "" (unknown)
	Since           time.Time `json:"since,omitempty"` // when the state last changed, as seen by the monitor
	LastError       int       `json:"lastError,omitempty"`
	NextSpliceS     int64     `json:"nextSpliceS,omitempty"`
	Paused          bool      `json:"paused,omitempty"`
	ObservedAt      time.Time `json:"observedAt"`
}
```

## 2.10 New stubs (wave 0b)

- `internal/alarm/catalogue.go` (WP10): `func CatalogueV2Entry(app string, id int) (Classification, bool)` (named V2 because overrides.go already has `type CatalogueEntry`), `func IsMergeLoss(app string, id int) bool`, `func IsSpliceAlarm(app string, id int) bool`, `var UseCatalogueV2 atomic.Bool`. All return false or zero until WP10.
- `internal/correlation/wholets.go` (WP13): `func ltsRefs(o *Entity, children map[string][]string, segsOf map[string][]int, byID map[string]*Entity, split bool) []svcRef`, returning the legacy references. `services.go` (WP3b) calls it once from `outServices`.
- `internal/correlation/sticky.go` (WP13): `func sameProgrammeSticky(nameMatch, sidEqual, alreadyMember bool) bool { return nameMatch }`.
- `internal/service/loopthrough.go`, `identity.go` (WP13): empty files with package clauses; `BuildWith` ignores `SplitLoopThrough` until WP13.
- `internal/adapter/vdcm/status_alarms.go` (WP11), `internal/adapter/vdcm/dpi.go` (WP12): empty files. WP1 must not touch these two names.
- `internal/splice/doc.go` (WP12): package clause.

---

# 3. Splice and program-switching monitoring (not a redundancy group)

**What is read.**
- **Discovery loop `splice_discover`** (collector loop, interval 1 h, jittered, skipped when `SpliceMonitor` is false). For each live output service of the device it calls `GET /OutputServices/{id}/Processing`, two at a time, through the shared client limiter. It keeps `dpi.mode`, `dpi.paused`, `dpi.outputSpliceName` and `lss.mode`.
- A service with `dpi.mode` or `lss.mode` other than Disabled (or empty) becomes a row of `splice_channel`. A service whose mode is Disabled has its row deleted.
- **Poll loop `splice_poll`** (interval 30 s). For each channel with a DPI mode it calls `GET /OutputServices/{id}/Processing/DpiStatus`. A device is polled for at most 20 channels per tick, in order, with the rest on the next tick.
- Load: [V] the lab has no DPI-configured services, so the poll costs 0. Discovery costs one call per output service per hour (about 0.003 requests per second per device at 12 services). If DpiStatus returns 404, 409 or 410 for a service, its row is marked `state=''` and it is not polled for an hour.

**Storage (migration `00030_splice_channels.sql`, WP12):**
```sql
-- +goose Up
CREATE TABLE splice_channel (
  entity_id     uuid PRIMARY KEY REFERENCES entity(id) ON DELETE CASCADE,  -- the output service
  vdcm_id       uuid NOT NULL REFERENCES vdcm(id) ON DELETE CASCADE,
  mode          text NOT NULL DEFAULT '',      -- dpi.mode as the device says it
  lss_mode      text NOT NULL DEFAULT '',
  paused        boolean NOT NULL DEFAULT false,
  splice_name   text NOT NULL DEFAULT '',
  state         text NOT NULL DEFAULT '' CHECK (state IN ('','primary','insertion','alternate')),
  state_since   timestamptz,
  last_error    int,
  next_splice_s bigint,
  ad_servers    text[] NOT NULL DEFAULT '{}',
  configured_at timestamptz NOT NULL DEFAULT now(),
  observed_at   timestamptz
);
CREATE INDEX splice_channel_vdcm_idx ON splice_channel (vdcm_id);
-- +goose Down
DROP TABLE IF EXISTS splice_channel;
```
A state change writes an `event` row of kind `splice_state` (payload `{service, name, from, to, error}`). [A: consumers of `event` ignore unknown kinds; WP12 verifies with a test that the timeline and SLA queries do not choke.]

**How it appears.**
- **Path:** each output node whose output service is a splice channel carries `Node.Splice[]` (A.8 delta §2.7), merged live at serve time and excluded from the hash. The UI shows a pill: "SPLICE: primary" (gray), "SPLICE: insertion" (INFO tone), "SPLICE: alternate" (INFO tone), with `lastError != 0` shown as a red indicator (the guide's red marks, p.839).
- **Service detail:** `GET /services/{id}` gains `splice: [SpliceState]` and `splicing: bool` (any channel in `insertion`).
- **Health:** none. An active insertion never changes health, never counts as `running_on_backup`, never as `protected`.

**Alarms (all `other`, pinned not service-affecting, device severity; table in §4):** 137 Splice problem, 256 Splice_request Denied, 547 Splice Aborted On Video Loss, 910 Overlapping use of TS for ad insertion, 838 Video Codec Not Supported On Splicer, 57 Insertion Channel Active. Ids 57 and 547 have nb off [V], so they appear only with WP11 on. 115 "Selected Alternate Service Not Present" is a switching alarm and is classified separately (loss, service-affecting, Q4; [A]).

**A backup transition during a splice.** [V GS p.1003, p.969] a transition during a splice can interrupt the splice. In the redundancy engine (WP5, wave 3), when a group's carrying leg changes (any group of a service) and any splice channel of that service is in `insertion`, or changed state in the last 10 s, the finding detail gets `duringSplice: true` and the INFO note "A backup transition happened during a splice; the splice may have been interrupted." Nothing else changes. If a splice is `insertion` the service is flagged `splicing` for the UI. The engine reads the channels through `splice.Load(ctx, q, serviceEntityIDs)`.

---

# 4. Alarm policy and northbound recovery

## 4.1 WP10: classification table, licence, switch

**Scope.**
1. **Key by (app, id).** New `type alarmKey struct{ app string; id int }` and `byKey map[alarmKey]entry`. Normalise `RawAlarm.App` to `XGRESS`, `VMFP`, `Node` (case-insensitive). Lookup order for catalogue v2: (app, id); then the id-only table for ids not in `ambiguousIDs` (`{994}`); then the name rules; then the device-severity rule. The v1 table and `Classify` stay untouched.
2. **v2 entries take the device severity** (`FromVDCMSeverity`), not the category default. Existing v1 ids keep today's classification so no existing result moves (a snapshot test over every v1 id).
3. **Packager prefix rule (v2):** severity = device severity; service-affecting iff the device severity is Major or Critical. The four exact ids stay as today.
4. **Pinned entries.** An entry has `pin bool`: a pinned `other` entry is never promoted by any future blanket rule.
5. **`other` rule:** default unchanged (not service-affecting). Only the explicit list below is service-affecting. [Q4: owner can switch to the blanket rule; the code keeps a constant `OtherMajorIsServiceAffecting = false`.]
6. **Coverage test:** for every (app, id) in `reference/captures/*/api_v2_AlarmSettings_{Node,Xgress,vMFP}.json` with severity Major or Critical, v2 has an explicit entry or an explicit "`other`, reason" line. Collision test: 994 gives two different results for `Node` and `XGRESS`.
7. **Hardware:** 32788 and 32789 → `equipment`, not service-affecting.
8. **Licence** (`internal/health/conditions.go`, `licenceConditions`): match the state text case-insensitively by tokens.
   - "evaluation" with "expired" → critical, `licence_state`.
   - "authorization" with "expired" → major.
   - "compliance" → warning, escalating to major when `oocTimeLeft` is under 2 days.
   - "evaluation" alone → warning.
   - "temporary" → no state alarm; the lease alarm applies when the time left is under `LeaseWarning`.
   - `authorized` → none. Containers (`hostData.deployMode` not `bareMetal` and not an appliance [A]) raise no licence alarm.
9. **Switch:** `alarm.UseCatalogueV2` (atomic) is set by the wiring from `RedundancyModel.CatalogueV2` every 5 s.

**Proposed classification of the previously unmapped alarms** (app / id; category; svc). Device severity unless noted. Everything not listed and Major or Critical is `other`, not service-affecting, pinned, with a reason line.

| Group | Ids | Category | svc |
|---|---|---|---|
| Bandwidth and bitrate (packets dropped or TS Out Loss) | XGRESS 6, 38, 913, 544; 48, 78 | `equipment` (6, 38, 913, 544), `loss` (48, 78) | yes |
| Output cannot stream | Node and XGRESS 969 (IP Alias Error), XGRESS 918 (VLAN missing), 893 (FQDN not resolved), Node 114 (Port In Use) | `equipment` | yes |
| A/V processing failure | VMFP 996, 997 (video, audio output loss), 843 (Processing Error), 857 (MFP Overload), 998 (Video Format Not Supported), 95 (Format Mismatch), 92 (Audio Mismatch), 90 (No PCR Present), 564 (Audio Encoding Failure) | `av` (90: `timing`) | yes |
| SDI and essence input loss | VMFP 816, 1, 888, 1004 | `loss` | yes |
| Input connection loss | XGRESS 1025, 1027, 1017, 1019, 1007, 992 (Zixi), 984 (SRT receiver buffer overflow) | `loss` | yes |
| RTMP | XGRESS 937 (server not connected) | `loss` | yes; 897 (invalid content) `av`, yes |
| CA that stops content | XGRESS 524, 990, 545, 991, 19; Node and XGRESS 898 | `ca` | yes |
| ECMG, EMMG, CWG, PSIG, EIS, EMM resources | Node 18, 21-24, 30, 529, 530, 896, 916, 994 | `ca` | no |
| Output control | XGRESS 1021-1024; VMFP 1023, 1024 | `equipment` | yes |
| Redundancy and HA | 134, 136, 116 (Xgress and VMFP), 135, 117, 74, 77, 84, 551, 65, 941, 1008, 971, 972, 993 | `redundancy` | no |
| Hitless merge | XGRESS and VMFP 795; XGRESS 1026, 1028; VMFP 791, 792, 794 | `redundancy` (791, 792, 794: `other`) | no |
| Switching | XGRESS 115 | `loss` | yes (Q4, [A]) |
| Splice and SCTE | XGRESS 137, 256, 547, 910, 838, 57; VMFP 940; Node 806; VMFP 978, 979 | `other` | no (pinned) |
| Packager | all `Packager ...` ids | `packager` | by the new prefix rule |
| Packager HA | XGRESS 890, 912 | `redundancy` | no |
| Hardware | Node 32788, 32789 | `equipment` | no |
| Statmux and URC | XGRESS 534-537, 770-778, 785, 786, 960, 961; VMFP 775, 830-832, 964, 965, 986, 988 | `other` | no (pinned; statmux is backlog) |
| Watermarking | XGRESS 900-905 | `other` | no (pinned) |
| Everything else (captions, logos, subtitles, VBI, Dolby E, ST2110, ASI/dejitter resets, max clients 943, 944, 982) | | `other` | no |

[A] The category and svc choices for ids not in the guide's text are my reading of the alarm names and the pages cited in review B. The owner confirms the service-affecting rows once (Q4).

**Tests:** v1 snapshot unchanged; every row above; the 994 split; packager severity cap (970 Warning stays Warning, not service-affecting); the coverage test; licence state table; `go test ./internal/alarm ./internal/health`.

**Size:** M. **Files:** `internal/alarm/{policy,catalogue}.go` (+tests), `internal/health/conditions.go` (+tests). **Depends on:** the wave-0b stub only.

## 4.2 WP11: northbound recovery

**What:** while `StatusAlarms` is true, each open-set reconcile also reads the Status alarms and reconciles the union.

**Where and how.**
- `internal/adapter/vdcm/status_alarms.go` (new file): `func (c *Client) StatusAlarms(ctx) ([]RawAlarm, StatusAlarmsInfo, error)`. It issues `GET /api/v2/Xgress/Status?openAlarms=FromLevel`, `/vMFP/Status?openAlarms=FromLevel` and `/Node/Status?openAlarms=FromLevel` (the query value URL encoded as the API says). Each response's `alarms[]` becomes `RawAlarm` with `App` = `XGRESS`, `VMFP`, `Node` per endpoint, `Status` "", `Class` "", `Number` 0, `Behaviour` as given, `DeviceTime` as given.
- `StatusAlarmsInfo{Incomplete bool}`. A 403, 404 or 410 (the release or account does not offer it) is skipped silently. Any other error sets `Incomplete = true`.
- `internal/monitor/alarms.go` `reconcile`: after `c.OpenAlarms(ctx)`, if `StatusAlarms` is enabled it calls `c.StatusAlarms(ctx)` and builds the union, deduplicated by `RawAlarm.IdentityKey()`. The open-set entry wins. Then it calls `Ingestor.ReconcileOpenOpts(ctx, id, union, ReconcileOpts{NoInfer: info.Incomplete})`.
- `internal/alarm/ingest.go`: new `type ReconcileOpts struct{ NoInfer bool }` and `ReconcileOpenOpts`. With `NoInfer` it raises and resets counters but does not count misses or clear. `ReconcileOpen(ctx, id, open)` calls it with the zero value (unchanged behaviour).

**Idempotence and binding.**
- An alarm in both sets has the same identity key and is one alarm. A status-only alarm has the same `identification` and is bound by the existing binder.
- The raise time of a status-only alarm is the time of first sight (the open set has the same caveat, ARCH fact 12). Debouncing begin and end are not applied by the device to Status, but the monitor's own soak applies.
- A second identical reconcile writes nothing. An alarm absent from the union for 2 reads is cleared as inferred, as today.

**Load.** +3 REST calls per 60 s per device (about +0.05 requests/s, +7 % on the measured 0.7/s). The 30 s status loop already calls Xgress, vMFP and Node Status, but without the query (alarms are not in the answer), so it cannot be reused without changing its three calls and sharing the result across packages. That optimisation (zero extra calls) goes to the backlog. The payload per call is about 8 KB (Xgress, [V capture]).

**Visible effect to announce.** With the switch on, previously invisible alarms appear: on 203.0.113.103 at least `TS Loss` and 8 "Destination IP Not Reachable Through ICMP". Default is off.

**Tests:** capture-based adapter parse of the three payloads; union test (the 203.0.113.103 capture yields the 9 extra alarms); integration `bk_wp11`: first reconcile raises, second is a no-op, `NoInfer` keeps alarms across a failed read, two clean reads without an alarm clear it; setting off means no call is made. **Size:** M. **Files:** `adapter/vdcm/status_alarms.go` (+test), `monitor/alarms.go` (+tests), `alarm/ingest.go` (+tests). **Depends on:** the wave-0b stub.

---

# 5. Identity work packages

**Where each union can merge programmes, and what is done:**

| Union | Rule | WP |
|---|---|---|
| `service.Build` DSU | Carry edges only. Same programme by construction. No veto needed. | WP3a |
| Loop-through MPTS | Split into one service per programme. | WP13 |
| Downstream match of a whole TS | For N>1 programmes, match by SID then name; no single-service shortcut. | WP13 hook, WP3b call |
| Packager | Warning only. | WP13 |
| Step 4a (TS-backup join) | Strict name match plus sticky rule. | WP3b + WP13 |
| Twin edges (HA) | Unchanged. | no change |
| Reconcile | Delivery-based voting. | WP8 |
| `same_service` override | Operator's decision, no veto. | no change |

**WP13 rules (exact).**
1. **Loop-through split** (`service.BuildWith` with `SplitLoopThrough`, code in `service/loopthrough.go`):
   - For each `ts_routes` edge (source S to loop-through TS L): programmes = the input services of S.
   - If there are 0 or 1 programmes: the legacy component, anchor `ltts:<L native id>`.
   - If there are N>1: one component per programme p with anchor `ltts:<L native id>:<p native id>`, members `{L: output_ts, S: source, p: input}`, `Delivery = [L]`, `Name` = p's name (else `L.Name#<serviceId>`), channel ID from p, else L, else S.
   - With `CarryOnly`, S's backup TSs are `leg` members of every one of the N components.
   - Deterministic order. An alarm on L or S reaches all N; an alarm on a programme's input service reaches only its service.
2. **Whole-TS match** (`correlation/wholets.go`, `ltsRefs`): in groups mode with N>1 programmes, one `svcRef` per programme with `names` = folded names of p, `sid` = p's serviceId and `whole=false`. N=1 keeps today's `whole` behaviour. A downstream input that matches nothing pairs with nothing and yields the existing warning "no service of the stream could be matched".
3. **Packager warning** (`service/identity.go`): `ProgrammeBase(name)` strips trailing `[...]` and `(...)` groups and folds case. If the base names of the output services of one packager differ, `Component.Warnings` gets "packager unions N programmes: ...". [V lab] gives 0 warnings (AP_Bot, hbx+, novax and Warden each have one base).
4. **Sticky same-programme** (`correlation/sticky.go`):
   ```go
   func sameProgrammeSticky(nameMatch, sidEqual, alreadyMember bool) bool { return nameMatch || (alreadyMember && sidEqual) }
   ```
   `alreadyMember` is true when the upstream output service entity is already a member of the stored service. WP3b passes it and records the verdict with `redstore.SetProgramme`. SID equality alone never joins (lab: SID 1 everywhere).

**Tests:**
- Lab: "Syncast Sport" (5), "Multisport" (4) and "Halcyon Channel" (4) split into 5, 4 and 4 services; single-programme loop-throughs keep their anchors.
- Corpus golden: a downstream SPTS tap of one programme of an MPTS joins only that programme's service; a tap that matches nothing stays unlinked.
- Packager warnings: 0 on `whole_lab`; 1 on a synthetic packager with two base names.
- Sticky: names equal → same; name changes, SID equal, already member → stays same; SID differs → other; a different programme with SID 1 never joins.
- Reconcile after the split keeps the id of the component with the most overlap (with WP8's tie rule).

**Ownership.** WP13 owns `service/loopthrough.go`, `service/identity.go`, `correlation/wholets.go`, `correlation/sticky.go` and their tests.

---

# 6. Work packages, waves, paste-ready brief deltas

## 6.1 Full list with ownership (no overlaps)

| WP | Goal | Files owned | Depends on | Size |
|---|---|---|---|---|
| 1 | Adapter groups | `internal/adapter/vdcm/**` except `status_alarms.go`, `dpi.go`; `redgroup/fromedges.go` | wave 0b | M |
| 2 | Migration 00029, `redstore`, discovery apply, fast loop | `store/migrations/00029_*`, `redstore/**`, `discovery/apply.go` | wave 0b | M |
| 3a | Carry-only membership | `service/{build,build_test,options,sync}.go`, `sync_integration_test.go` | wave 0b | S |
| 3b | Cross-device join, relations, shadow plan | `correlation/{services,tsbackup,receivers,run,store,explain,forward}.go` and goldens; `service/relations.go` | WP3a, WP13 stubs | L |
| 4 | Path v3, topology hash, live merge | `internal/path/**` | wave 0b (RGroup types), WP5 types | L |
| 5 | Rules, alarms, shadow | `redgroup/{rules,shadow}.go`; `redundancy/**` | wave 0b | M |
| 6 | Impact, health, incident snapshots | `incident/**`; `service/{health,history}.go` | WP2, WP3b, WP5 | M |
| 7 | UI and query | `web/**`; `query/{relations,protection}.go` | A.8/C5 JSON, fixtures | M |
| 8 | Reconcile veto and anchor | `correlation/{identity,anchor}.go` | wave 0b | M |
| 9 | Contracts, setting, corpus, sim, corrplan, wiring, docs | stubs; `appsettings/{redundancy_model,http}.go`; `cmd/**`; corpus `.json`; `sim/**`; `docs/**`; `Makefile`; `test/**` | wave 0b first | M |
| 10 | Alarm policy catalogue and licence | `alarm/{policy,catalogue}.go`; `health/conditions.go` | wave 0b | M |
| 11 | Northbound recovery | `adapter/vdcm/status_alarms.go`; `monitor/alarms.go`; `alarm/ingest.go` | wave 0b | M |
| 12 | Splice monitor | `splice/**`; `migrations/00030_splice_channels.sql`; `adapter/vdcm/dpi.go` | wave 0b (SpliceState) | M |
| 13 | Identity and loop-through | `service/{loopthrough,identity}.go`; `correlation/{wholets,sticky}.go` | WP3a for the Options flag; WP3b for call sites | M |

Shared-package rule: `internal/alarm` is split by file (WP10 `policy.go`, `catalogue.go`; WP11 `ingest.go`); `internal/adapter/vdcm` is split by file (WP1 all, WP11 `status_alarms.go`, WP12 `dpi.go`); `internal/service` by file (WP3a, WP3b, WP6, WP13).

## 6.2 Order

- **Wave 0b (≤1 day, WP9, one commit):** the deltas of §2. `go build ./... && go vet ./...` and the existing tests pass. Nothing else starts until it is committed.
- **Wave 1, start immediately and in parallel:** WP1, WP2, WP3a, WP4, WP5 (rules first), WP7 (against JSON fixtures), WP8, WP9-rest, WP10, WP11, WP12 (adapter, store, loops), WP13 (service parts).
- **Wave 2:** WP3b (after WP3a merged), WP13 (correlation hooks after WP3b), WP6 (after WP2, WP3b SQL, WP5 types).
- **Wave 2b:** WP12 integration (path live merge via WP4, redundancy "during splice" via WP5).
- **Wave 3:** WP9 wiring, shadow mode on the lab, `corrplan` dry run, owner approval of the diff, then the flip. WP10, WP11 and WP12 ship independently behind their three settings.

## 6.3 Paste-ready additions to the existing briefs

**WP1 (add):**
- Implement §2.3 exactly: `RoleVirtual` legs, the Parent rule, the Role rule, the Policy sources, `Parent` of TS backups = 0.
- Do not touch `status_alarms.go` or `dpi.go`.
- Tests: an alternate with a zero-UUID source becomes a virtual leg (no `unresolved` increment); a backup under an alternate has `Parent` = the alternate's position; a merged leg with 2 backups; Mixed with 3 backups; `out_alternate` policy is empty; the lab golden of A.1 rule 9 with the new Parent values.
- Keep fixtures from the lab raw JSON (policy `serviceBackup` shape from the processing raw).

**WP2 (add):**
- Apply the migration edit of §2.4 and add `SetProgramme` (§2.5). `Load`, `FromInventory` and `ReplaceDevice` handle virtual legs (NULL `entity_id`).
- Tests: a group with a virtual leg round-trips; `SetProgramme` survives a `ReplaceDevice` of unchanged content; the check constraint refuses a NULL entity on a non-virtual leg.
- `Loops.Every` is read from `RedundancyModel.FastEvery()`.

**WP3a (add):**
- `Options.SplitLoopThrough` and `Component.Warnings` exist (WP13 fills them). The `CarryOnly` rules also apply to the alternate role: alternate and virtual legs become `leg` members of the owner (an alternate with its own carry route stays in its own service too).
- Tests: Jackpot and Soccer shapes as before, plus an alternate that is a profile.

**WP3b (add):**
- Add `LegRole` and the 10th SQL column (§2.8); merged legs are always `active`.
- Call `ltsRefs` (WP13) from `outServices` in groups mode, and `sameProgrammeSticky` (WP13) in step 4a and the generalised leg join, passing `alreadyMember` from the stored membership; write the verdict with `redstore.SetProgramme`.
- Tests: relation SQL for `alternate` and `merged` legs; `BackupNotes` returns notes for `backup` and `merged` only.

**WP4 (add):**
- Implement chains (roots, backups by `Parent`) in the builder; one entity may be a leg of several groups with different roles.
- `RLeg.Role` includes `virtual`; `Node.Splice` is live only and excluded from the hash; `Active` of a leg is the deepest Active leg of its chain on the program root.
- Tests: v3 goldens for an alternate with backups, a virtual alternate, a merged leg with a backup, Mixed with 3 backups, a switched program; `Node.Splice` does not change `TopologyHash`.

**WP5 (add):**
- Implement §2.2 verbatim, including the chain evaluation, `LegNA`, `StateSwitched`, `ImpactNone`, the Note texts, the idle rule with `ReceiveState`, `FallbackPos` and `AutoCapable`.
- The engine sets `GroupState.Cause`: `failure` when the previous carrying leg had a loss alarm or loss gauge within the last 60 s before the change, `other` when it was healthy, `unknown` when there is no history.
- Merge groups: `MergeLost` (from `alarm.IsMergeLoss` on the owner) makes the group `redundancy_lost` with the reason "at least one stream not received (alarm 795)"; with both legs lost, `both_lost`.
- Processing groups read `serviceInBackup` from the stored processing status with `InBackupFreshFor = ProcessingFreshFor`.
- Wave 2b: `duringSplice` (§3).
- Tests: every §2.2 row, with the lab MUX 02 and MEG Gridcast idle cases as fixtures; Floating, NonRevertive, Mixed on regular and fallback legs; mode "" gives no judgement.

**WP6 (add):**
- `ImpactNone` rows are written to `alarm_impact` as `'none'` and never to `incident_service`.
- `refreshProtected` uses `GroupState.Protected`; a `switched` group never protects.
- Tests: an alarm on an idle alternate gives `none` (health unchanged); on an active alternate gives `service`; a merged leg alarm gives `service`.

**WP7 (add):**
- Draw `switched` (INFO pill "ALTERNATE ON AIR"), `n/a` legs (grey, "not in use"), virtual alternates ("virtual alternate"), the Mixed fallback marker, the NonRevertive note text, the idle standby tag, `Node.Splice` pills, `legRole` chip text.
- Fixtures: the lab MUX 02, MEG Gridcast, a switched alternate, a splice in insertion.

**WP8 (add):** nothing new except: the tie rule order is delivery count, name equality, anchor equality, anchor order (as already specified).

**WP9 (add):**
- Wave 0b: apply §2 and §2.10.
- Docs: fix ARCHITECTURE §7.4 ("Hitless merge: no per-leg status exists" is wrong: alarm 795 and per-leg counters, p.985, p.1049); add the three settings to API_SPEC; DEVICE_LOAD gets the load lines: fast loop +4 calls per 30 s, status alarms +3 per 60 s, splice discovery about 0.003 requests per second per device plus polls, total about +0.19 requests per second per device in the worst case (+27 % on 0.7/s).
- Wiring: set `alarm.UseCatalogueV2`, pass `StatusAlarms` to `AlarmLoops`, start the splice loops when `SpliceMonitor` is true.

**WP10, WP11, WP12, WP13:** the briefs are §4.1, §4.2, §3 and §5. Each follows the common rules of the earlier note (read-first, owned and forbidden files, scratch DB `bk_wp10` and so on, commands, report).

---

# 6.4 Lab findings of 2026-11-13 (FIESTA, Jackpot): churn of a joined service, the backup's name, the switch flow

Observed on the lab after the owner made the backup TS of xCoder 01 active. Tests: `internal/correlation/churn_integration_test.go`,
`legjoin_rename_test.go`, `internal/service/name_stable_test.go`, `internal/path/carry_integration_test.go`, `live_carry_test.go`.

**Churn of a joined service.** The xCoder's shape is reconstructed from the member list of the stored service (no capture of it after the change is in the repository); the corpus case `pylon_backup_source` has the same shape from a real device. Cause: the device renames an output service to the programme on air. FIESTA's xCoder has an output service fed by the main
input; once the backup TS (which carries Jackpot) was on air that output service was called "Jackpot", the leg join matched the Jackpot upstream
against the owner's output service name (`legJoin.ident`), joined the Jackpot chain of the Source device into FIESTA's service, and the stickiness of
a stored membership kept it there. The service was named Jackpot (`nameOf` took the output service name: a TS backup is a leg source, but only
input services that are legs counted as the backup's programmes). Then every inventory made the Syncer split the stored service (`voteByDelivery`:
the stored name Jackpot and the delivery count gave the row to the Jackpot side, `splitsDelivery` vetoed the absorption of the FIESTA side, so FIESTA was
inserted as a new service) and the correlation merge it back and retire it (without `forwarded_to`: the veto of `reconcile` compared with the keeper's stale
derived name). Fixes: `legOnlyNames` counts the programmes on a leg source; `legJoin.legOnly` makes the backup's programme never the owner's; the
Syncer leaves the split of a service across devices to the engine (`splitsDelivery` is for a service of one device only), whose `Reconcile` gives the
row to FIESTA by delivery count; `reconcile` compares the veto with the name the keeper will carry (`keeperName`). A stored lump of the old behaviour is split once
by the correlation (FIESTA keeps the row, the Jackpot chain gets a new one) and is stable after. Corpus goldens: the groups goldens of
`pylon_backup_source` and `whole_lab` show the programme named after its main (prog-06, not prog-05); legacy goldens are unchanged.
Not verified without the lab: the churn of the other three devices (the same mechanism needs a stored service across devices that holds two
components of one device under two names); the Source chains with no backup TS are not affected.

**Switch flow.** The stored path, the actions and the header agree within seconds of a switch: see ARCHITECTURE "Switch flow" and API_SPEC §3.3. The state
of a group (`redgroup.Evaluate`) judges the freshness of the REST statement and of the in-backup gauge; the builder read the gauge whatever its age, so a
stale gauge could put the backup on air in a stored version while the header said main (test `TestStoredPathFollowsTheLiveStateNotAStaleGauge`), and the
list of actions read the in-device edge of the last inventory only (up to five minutes old). `redundancy_leg.active` is written by the state loop (30 s) and,
for a complete list, by the inventory; a discovery that is partial writes no groups (`Inventory.GroupsComplete`), so for xCoder 01, which is partial every cycle,
the state loop is the only writer and nothing else started the path engine after it. A complete inventory that only moves the flags of the legs is `discovery.Result.Changed() == false` (flags are no topology), so the `After` hook of `cmd/vdcm-monitor/main.go` did not trigger the path engine either: the path followed at the next 30 s tick, after the state loop's own 30 s period. Now `Result.FlagsChanged`, `redstore.Loops.OnChange` and the action's own `Refreshed` hook (state read, `Forget`, `Refresh`, trigger) start it; `Refresh` never skipped a service (`Current` has the 10 s `FreshFor`, which `Forget` and a newly written version now clear).

---

# 7. Ranked backlog (not in this build)

| Rank | Item | Size | Value |
|---|---|---|---|
| 1 | HA split-brain state (both Main/Backup nodes Active; [V p.1015]) | S | high |
| 2 | Output-stopped awareness; stale alarms on stopped streams ([V p.1124]; false alarms on an HA standby) | M | high |
| 3 | Reuse the 30 s Status calls for WP11 (zero extra calls) | S | medium |
| 4 | Synced Service Backup coupling (alarms 941, 1008) | M | medium |
| 5 | SRT/RIST/Zixi connection alarms: caller/listener split | S-M | medium |
| 6 | Per-leg HM counters (Missing Packets on Main / on HM Backup) | M | medium |
| 7 | Mirror port, probe TS, UDP overrule keys | M | medium |
| 8 | UI exposure: licence state, VSM control, streaming Active/Paused/Stopped/Blocked, receive modes, connected clients, Forced SID | M | medium |
| 9 | Live-Live `node_active` in active/active stages ([A] depends on Output Streaming Auto) | S | low-medium |
| 10 | Statmux pools and statmux service backup | L | medium |
| 11 | ST 2110, 2022-6, NDI keys | M | medium if used |
| 12 | ABR `syncUUID` and packager `synchronizationId` twin keys | M | low-medium |
| 13 | Name-follows-leg beyond the sticky rule | S | low |
| 14 | `behaviour` handling for transient alarms | S | low |
| 15 | Packager publish Auto and Paused | S | low-medium |
| 16 | FQDN resolution on UDP outputs; Zixi and RTMP key weight | S | low |
| 17 | Anycast / prioritycast | M | low |
| 18 | `scte` category, `vdcm_dpi_*` metrics | S-M | low |
| 19 | Sources/Statistics collector | M | low-medium |
| 20 | Scrambling and CAS block | M-L | medium |
| 21 | SDI-over-IP alternates (887), HTTP seamless CDN vs source | M | low |
| 22 | PTP and time-sync awareness | M | low |
| 23 | Log access (syslog receiver) | L | low-medium |
| 24 | Tenancy and grouping | M | low |
| 25 | Pair name join: services of the two devices of an HA pair with the same name and the same input are one service (no shared stream key needed); kill switch `pairNameJoinOff`. Implemented, see `docs/DESIGN_PAIR_NAME_JOIN.md` | S | high (the lab pair `oci`) |

---

# 8. Open questions for the owner

1. **Mixed on a regular backup.** The guide marks Mixed on a regular leg as normal and on the fallback leg as red. Default: Mixed on a regular leg is OK with an INFO note; on the fallback it is WARNING.
2. **Floating or NonRevertive on a backup while the former main is still lost.** The mode says "OK with INFO", but with the main lost there is no standby left. Default: WARNING `redundancy_lost` stays (a state fact), and the INFO note appears once all legs are healthy.
3. **Mode not reported by the device.** Default: no judgement (OK with INFO "mode not reported").
4. **Service-affecting alarms.** Default: no blanket "Major in `other`". The explicit list of §4.1 is service-affecting, including 115 (selected alternate not present) as loss. Confirm the list once.
5. **Loop-through MPTS split into one service per programme.** It changes the row count of the 7 lab loop-through services. Default: yes, in groups model only.
6. **Switch defaults.** All of `statusAlarms`, `spliceMonitor` and `catalogueV2` start false. Default: the owner turns each on after reading the effect (new alarms appear with `statusAlarms`).
7. **Evaluation Period Expired severity.** It disables output streaming ([V p.94]). Default: critical on the device, but not deriving service ALARMs for its services (backlog).