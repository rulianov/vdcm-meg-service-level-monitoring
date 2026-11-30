# Device import: end-to-end test, 2026-11-22

The Excel/CSV device import was tested end to end on a monitor built from source and run locally (never against the
lab), with a fresh PostgreSQL of its own and fake vDCMs on `127.0.0.1`. Two bugs were found and fixed, both in
`internal/vdcmxlsx/read.go`, each with a regression test. A ready-to-use sample file is in `docs/samples/`.

## Which import the product uses

The web UI (`web/src/features/vdcms/VdcmImportDialog.tsx` through `web/src/api/vdcmImport.ts`) uses only the
single-request flow of API_SPEC §3.5: `GET /vdcms/import-template.xlsx`, `POST /vdcms/import` (dry run by default,
`dryRun=false&confirm=true[&planId=…]` applies) and `GET /vdcms/export.xlsx`. The older job-based routes
(`POST /imports`, `GET /imports/{id}`, `PATCH /imports/{id}/rows/{n}`, `…/test`, `…/commit`, `GET /imports/template.xlsx`,
API_SPEC lines 577–582, and the column list on line 596) exist **only in the spec**: no server route mounts them and
the web never calls them. The spec still describes them as if they existed (not changed here).

## Setup

| Part | How |
|---|---|
| Monitor | `go build ./cmd/vdcm-monitor`, run with `VDCM_MON_ROLES=api,collector`, `VDCM_MON_LISTEN_ADDR=127.0.0.1:18093`, `VDCM_MON_AUTO_MIGRATE=true`, `VDCM_MON_ALLOW_LOOPBACK_TARGETS=true`, a generated master key, `VDCM_MON_TLS=off`, debug log |
| Database | own PostgreSQL cluster (`initdb`, `LC_ALL=en_US.UTF-8`) on `127.0.0.1:54387`; databases `vdcm_import_test` (the monitor) and `vdcm_import_it` (integration tests), both dropped afterwards |
| Admin | bootstrap administrator (`VDCM_MON_BOOTSTRAP_ADMIN_USER` / `…_PASSWORD_FILE`, OPERATIONS.md §8) with a generated test-only password kept in a scratch file |
| Devices | six fake vDCM REST agents (TLS, own self-signed certificate each) on `127.0.0.1:19441–19446`, modelled on `newFake` in `internal/adapter/vdcm/client_test.go` (`/api/authenticate`, `/State`, `/api/v2/AppSettings/Node/Configuration`). `cmd/vdcm-sim` is still a placeholder and `sim/` is empty. A login is accepted only with the generated test password |

## Results

