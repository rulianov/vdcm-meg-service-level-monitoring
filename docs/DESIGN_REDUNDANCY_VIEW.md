# DESIGN_REDUNDANCY_VIEW: drawing redundancy in the service path (Flow view)

**Status: design only, 2026-11-10. Nothing in `web/src` or `internal/` was changed.** Written after the owner looked at the live lab following the redundancy rebuild: "that is not good, not clear where the backup is, I want an intuitive view".
All screenshots were taken from the real components (current view) or from mockups built on the real view model (`groups.ts` `buildGroups`), the real fixtures (`web/src/test/groupFixtures.ts`) and the real tokens (`web/src/styles/tokens.css`). The throwaway harness is `web/.design-harness/` (own Vite config, port 5199, outside `src/`, outside every tsconfig, not imported by anything; delete the folder when the design is decided). Related: [`REDUNDANCY_DESIGN.md`](REDUNDANCY_DESIGN.md) (model, catalogue of 25 cases, section 4 expected result), [`UI_DESIGN.md`](UI_DESIGN.md) section 4.3.

**Decision 2026-11-12: the owner chose design C ("signal lanes") as the only redundancy layout.** Designs A and B and the temporary switch (`redview`, the "Redundancy layout" control, `?redview=`, the `vdcm.redview` key) were removed from the code; the sections below keep the three designs as the record of the comparison. What is built: `web/src/features/path/redundancy/` (`RedundancyCard`, `RedundancyLanes`, `lanes`, `geometry`, `parts`, `RedundancyStrip`, `stripSize`), `redundancyScene.ts` (the scene, the on-air rule), `flowLayout.layoutLanes`. Screenshots of the real components: `docs/mockups/real_C_<case>[_1028|_light].png` (the `real_A_*` and `real_B_*` files are the removed designs), `onair_*.png` (the on-air rule), `active_C.png` (Make active). A hop the lanes cannot draw whole (a device-level HA group, folded lanes, an input that feeds the lane of the groups without being a leg, groups of two unrelated trees on one side, no output in the lane of the groups) and any hop in a container narrower than 720 px (where the stacked outline of classic cards is used) stays the classic group card; a note above the flow says which device and why ("xCoder 01 is drawn as a classic card: ...", not shown for the narrow case).

**The on-air rule (2026-11-12, after the owner saw "both main and backup on air").** Only one source feeds an output. A lane is ON AIR only when its leg is carried by every selector on its route to the output: its own group, and each group its branch enters on the way (the service group, then the output group). Per lane: `air = every group on the route selects it`; the groups' own states are unchanged. A lane whose own selectors carry it but whose output selector carries another lane is `MAIN · NOT ON AIR` (kind `running`): no tint, a thin solid neutral wire from the tile through its selectors and the blocks up to the output selector, and the bold accent wire after the output selector belongs only to the carried lane; the rail chip's tooltip explains. A lane that is not carried keeps STANDBY, IDLE, NOT IN USE. On the inactive (standby) device of an HA pair (2026-11-22, MUX 02) a lane is still drawn `off` (dotted, nothing on air), but its chip says what the device's own selector does: `MAIN · IN USE (STANDBY DEVICE)` for the leg it uses (server `selected`), `BACKUP · STANDBY (STANDBY DEVICE)` for the others, and the strip says `main in use on the standby device, not on air`; `not in use (alternate not on air)` is said only when an alternate is in the group. The strip keeps one phrase per selector (`main on air` on selectors 1 and 2 means they select the main; selector 3 says `backup on air`). Tests: `redundancyScene.test.ts` (all main; output on backup; TS group on backup with the output on main; two selectors on backup; the service group on its alternate; a merge group) and `Redundancy.test.tsx` (lane kinds, rail words, wires, blades).

