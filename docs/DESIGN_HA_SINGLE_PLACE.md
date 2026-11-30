# Design opinion: one place to define HA pairs and pools

Status: proposal for the owner's decision. Author: architect review of 2026-11-13. Code, tests and other docs are not
changed by this document. Nothing was read from the lab: every statement comes from the repository (code, migrations,
fixtures, tests, docs) and from the notes in the project memory.

## 0. Answer in short

Yes, simplify, but not the way the question first suggests. The two places are not two copies of one thing:

* `vdcm.ha_group_id` + `vdcm.ha_role` (columns on the device row) say **who is in which group, in what role**. This is one
  piece of data. A group's "member role" is not stored anywhere else: it IS `vdcm.ha_role`.
* `ha_group` (name, type, mode, `detected`) says **what the group is**. A mode ("Active / Active") or a name is a property
  of the two devices together and cannot live on one device.

The real defect is that the **device dialog writes half of the membership** (`ha_role` only, never the group), and
the **API and the Excel import write both halves independently with no validation**. Nobody enforces that role and group
agree, and every reader picks the half it likes (section 2).

Recommendation: **Option B, strengthened (B+)**. The group is the only place where membership is edited; the device
dialog shows it read-only and offers "Make a pair with...". The stored columns stay (nothing dropped, no data moved), but
they become **server-owned**: one function writes them, validates them and keeps them consistent for every entry point.
Pairs that exist only as a declared role (the lab's MUX 01 / MUX 02) stay working exactly as today until the owner confirms
them with one click; the migration never creates groups by itself. Option C (device is the source, groups derived) does
not make sense and is rejected in section 3.

Does the simplification make sense? Yes for editing and for consistency. No for deleting the group concept, and no for a
big-bang data migration.

## 1. What exists today, and why there are two places

### 1.1 Data (migration 00001, 00027)

| Item | Where | Written by |
|---|---|---|
| `ha_group(id, name UNIQUE, type pair|pool, detected, created_at)` | `00001_baseline.sql:117-123` | `HAStore.Create/Update/Delete` (`internal/correlation/hastore.go:126,154,242`) |
| `ha_group.mode active_standby|active_active`, CHECK only for a pair | `00027_ha_group_mode.sql:14-16` | same |
| `vdcm.ha_group_id` (FK, `ON DELETE SET NULL`) | `00001_baseline.sql:134` | group store (`setMembers`, `hastore.go:219-239`), `PATCH/POST /vdcms` (`registry/prepare.go:64,128-143`), Excel import (`registry/bulk.go:368,426,502-524`) |
| `vdcm.ha_role standalone|main|backup|member|spare` | `00001_baseline.sql:135-136` | the same three writers, plus the device dialog |

### 1.2 What each editor writes

| Editor | Writes `ha_group_id` | Writes `ha_role` | Validates pair/pool rules |
|---|---|---|---|
| Device dialog, "HA role" select (`web/.../VdcmFormDialog.tsx:434-440`, `formState.ts:194,249`, labels `domain/vdcm.ts:12-18`) | **never** (there is no group field; `UI_DESIGN.md:486` still promises "HA group (pick or create)", it was never built) | yes, alone | no |
| HA groups dialog (`HaGroupsDialog.tsx`) | yes, on create | yes, from the Main/Backup selects | yes (`ValidateGroup`, `ha.go:204`) |
| `POST/PATCH /ha-groups` | yes | yes | yes, plus mode |
| `POST/PATCH /vdcms` `ha` | yes (`ha.groupId`, `ha.clearGroup`, the latter undocumented in `API_SPEC.md`) | yes | **no**, only "role is one of five words" (`registry/validate.go:115`) and "group exists" |
| Excel import columns `HA group`, `HA role` | yes, by name, existing group only | yes | **no** |

The groups dialog is also limited: it creates **pairs only** (`HaGroupsDialog.tsx:262-270`, `type: 'pair'`), it cannot
change the members of an existing group ("To change the devices of a group, use the API or the device import",
`HaGroupsDialog.tsx:320`), and it cannot create a pool at all.

### 1.3 History (reconstructed from the docs and code, no git history available)

1. Baseline (M1): the registry had a device role from the start; R10 in `TASKS.md` ("HA role or pair" when adding a device)
   and the Excel columns `ha_group`, `ha_role` came with the registry. The role is an operator declaration about one device.
2. M4-01: `ha_group` CRUD, spares, suggestions were added for correlation (twin edges, "several candidates in one group
   are legs", `ARCHITECTURE.md` section 7.3 step 5). The group owns the unit that counts as one sender
   (`correlation/model.go:97-102`) and the spares count of a pool.
3. Path engine: a device with a declared role but no group still needed leg labels, so `assignLegs` got the "implicit
   pair" fallback (`path/build.go:409-412`, `ARCHITECTURE.md` section 7.4 row 2). The lab's MUX 01 (main) / MUX 02 (backup)
   are exactly this (`path/implicit_pair_test.go:9-13`: "the operator named the roles but never accepted the suggested
   group").
4. Migration 00027 put the **mode** on the group "because it is a property of the two together"
   (`ARCHITECTURE.md` section 7.4, *Pair mode*). From then on a pair without a group could not be Active / Active.
5. The groups dialog (mode, "New pair") was built for the mode and nothing else; it never got a member editor.

So the second place appeared because roles came first, groups were needed for correlation and then for the mode, and the
two were never joined.

### 1.4 Lab data shape (from the repository only)

* Two HA groups of two gateways each (Pylon DGW): `corpus/whole_lab.json` and `pylon_backup_source.json`
  (`dev-07/08`, `dev-09/10`; `REDUNDANCY_DESIGN.md:40`). The corpus files carry only `HAGroup`, not the roles, so whether
  their members are stored as main/backup in the live database cannot be seen here.
* MUX 01 (main) and MUX 02 (backup): role declared, **no group** (implicit pair; project memory, 2026-11-07).
* All other lab devices: standalone, no group. No pool is known to exist (pools are only in synthetic scenarios,
  `ARCHITECTURE.md` section 7.3 corpus paragraph).
* Test and load fixtures write both columns consistently (`test/load/topology.go:168-181`); the registry tests use
  `HARole: "standalone"` with no group.

A read-only audit query for the real lab is in section 5.1; it must be run by the owner (nothing here connects).

## 2. The real problems

### 2.1 Who wins when they disagree

Nobody. There is no reconciliation: the last writer wins and each reader takes the column it needs.

| Reader | Reads | Where |
|---|---|---|
| Leg labels main/backup/pool | `ha_role` only (even for an ungrouped device) | `path/build.go:386-395` |
| Stage is pair / pool; spares; mode | group (+ role for legs) | `path/build.go:600-640`, `correlation/ha.go:140-176` |
| Implicit pair | role only, requires no group, exactly one main and one backup/spare in one stage | `path/build.go:464-490` |
| Protected / running on backup | leg label (i.e. role) | `path/protection.go:154-170` |
| Standby "node inactive" fact | `ha_role` OR the device's own `backup.role` | `path/facts.go:144`, `redundancy/facts.go:147` |
| Active / Active, device hand-over refusal | group mode only | `path/build.go:491-500`, `actions/plan.go:575-601` |
| Identity of a sender, twin edges, name twin | group id only (name twin: group type pair) | `correlation/model.go:97-102`, `services.go:526-531`, `nametwin.go:95` |
| Notification rules, maintenance windows, reports "by HA group", device filter `haGroupId` | group id only | `notify/match.go:111`, `maintenance/store.go:166`, `reports/report.go:329`, `registry/pgstore.go:101` |
| Partner refresh after discovery, suggestions | group members + the device's own `backup.role` and peer IPs | `correlation/ha.go:292,343` |
| Correlation run fingerprint | both columns | `correlation/store.go:600` |

### 2.2 Concrete failing scenarios

**P1. "I declared a pair" is half a pair.** The operator sets MUX 01 "Pair main" and MUX 02 "Pair backup" in the device
dialog (the only thing the dialog can do). The path shows a pair, but: no HA group row, so the name twin is off
(`nametwin.go:95`), the pair can never be Active / Active (mode is on the group), a notification rule or maintenance
window cannot target it, "availability by HA group" leaves its services out (`API_SPEC.md` line 998 note), there is no
spares or "no member active" warning, and `GET /ha-groups/suggestions` proposes the same two devices forever. The
suggestions have no screen in the web UI (no caller of `/ha-groups/suggestions` in `web/src`), so the proposal is
invisible. This is the lab today.

**P2. The groups dialog silently overwrites declared roles.** "New pair" offers every device with no group
(`HaGroupsDialog.tsx:250`), including MUX 01 / MUX 02. Choosing MUX 02 as "Main device" rewrites its declared role
`backup` to `main` (`hastore.go:221`) with no warning.

**P3. A device in a group with role Standalone.** In the device dialog, set a grouped device's role to Standalone:
`prepare.go:128-143` and `pgstore.go:147` change only the role, the device stays in the group. Both members are now main
legs (`legOf`, `build.go:386-395`), so when the standby device takes over there is no backup-leg hop:
`ProtectionReasons` (`protection.go:154-170`) never fires and `running_on_backup` is never raised; `Summarise` shows
`spareTotal` 0 (`ha.go:124,140`). The same state arises from `POST /vdcms` with `ha.groupId` and no role (the role
defaults to standalone, `registry/http.go:108`) and from an Excel row with a group and a blank role (`bulk.go:426`).

**P4. API and import skip the group rules.** `ValidateGroup` (`ha.go:204`) allows a pair at most one main and one backup
and no member/spare. `PATCH /vdcms` and the import never call it (`registry/prepare.go:128-143`, `bulk.go:502-524`), so
two mains, a "member" in a pair, or three devices in a "pair" are storable. The import does validate the dry run per row, but
not the group as a whole.

**P5. "The group went away" has two outcomes.** `HAStore.Delete` resets members to `standalone` and wipes their declared
roles (`hastore.go:248`), as does `Update` with `members` (`hastore.go:209`). The FK `ON DELETE SET NULL`
(`00001_baseline.sql:134`) keeps the roles, which turns the former members into an implicit pair. Same intent, two results.

**P6. Replacing a failed unit has no safe path.** `SoftDelete` leaves `ha_group_id` and `ha_role` on the removed row
(`pgstore.go:195-202`); the group list hides removed members (`hastore.go:47`) while the path loader still sees them
(`path/load.go:344-346`, no `removed_at` filter). The group dialog cannot swap a member (`HaGroupsDialog.tsx:320`) and the
import cannot take a device out of a group (`columns.go:78`). The only routes are the API, or delete the group and recreate
it, which wipes the surviving device's role (P5) and, once the name twin exists, splits every service it joined ("a split
when the group goes away", `nametwin.go:48`).

**P7. Pool roles are decoration.** The device dialog offers "Pool member" and "Pool spare", but no screen creates a pool.
Without a group, a "member" gets the leg label `pool` while its stage has no pool (`legOf`, `build.go:386-395` does not
check `grouped`), and an ungrouped "spare" counts as the backup of an implicit pair (`build.go:470`).

**P8. Naming hazard.** In `path.Device`, `Role` is the monitor's `ha_role` and `HARole` is the device-reported
`backup.role` (`path/load.go:345-354`); `redundancy/facts.go:144-147` mixes both in one condition. Easy to read the wrong one,
and the UI word "role" means a third thing in the Excel file.

**P9. `ha_group.detected` is dead.** Documented as "suggested automatically, awaiting confirmation"
(`ARCHITECTURE.md` line 422), but no code ever sets it to true; it is only read and reset (`hastore.go:53,202`). It
cannot serve as the marker for an unconfirmed group.

**P10. Docs and UI disagree.** `UI_DESIGN.md:486` describes a group picker in the Add device dialog that does not exist;
`API_SPEC.md:595` says an import "cannot take a device out of an HA group" but does not say that a role-only row creates
an implicit pair.

## 3. Options

### A. Keep both as is

* Pros: zero work, zero risk to the lab.
* Cons: P1 to P10 stay; the pair-twin join being built now needs "declared pair of type pair", so the owner's "I declared
  a pair, why is it not joined?" will be asked the first day; every new feature (mode, twin, notifications) has to decide
  which half to read.
* Verdict: not recommended. It is only acceptable as a pure fallback if the owner wants no changes.

### B. Group is the single source (as the owner sketched)

Device dialog loses the role select and shows read-only "Member of group X as main" with a link; the groups dialog is the
only editor; a "Make a pair with..." shortcut on the device opens the group dialog prefilled.

* Pros: one editor, one validation, mode/name/members together; matches `ARCHITECTURE.md` ("the mode lives on `ha_group`
  because it is a property of the two together"); fixes P1 to P4, P7, P10.
* Cons as sketched: the groups dialog today cannot edit members or create pools, so B without the member editor makes P6
  worse (the device dialog would no longer be a workaround). The existing role-only pairs (MUX 01/02) need a plan.
  Scripts that PATCH `ha.role` would break if the field were removed.
* Verdict: right direction, needs the additions below.

### C. Device field is the single source, groups derived

Name and mode edited elsewhere; groups computed from device roles and peers.

* Does not make sense. A derived group has no stable identity, but `ha_group.id` is referenced by notification rules
  (`haGroupIds`), maintenance windows, report filters, the correlation sender identity (`ha:<id>`), and the service
  identity of joined twins. The mode and the name have no device to live on. A pair of two devices cannot be derived
  from "main" and "backup" labels when there are several of each (a pool, or two pairs: which main goes with which
  backup?). The device's own configuration (`backup.role`, peer IPs) is the only thing the monitor can derive from,
  and the owner's rule is that the monitor never guesses a pair or a mode.
* Verdict: rejected.

### D. B+ : group is the source, membership is server-owned, one shared editor (recommended)

Same as B, plus:

1. **One membership function on the server** (`HAStore.SetMembership` or equivalent) that every writer calls inside one
   transaction: groups API, `PATCH/POST /vdcms` `ha`, Excel import, soft delete. It applies `ValidateGroup` to the group
   *as it will be after the change*, keeps `ha_group_id` and `ha_role` consistent, clears membership when a device is
   removed, and gives "group deleted" a single meaning.
2. **A real member editor** in the groups dialog: add, remove, swap main/backup, replace a device keeping its slot, create
   a pool.
3. **Declared-but-ungrouped pairs are first-class and visible**: a read-only "Declared, not confirmed" section with a
   one-click "Create group" (prefilled from the declared roles), instead of a silent special case.
4. **The columns stay.** `ha_role` is not dropped or moved. Roughly ten readers (path, redundancy, correlation, notify,
   maintenance, sla, reports, registry, xlsx) read the two columns today; changing the physical model buys nothing the
   single writer does not buy. A separate `ha_member(vdcm_id PK, group_id, role)` table would enforce "one group per device"
   in the schema; it is cleaner on paper and not worth the migration and the reader churn now. Revisit only if the
   single-writer rule proves not enough.

## 4. Recommended design (Option D)

### 4.1 Target data model

* Kept: `ha_group(id, name, type, mode, detected, created_at)`, `vdcm.ha_group_id`, `vdcm.ha_role`. No column dropped.
* Meaning, written into `ARCHITECTURE.md` section 7.4 and `API_SPEC.md`: `ha_role` is the device's slot in its group,
  **owned by the group editor**. Pair: `main`, `backup`. Pool: `member`, `spare`. `standalone` iff no group.
* Invariants, enforced by the membership function, then by a DB constraint in the last step:
  * `ha_group_id IS NULL` exactly when `ha_role = 'standalone'` (CHECK, added `NOT VALID` first, validated after the lab
    audit is clean; section 5.3);
  * a pair has at most one `main` and one `backup`, no `member`/`spare`; a pool has no `main`/`backup` slot in the UI
    (the API keeps accepting main/backup/member/spare in a pool for existing data, since `ValidateGroup` allows them);
  * a pair may have a **vacancy** (one member): it is the state during a unit swap, shown as "Backup: empty".
* `detected` stays unused; not the marker for unconfirmed pairs (P9). Optionally remove it later.
* Implicit pair (role without group): **kept** as a tolerated legacy state. The path engine code (`build.go:409-490`) is
  not touched. It becomes "Declared, not confirmed" in the UI.

### 4.2 API changes (all additive, backward compatible)

| Endpoint | Change |
|---|---|
| `GET /vdcms`, `GET /vdcms/{id}` | `ha` keeps `groupId`, `role`; adds `groupName`, `groupType`, `state` (`standalone` / `member` / `declared`, `declared` = role without group, i.e. an implicit pair). Old clients ignore the new fields |
| `POST /vdcms` `ha` | accepted as today. New: `ha.groupId` + `ha.role` are validated as a group member set (422 with the group's own message, e.g. "a pair has one main and one backup"); `ha.groupId` without a role defaults to the free slot of a pair (the missing main or backup), or `member` in a pool, instead of `standalone` (fixes P3) |
| `PATCH /vdcms/{id}` `ha` | accepted as today, routed through the membership function. `role: "standalone"` on a grouped device now means "leave the group" (same as `clearGroup`, which gets documented) instead of leaving an inconsistent row. `role` alone on an ungrouped device: accepted in the transition (stays an implicit pair), answered with a `warnings` entry "not in a group: the pair is not confirmed"; becomes 422 in strict mode (step 7). The response is the same device body |
| `DELETE /vdcms/{id}` | clears `ha_group_id`/`ha_role` of the removed row (fixes P6); the group stays, with a vacancy |
| `POST/PATCH/DELETE /ha-groups` | unchanged contract. `PATCH ... members` is what the UI will now use. Delete resets members to standalone, as today, and the audit entry lists the members. The app is the only deleter of groups, so the FK's `ON DELETE SET NULL` path (which keeps roles) is never taken in practice |
| `GET /ha-groups/suggestions` | new reason `declared_roles` for two ungrouped devices with a declared main and backup (and, for N:1, member/spare), `members[].role` prefilled from the declaration. This is what the "Declared, not confirmed" section reads |
| Excel export | columns unchanged (`HA group` by name, `HA role`) |
| Excel import | same columns. New checks, all in the dry run and again at apply: the **group as a whole** must satisfy `ValidateGroup` after all rows and the stored members are merged (two mains in one group is a row error naming the group); a group without a role fills the free slot; role `standalone` with a group is an error ("standalone cannot have a group"); a role without a group is a **warning** in the transition (error in strict mode). Still: groups are not created by an import and an import cannot take a device out of a group (a blank cell means unchanged). Optional later: a "create missing groups" switch, not needed now |

### 4.3 UI changes

**Device edit dialog** (`VdcmFormDialog.tsx`): the "HA role" select (lines 434-440) is replaced by a read-only block
"High availability", three states:

* Standalone: "Not in a group." Buttons **Make a pair with...** (opens the HA groups dialog on the create form with this device as
  Main, the partner to be chosen) and, later, **Add to a pool...**.
* In a group: "Main of pair *Mux pair* (Active / Standby). Partner: MUX 02." with links **Open pair** (groups dialog on that
  group) and no editable control.
* Declared, not confirmed: a short amber note "Declared as pair main, but not in an HA group. Name, mode, notifications and
  joining services by name only work for a group." with **Create the group...** (prefilled with the declared partner, if the
  suggestion found one).

`formState.ts`: drop `haRole` from the form values and from `buildPatch`/`buildCreate` (the body then carries no `ha` and
the server keeps the stored membership). **Add device** dialog: no HA field; after saving, the Devices list offers
"Make a pair with...". (Matches today's real behaviour, fixes the `UI_DESIGN.md:486` mismatch by removing the promise.)

**Devices list** column "HA role" becomes "HA": "Main · Mux pair", "Backup · Mux pair", "Declared main (not confirmed)",
or "-"; a click opens the pair.

**HA groups dialog** (`HaGroupsDialog.tsx`):

* List: groups as today, plus a section **Declared, not confirmed** from the suggestions (reason `declared_roles` first),
  each row with **Create group** (prefilled, name proposal "MUX 01 + MUX 02", editable).
* Create form: choose **Pair** or **Pool** (today pair only). Pair: Main, Backup (free devices **and** declared-ungrouped
  devices; a declared role is preselected and a change of a declared role is announced: "MUX 02 is declared Backup. Use it
  as Main?"). Pool: members and spares.
* Edit form: name, mode (as today), and a **Members** table: role per member (Main/Backup, or Member/Spare), **Swap**,
  **Replace device...** (a free device takes the slot; the old one becomes standalone), **Remove** (leaves a vacancy).
  The text "use the API or the device import" goes away.
* Delete: confirm text "The devices become standalone. Services of this pair that were joined by name are separated
  again." (accurate once the name twin lands; until then the first sentence only).
* Wording: in the group UI the roles are **Main / Backup** (pair) and **Member / Spare** (pool); "Pair main" and "Pair
  backup" exist nowhere else.

### 4.4 Behaviour of implicit pairs

* Until the owner confirms them: unchanged. `implicitPair` (`path/build.go:476`) and all its tests
  (`implicit_pair_test.go`, `pair.golden.json`) stay as they are; the path content hash of every service is unchanged.
* On confirmation (the owner clicks Create group): the pair gets a group row. Visible consequences, listed in the
  confirmation text and checkable beforehand with the read-only `cmd/corrplan` dry run: the stage gains an `haGroup`
  reference (one new path version per service through the pair, no failover is recorded because the active hop does not
  change); the pair can be set Active / Active; notification rules, maintenance windows and reports can target it; the name
  twin may join services of the two devices (a new service identity, which is why it is **not** done automatically).
* Retirement (step 7, optional and later): when the audit shows no `declared` device, strict mode makes a role-only write a
  422 and `implicitPair` can be deleted in a separate cleanup with its goldens reviewed. If the owner prefers to keep the
  fallback for devices whose own `backup.role` says Main/Backup, it can stay: it is read-only logic.

### 4.5 Impact on correlation, path, redundancy

* Readers do not change. They keep reading `ha_group_id`/`ha_role`/`ha_group`. Steps 1 to 6 change **who writes**, not
  what is stored, except that bad combinations (P3, P4, P6) disappear.
* The writes stay atomic (one transaction per membership change). This matters: the correlation fingerprint covers both
  columns (`correlation/store.go:600`), so a two-step edit (role first, group second) could be seen by a run in between
  and flap service identity. The membership function removes that window.
* Path: a membership change that is valid today changes the same things it changes today (stage `haGroup`, mode, legs).
  Nothing new is introduced in the path JSON.
* Redundancy: `eval.go` reads the stage (`st.ActiveActive()`, pool spares). Unchanged.
* Actions: device hand-over refusal for Active / Active (`actions/plan.go:575-601`) keeps working and now also applies to
  confirmed ex-implicit pairs; for an unconfirmed pair it still cannot, because the mode lives on the group.

### 4.6 Interaction with the pair-twin join (name twin) being built in `internal/correlation`

Do not touch it; this design only has to stay compatible.

* The name twin requires `Device.HAGroup != ""` and `HAType == pair` (`correlation/model.go:87-95`, `nametwin.go:24,95`).
  It is blind to a role-only pair, which is P1. With B+ the owner's phrase "declared pair" has one meaning: a group of
  type pair. The "Declared, not confirmed" section is the place to tell the operator that the join needs the group.
* Membership edits are now also **service identity edits**: creating, deleting, swapping a member or changing the type
  join or split services ("a split when the group goes away", `nametwin.go:48`). That is why the dialogs warn on delete and
  replace, why confirmation of an implicit pair is manual and previewable, and why the migration creates nothing.
* The twin code needs `ha_group.type`, the device's `ha_group_id` and the group id to stay stable. B+ keeps all three; it
  never recreates a group to change a member (Replace keeps the id). The existing `twinEdges` (sync id, channel id, input
  key) joins devices of any group type (`services.go:526-531`) and is unaffected.
* If the other agent adds fields to `correlation.Device`/`loadSnapshot`, the membership function does not interact with
  them; only the SQL in `correlation/store.go:21-24` reads the same columns.

## 5. Migration plan (keeps every lab pair and the Pylon groups intact)

### 5.1 Step 0: read-only audit, no code change (owner runs it, or a tunnel as for `cmd/corrplan`)

```sql
-- A. devices with a role but no group (implicit pairs; expected: MUX 01, MUX 02)
SELECT id, name, ha_role FROM vdcm
 WHERE removed_at IS NULL AND ha_group_id IS NULL AND ha_role <> 'standalone';
-- B. devices in a group with role standalone (P3)
SELECT v.id, v.name, g.name AS grp, g.type FROM vdcm v JOIN ha_group g ON g.id = v.ha_group_id
 WHERE v.removed_at IS NULL AND v.ha_role = 'standalone';
-- C. groups that break the pair rules (P4): count per role
SELECT g.name, g.type, v.ha_role, count(*) FROM ha_group g JOIN vdcm v ON v.ha_group_id = g.id
 WHERE v.removed_at IS NULL GROUP BY 1,2,3 ORDER BY 1,3;
-- D. removed devices still holding a membership (P6)
SELECT id, name, ha_group_id, ha_role FROM vdcm WHERE removed_at IS NOT NULL AND ha_group_id IS NOT NULL;
```

Expected on the lab (not verified): A returns the two MUX devices; B, C (violations) and D return nothing; the two Pylon
groups show one `main` and one `backup` each.

### 5.2 Steps with a schema or data effect

* **Migration 00031 (data-only, idempotent, no DDL on existing columns):**
  1. D rows: `UPDATE vdcm SET ha_group_id = NULL, ha_role = 'standalone' WHERE removed_at IS NOT NULL AND ha_group_id IS NOT NULL`.
  2. B rows, only where unambiguous: a pair member with role `standalone` whose partner is `main` becomes `backup` and vice
     versa; in a pool `standalone` becomes `member`. A pair where both are standalone is **not touched** and stays in the
     audit list for the owner to decide (the monitor does not guess who is main).
  3. A rows: **not touched.** Not auto-created as groups. Reason: creating the group changes the path (a new version per
     service), may start the name twin (new service identity) and was never accepted by the operator ("the monitor does
     not guess"; the owner approves corrplan diffs before such a change). Stay implicit until confirmed with one click.
  4. Existing groups, ids, names, modes, and every row that is already consistent: not rewritten. Therefore the group ids
     (`ha:<id>`), notification rules, maintenance windows, and the content hash of every path are unchanged. A test asserts
     this on a lab-shaped seed.
* **Later, only after the audit shows A = 0, B = 0, C = 0:** `ALTER TABLE vdcm ADD CONSTRAINT vdcm_ha_membership_chk
  CHECK ((ha_group_id IS NULL) = (ha_role = 'standalone')) NOT VALID;` then `VALIDATE CONSTRAINT`. Down migration drops it.
  This is the step that retires the implicit pair, so it is optional and the owner's call (question 2).

### 5.3 Rollout order and gates

Each deploy needs the owner's explicit yes (project rule). Run `cmd/corrplan` on the lab before the step that touches
behaviour (step 6). Steps 1 to 5 change no stored path and no correlation result.

## 6. Steps and size

| # | Step | Content | Size |
|---|---|---|---|
| 0 | Audit | The queries above, run by the owner | S (owner action) |
| 1 | Single membership writer | `HAStore.SetMembership` with whole-group validation; `PATCH/POST /vdcms` `ha`, import apply and soft delete go through it; `role: standalone` = leave; unambiguous default role; document `clearGroup`; one audit action | M |
| 2 | API additions | `ha.groupName/groupType/state`; suggestions reason `declared_roles`; `warnings` on role-only writes; API_SPEC, ARCHITECTURE 7.4 text | S |
| 3 | Groups dialog | Pair/Pool create, member editor (swap, replace, remove), "Declared, not confirmed" section, delete/replace warnings | M |
| 4 | Device dialog and list | Read-only HA block, "Make a pair with...", list column; remove `haRole` from `formState`; UI_DESIGN text | S |
| 5 | Excel import | Whole-group validation in dry run and apply, standalone-with-group error, role-only warning, Read me text | S |
| 6 | Data migration 00031 and lab confirm | Cleanup of removed rows, unambiguous standalone fix; owner confirms MUX 01/02 through the UI with a corrplan preview | S (+ owner action) |
| 7 | Strict mode and CHECK, retire implicit pair | `ha_strict` app setting then CHECK; role-only writes 422; delete `implicitPair` and review goldens | M, optional, later |

Total for 1 to 6: about M+M+S+S+S+S, roughly one working week of one agent. Steps 1 and 3 are the only ones with logic risk.

## 7. Test plan

* Go unit (`correlation/ha_test.go`, new `registry` tests): table of the nine inconsistent states from section 2.2: each
  writer (groups API, `POST/PATCH /vdcms`, import, soft delete, group delete) leaves a valid state or answers 422; swap,
  replace, remove keep the group id and leave a vacancy; deleting a group and the FK path give one outcome.
* Integration on a **fresh** scratch database (project rule): create, replace a member, soft delete a member, group delete,
  with the correlation fingerprint (`store.go:600`) unchanged between the two halves of one change (atomic).
* Migration test with a lab-shaped seed (two Pylon groups with main/backup, MUX 01/02 role-only, standalone rest, one
  removed device holding a group): after 00031, group rows, `ha:<id>` ids and the path content hashes of the existing
  golden services are byte-identical; MUX stays implicit; the removed row is cleaned.
* Path: `implicit_pair_test.go` and goldens unchanged in steps 1 to 6. New case: the same pair after confirmation shows one
  new version and no failover row (`hop`, SLA failover count).
* API: contract tests for the new fields, `warnings`, `standalone` = leave, suggestion reason `declared_roles`; the old
  request shapes still work (compatibility test with the current `formState` bodies).
* Web (`VdcmFormDialog.test.tsx`, `HaGroupsDialog.test.tsx`, `VdcmsPage.test.tsx`, `formState.test.ts`): no role select;
  read-only block in the three states; "Make a pair with..." opens the group form with the device as Main; the member
  editor (swap, replace, remove, pool create); "Declared, not confirmed" section and its Create button; delete warning;
  keyboard and screen-reader behaviour of the new controls.
* Excel: round trip export then import is a no-op; whole-group violations are row errors in the dry run; role-only row
  warns.
* Before deploy: `cmd/corrplan` dry run on the lab DB for step 6 and for the first MUX confirmation.

## 8. Risks

* **Service identity.** Membership edits join and split services once the name twin exists. Mitigation: no automatic
  group creation, warnings in the dialogs, corrplan preview, audit entry with before/after.
* **API clients and spreadsheets** that set `ha.role` alone keep working in the transition (warning only); they fail only in
  strict mode, which is opt-in and later.
* **Data loss on delete** (P5) is unchanged by design; the dialog now says so. The audit entry records the members.
* **Operator habit:** setting the role on a device was one dialog. The shortcut keeps it one dialog (the group form, with
  the device preselected) and adds the group name and mode.
* **Concurrency with the name-twin work:** none in code; both read the same columns. Merge order is free as long as the
  membership function keeps `ha_group.type` and group ids stable.
* **A pair with a vacancy** is a new tolerated state; `Summarise` already handles one member (it can warn "no member of the
  pair is active"); the path treats a lone group member as before.

## 9. Questions for the owner

1. Option B+ (group is the only editor; device dialog read-only with "Make a pair with...")? Or keep Option A?
2. MUX 01 / MUX 02: confirm them as a real group now (one click after the corrplan preview), or leave them as a
   declared-only pair? And long term: retire the implicit pair completely (step 7) or keep it as a fallback?
3. Should confirming a pair be allowed to start the name twin (joining services by name and same input) on that pair
   without a separate switch, or do you want a per-group opt-out?
4. Pools: are they used or planned at all? If not, the pool create form (part of step 3) can wait and "Pool member" and
   "Pool spare" can disappear from the UI altogether (the API keeps them).
5. Replacing a failed unit: is "Replace device..." (keeps the group, name, mode and service identity; the old unit becomes
   standalone) the flow you want, with a pair allowed to have a vacancy meanwhile?
6. Any external scripts or spreadsheets that PATCH `ha.role` alone? If yes, the transition period stays long; if no, strict
   mode can follow soon after the lab is clean.

## 10. Progress (backend, 2026-11-13)

Owner decisions of 2026-11-13: option B+ (the group is the only editor, the columns stay and are server-owned, one validated function writes them); pools are planned, so pool create and edit are validated like pairs; confirming a pair makes the name twin apply; **no "Replace device" flow**: the monitor detects pairs and pools from what the devices report and proposes them, an operator confirms in one call, the monitor never creates a group and never changes a confirmed group.

| # | Step | State |
|---|---|---|
| 1 | Single membership writer | **Done (backend).** `correlation.ApplyMembershipTx` / `ResolveMembership` (`internal/correlation/hamember.go`); used by `HAStore.Create/Update/Delete`, `POST/PATCH/DELETE /vdcms` (`registry/pgstore.go`, `prepare.go`), the import (`registry/bulk.go`, all rows together) and the soft delete. `role: standalone` leaves; roles are checked by group type; ValidateGroup runs on every path; group delete has one meaning and is audited; a removed device leaves its group. |
| 2 | API additions | **Done.** `ha.groupName/groupType/state`, `warnings` on the answer of POST/PATCH `/vdcms`, `warnings` on every group, `declared_roles` suggestions; `ha.clearGroup` documented. `API_SPEC.md` §3.5 *HA membership*, *HA detection*. |
| 3 | Groups dialog | Web agent. The API it needs is in place: member editing through `PATCH /ha-groups/{id}` (`members` is the whole new membership, the group id stays), pools, the suggestions list and its confirm call. |
| 4 | Device dialog and list | Web agent (`ha.state`, `groupName`, `groupType` are there). |
| 5 | Excel import | **Done.** Whole-group validation in the dry run and at apply; standalone-with-group is a row error; a role without a group is a warning; a group without a role takes the free slot; Read me text updated. |
| 6 | Data migration | **Done (code and tests), not deployed.** `00031_ha_membership_cleanup.sql`; the before/after proof is `correlation/ha_migration_integration_test.go` (Pylon DGW and Encoders pairs, the OCI pair, and each of them as an implicit pair, migrated from version 30: stored services, paths and path hashes identical, no new path version). Confirming MUX 01 / MUX 02 stays an owner action with a `cmd/corrplan` preview. |
| 7 | Strict mode, CHECK, retire the implicit pair | Not started (optional, later). |
| new2 | Dismiss and tighter detection | **Done (2026-11-14), not deployed.** Owner report: the lab offered "Source + vDCM-Source-01" (reason `shared_outputs`, no roles), but they are two setups in different places that use the same sources. `shared_outputs` is now supporting evidence only (`hadetect.go`): a suggestion needs `backup_role` (matching roles and a peer link) or `declared_roles`, and the shared-output evidence is attached to such a suggestion (the MUX 01 + MUX 02 suggestion, reason `declared_roles`, is unchanged; the lab corpus test now proves two gateways with 35 shared groups and no role are not proposed). "Not a pair": `POST /ha-groups/suggestions/{id}/dismiss {note?}`, `GET /ha-groups/suggestions/dismissed`, `DELETE /ha-groups/suggestions/dismissed/{id}` (engineer, audited `ha_suggestion.dismiss` / `ha_suggestion.restore`), table `ha_suggestion_dismissal` (migration 00032, additive, old binary starts), keyed by the unordered device set (the suggestion id), never proposed again whatever the evidence until restored. Groups dialog: a **Not a pair** button with a short confirm and an optional note on the Detected and Declared rows, a collapsed **Dismissed suggestions** list with **Undo** (engineers only). Tests: `ha_test.go` (`TestSuggestFromSharedOutputs`, `TestDropDismissed`), `golden_test.go` (`TestLabHASuggestion`), `hadismiss_integration_test.go`, `HaGroupsDialog.test.tsx`. |
| new | Detection and one-call confirmation | **Done.** `correlation/hadetect.go`, `POST /ha-groups/suggestions/{id}/confirm`, `ha_group.detected` set on a group that came from a confirmation, warnings in the group state when a device disagrees (`GroupWarnings`). |

Deviations from the proposal in sections 4 and 5, all following the owner's decisions:

* A pool takes `member` and `spare` only for what a request writes; `main` and `backup` in a pool are refused (`422`). Section 4.1 had kept accepting them. A pool stored by an older release stays readable and the members a request does not name are not judged.
* `ha_group.detected` is not "awaiting confirmation" (section 2, P9). It marks a group that was created by confirming a detection; an operator edit clears it. The monitor creates no unconfirmed group.
* The import can take a device out of its group, with the role `standalone` and a blank group cell (the plan shows it with a warning). A blank group cell with any other role still keeps the group. Section 4.2 said an import cannot.
* A pair with one member (a vacancy) is valid. A `main` or `backup` role in the declared state (no group) is not refused: it is accepted with a warning (strict mode, step 7, stays optional).
* Shared outputs no longer propose a pair on their own (2026-11-14, owner report): they are evidence next to a device-reported or declared reason, and an engineer can dismiss a suggestion for good. A dismissal is keyed by the exact set of devices: dismissing a three-device pool does not hide the pair that remains if one device drops out (another set, another id).
* The detection requires agreement (matching `backup.role` on both devices and a peer link); before, one device naming the other's address was enough, whatever the other reported. A device in a group is never proposed (before, a grouped and an ungrouped device could be).
