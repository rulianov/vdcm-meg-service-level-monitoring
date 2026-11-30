# Design: programme-level services, MPTS and SPTS, services without names

Owner's decision (2026-11-14): fix the Soccer/OCI problem first (one service per programme), then deploy; think through MPTS versus SPTS; say
what can be identified when names are missing. Status: section 3 (the split) and section 6 (identity basis, fallback names, the list) are
implemented, behind switches, with tests and a replay of the lab; sections 7 and 8 are the matrix and the proposals that were **not** built.
Everything is reproducible: `cmd/pathreplay` over the read-only export (section 9).

## 1. What the lab shows (read-only data, 2026-11-14, 179 sources, 171 output TSs, 422 input services, 109 live services)

| Fact | Value |
|---|---|
| The case | device `Source`: ONE input service `Soccer` (service id 1, an SPTS file `SPRT.trp`) with two `processes` edges to the processing services `Soccer` and `OCI`; each routes to two output services of its own name (`Soccer` x2, `OCI` x2) on four output TSs (`SRT :26006`, `UDP 233.31.1.8:50000` for Soccer; `SRT :26015`, `SRT :26016` for OCI) |
| What the builder did | `internal/service/build.go` unions everything connected by `processes` / `routes`: one segment. The stored row `Soccer` (1b87c76b) already held both programmes. The correct link from `OCI` to the pair joined that segment to the pair, so `Soccer` was retired by the `reconcile` veto (both rows hold delivery members, names differ) without a forward |
| Fan-outs of one input service into several processing / output services in the lab | 10. Only this one has differently named programmes behind **processing services**. The others: a pass-through output next to the processed one (HBX, Halcyon, AP Bot, WXYZ, novax), several `#n` variants of one programme (ULTRA), several output services of equal name (NBA, ...) |
| MPTS | 37 of 179 sources carry more than one input service: TS files on `Source`, `vDCM-Source-01`, `xCoder 01`, and one multicast MPTS (`225.1.2.1:49152`, `Pylon xCoder 01`). **All of them are origins**: not one of the 45 links ends in a source with more than one input service |
| Output MPTS | 0 of 171 output TSs hold more than one output service. 13 loop-through outputs (a whole TS passed on) |
| Links | 45, all SPTS to SPTS: 42 with one service on each side and the same service id on both sides (0 remapped), 3 loop-through |
| Names | 31 entities (input services) with a generic name (`Program 3847`, `Program 3499`, `Program 1`, `Service01`); **0 of the 109 services** has one: the name of a service comes from the processing or output service, which operators name. 300 of 422 input services have the user name `Program N` |
| Channel IDs | on 126 of 179 sources, 30 of 171 output TSs; 105 of 109 services have one. A channel ID set on a TS is the TS's: on the file `SPRT.trp` it names both programmes |
| The owner's remark ("mostly SPTS except TS files") | confirmed by the data |

## 2. What a programme is

A **programme** is what one operator would call one channel on one device: the chain from an input service through the processing that is
applied to it to the output services that leave. Precisely, in the order the engine trusts it:

1. **The routing inside the device is authoritative.** The device's `routings` (input, descrambled or processed service -> output service) and its
   processing (input service -> processing service -> profiles / output services) are stored as `routes` / `processes` edges. Two output services
   that are fed by the same processing service, or share an output service, are one programme.
2. **Names decide only between chains that nothing else ties together.** Two processing services fed by one input service are two programmes when
   the set of folded names of the output services they deliver differs, and only then. Equal sets are one programme (a processing service renamed in
   front of the same outputs). A missing name never separates anything.
3. **Shared elements are shared, not merged.** The input service, the source TS (an MPTS file, a multicast group) and an output TS that two
   programmes use belong to each of them. A shared member joins none of them to the other.
4. **Identifiers that are not used to define a programme:** the service id (it can be remapped and is only unique within one TS), PIDs (remapped,
   not stored, section 7), the channel ID (it is set on a TS and names a stream; section 6).

## 3. The split (implemented)

