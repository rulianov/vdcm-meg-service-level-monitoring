# vDCM software upgrade from the monitor: design

Status: built and tested against fake devices only (2026-11-23). Not deployed. No real or lab vDCM was contacted.
The first real run needs the owner: see §10.

Code: `internal/upgrade` (service, engine, store, package files, planner), `internal/adapter/vdcm/upgrade.go` (the
device calls, own allow-list), `internal/upgrade/fakevdcm` (the fake device), migration `00035_device_upgrade.sql`,
`cmd/vdcm-monitor/upgrade.go` (wiring), web `src/features/upgrade`, `src/api/upgrade.ts`. API: `docs/API_SPEC.md` §3.10b.

## 1. What the owner asked, and the short answer

| Asked | Answer |
|---|---|
| Upgrade the **software** | Yes. The REST API documents a full application upgrade: upload a `.zip` installer, start the install, follow its progress. Built. |
| Upgrade the **OS** | **No documented REST call for a VM or container vDCM.** The only OS hook is an `os_update` flag documented for Vendor **appliances** ("installs the latest bug fixes and security patches" for the OS, user guide p. 98). The lab devices are VMs (Rocky Linux 9.8). The monitor sends `os_update: false` always and offers no OS upgrade. Closest safe alternative: the OS of a VM vDCM is patched by the VM/host owner with their own tooling (dnf, image rebuild), in the same maintenance window, with this monitor's pre-flight and backup run first. If the owner has appliances, an "OS update" option can be added once its behaviour is confirmed on one. |
| Pull settings before the upgrade | Yes: `GET /api/v2/AppSettings/SettingsBackup` (.tgz), mandatory, stored in the monitor's database and downloadable. |
| Upload a 2-3 GB file, then use it | Yes: browser → monitor in resumable 8 MiB chunks with SHA-256; monitor → device streamed (never in memory). |
| Clean the upgrade files | Yes: on the device (the installer is deleted after a verified upgrade, and before the upload because the repository holds one file) and on the monitor (delete a package). |
| Check the version changed | Yes: `versions.packageVersion` before and after; compared with the version given for the package. |
| Status of the upgrade | Yes: the installer's progress URL (`follow_url`, percent and messages), then `/State` until Ready. |
| Strategies: rolling, HA backup-first, bulk | Yes: single, HA-aware rolling (recommended), rolling batches, bulk with an explicit on-air acknowledgement. §4. |

## 2. Device API findings

Sources: `reference/vdcm_api_doc.html` (API 26.1.1.90), `reference/dcm_user_guide.txt` (V25.00), the Postman collection,
`reference/captures/`. The full research note with quotes is in the session notes (`upgrade-api-findings.md`); the
summary that the code relies on:

| Purpose | Endpoint | Method | Body / params | Response | Used by the monitor | Unknown |
|---|---|---|---|---|---|---|
| Sign in | `/api/authenticate` | POST | `{login, password}` | `{token:"Bearer …", group}`; token valid 10 min | yes (privileged account only) | which group may upgrade (no per-call privilege matrix; GUI needs "Administrators") |
| Ready? | `/State` | GET, no auth | – | `appState`: Ready, NotReady, Unknown | yes | – |
| Software and OS version | `/api/v2/AppSettings/Node/Configuration/Base` | GET | – | `versions.packageVersion` (e.g. `V26.01.01`), `sourceVersion`, `OSName`, `OSVersion` (V26_01_00+) | yes | – |
| HA state | `/api/v2/Node/Status` | GET | – | `nodeActiveState` Active/Inactive | yes (pre-flight, switch-over gate) | – |
| Settings backup | `/api/v2/AppSettings/SettingsBackup` | GET | `include_identity` (default false) | the .tgz | yes, `include_identity` false | content type not declared |
| Settings restore | `/api/v2/AppSettings/SettingsBackup` | PUT | multipart, field `Attachment`, `restoreType` | 202 | **no** (manual restore only, §7) | – |
| Installer list | `/api/v2/AppSettings/Installers` | GET | `ids_only`, `os_upgrade` (appliance) | `{Installers:[{id, installer_name, …}]}` | yes | – |
| Upload installer | `/api/v2/Upload/Installers?file_name=<x>.zip` | POST | **raw** `application/octet-stream` (curl `--data-binary`, or `-T` above 2^31 bytes) | 201 `{id, url, sw_ref}`; 409 `validation_issue` | yes, streamed with Content-Length | size limit; resumable (no); checksum (none); whether the one-file limit gives 409 |
| Start install | `/api/v2/AppSettings/Installers/{id}` | PUT | "Installers" (required); exact body **not given** | 202 `{follow_url}` (absolute) | yes: the installer resource as read, plus `startInstall: true`, `os_update: false` | **the body** (§10 #1) |
| Install progress | `follow_url`, e.g. `https://ip:8444/api/v1/status_update?index=2` | GET, **no auth** | – | `status_updates[{info, end_progress}]`, `follow_url` (next), `remaining_time`, `exit_code` (null = busy, 0 = success) | yes, host rewritten to the device's address, https only, fixed path | first answer may take up to 2 min; port 8444 only in the example; its certificate |
| Delete installer | `/api/v2/AppSettings/Installers/{id}` | DELETE | – | `{Result[{id,status}]}` | yes | – |
| Device pulls from the Vendor portal | `/api/v2/AppSettings/Installers` | POST | `installerFileInfo` from the portal manifest | 201 | **no** (needs portal credentials; not asked for) | – |
| Restart | `/api/v2/Restart` | PUT | `restartAction` KeepSettings/ClearSettings/OSReboot | 202 | **no** (the installer restarts the app itself) | – |
| Device switch-over | `/api/v2/AppSettings/Node/Configuration/Backup` `currentActivation` | PUT/PATCH | Active/Inactive | – | **no** (§4.3) | semantics beyond the field name |
| Free disk | none | – | – | – | host metrics instead (node exporter 9103, already scraped and stored by the monitor) | the filesystem the installer writes to |

What the documents do not answer (and the code does not guess): an OS upgrade for VMs; upload size limit, resume or
checksum; the exact install PUT body; an install state enum or error field (only `exit_code` and free text); any
compatibility, licence or downgrade pre-check; rollback; version history; free disk; a per-call privilege list. The
user guide adds: the repository holds **one** installer ("delete the current one first"), the GUI warns "Installation of
different products is not allowed" and "DCM version … is not licensed" (a major version needs a matching licence, the
lab holds `VDCM_VERSION_V26`), and there is no HA upgrade procedure; the heartbeat alarm says mixed versions in a pair
work only if the lower version understands the higher one's configuration, so a pair should not stay mixed for long.

## 3. Pre-flight (the dry run)

Run by an administrator on a planned job; it reads each device with its **privileged** account (so it proves the
account works) and writes nothing. Start is refused without a passing pre-flight younger than 30 minutes.

| Check | Source | Blocks when |
|---|---|---|
| Device enabled, privileged credential stored | registry | missing |
| Another unfinished upgrade job has the device | database | yes |
| Package complete, SHA-256 matches the one given | monitor | no match (warning when none was given) |
| Reachable, Ready, privileged account signs in, version readable | device | any fails |
| Version: already at the package version → skipped; else before → after | device | – (warning) |
| Free disk on the device | host metrics (stored, < 30 min old) | below the package size; warning below twice; "not known" without host metrics |
| Installer repository not empty (will be emptied) | device | – (warning) |
| Open critical alarms | database | yes, unless "allow open alarms" |
| Services through the device | database | – (warning when they will be interrupted) |
| Maintenance window covers it now | database | – (warning) |
| HA: which leg is active | device `nodeActiveState` | – (warning; the gate handles it) |
| Partner reachable and healthy | registry | partner not reachable |

## 4. Strategies

Every strategy runs the same per-device state machine (§5): pre-flight → **backup** → upload → install → restart →
verify → soak → cleanup. They differ only in the order and how many devices run at once ("waves"). A wave starts only
when every device of the previous wave has passed its soak (the health gate).

### 4.1 Single device

One device. Its services are interrupted while it restarts unless it is the standby of a pair.