| # | Case | Result |
|---|---|---|
| 1 | Template download (`GET /vdcms/import-template.xlsx`) | 200, `vdcm-import-template.xlsx`, sheets `Devices` + `Read me`, drop-downs and port checks on rows 2–2001. Importing it unchanged: its example row is an error on `password` (by design: no made-up device by accident) |
| 2 | Dry run of the sample, HA group not created yet | 6 error rows: the pair rows on `ha_group` ("no HA group with this name"), the other four on `password` (and `privileged_password` for the row with a privileged user) |
| 3 | Dry run of the sample (xlsx and csv) with the group created | 6 error rows, each only "password required" (on `password`, plus `privileged_password` on row 6). Nothing else is wrong with the file |
| 4 | Corrected file (hosts → `127.0.0.1`, ports → the fakes, test passwords typed in), dry run | 6 `create`, `canApply` true, "certificate will be read and pinned" on the five rows without a fingerprint; no connection to a device during the dry run |
| 5 | Apply guards | no `confirm` → 400; `dryRun=maybe` → 400; wrong `planId` → 409 and nothing stored; a file with errors applied → 422 "nothing was stored" |
| 6 | Apply for real | 200, 6 created. Stored: the pair as main/backup in "Dallas mux pair", product `meg` on the MEG row, `Enabled` FALSE on the spare, default ports 9123/9103 where blank, 9124 where given, tags normalised. All six pinned fingerprints equal the fakes' certificates (the one typed with colons in upper case included) |
| 7 | Stored passwords work | `POST /vdcms/{id}/test` on all six: certificate, state, login and device steps OK (metrics steps fail: the fakes serve no metrics). The collector polls the five enabled devices and not the disabled one |
| 8 | Update by re-import (from an export) | changed tag → `update` (`tags`); blank Name, Product, Username, TLS mode, metrics port, password → `unchanged`, stored values kept; blank Tags cell → tags cleared; a password typed in → change marked `secret: true` with empty `from`/`to`; login still works after applying |
| 9 | Export round-trip | export, re-import: 6 `unchanged`, `canApply` false (three times, after each change) |
| 10 | HA rules | swap of main and backup in one file: valid; two mains: error naming the group; `standalone` with a group: row error; a role without a group: `update` with the "not confirmed" warning; a third device into the full pair: error; leave (standalone, blank group) and join in one file: valid, both changes and the warning shown; half a swap (only one row): error naming the group |
| 11 | Duplicate host and port | error on the second row ("already in row N"), also for blank port vs `8443` and for `HOST.example.` vs `host.example` |
| 12 | Formula cells | refused with "formulas are not accepted" in Name, Tags, Enabled and Password, with or without a cached value (**bug 1**, fixed) |
| 13 | Bad ports | `0`, `70000`, `-1` → "between 1 and 65535"; `abc`, `8443.5` → "whole number"; a bad metrics port too |
| 14 | Unknown and retired columns | `Rack` → warning "not known and is ignored"; `Location` → warning with the hint to use Tags; nothing fails |
| 15 | Oversize file | 5 MB + 1 byte → 413 "the file is larger than 5 MB"; 7 MB → 413 "request body too large" (the request limit stops it first) |
| 16 | CSV with semicolons | delimiter detected; a quoted `"Lab; spare"` is one value; `Lab, spare` in Tags gives two tags. An unquoted `Austin;meg` in the Tags cell spills into a column without a header: now reported as a file warning (**bug 2**, fixed) |
| 17 | Former sheet name `vDCMs` | an export with the sheet renamed imports as 6 `unchanged` |
| 18 | Other file errors | `.xls` (also renamed to `.xlsx`), empty file, header only, no host column, `.txt`, two columns meaning the same → 422 with a clear message |
| 19 | No secret anywhere | both test passwords searched (fixed strings) in every answer, list, audit answer, export and template (unzipped), the monitor log (325 lines), the fakes' log, a full `pg_dump` (6142 lines) and the sample files: **0 hits**. The two uploaded input files that carry the password on purpose were the positive control (found). The audit entries `vdcm.import` hold counts and a 16-hex-digit file digest only |

## Bugs found and fixed

**1. A formula cell without a cached value was read as a blank cell.** A formula that was never calculated (files
written by scripts such as openpyxl, pandas or excelize) has no value, and the reader only looked for formulas in
cells that had one. Such a cell then meant "unchanged" (a Password formula silently kept the stored password) or, in
Tags, "clear": a Tags formula planned and would have applied the removal of the device's tags, while the spec says
formula cells are refused. Fix (`readXLSX`, `interpret`): every cell of a row in use is checked for a formula up to
the widest row, empty or not, and a formula cell is refused even when its value is empty. The cost stays within the
earlier worst case (excelize finds a cell by binary search over rows). Test: `TestParse/formulas_without_a_cached_value_are_refused`
(Tags in the middle of a row and Password as the last cell of a row).