`service.Options.SplitProgrammes` (`internal/service/programmes.go`), used by both writers of single-device services, the Syncer and the
correlation engine, so that they agree. One input service whose outgoing `processes` / `routes` edges go to two or more processing services is a
fan-out of programmes **only if every one of these holds**; otherwise it is one component, exactly as before:

- every outgoing edge of the input service goes to a processing service (no pass-through output of the same input, no decode output, no
  `alternate` / `backup` / `merge` / `ts_backup` edge in either direction on the input);
- each of those processing services has the input as its only upstream (no second input, no alternate leg);
- each is a plain chain: it routes to output services and to nothing else (no profile: not an ABR ladder; no decode output), at least one output
  service, none unnamed, and no output TS of theirs is read by a packager;
- processing services that share an output service are one programme; programmes with the same set of folded output names are one programme; two
  or more programmes remain; and no output name is in two of them.

The result: one component per programme (processing services, their output services and output TSs), plus the input service and, through it, its
source TS as members of **every** programme. The anchor of a programme is the smallest native id of its output services, so the programme that
held the smallest keeps the anchor the merged component had. Names, channel ID and functions are the programme's own (`nameOf` / `channelOf` run per
programme). The loop-through MPTS split (`SplitLoopThrough`, groups model) is the precedent for a shared member in several components; the leg join
and `programmesOfSources` were left as they are.

**Correlation.** A link out of an output TS joins the programmes whose output services that TS carries (the existing per-output-service pairing,
now over programme-level segments). A link **into** a shared input service reaches the segments of **all** programmes that read it (new:
`svcRef.also`), so what feeds the input feeds all of them and they are, with the upstream, one service: that is the old meaning of a fan-out
downstream of one upstream and it is deliberately kept. **HA pair that fans out the same input** (review S2): both devices of a pair that receive the same input and fan it out into two programmes are, with the split,
**one two-device service per programme** (the Soccer chain of both devices, the OCI chain of both). The siblings of a device (segments that share an input
service; loop-through components excluded) are counted once for a channel label, and a sibling is twinned only with the segment of the same programme name on
the other device, whatever joins the twins (a channel label, the same input key, the name and the input). Without that, a channel-label twin was lost
(`chanCount` 2 for the shared source: four services instead of one two-device service) and an input-key twin matched all four pairs (one service for both programmes).
`TestPairThatFansOutTheSameInputIsOneTwoDeviceServicePerProgramme`; with the switch off it is the old single service.

**Limit:** the split keeps programmes apart only where they have no common upstream (the lab's
file input). Keeping them apart behind a common upstream needs the upstream segment to be a shared member of both services, a larger change
(section 8, proposal P3).

**Stability.** The first run after the deploy: the stored `Soccer` row and the stored `OCI` row each keep their id (they vote for the programme they
share most members with); the programmes are re-assigned in the same run as the correct FQDN link appears. For a service that is not split nothing
changes: ids, names, members, tags, masks, windows and history stay (tested through the whole pipeline, section 5).

**Switch.** `redundancy_model.programmeSplitOff` (default `false` = split on; a PUT without the key keeps the stored value; `cmd/corrplan`, the engine,
the Syncers and the fingerprint read it). `true` makes a fan-out one service again at the next run.

## 4. The other switches of this work

| Setting | Default | Meaning |
|---|---|---|
| `programmeSplitOff` | false (on) | section 3 |
| `fallbackNamesOff` | false (on) | section 6.2 |
| `hostFormsOff`, `pairNameJoinOff` | false (on) | docs/DESIGN_PATH_PAIR_ROBUST.md |

All are fields of `PUT /settings/redundancy-model`; a body without a key keeps the stored value of that key (the rollout bodies cannot switch a rule
back on by accident).

**These switches are not a rollback.** Once the first run with the new binary has written its result, `programmeSplitOff: true` does **not** go back
to yesterday: on the lab it retires `Soccer` (1b87c76b) **without a forward** and `OCI` goes from 21 to 30 members (the old failure), and turning the
split on again later gives the programme a new id. The rollback of this release is the previous image,
`deploy/deploy-remote.sh --rollback 20261114-054619 --keep-database` (the previous binary opens the migrated database). The switches are for a
site where the rule turns out to be wrong for a topology, decided with the replay (`pathreplay -vs`) in hand.