### 4.2 HA-aware rolling (recommended for pairs)

1. For each pair, the leg that is **not active** now goes first (from the stored `node_active`, read live in the
   pre-flight; backup role first when unknown). After a failover the "main" may be the standby: the order follows the
   real state, not the role name.
2. It is upgraded, verified (version changed, Ready) and soaked (default 5 minutes healthy).
3. **Switch-over gate.** Before the active leg, the job pauses ("awaiting switch-over") and reads that device live.
   The operator moves the services to the upgraded partner (on the device, or with the monitor's redundancy actions on
   the service pages) and presses *Continue*; the engine reads the device again and goes on only if it is no longer
   active, otherwise it pauses again. *Upgrade active device anyway* (typed confirmation "ON AIR") lets the pair's own
   failover handle it.
4. The other leg is upgraded the same way. The pair runs mixed versions only between steps 2 and 4.

Several pairs: all first legs (in batches of 1 by default), then all second legs. Standalone devices follow, one at a
time. Active/active pairs have no gate (both carry the services; each upgrade halves the capacity).

### 4.3 Why the switch-over is a gate and not automatic

The API has `currentActivation` (PUT/PATCH on Node/Configuration/Backup) but documents nothing beyond the field name,
and the existing redundancy actions deliberately do not use it (`internal/adapter/vdcm/actions.go`). Switching a whole
device unconfirmed could take services off air. Once the owner confirms on a lab pair what it does, an "automatic
switch-over" option can call it in the gate, guarded by the same read-back the redundancy actions use.

### 4.4 Rolling over a group

Batches of *max unavailable* devices (default 1), standby legs before active ones, never both devices of a pair in one
batch (a pair is split across batches automatically). No switch-over gate: the pair's failover takes the services.
Stop on the first failed device (default) or go on with the others; with "go on", the partner of a failed device is
never upgraded (it carries the services, on the old version).

### 4.5 Bulk (parallel)

For when one by one is impossible (an incompatible version pair, a maintenance window too short, a fleet-wide fix):
every chosen device in one wave. The UI and the API refuse it without `acknowledgeOnAir`; the plan says "all N devices
restart at the same time", and *Start* needs the word **BULK** typed. Both legs of a pair restarting at once is called
out per pair.

### 4.6 Comparison and defaults

| | Off-air risk | Time for N devices | Needs an operator | Use when |
|---|---|---|---|---|
| Single | services of that device (none for a standby) | 1 × T | starts it | one device, a test |
| **HA-aware rolling** | **none if the switch-over is done** | N × T (+ switch-overs) | at each gate | **pairs (default)** |
| Rolling, batch k | a failover per active leg; k devices down at once | N/k × T | starts it | many standalone devices, pairs with reliable automatic failover |
| Bulk | **everything on the devices** | ~1 × T | starts it, types BULK | one-by-one impossible, inside a window |