A pass-through device whose output alternate has two plain inputs as legs (the lab's MUX) is drawn too: no input group, no blocks, A and B as lane tiles into the OUTPUT selector.

**Earlier update 2026-11-11: the three designs were built into the product behind a temporary switch (now removed, see above).**

## 1. The current view and why it fails

The Gold Plaza fixture (xCoder 01: input TS group with main SRT :25011 and backup SRT :55012 whose sender is the Nova Tournament programme on Source; service alternate with Jackpot; output alternate with Soccer) at a 1280 px laptop, the real Flow view:


The card of xCoder 01 close up (2x):


On backup (Nova Tournament carries; only a small pill and a header badge change):


Other renders of the current view: light, same name, 3 backups Mixed, alternates, merge.

**Diagnosis, in the order the eye meets it**

1. **The backup is text, not a place.** Each group is a box in the card header that lists its legs as rows of words ("CARRYING", "STANDBY", "BACKUP", a dashed chip "Backup service: Nova Tournament"). Nothing says where on the page that backup physically enters the signal. The real inputs are drawn again, a second time, in the dotted body below. The operator has to match words in the top box with tiles in the bottom area.
2. **There is no switch.** The product is a changeover and the picture has no changeover: three dashed curves run into the left edge of the Transcode block like any other wire. The mode (Floating, Revertive), the delays and the state live in a header of a box three screens away from the wires they describe. A same-name pair with no group box (the simple case) shows no mode at all.
3. **The same leg is drawn in three places.** Input A is a leg of two groups, so "A / CARRYING" appears in the input TS box, again in the service alternate box, and again as a tile. Jackpot appears in a box row, in a chain stub, and as a tile with a chip. There is no single object that is "the Jackpot backup".
4. **The backup's upstream is a stub, not a chain.** "BACKUP SERVICE · Nova Tournament · from IN SRT caller :55012" is a separate dashed rectangle with Open and Why links. The sender (device Source, output :26010, programme Nova Tournament) is not on the same line as the leg, and Soccer's sender (the output alternate) is not drawn at all, only a chip.
5. **Active versus standby is two small pills and a dash pattern, and three groups share one card with no spatial relation to the blocks they feed.** The output alternate (Soccer) is in the same stack as the input groups, far from the OUT block it protects. When the service goes on its backup the only changes are a pill and a badge in a box at the top; nothing on the wires moves. On top of that the whole picture is scaled to 53 % at 1280 px (natural width about 1950 px, because two cards of about 870 px sit side by side), so every label is 6 to 7 px.

What the operator needs to see in two seconds: what is the main, where the backups are, which one is on air now, what each backup receives from, what the switch rule is. None of the five is answered by a spatial cue today.

## 2. Shared visual grammar (all three designs)

This is the word, shape and colour system; each design arranges the same pieces differently.

| Thing | Drawing | Words (never colour alone) |
|---|---|---|
| Leg on air | thick solid wire in the accent colour (3.2 px), tile with a solid accent border, filled role chip | `MAIN · ON AIR`, `BACKUP #2 · ON AIR` |
| Standby leg | dashed muted wire (1.8 px), dashed tile border, outlined chip | `BACKUP · STANDBY` |
| Idle standby (activation Auto, receive state Inactive) | dotted wire, dashed tile | `BACKUP · IDLE`, selector caption `activation Auto`; never a loss |
| Standby lost | amber dashed wire, triangle on the tile | `BACKUP · LOST`; the main's tile, wire and group border stay untouched |
| Carrying leg lost, standby healthy | red dashed wire | `CARRYING LEG LOST` (a switch is due) |
| Both lost | every wire red dashed, red selector border | `BOTH LOST` / `ALL LOST` (more than 2 legs) |
| Alternate (program switching) | same lanes, but blue INFO tone only; a not-on-air alternate is dotted and grey | `ALTERNATE ON AIR` (info), `NOT IN USE`; never amber |
| Virtual alternate | dotted ghost tile with no input | `VIRTUAL · NO INPUT` |
| Merge (hitless) | every lane thick; the selector glyph is a merge, not a swap | `ALL CARRY`, one lost leg: `REDUNDANCY LOST` (amber) |
| Selector | a vertical bar with pins on its left edge (one per leg), a bus, a blade drawn over the live lane to the common terminal on the spine; the number badge links it to the summary strip; border tone = group tone | `n · LEVEL`, state tag (icon + words), mode word (`FLOATING`, `REVERTIVE`, `NONREVERTIVE`, `MIXED`), `activation Auto` only when Auto |
| Failover rule | one line per group in the summary strip: `lost: switch after 0 s · no auto return`, `lost: switch after 2 s · back to main after 30 s`, `returns by hand only` (NonRevertive); built from the policy the device reports, a missing field is left out (never invented) | |
| Sender of a leg | a node on the same row to the left, in the card or column of its device: device name, programme, output | `Backup service`, `Alternate programme`, `Sender` |
| Fallback (Mixed) | warning-outlined tag on the last-priority backup | `FALLBACK` |
| Splice | pill on the output block, info tone; flag on the selector only while the group is away from its main | `SPLICE · INSERTION`, `MAY INTERRUPT SPLICE` |

The **summary strip** above every design is one chip per selector: `① INPUT TS · OK · FLOATING · main on air` and the rule line under it. It is the "one-line state" the owner wants and it is also what a screen reader reads (each selector also carries `role="group"` with the existing `GroupView.sentence`).

Tones come from the existing `groups.ts` (`stateOf`, `statusOf`): the monitor never judges the configuration (Floating or NonRevertive on a backup is OK with an INFO note, only Revertive warns, a standby problem never colours the main). The mockups call the real functions, so these words are the product's words.

## 3. The three designs

All three show the same real data. Screenshots at 1280 px, dark theme; 2x for the Gold Plaza.

### Design A: "changeover switch" (device cards kept)

Each group is drawn as parallel lanes: the main on the straight spine, every backup directly under it, all entering a **selector bar** that feeds the block. The sender of a backup continues to the left on the same row, in the card of its device. Rows are shared by the cards, so one row is the life of one source. The selector sits where the group acts: input TS and service selectors before the Transcode, the output selector after it, with Soccer's lane running under the whole card.


On backup (the thick wire runs from the Nova Tournament sender node through the backup tile into the blade; the main goes dashed):


Same name (simple), N=3 Mixed, nested alternate with backups, merge: same name, Mixed, nested, merge. Light: light.

Pros: closest to the current layout engine (device cards, stage columns); the switch is literal; the backup chain is a continuation of the lane; the main stays a straight line; replaces the three header boxes entirely. Cons: the role and the programme of a lane are only on its tile (no single place that lists the lanes); a card with a second device's senders stacks several sender nodes inside the upstream card; width about 1215 px natural.

### Design B: "stacked redundancy slots"

A protected element is one **slot**: the main is the primary tile, every backup a compact tile stacked directly under it, all inside one bracket whose header says level, mode and state, with a one-line state ("Main on air · 1 of 1 backup ready"). Nested groups are slots inside the slot of the leg they protect. The sender is a small line on the tile (`← Source · Nova Tournament`). One exit wire goes from the slot to the next block.


On backup: B on backup. Cases: same name, Mixed, nested, merge, light.

Pros: the most compact vertically for 7 backups (compact tiles), nesting is natural (brackets), works in a narrow container because it is plain flow layout with no wires to route; the one-line summary is excellent. Cons: no visible switch, so "where it switches" and "what is on air" are only words and a border; the backup's wire does not exist, so the failover is not a picture; nested brackets are heavy (the Gold Plaza needs two levels of box); the sender is a line of text, not a place; width about 1250 px natural.

### Design C: "signal lanes" (swim lanes across devices), with the selector of A

One horizontal lane per signal source across all devices. A **rail** at the left says what each lane is: role chip with state (`MAIN · ON AIR`, `BACKUP · STANDBY`), the programme name (The Gold Plaza, Nova Tournament, Jackpot, Soccer pass-through) and which selectors it feeds (the numbered dots). Devices are columns, not boxes, so a backup's lane starts in the column of its sender (Source) and ends at the selector. **The lane that is on air is the tinted row**; when the service fails over, the tint moves down a row and the thick wire follows. Selectors are the bars of A, numbered, with the state, the mode and the summary strip above.


On backup (the tint, the chip `BACKUP · ON AIR`, the blade and the thick wire all move to the Nova Tournament row):


Cases: same name (simple), N=3 Mixed with other programmes, fallback marked, nested alternate with backups, merge, light, laptop 1028 px content width, fitted at 79 %.

States and catalogue extras on C: redundancy lost, both lost, Revertive on backup, idle Auto; alternate on air with a virtual alternate, merge with a lost leg, Mixed on the fallback, device HA pair, loop-through, splice pill.

Pros: answers all five questions with a place: the rail names the backup and its programme (the question "where is the backup"), the tint and the thick wire say which is on air, the sender is on the same row, the bar is the switch and carries mode and state, the rail's dots tell which selector a lane feeds. Failover is a visible move. A backup that is a different programme is obvious (its rail names another programme). Works the same for 2 or 8 lanes. Cons: a new layout (lanes instead of ELK ranks) for hops with groups, which is the main cost; the rail takes 148 px; width about 1260 px natural; below 720 px the rail must become a heading above each lane.

### Comparison

| | A changeover | B slots | C signal lanes |
|---|---|---|---|
| Where is the backup | a dashed tile under the main | a compact tile in the bracket | a named row (rail) with its sender |
| Which is on air | thick wire, blade, tile chip | tile border and header line | tinted row, thick wire, blade, chip |
| What it receives from | sender node on the row, left | one line on the tile | sender node on the row, rail names the programme |
| Switch rule | strip + caption under the bar | header line + footer line | strip + caption over the bar |
| 7 backups | 8 rows | 8 compact tiles (shortest) | 8 rows |
| Nested | bars chained, lane captions | bracket in bracket | bars chained, rail says which outer lane |
| Failover looks like | the thick wire moves | the border and a line move | tint, wire and blade move |
| Layout cost | medium | small | large |
| Width natural | ~1215 px | ~1250 px | ~1260 px |

## 4. Recommendation: Design C, with A's selector (and B's one-line summary as the strip)

Why:

* **It makes the backup a place with a name.** The question the owner asked ("where is the backup") is answered by the rail: a row called BACKUP · STANDBY, Nova Tournament, fed by Source OUT SRT :26010. In A and B the answer is a tile among tiles.
* **The failover is a picture.** In C one glance at the tint says which source is on air; after a switch the tint, the wire and the blade are all in another row. This also gives the right reading for the same-name case (a Revertive channel on backup shows the amber selector and the tint on the backup row).
* **The switch is explicit** (A's bar with mode, state, blade), and the failover rule is in the strip, so no panel has to be opened.
* **It degrades gracefully** (section 5, case 1): the same-name main/backup is two rows, one bar, no sender nodes, the rail says `MAIN` and `BACKUP`, no group box.
* **It scales** to 8 rows and nesting with the same grammar, and it handles senders on several devices (each device is a column header or its own sender node).
* It cuts the natural width from about 1950 px to about 1260 px (a fit of 0.79 at 1028 px content width instead of 0.53), because the three header boxes and the duplicate input tiles disappear and nodes become compact (about 120 px).

Fallback if the lane layout proves too costly: ship A (it needs no rail and keeps the device-card engine), and keep B as the narrow (< 720 px) form of the same data.

## 5. Rules for every catalogue case (design C)

Numbers refer to [`REDUNDANCY_DESIGN.md`](REDUNDANCY_DESIGN.md) section 2. "Lane" is a row, "selector" the numbered bar.

| Case | Rule |
|---|---|
| **Same-name main/backup (12, 1, 3, 5)** | Two rows (MAIN, BACKUP), one selector, no number badge or level label (compact variant, `GroupView.simple` and the only group), no sender node (`upstream: in_service`). The strip is one chip with the rule. Compare C same name with the current same-name view: it gains the mode, the state and the rule and loses nothing. |
| **N backups (1, up to 7; 7 and 8 per service)** | One row per backup in priority order (`BACKUP #1 ... #7`, the roleLabel of `groups.ts`). The bus has one pin per leg. More than 4 backups: rows 5+ use a compact row (rail one line, no sender sub-line). More than 8 legs on a service: a `+n more` row that opens the leg list. Mixed: the last-priority backup carries the `FALLBACK` tag (Mixed, on the fallback). |
| **Different programme as backup (12, 8)** | Rail names the other programme and the sender node says `Backup service`; the tile says `carries “Nova Tournament”` in italics so a different programme is never mistaken for a copy. Its chain beyond the sender node is one click (`▸ chain`, the shared-path `backups` already carry it, up to 5 chains) and draws dashed on the same row; a stub chain (not resolved) shows `Sender not found` in the sender node, never a loss. |
| **Nested alternate with own backups (7, 8)** | Inner group first (left), its selector output continues as the main wire of the outer lane into the outer selector (nested). Rows are allocated depth first, so no wire crosses. The rail names the outer lane (`ALTERNATE #1 Studio B`) and `ALT BACKUP` for its backup. Selectors are numbered in signal order. |
| **Merge (4, 10)** | Same rows, every wire thick, merge glyph, caption `ALL CARRY`, no blade, no `ON BACKUP`. One leg lost: that lane goes amber dashed with `MERGED · LOST`, selector `REDUNDANCY LOST`, no alarm colour on the carrying legs (merge lost). |
| **Virtual alternate (7)** | A ghost row with no sender and no tile input: `VIRTUAL · NO INPUT`, dotted pin; only ever `ON AIR` or `NOT IN USE`. |
| **Alternates, program switching (7)** | Same selector, but the tone is INFO: `ALTERNATE ON AIR`, never amber, no `lost` rules (the strip says `program switch` for an alternate group that has no failover mode; an output alternate group that has a backup service shows the mode of its output service, like the other selectors). An alternate not on air is `NOT IN USE` (dotted). |
| **Idle standby, Auto (2, 18, 19)** | Dotted wire, `BACKUP · IDLE`, caption `activation Auto`; disabled alternate (19): grey `DISABLED`. Never amber. |
| **Output-side alternate and merge (9, 10)** | The selector sits after the processing block, before the OUT block. The main lane is the processed spine; the backup lane (Soccer pass-through) runs under the card from its sender column to the output selector. Out merge: as input merge. |
| **Shared backup, backup that is also a main (13, 14)** | A shared backup is a row with two numbers in its `feeds` dots (rows can feed several selectors). The own service of a backup stays a separate path; the sender node says `Backup service: <name>` and links to it. |
| **Device pair, pool (15)** | A selector of level DEVICE between the two devices of the stage, rows `MAIN DEVICE`, `BACKUP DEVICE`; a pool adds spares as STANDBY rows with `2 of 3 spares ready`; active/active draws both rows thick like a merge (HA). |
| **Loop-through** | Not redundancy: a dotted tap off the input labelled `LOOP-THROUGH`, no selector, no number. |
| **Splice (the output)** | Info pill `SPLICE · INSERTION` on the OUT block; `MAY INTERRUPT SPLICE` tag on a selector that is away from its main, while the splice is in insertion. |
| **States (5)** | OK: main row tinted, green OK tag, selector outline neutral. ON BACKUP: tint, blade, thick wire on the backup row; Floating and NonRevertive are `OK`-toned with an INFO tag, Revertive amber (Revertive). REDUNDANCY LOST: amber selector, standby row amber dashed, main untouched (lost). BOTH LOST: red selector, every wire red dashed. `STATE CONFLICT`, `INFERRED`, `LEG UNKNOWN` stay as small tags on the selector caption (as `GroupFlag`). No state: neutral dashed selector `NO STATE`, never OK. |
| **Unknown or incomplete (20, 22, 23)** | Neutral dashed selector and rows, `UNKNOWN`; sender node `Sender not found`; `redundancy partially known` tag on the strip. |
| **Accessibility** | Every selector is `role="group"` with the `GroupView.sentence`; every row has the leg sentence (`GroupLegView.sentence`); the strip is a list; Up and Down walk rows, Left and Right follow a lane; every state is icon + word + line style; dark and light themes use the existing tokens only (`--accent` for on air, `--state-*` for health, `--text-muted` for dotted). |

Narrow (below 720 px): the rail becomes a one-line heading above each row, the Source column collapses into the sender line of the row (`from Source · OUT SRT :26010`), selectors keep the bars. At 720 to 1100 px the existing fit scale applies (0.79 at 1028 px).

## 6. What has to change in the code

No backend change is needed. Everything drawn is in the path JSON today: legs with `role`, `index`, `parent`, `upstream`, `name`, `candidates[0]` (sender device and output label) (`internal/path/model_v3.go` `RLeg`), `policy` with the two delays and the mode, `state.legs[].carrying/health/idle`, `state.active`, and the relations (`ServiceRelation.name`, `active`, `health`) for the programme and its health. Optional later, not required: a `leg.programme` string (today `leg.name` or the relation name is used), and a per-leg `since` timestamp for "on backup since 14:02".

Frontend, all in `web/src/features/path/`:

| File | Change |
|---|---|
| `groups.ts` | Add a pure `laneTreeOf(hop, views)` (the nesting rule is: a leg whose entity owns a group of a lower level has that group as child, as in the mockup's `scene.ts`), `assignRows`, rail text (`railOf(lane)`: role chip, programme, selector numbers) and the strip lines (`ruleLines` from the policy). `buildGroups`, `stateOf`, `statusOf`, `noteOf` stay untouched; `GROUP_BOX` and `groupHeight` are removed with the box. Add `compact` selector variant (reuse `GroupView.simple`). |
| `flowLayout.ts` | New exported `layoutLanes(tree, options)`: columns (senders, legs, one column per selector depth, blocks, selector out, OUT) and rows (spine = row 0). Pure, no DOM; the ELK ranking stays for hops without groups and for the vertical form. `CARDS.extras`, the group chrome in `chromeOf` and the stub heights go away for hops with groups. |
| `flowModel.ts` | In `buildFlow`, when `hop.groups` is non-empty, emit lane rows and selectors instead of legs as plain input nodes plus `GroupView` boxes plus `stubs`. Pills `legPillsOf` (MAIN · ACTIVE, STANDBY, IDLE, LOST, chip) move to the rail; `BackupChips`, `BackupRibbonStrip` and the backup stubs on a card are replaced by the sender node (`BackupBox` stays only for a chain that is not drawn). |
| New `LaneRail.tsx`, `SelectorBar.tsx`, `SenderNode.tsx`, `RedundancyStrip.tsx` | The four visual parts (about 120 lines each in the mockup). `GroupBox.tsx` is deleted after the switch. `FlowWires.tsx` gets the lane wire styles (`WIRE` of the mockup: live, standby, idle, lost, off) next to `wireLook`; the pulse animation stays on live wires (and is off under reduced motion as today). |
| `DeviceFlow.tsx` | Draw device columns and lane bands for hops with groups; keep cards for hops without. `traceAcross`/hover: lighting a lane lights the sender, the leg, the selector and the blocks after it. Arrow-key walk follows lanes. |
| `PathPanel.tsx`, `PathText.tsx`, `model.ts` | "Path as text" keeps `groupLines`; the Selected block panel keeps `legFact`. Add the selector as a selectable item (its panel shows the policy and delays in full). |

Reuse as is: `buildGroups` and its tests, `GroupStateBadge` words (the mockup uses its own wrapping `StateTag`; either wrap the product's badge or add a `wrap` prop), tokens, `HealthIcon`, `StateBadge`, `ExplainDrawer` (the `Why?` of a sender node).

**Effort: large** for the full lane layout (about 8 to 10 working days including tests): `layoutLanes` and its wiring (3 to 4 days), the four components with states and themes (2 days), flowModel integration and removal of the box and stubs (2 days), a11y, narrow form and tests (2 days). A staged delivery is possible: step 1 (medium, 3 to 4 days) selector bars plus sender nodes in the existing card (Design A, which is on the way to C), step 2 the rails and the lane bands.

## 7. Test plan

* `groups.test.ts`: `laneTreeOf` for every fixture of `groupFixtures.ts` (Gold Plaza, same name, `manyBackups(1..7)`, `alternates` with a virtual leg, `mergeGroup`, nested alternate, shared backup); rows have no crossing; numbering in signal order; strip lines for each state (`ok`, `on_backup` Floating, NonRevertive, Revertive, `redundancy_lost`, `carrying_lost`, `both_lost`, `switched`, `unknown`, no state).
* `flowLayout.test.ts`: `layoutLanes` is pure and deterministic; selector bars span first to last pin; the spine is row 0; the Soccer lane passes under the other selectors; widths at 7 and 8 legs; vertical form.
* Component tests (`GroupFlow.test.tsx` pattern, jsdom reads names and attributes): selector `role="group"` names, `data-leg-carrying`, tint attribute on the live row, the blade attribute (`data-live-pin`), the same-name case draws no number and no level label, "ON BACKUP" moves the live row, a standby loss leaves the main's selector pin and tone untouched, `INFO` tone for alternates, Revertive amber, idle never amber, merge: all rows live.
* Visual (manual, with the harness or the dev server): the 18 mockup renders against the real view at 1280, 1028 and 720 px, dark and light; contrast of the rail chips and the dotted wires against `--bg-canvas` (the tokens test already forbids raw colours in `src/`); reduced motion; colour-blind check (every state is an icon + word + line style).
* Existing tests that assert the old DOM (`GroupFlow.test.tsx`, `BackupPath.test.tsx`, `DeviceFlow.test.tsx` parts on `data-group`, `data-leg`, `[data-backup-owner]`) are rewritten to the new attributes; the Table view and the path text are unchanged.
* Regression: a path without `groups` renders exactly as today (golden DOM of the existing fixtures).

## 8. Open questions for the owner

1. Is "the tinted row is on air" acceptable as the main signal of the view (A has no rails and no tint)? If you prefer to keep device boxes, we ship Design A first.
2. Should a backup chain beyond the sender node (the backup service's own IN, Transcode, OUT blocks) be drawn on the lane by default for the three or four lanes, or stay one click away (`▸ chain`)? The default in this design is one click, which keeps the width at about 1260 px.
3. Wording: for the main of a program-switching alternate that is not on air the product says `STANDBY`; I would say `OFF AIR`. And is `CARRYING LEG LOST` (a switch is due) clear enough for the operator, or should it read `SWITCHING SOON`?

## 9. Files

* This document and `docs/mockups/` (all PNG): `current_*` (real current view: Gold Plaza dark and light, on backup, card zooms, same name, Mixed, alternates, merge), `designA_*`, `designB_*`, `designC_*` (Gold Plaza, on backup, same name, Mixed, nested, merge, light), `designC_goldplaza_1028_fit.png`, `designC_states_1.png`, `designC_states_2.png`.
* Harness (throwaway, `web/.design-harness/`): `vite.config.ts`, `current.tsx` + `index.html` (the real Flow view of a fixture), `mock.tsx` + `mock.html`, `scene.ts`, `parts.tsx`, `designA.tsx`, `designB.tsx`, `designC.tsx`, `extras.tsx`, `cases.ts`. Run: `cd web && npx vite --config .design-harness/vite.config.ts`, open `/index.html?case=goldplaza&theme=dark` (real view) or `/mock.html?design=C&case=goldplaza` (cases: goldplaza, goldplaza_backup, goldplaza_lost, samename, samename_backup, many, many_fallback, nested, merge, merge_lost, alternates, idle, bothlost). Note: `npm run lint` (`eslint .`) would also lint this folder; `npx eslint src`, `npx tsc -b` and `npx vitest run` do not touch it. Delete the folder once the design is chosen.