## 5. Proof (what was run, how to repeat it)

| Check | Result |
|---|---|
| Existing corpora and goldens | **byte-identical**: all 13 older corpora, both models, and the corrplan goldens of the older corpora. The split changes only the fixtures made for it |
| New corpus fixtures from lab data | `source_soccer_oci` (the Source device and the pair) and the updated `pair_oci_fqdn` (Source, the pair and the transcoder), goldens in both models: `Soccer` and its transcoder are a service of their own, `OCI` is Source -> pair `oci` |
| Why the existing corpora do not change | three existing fan-outs (`whole_lab` prog-07 and prog-11, `srt_listener_any` prog-02) are not programmes by the rule: equal output names (a renamed processing service) and decode outputs. `TestFanoutsThatAreOneProgrammeAreNotSplit` covers pass-through branch, equal names, unnamed output, ABR profile, decode output, alternate, second input, shared output service and packaged TS |
| Replay of the lab export (real engines in a scratch database, `pathreplay -db`) | 109 services before and after; **0 created, 0 retired**; 107 services identical in id, name, members and topology of the path; `Soccer` (1b87c76b) keeps its id, 16 -> 11 members (it loses the OCI chain); `OCI` (e67a5deb) 14 -> 21 members, Source -> pair `oci` (both devices side by side, no link between them, links Source -> us-east `192.0.2.71:10000` and Source -> us-west `198.51.100.17:10000`). Rules off against rules on (`-vs programme-split,fallback-names`): exactly these two services differ |
| Paths | 13 topologies differ from the stored lab paths in the replay; 12 of them differ with every new rule off too (the replay has no live state: `node_active`, status flags), the 13th is `Soccer`. So the new rules write new path versions for `Soccer` and `OCI` only |
| Pipeline integration (fresh scratch database, correlation -> Syncers -> paths -> health) | `TestProgrammeSplitChangesOnlyTheServiceItSplits`, both models: with the rule off and then on, exactly one service is created (the programme that is split off, it starts with the tags of its origin), none retired, exactly one existing service changes members; every service keeps its id, name, tag, mask, maintenance window and kpi row; a further round writes nothing |
| Property tests | order independence of the builder (40 shuffles), of the services of the corpora, partial inventories (`TestPartialInventoriesKeepTheInvariants` runs over the new fixtures) |
| Stable | the replay's third round writes nothing except the pre-existing `Syncast Sport` disagreement of the Syncer and the engine (docs/DESIGN_PATH_PAIR_ROBUST.md section 15) |

Reproduce: `go run ./cmd/pathreplay -export <export dir> -db -vs programme-split,fallback-names` (with `VDCM_TEST_DATABASE_URL` pointing at a PostgreSQL
server; scratch databases are created and dropped), `go test ./internal/service ./internal/correlation`, and the integration test above.

## 6. Names, identity, confidence

### 6.1 What the device exposes (captures, `internal/adapter/vdcm`)

| Datum | Where | Use |
|---|---|---|
| input service: `serviceId`, `serviceSystemName`, `serviceUserName` (`Program 1` when nobody named it), `syncId` | `InputServices` (`xgressSettings`) | name, SID, sync id |
| output service: `name`, `sid`, `externalIdentifier` | `OutputServices` / `routings` | name, SID |
| routing: input service **or** descrambled **or** processed service -> output service | `routings` | **authoritative inside a device** (`upstreamKind`, `upstreamId` on the output service) |
| processing -> profile -> output | `LinearTranscodeServices`, `ABREncodeServices`... | authoritative inside a device |
| per-PID structure and rates of a source, input service, output TS, output service | `.../Pids`, `.../Bitrates?includePids=true` (read on demand, `internal/pids`, **not stored**) | not used by the correlation |
| a PID map (input PID -> output PID) | **none**: PIDs of a transcoded output are the output's own; for pass-through the device may keep or remap them and exposes no map | not available |
| TS identity | multicast group and port (+ SSM sender), SRT / RIST listener and caller endpoints, Zixi stream, HTTP / RTMP URL | the stream-level keys (`udp`, `srt`, ...), host names through `internal/hostid` |