**2. Values in columns without a header were dropped silently.** In a hand-written semicolon CSV, a Tags cell typed
as `Austin;meg` becomes two fields; the second lies beyond the header and was ignored without a word, so the import
planned `Austin; meg → Austin`. Fix (`interpret`): rows with a non-blank value in a column without a header are named in
one file warning ("row 3: values in columns without a header are ignored; check that the row lines up with the header
(in a CSV file, quote a value that contains the separator)"). It is a warning, not an error, so a workbook with notes
beside the table still imports; trailing empty fields do not count. The web dialog shows file warnings already. Test:
`TestParse/values_in_columns_without_a_header_are_reported`.

## Observations, not changed

- A row with an early error (unknown HA group, bad port, bad tags) does not also report a missing password: the
  operator learns about the password after fixing the first error (row 2 and 3 of case 2).
- The empty-password message is the shared validation's "required, at most 256 characters".
- Two mains where one row repeats the stored main: only the changing row is an error (the repeat is `unchanged`).
  Nothing is stored either way; `TestImportJudgesTheWholeGroup` documents the same behaviour for a stored member.
- A row whose cells are all uncalculated formulas still reads as a blank row and is skipped (no device is touched).
- The `planId` in the apply answer differs from the dry run's (the new ids are part of it); harmless.
- The name of a row whose Name cell is refused shows as empty in the plan.

## Not verified

- The web dialog in a browser (the web was not changed; its tests were not run).
- `409` "another import is running" (needs two parallel uploads; covered by the handler's lock).
- Roles on the live server (viewer/engineer refused): covered by `TestRolesAndUploadChecks` and the route guard test,
  not repeated live.
- Real devices, TLS on the monitor, and metrics collection (the fakes serve no metrics).

## The sample for the owner

`docs/samples/vdcm-import-sample.xlsx` (built from the product's own template, so it keeps the drop-downs, port
checks and the `Read me` sheet) and `docs/samples/vdcm-import-sample.csv` (the same rows, comma separated, UTF-8).
Six devices: an HA pair (`Dallas mux A` main, `Dallas mux B` backup, group `Dallas mux pair`), a packager with a TLS
fingerprint, a MEG (`Product` meg), a transcoder on REST port 9443 with metrics service port 9124 and a privileged
user, and a disabled lab spare. Addresses are documentation ranges (192.0.2.x, 198.51.100.x), user names are
placeholders, **password cells are empty**, ports are blank where the default applies.

To use it:

1. Create the HA group `Dallas mux pair` (pair) in the HA groups dialog, or use your own group name in the
   `HA group` cells, or empty the two HA columns. An import never creates a group.
2. Replace names, addresses, tags and user names with real ones. The fingerprint of `Dallas packager 01` is a
   placeholder: put the device's real SHA-256 fingerprint there or empty the cell (the certificate is then read and
   pinned when the import is applied).
3. Type the passwords into `Password (write only)` (and `Privileged password (write only)` for the transcoder).
   Keep the file private afterwards, or empty those cells again: the monitor never exports them.
4. Devices → Import, choose the file, read the dry run (it shows what will be created and any errors), then Apply.
   Later, Devices → Export gives the registry in the same layout for bulk edits; re-import it to apply changes.
5. In a semicolon-separated CSV (Excel in many European locales), quote cells that contain `;`, or separate tags
   with commas.

Regenerate the sample after a column change: `go test ./internal/vdcmxlsx -run TestSampleFiles -update-sample`.
Without the flag the same test checks that the committed files still parse identically (xlsx and csv), carry no
password, dry-run to "password required" on every row and, with passwords typed in, create the six devices with the
pair placed.

## Files changed

- `internal/vdcmxlsx/read.go`: bugs 1 and 2.
- `internal/vdcmxlsx/xlsx_test.go`: the two regression tests.
- `internal/vdcmxlsx/sample_test.go` (new): sample generator and guard.
- `docs/samples/vdcm-import-sample.xlsx`, `docs/samples/vdcm-import-sample.csv` (new).
- `docs/TEST_IMPORT_2026-11-22.md` (this file).

Checks: `gofmt -l` clean; `go vet` (with and without `-tags integration`); `go test -race ./internal/vdcmxlsx` and
`go test -race -tags integration ./internal/vdcmxlsx` against an own database (the four Postgres tests ran and passed).