T ≈ upload (3 GB at the link's speed) + install + restart + soak. Defaults: HA-aware rolling, batch 1, soak 300 s,
stop on first failure, switch-over gate, reboot timeout 30 min, mute alarms during the job, clean the device afterwards.

## 5. The engine (state machine)

* A job and each device's phase, progress, versions, backup id, installer id, upload attempts and whether the install
  request was sent are **in the database** (`upgrade_job`, `upgrade_target`). Every step is saved before and after.
* **Resume after a restart of the monitor:** a running job holds a lease (2 min, renewed); a monitor that starts
  claims running jobs whose lease expired and continues each device at its phase. An upload that was cut is deleted from
  the device and sent again (the device API cannot resume); a device already past the install request is only watched.
* **At most one install request:** `install_requested` is written before the PUT; a resumed job never sends it again.
  If the PUT gets no answer, the engine does not resend: it watches the device for the new version.
* Upload: the repository is emptied first (one file), the file is streamed with its size; on a dropped connection the
  partial file is deleted and the upload repeated (3 attempts). A 4xx answer (disk full, wrong product) fails at once.
* Progress: the `follow_url` is read every 2 s (host replaced by the device's address, https and the documented path
  only, no credentials sent). Exit code ≠ 0 fails the device with the installer's last message. If the URL stays silent
  for 3 minutes the engine watches `/State` and the version instead.
* Restart and verify: `/State` Ready and `packageVersion` different from before → verify (and equal to the package's
  version when one was given). Ready with the old version after it was down (or for 10 min) → "version did not
  change". Not Ready within the reboot timeout → "did not come back".
* Soak: `/State` read every 10 s for the soak time; two failed reads in a row fail the device.
* Cleanup: the installer is deleted from the device (a failure is a warning).
* Cancel: devices not started are cancelled; a device before its install request stops and its uploaded file is
  deleted; a device after it is watched to its end (an install cannot be interrupted safely).

## 6. Packages on the monitor

* Browser → monitor: `POST /upgrade/packages` (name, size, optional SHA-256 and version), then `PUT …/content?offset=`
  chunks of 8 MiB (server limit 32 MiB). The server appends each chunk to `<dir>/<id>.part`, syncs it and saves the
  SHA-256 state (`<id>.state`) so the checksum of 3 GB is never computed in one go and survives a restart. A chunk at
  the wrong offset gets 409 with the offset; the browser resumes there (also after a reload: choose the same file).
  When complete, the SHA-256 is compared with the given one and the file becomes `<id>.pkg`. Per-chunk SHA-256 is sent
  when the page runs in a secure context (HTTPS); over plain HTTP the whole-file check still applies.
* Only `.zip` with a plain name (the device accepts only .zip).
* Limits (environment): `VDCM_MON_UPGRADE_DIR` (empty: uploads off), `VDCM_MON_UPGRADE_MAX_BYTES` (default 4 GiB),
  `VDCM_MON_UPGRADE_MIN_FREE_BYTES` (default 2 GiB that must stay free after the upload; checked at creation and on
  every chunk). The Upgrade page shows the free space and warns when a 3 GB package would not fit.
* **Compose (lab):** `./upgrades` on the host, mounted at `/var/lib/vdcm-monitor/upgrades`, created by the deploy
  script for uid 10001; it is a host directory, not the database volume. The lab disk has about 15 GB free (17 %):
  one 3 GB package plus the 2 GB reserve fits; **delete packages after use**.
* **k3s:** the container's root filesystem is read-only, so the component `deploy/kubernetes/components/upgrades` adds a
  PVC (10 GiB, ReadWriteOnce; NFS works, one replica) and sets the variables. Without it uploads are off.
* Settings backups are small and kept in the database (`upgrade_backup`, newest 20 per device) so the nightly database
  backup includes them.

### 6.1 The upload control (revised 2026-11-25)

The first version used the browser's native file input. It renders as plain text ("Choose File name.zip"), so people did
not see it was clickable and pressed Upload with nothing chosen. Now (`web/src/features/upgrade/PackageUpload.tsx`):

* **Two steps, one primary button each.** "Choose installer file…" (primary until a file is chosen) opens the system
  file picker; the native input is hidden and only the button is in the tab order. Then "Upload" is the primary button.
  The chosen file's name and size are shown, "Choose another file…" replaces the first button.
* **Choosing does not start the upload.** The version (filled in from the file name) and the SHA-256 are entered first,
  and a 3 GB transfer should start on a deliberate click.
* **Upload is disabled with a one-line reason** (`aria-describedby`): no file, not a `.zip`, larger than the limit, no
  room on the package disk, no version, malformed SHA-256. The version is now required in the page (the server still
  accepts none): without it the dry run cannot check that the version changes to the expected one.
* **While uploading:** progress bar with bytes and percent, **Pause** (keeps what was sent) and **Cancel and discard**
  (deletes the partial package). Paused or failed: "Resume upload" continues from the monitor's offset.
* **After a reload** a notice lists the unfinished uploads ("182 MB of 2.62 GB received") and says to choose the same
  file again; the same name and size resumes (no new package; the version and checksum given at the start apply), the
  same name with another size starts a new upload; "Discard" deletes a partial after the usual confirmation. A resumed
  upload is checked for room against what is still to come, not the whole file.
* **Done:** "Upload complete and checked" with the file, version and whether the SHA-256 matched the entered one (or the
  value the monitor computed), and "Go to New upgrade" moves the focus to that section.
* Unchanged: `.zip` only, whole-file SHA-256, limits and free-space warning, "Uploads are off: …" shows no control,
  engineers see no upload control.

Not built: drag and drop of the file onto the control.

## 7. Rollback

The API documents no rollback, no downgrade and no version history. Options, all manual and in the runbook:

1. Upgrade again with the previous version's installer (a new job with that package). Whether the device accepts a
   lower version is not documented: confirm on a lab device first.
2. Restore the settings with the backup taken before the upgrade (download it from the job or the device's Upgrade tab;
   restore on the device GUI or `PUT /api/v2/AppSettings/SettingsBackup`). A restore may restart the node.
3. In a pair, the not-yet-upgraded leg keeps carrying the services: stop the job, investigate, and either fix forward or
   re-install the old version on the upgraded leg.

The monitor does not restore automatically: a restore is a second change to a device that is already in trouble.

## 8. Scheduling, alarms, audit, notifications

* *Start later*: a time (or a maintenance window's next start); the job is `scheduled` and starts by itself.
* *Mute the alarms*: the job creates a maintenance window over its devices when it starts and ends it 5 minutes after
  the job (alarms of the restart settle).
* Audit log: package upload and delete, job create, dry run, start, continue (forced or not), cancel, each device's
  result (versions before and after), job end, backup pull and backup download.
* The job's own log (`upgrade_event`) is shown live on the page.
* Notifications: a paused job (gate) and a failed device are in the log and the job state; sending them through the
  notification rules is a follow-up (§11).

## 9. Security

* Every route that changes a device, uses the privileged credential, uploads or deletes a package or hands out a backup
  needs the **administrator** role; engineers can read jobs, packages, plans and the list of backups.
* The device session is built from the privileged credential only (never the read one), decrypted for the session.
* The adapter's `Upgrader` can send exactly: POST upload, PUT and DELETE of `/api/v2/AppSettings/Installers/{id}`, and
  GETs. It cannot restart, restore or change settings.
* Every action asks for confirmation; bulk and "upgrade the active device" need a typed word; a reason is required and
  audited.
* The progress URL is called only on the device's own address, over https, at the documented path, without credentials.

## 10. To confirm on a real device before the first use

Run on one lab device chosen by the owner, with its privileged credential typed by the owner, after a dry run whose
result the owner has read:

1. **The install PUT body.** The monitor sends the installer resource as the device returned it with `startInstall:
   true`, `os_update: false`. Check it starts the install (and nothing else).
2. The `follow_url` the device returns: host, port (8444?), certificate (the device's pinned fingerprint may not cover
   that port; then the engine falls back to watching `/State` — check which happens).
3. The upload: a 2-3 GB raw POST with Content-Length is accepted; the time it takes; what a second file gives (the
   one-file limit), and what a full disk answers.
4. Which REST group the privileged account needs for upload, install and SettingsBackup (403 otherwise).
5. How long the restart takes (reboot timeout default 30 min) and whether `/State` goes NotReady during it.
6. `packageVersion` after the upgrade matches the package's version string as the operator types it.
7. The settings backup content type and size; that `include_identity=false` is what a restore on the same device needs.
8. On a lab **pair**: the backup leg's upgrade does not make it active; the switch-over procedure the operators use;
   whether `currentActivation` would be a safe automatic switch-over (§4.3).
9. Whether the device accepts the previous version's installer (rollback, §7).
10. Free disk: which filesystem the installer uses (the pre-flight reads `/` from the host metrics).

## 11. Follow-ups (not built)

* Notification rules for "upgrade paused / failed / finished".
* Automatic switch-over through `currentActivation` after §10 #8.
* OS update for appliances, if the owner has any (§1).
* Restore a backup from the monitor (a second confirmed action).
* Pull the installer from the Vendor portal on the device (`POST /api/v2/AppSettings/Installers`) instead of
  uploading, if portal credentials are available: saves the 3 GB transfer through the monitor.