### 6.2 Fallback names (implemented, `fallbackNamesOff`)

A service whose chosen name is empty, the anchor, or generic (`Program`, `Programme`, `Service`, `Pgm` with an optional number) is called
`<name> @ <source>` where the source is the name of its (smallest) source TS (a file name, a multicast group, `SRT listener :10000`); a service with no
name at all is `Service <sid> @ <source>`. Deterministic, device-independent, stable across restarts. A fallback name is told from a real name that contains " @ " by its generic base (`service.GeneratedBase`); the forward veto of the service identity ignores the source suffix, so two services that both say `Program 5` are the same programme whichever file they read and a join of them is forwarded, not vetoed. It is derived like every derived name: a real
name replaces it at the next run, the service id does not change (the anchor does not depend on the name), and an operator's name is never touched.
Two different devices with the same file collide as they always did; the list below shows them. Lab: no live service has a generic name, so the
switch changes nothing there; no corpus has one (they are sanitised).

### 6.3 Identity basis and confidence (implemented, read only)

`correlation.ServiceIdentities` computes, for every service, what its identity rests on and how far to trust it; nothing is stored and no join depends on it.

| Basis | Confidence | When |
|---|---|---|
| `sync_id` | 0.95 | the legs carry a sync id |
| `channel_id` | 0.95 | a channel ID on the programme, used by this service only |
| `channel_id` | 0.80 | the same channel ID on several services: instances of one channel (the channel groups) |
| `channel_id` | **0.55** | the channel ID is set on a **whole transport stream that carries several services**: it names the stream, not the programme (the MPTS limit the owner described) |
| `name` | 0.80 / **0.55** | a name no other service has / a name that several services share and no channel ID separates |
| `generic_name` | **0.40** | the name was composed from a generic one |
| `anchor` | **0.20** | no name at all |

Reliable is 0.70 or more. `GET /correlation/identity?unreliable=true` (cached by the engine fingerprint, the model, the switches and the DNS digest) and the Admin tab **Service identity** list the others, the least reliable
first, with the reason and what to do (a name or a channel ID on the programme on the device, a pinned link). Lab as it is now (after the deploy of the programme split): 108 services, 3 without a reliable
identity: `APBOT` on `CX vDCM-xCoder-03` (a name three services share) and two `Halcyon Channel` services of `MEG Gridcast`; they show as 2 rows of the Services list,
because the two Halcyon services are one merged service. (On the export of 2026-11-13, before the split, `OCI` and `Soccer` of `Source` were two more: their
channel IDs are set on a whole transport stream.)

### 6.4 In what order the engine identifies a service across devices (today, unchanged)

1. a `sync_id` (twins); 2. a protocol key of the stream (group and port, SRT / RIST endpoints, URL; host names through the registry and DNS) decides
which **stream** feeds which; 3. inside the linked stream: a single service on each side match; otherwise the **service id**, then the **name**
(`matchServices`); 4. the channel ID as a label (never alone between twins, docs/DESIGN_PATH_PAIR_ROBUST.md). Nothing is guessed below that: a stream
whose services cannot be paired is reported ("no service of the stream could be matched", Explain) and its services stay separate.

## 7. MPTS / SPTS matrix and verdicts

Verdicts: **S** solved today (evidence), **D** solved by this design, **C** needs the owner to configure something, **N** not feasible with the data.

| # | Variant | Expected picture, and how the engine decides | Verdict |
|---|---|---|---|
| 1 | SPTS -> SPTS | one service across devices; stream key joins the streams, one service on each side matches. Lab: 42 of 45 links | **S** |
| 2 | MPTS -> MPTS, same programmes, SIDs kept | one service per programme, the MPTS (output TS of one device, source TS of the next) is a shared member of all; services paired by SID | **S** (corpus `gateway`, `TestMPTSReceiversAreMatchedPerProgramme`); no such link in the lab |
| 3 | MPTS -> MPTS, SIDs remapped, names kept | paired by name when the SID pass fails | **S** if the names are real and unique in the stream |
| 4 | same, SIDs remapped and names generic (`Program 1`) or duplicated | pairing by a name that several services share is order dependent. **C**: give the programmes names (or keep SIDs). P1 (section 8.1) refuses such pairs and says so in Explain | **S** since P1 (not seen in the lab) |
| 5 | MPTS -> several SPTS on one device (demux) | one component per routed input service; each SPTS output TS links on; the MPTS is a shared source member | **S** (`TestPassThroughServicesAreOnePerRoutedService`) |
| 6 | MPTS -> several SPTS across devices | the MPTS link pairs services by SID / name, each SPTS link is 1:1 | **S** |
| 7 | several SPTS -> one MPTS (mux) | one service per routed input service; the output TS is a shared member; each upstream SPTS links to its own source | **S** |
| 8 | MPTS with one channel ID on the whole TS | the channel ID is the stream's. The adapter writes `channel_id#sid` for a TS that carries several services, so a link by channel needs equal SIDs. Identity confidence 0.55, in the list; no join is made by it alone | **D** (list) / **C** (give programmes names or a channel ID on the programme) |
| 9 | MPTS, some services processed, some passed through, some dropped | per routed service one component; an input service routed nowhere is not a service (A-2); a dropped programme leaves no member | **S** |
| 10 | MPTS fanned out to several outputs with different service subsets | one component per routed service; the shared source and each output TS are shared members | **S** (lab: pass-through + processed outputs of one input are one programme) |
| 11 | one input feeding several processing services (the lab case) | one service per programme when the output names differ; one service when they are equal, unnamed, an ABR ladder, a decode or a packager | **D** (section 3); the narrow rule is intentional |
| 12 | same MPTS on both devices of an HA pair | twin edges per segment (input key + SID, sync id, channel, name and input within a pair); each programme is one pair stage | **S** (corpus `pylon_backup_source`, `pair_name_twin_tsx`) |
| 13 | MPTS from a TS file | an origin: no network key; the file name is the source name; services by SID and name | **S** (37 of 179 sources in the lab) |
| 14 | service id remapped between input and output | pass 1 (name). The SID is not an identity across a processing device | **S** with names, **C** without (as 4) |
| 15 | PID remapped | not used, not stored. The device exposes no PID map; only a PID-shape (a set of PIDs, stream types and rates) could be compared, read on demand per service. Probabilistic, load on the device | **N** as a key (P2) |
| 16 | programmes with the same name in different MPTSs | matching is per **linked stream**, never by name across streams; Explain and the identity list show duplicated names | **S** |
| 17 | multicast group and port as the TS identity | `udp:<group>:<port>` (+ SSM sender) | **S** |
| 18 | SRT / RIST / Zixi / HTTP carrying an MPTS | the same stream-level keys; names by FQDN through `internal/hostid` | **S** (+ FQDN: DESIGN_PATH_PAIR_ROBUST) |
| 19 | cascade: demux on the middle device, re-mux on the last | link A->B pairs by SID / name; B's SPTS outputs link to C's inputs; each programme chain is one service across the three devices, the two MPTSs are shared members | **S** with real names or kept SIDs, else as 4 |
| 20 | an input shared by two programmes, fed by an upstream device | the upstream feeds both chains, so the three are one service (the old fan-out semantics). Keeping them apart needs the upstream as a shared member (P3) | **C** / proposal |
| 21 | services without any name | `Service <sid> @ <source>`; confidence 0.20, in the list; never merged with another by name | **D** (names), **C** (to make them reliable) |

## 8. Proposals: built and declined

The owner decided on 2026-11-14: P1, P4 and P5 are built (this section says how); P2 and P3 are declined and are not built. The TSX branch of
`Rogers_1.ts` belongs in OCI and nothing is changed for it.

| # | Proposal | Decision |
|---|---|---|
| P1 | Refuse to pair services of a linked MPTS by a name that is generic or shared by several services on either side | **built**, default on, switch `genericNameJoinOff` (8.1) |
| P2 | Use the PID shape of an input and an output service as a confirming key | **declined** by the owner |
| P3 | Keep programmes apart behind a common upstream: the upstream segment becomes a shared member of both services | **declined** by the owner |
| P4 | Operator overrides "different programme" and "one programme" | **built** (8.2) |
| P5 | Store the identity basis and confidence on the service and show them in the Services list | **built** (8.3) |

### 8.1 P1: safe pairing of the services of a linked stream (`internal/correlation/services.go`, `matchServicesSafe`)

The services on the two sides of a linked MPTS are paired (ARCHITECTURE section 7.3 step 4) as before when each side has one service (a link between two
SPTS, whatever they are called), and otherwise by these rules, in this order:

1. **by service id**, only when the id is unique on both sides (an id that two services of one side share pairs nothing);
2. **by name**, only when the name is not generic (`IsGenericName`: empty, `Program`, `Service`, `PGM`, each with an optional number) and is borne by one service
   on each side (a name two services of one side share pairs nothing).

**The new rule only prevents NEW pairings** (`pairServicesDetail`, `stickyPairing`). A pair that the old rule makes and that a stored service already holds (the
stored service has both the output service and the input service as members) is kept, so an established join does not split because the evidence became merely
generic, shared or repeated (a second service of the same name appeared on one side: the join that exists stays, the new service stays unpaired and Explain says why,
`links[].kept`). A real change that contradicts the stored pair (the name or the id no longer matches by the old rule either) is not an old-rule pair and may split, like
the other sticky rules. On the first run over what the old rule stored, nothing is created or retired and no split event is written (proof in `safe_pairing_test.go`).

What is left stays unpaired: it is not joined to anything, and Explain (`links[].unpaired`, one entry per refusal with the `fate` `generic_name`, `shared_name`
or `duplicate_sid`, and one sentence in `summary`) says which programmes were not paired and why. A refusal is reported only when neither of the two
services ended up paired some other way (a service that found its partner by another rule is not reported as unpaired). MPTS to SPTS and SPTS to MPTS follow
the same rules: the one service on the single side is paired with the one on the other side that has the same unique id or the same real unique name.

Switch: `redundancy_model.genericNameJoinOff`, default `false` (on), a PUT without the key keeps the stored value; `true` restores the old pairing at the
next correlation run (the engine fingerprint, `Snapshot.NoSafePairing`, `DryRun`, `pathreplay -vs safe-pairing` read it). Like the other switches it is not a
rollback of a deploy.

Proof: `internal/correlation/safe_pairing_test.go` (the table of 14 cases for both rules and both directions; an MPTS link with duplicated generic names
pairs nothing and the switch off restores the old join; unique ids pair although the names are generic; repeated ids with real names pair by name; the
Explain entries carry no secret), the corpus and the goldens unchanged (nothing in them paired by a generic or shared name), the lab replay with
`-vs safe-pairing`: **0 services differ** (the lab has no MPTS link whose services share a generic or duplicated name).

### 8.2 P4: operator overrides of the programme split (`internal/service/overrides.go`, `internal/correlation/overrides*.go`)

Two new kinds of `correlation_override` next to `same_service` and `never_merge` (migration `00033`, the type list of the CHECK constraint is the only change):

* `different_programme`: the entities are separate services. The single-device builder splits the component at an input service that feeds all the
  branches they sit in (that input service is, as in the automatic split, a member of every branch). It works for the shapes the narrow automatic rule keeps as
  one service: equal or missing output names, an ABR ladder, a decode output, a pass-through output of the same input.
* `one_programme`: the entities are one service. The programmes of an automatic fan-out that hold them become one, and components that are separate are joined.

The entities are input, processing, output services, profiles, decode outputs, packagers, output TSs or sources; an output TS stands for its output services, a
source for its input services. A programme override is about **one vDCM** (the API refuses entities of two); `same_service` and `never_merge` keep joining and
separating services across vDCMs.

**Order.** The operator's overrides are decided **before** the automatic rule: `mergeFanoutGroups` applies the one-programme sets to the automatic fan-outs, the
different-programme sets then split at the first input service (by native id) that separates the pair, and the automatic rule only sees what is left. Both
writers of the single-device services, the correlation engine (`buildSegmentsV`) and the Syncer (`loadProgrammeOverrides`), read the same rows and pass the
same options, so they agree; the programme level switch (`programmeSplitOff`) switches the overrides off with the automatic split (the rows stay).

**Conflicts.** Overrides that contradict each other (A and B are one programme; A and B are different, also through a chain of one-programme overrides)
are not both honoured: **the newer one wins**, the older is reported `overridden` with `by` the winner, and removing the winner brings the older one back.
The API answers a `POST` with `supersedes`, the ids it now hides; the list and Explain show the result of each override: `applied` (it changed the automatic
result), `already` (the automatic rule gives the same), `overridden`, `not_possible` (nothing to split at: the entities share an output service or a packager;
nothing is changed and the sentence says so) or `no_entities`.

**Effect on identity (what follows an operator's decision).** A merge or a split that an operator's override causes is the operator's word, not the automatic
rule's, so the veto of the reconcile (two differently named programmes are not forwarded into one identity) does not apply to it: `operatorJoins` lists the
entity sets of `one_programme`, `same_service` and of a programme override that was just removed, and a stored service that is merged into a keeper across such a set
is retired **with a forward**. Its tags are carried to the survivor (the union), its masks, silences and maintenance windows follow, and the `merged` events are
written. The Syncer leaves such a service to the engine instead of retiring it without a forward. A removal is not deleted at once: `DELETE` turns a programme
override into its `..._released` kind (migration 00033; never listed, ignored by the builder and by an older binary), which the next engine run reads as an operator
decision a moment ago and then deletes in the same transaction, so that the services that merge back (a split removed) are forwarded into the one that stays.
A service created by a `different_programme` split starts with the tags of the service it was split from (the usual split rule); the same holds for the part that
comes back when a `one_programme` override is removed. What is not restored by a removal: the absorbed service is not un-retired, so after removing a
`one_programme` override the part that was merged away is a **new service id** (history, masks and silences that moved to the survivor stay there; the tags are
copied). An override survives restarts (it is a row).

**Naming the service (migration `00037`, `correlation_override.service_name`).** A `one_programme` override can carry a name (1 to 120 characters, no control
character; the column is checked by the database too, and only the one-programme kinds may have it). The service that holds **all** the override's entities
(carry members, no legs or receivers) is called exactly that, in every place, because every place reads `service.name`. It is the name of the override, not of a
service row, so it cannot be lost: the Syncer (`service.NameComponents`, after `BuildDetailed`, for the services of one device) and the correlation engine
(`nameServices`, on the finished services of `ComputeServices`, also those across vDCMs) both read it from the row at every run and write it with the other
derived fields; `service.AssignOverrideNames` is the one rule they share, so they agree and nothing is rewritten. The Admin Rebuild runs the same two writers and
keeps the overrides, so it keeps the names. The builder's own names (`Component.Name`) are left alone, because the twin and pairing rules compare them; only the
finished name changes. Two overrides naming one service: the newer wins (`nameNote` on the older). Entities in different services, or an override that is
not applied itself (`overridden`, `not_possible`, `no_entities`, the programme level off): nothing is renamed, and the result sentence says `the name "X" is not
used`. A service whose `name_source` is `operator` keeps its stored name (nothing in the product sets it today). Clearing the name (`PATCH` with `null`) or removing
the override gives the automatic name back at the next engine run, which the API starts. The fingerprint of the run includes the name, so a change of the name alone
triggers a run. Proof: `internal/service/overrides_name_test.go`, `internal/correlation/overrides_name_test.go`, integration `TestOverrideServiceNameThroughThePipeline`,
`TestOverrideServiceNameOfAnOverriddenOverride`, `TestSyncerKeepsTheNameOfAProgrammeOverride`, `TestRebuildKeepsTheNameOfAProgrammeOverride`.

API (engineer role, audit records `correlation.override.create`, `correlation.override.update` and `correlation.override.delete`) and UI (Admin > Programme overrides, with a shortcut from the
service header and from Admin > Service identity): `docs/API_SPEC.md` section 3.6. Explain says `operator override: ...` for the services that hold the input
(`overrides[]` and one sentence each in `summary`).

Proof: `internal/service/overrides_test.go` (the four shapes the automatic rule keeps, both models, output services and output TSs as the named entities, joining an
automatic split, joining separate components, results that change nothing, a split that cannot be honoured, the conflicts in both directions and through a chain,
the removal, order independence, inertness without overrides, with another kind and with the switch off), `internal/correlation/overrides_test.go` (through `Run`,
Explain, the conflict sentence, the switch, the older kinds untouched), integration `TestProgrammeOverridesThroughThePipeline` and
`TestOneProgrammeOverrideThroughThePipeline` (the API validation, the split and the join through the Syncer and the engine, nothing written by a second run, a new
engine after a restart, the contradiction, the removal restoring the automatic result with the forwards, the switch off, the audit trail), web
`ProgrammesPanel.test.tsx`.

### 8.3 P5: the identity is stored on the service (migration `00034`, `internal/correlation/store.go`)

`service.identity_basis`, `identity_confidence` and `identity_reason` (all nullable, no default, no index; the reason is the sentences of section 6, `; `
apart). The correlation engine writes them when it applies a run: with the insert of a new service, and for a service it keeps only **when they are missing or
differ** (`ApplyResult.IdentityWritten`). It is bookkeeping: no event, no path version (the topology hash does not read it), not part of `Changed()`, not a
change of the service. A settled installation writes nothing: a second run and the run of a restarted engine write 0.

The first run after the deploy therefore writes the identity of every service once (the lab: 108 services, 3 of them below 0.70 - `APBOT` and `Halcyon Channel` twice -, 0 events, 0 path
versions caused by it). `GET /services` (list, channel view and detail) carries `identity: {basis, confidence, reliable, reason, service?}` (additive; absent until
the engine has assessed the service; for a merged service the least reliable member speaks, `service` names it), and `GET /services?identity=unreliable` lists the
services below 0.70 (a merged service when any member is; not assessed is not unreliable). The Services list has an Identity column (`Reliable`, `Low confidence`
with the reason in the tooltip and a link to Admin > Service identity) and the filter Identity, the service header an identity line with the reason and the links.

Rollback: the migrations are additive. The previous binary starts on the migrated database (`schema ok`; proven with the old-binary method of
an internal note that is not part of this repository section C: the baseline binary ran against a copy of the lab database at schema 34 with the new columns written and both
override kinds stored, `/healthz` 200, `/readyz` unavailable only for the missing VictoriaMetrics, it ignores the unknown override types and never touches the
columns). Taking the schema back is the `Down` of the two migrations; the rollback of a release stays the previous image.

## 9. Tests added

`internal/service/programmes_test.go` (the lab inventory, the nine shapes that must not split, three programmes and two with equal names,
order independence, fallback names and the generic-name rule), `internal/correlation` (`TestSourceFanoutIsTwoProgrammesAndTheLinkJoinsOnlyOne`, both
fixtures, both models, switch off; `TestLinkJoinsOnlyTheProgrammeWhoseOutputItCarries`, `TestUpstreamOfASharedInputReachesBothProgrammes`;
identity: `identity_basis_test.go`), integration `TestProgrammeSplitChangesOnlyTheServiceItSplits`, the switch round trip in
`TestPutWithoutTheKillSwitchKeepsIt`, web `IdentityPanel.test.tsx`, `labexport`/`pathreplay` (`-vs`, counts); the tests of P1, P4 and P5 are listed in 8.1 to 8.3
(`safe_pairing_test.go`, `overrides_test.go`, `overrides_integration_test.go`, `identity_store_integration_test.go`, `internal/query/identity_integration_test.go`, web
`Identity.test.tsx`, `ProgrammesPanel.test.tsx`).
