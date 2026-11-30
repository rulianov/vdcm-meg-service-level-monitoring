# Design: a path that cannot draw one device of a pair feeding the other

Status: implemented. Sections 1 to 10 are the root cause and the design as written before the code; sections 11 to 15 are what was built, the proof, the replay on the lab data, the risks and the decisions. Owner's report: service `OCI`
of the lab (path version 28) draws the two devices of the HA group `oci` (type pair, mode active_active) as a chain, `us-east` OUT tiles linked
into the `us-west` IN tile, with the header "WARNING, PROTECTED, ON BACKUP". The truth: two devices of a pair each receive the feed and each runs
the same chain; nothing is sent from one to the other.

## 1. What the lab holds (evidence, read-only)

All of it was read with SELECT on the lab database on 2026-11-14 06:3x UTC and replayed through the real code (`cmd/pathreplay`, `test/labexport`).
The lab runs image 20261114-054619, `redundancy_model = groups`, no `correlation_rule` rows (default rules), no overrides, no pinned or rejected link.

| Fact | Value |
|---|---|
| Group `oci` | type `pair`, mode `active_active`, two devices registered **by FQDN** (`vdcm-gw-tc-pkg-us-east.project-alpha.cloud...` main, `...us-west...` backup). Interface addresses (discovery): east `192.0.2.71`, west `198.51.100.17`, plus link-local IPv6 |
| Service row | `e67a5deb` named `OCI` (derived), 26 members, 14 of them carry entities: east and west each `source` (SRT listener :10000), `input_service OCI`, `processing_service OCI`, two `output_service OCI`, `output_ts SRT :26000` and `HTTP :0` |
| Stored path | version 28: **two stages**, stage 1 = east (leg main), stage 2 = west (leg backup), both `redundancy: none`, `haGroup` set but no `mode`, two edges `x:` (east `SRT :26000` -> west source, east `HTTP :0` -> west source) |
| Stored links | 2 of the 45 links of the lab: `47876522` east `output_ts SRT :26000` -> west `source`, `cc1bf75a` east `output_ts HTTP :0` -> west `source`. **rule `channel_id`, confidence 0.99, status auto, resolution single, notes `label_only`**, evidence `[{key: oci, rule: channel_id, 0.95}]`, adjustments base 0.95 + `ts_ident agrees` 0.03 + `service IDs agree` 0.03 |
| Why only east -> west | channel_id keys: west source `oci`, **east source `tsx`** (the device's source object still says `channelId: TSX`; the owner renamed the *services*), every output and processing service of both devices `oci`. East outputs `oci` match west's input `oci`; west outputs `oci` do not match east's input `tsx`. The asymmetry is an accident of an unfinished rename; with `oci` on both sources the engine would have drawn both directions |
| The real feed | device `Source` (standalone) has two SRT **caller** outputs, `SRT :26015` -> `vdcm-gw-tc-pkg-us-west...:10000` and `SRT :26016` -> `vdcm-gw-tc-pkg-us-east...:10000`, **by FQDN** (keys `srt:<fqdn>:10000`, mode caller, direction out). The listener keys of the pair are `srt:198.51.100.17:10000` and `srt:192.0.2.71:10000`: a name never equals an address, so the engine never linked the real feed. Nothing connected the pair to its source, and the label was the only thing left to link |
| Other keys | `http_ts` output keys `http://localhost:8091/...` (16) and `127.0.0.1:8091` (6): device-local, held by both devices of the pair; `srt` keys with IPv6 literals `[2602:...]:port` (5, from `xCoder 01`); lab-wide 45 links, 2 of them label-only |
| Name join | not on the lab. Replayed on the lab export with the join on and off: **identical** (`OCI`, 2 stages, `twins=1`): the pair is already joined by the channel_id twin (`twinEdges`), so the name join would say "also twins by channel_id" and add nothing |

## 2. Root cause

Three defects, each necessary:

1. **A label was accepted as wiring.** `channel_id` (priority 10, `use=both`) is a *label*: "the operator typed the same channel on both sides". The engine
   uses it to match an output to an input, and a candidate backed by a label alone survives when no protocol key competes (`resolveInput`, `labelOnly &&
   protocolBacked`). Both devices of an HA pair carry the same service, so every element of both carries the same label: any output of one matches any input
   of the other. The confirmations (`ts_ident agrees`, `service IDs agree`) are the same on twins by construction, and pushed the score to 0.99.
2. **Nothing compared the two ends' groups.** `ComputeLinks` rejects only `o.e.VDCMID == inE.VDCMID` (same device). The HA group is used to count senders
   (`Device.group()`: "an HA group counts as one sender") but never to ask whether sender and receiver are twins. A link between the two devices of one
   pair is accepted like any other, and the path builder obeys it: `assignStages` makes two segments twins (one shared stage) only when **no usable link joins
   them** (`linked[...]`); a link turns the pair into a chain, one hop per stage, and a lone backup hop that is active is "running on backup".
   Every later symptom (two stages, links between the boxes, WARNING, PROTECTED, ON BACKUP although the mode is active_active: `activeActiveHops` needs two hops
   in the stage) is a consequence.
3. **Host identity is IP-only, so the real wiring is invisible.** The pair is fed by SRT callers that name the devices by FQDN. `srt:<fqdn>:10000` is
   resolved by DNS at discovery time (synchronously, 2 s, cached 10 min, `correlation.Resolver`) and only for SRT/RIST callers; the registered host name of the
   device (its own FQDN!) is never an alias of its interface addresses. In the cloud the FQDN resolves to a public address that no interface owns, or not at
   all from the monitor container. So the real links were missing, the pair looked like an origin, and defect 1 filled the void.

The name join (`DESIGN_PAIR_NAME_JOIN.md`) **would have coexisted**: it joins services, not stages; the pair was already one service (the channel_id twin),
and the chain link between them survives the join (`linked` suppresses the shared stage). It does not touch this failure.

## 3. Why it was not caught

- Every fixture with an HA pair had devices that share no label with each other's inputs (Pylon pairs carry different channel IDs on in and out, or sync_id), and the one fixture of twins on a pair (`pair_name_twin_tsx`) was built with names but without channel IDs.
- No test asserted the *negative* "two devices of one group are never chained by a label". The goldens recorded what the engine did, and no one reviewed the Pylon goldens for the absence of intra-group links.
- Twin evidence (`twinEdges`) and chain evidence (`ComputeLinks`) are two independent computations; nothing checks them against each other.
- The path layer has no self-check: a stored path is whatever the stored links say.
- FQDN keys were covered by a unit test of the resolver only; no corpus has a caller by name.

## 4. Principles

P1. **Evidence has classes.** *Wiring* (W): a protocol key (udp, srt, rist, zixi, rtmp, http_ts, abr_url; the one list is `correlation.ProtocolKey`, which `path.labelOnly` also uses) matched between a complementary output and input.
*Label* (L): channel_id, a name. *Confirmation* (C): ts_ident, service ids, bitrate. A label says "same programme", a wire says "this feeds that"; C raises
confidence of W or L but is never evidence on its own, and between twins it is expected, so it proves nothing.
P2. **Twins are not a chain.** Two devices of one HA group are declared twins. Label evidence between them is twin evidence, never chain evidence. Only
a wire (or an operator's pin) between them is a chain, and then it is drawn honestly (a relay).
P3. **A label that can point both ways points nowhere.** If device A's outputs match device B's inputs by label *and* B's outputs match A's inputs by label,
the label cannot say the direction; it is the signature of two devices that carry the same programme (this also protects role-only pairs and pools that are
not an HA group).
P4. **One host identity.** An address or a name belongs to a device through one component (`internal/hostid`) built from the device facts (interface addresses,
registered host, aliases) and a resolution table fed by an asynchronous resolver. Everything that compares hosts goes through it. An address that two devices
claim (the same private range in two sites) has no single owner and never resolves a name to one device.
P5. **Determinism before cleverness.** The engine is a pure function of its snapshot; DNS is an input of the snapshot (a frozen table), never a call inside the
run. A name that does not resolve produces no key and no match: it neither joins nor splits at random. Last known good answers are kept through failures.
P6. **Loopback is local.** A key whose host is localhost, 127.0.0.0/8, ::1, 0.0.0.0 or ::, or whose port is 0, identifies nothing outside its device; it is never
a cross-device key. (An output URL on localhost is expanded to the device's own addresses, so a downstream pull by address still links.)
P7. **Draw only what passes the validator.** Every built graph is checked against invariants; a violation downgrades the picture to the safe one (the link is
dropped from the drawing, pair devices side by side) and raises a visible diagnostic. Nonsense is never drawn silently.

## 5. The decision rule for a link between two devices of one HA group

| Evidence | Decision | Picture |
|---|---|---|
| label only (channel_id), no operator pin | **no link**, fate `same_group_label` in Explain | one pair stage, no link (twin evidence) |
| wire (protocol key) from an output of A to an input of B, address-specific | link kept, note `group_internal`, resolution `relay` | honest chain A -> B (relay, daisy chain, cascade main -> backup) |
| wire both ways (A -> B and B -> A) | **both dropped**, fate `same_group_cycle` | pair stage; diagnostic |
| wire where B also emits the same key (A and B send the same group and port, and B listens to it) | dropped, `same_group_twin_key` | a loop of twin outputs is symmetry, not a relay |
| operator pin | kept whatever the evidence | chain |
| operator reject | never recreated | as before |

For two devices of different groups, or in no group, the rule is unchanged except P3 (label-only symmetric: dropped, fate `label_symmetric`) and P6.

## 6. FQDN and host identity

### 6.1 Sources of a device's identity (`hostid.Device`)

| Source | Kind | Strength |
|---|---|---|
| interface addresses from discovery (`vdcm_interface`, data, mgmt, VLAN, aliases), unicast, not link-local | `iface` | exact |
| registered management host (`vdcm.mgmt_host`), IP literal or name | `registered` | exact |
| device name and node host name reported by the device (`vdcm.device_name`, `vdcm.name` when a valid host label) | `alias` | exact for the full name |
| a DNS answer (A and AAAA) of the registered host or of any name used in a key | `dns` | exact when the answer set is a subset of one device's addresses |
| first label of a registered FQDN (`vdcm-gw-tc-pkg-us-east`) | `short` | only when no registered host or alias equals it; when several devices share the first label the name stands for **all** of them (a fan-out, deterministic, visible in Explain), never for one by guess |

Normalisation (one function, `hostid.Canon`): trim, strip brackets, drop one trailing dot, lower-case, IDN to punycode, IP literals canonical
(IPv4-mapped IPv6 unmapped, leading zeros read as decimal, zone dropped, link-local flagged), anything else (path, port, userinfo, spaces) is not a host.

### 6.2 What it does for correlation

At the start of every run the snapshot carries the resolution table (`Snapshot.Hosts`: name -> addresses + state + age). For every key whose value holds a host
(srt, rist, zixi `host:port/name`, rtmp, http_ts, abr_url, udp unicast) `hostid` produces the *match forms* of the key:

- IP literal: itself.
- name that is a registered host or alias of device(s) D: the key with every address of D (so `srt:<fqdn>:10000` of a caller meets `srt:192.0.2.71:10000` of the
  listener) **and** the name form (exact text still matches);
- name that resolves (table) to addresses: the key per address;
- name unresolved, state `negative` or `pending`: the name form only (no guess);
- loopback or unspecified host on an output: the key with the device's own addresses and aliases; on an input: no cross-device form;
- port 0: no form.

Matching then runs on match forms, exactly as today on stored keys; the stored key text is what Explain shows, plus `via` (`alias of <device>`, `dns <name> -> <addr>`).
Nothing in the database changes; no key is rewritten; a registry edit (host, alias) or a DNS change is a snapshot change, so the next run applies it.

### 6.3 The resolver (`hostid.Resolver`)

- Asynchronous: the engine calls `Observe(names)`; the resolver answers from its cache and queues unknown or expired names; a bounded worker pool (4) with
  a per-lookup timeout (2 s) and a queue cap; never a lookup inside the run.
- Positive TTL 10 min (a hard minimum of 30 s), negative TTL 1 min with backoff to 10 min, stale-if-error: a good answer stays usable for 6 h after its TTL while
  lookups fail (state `stale`); an answer that changes replaces the old one only when two consecutive lookups agree (anti-flap), sorted and de-duplicated.
- Names it looks up: only names that occur in a key or as a registered host (bounded set, cap 4096), never an arbitrary string.
- The container's `/etc/hosts` and search path are what the Go resolver honours; a registered host that is a short name is looked up as typed. Split-horizon:
  the monitor sees what its resolver says; device aliases win over DNS for the names the registry knows (they are facts the operator typed).
- Changes of the table trigger one correlation run (`OnChange`), debounced by the engine's 500 ms; the table digest is part of the engine fingerprint.

### 6.4 Every place that compares a host

| Place | Today | After |
|---|---|---|
| correlation keys (srt/rist caller destination, listener) | `adapter.canonHost`, discovery-time `correlation.Resolver` (sync, 2 s), SRT/RIST only | match forms from `hostid` at run time, all key types; the adapter keeps writing keys as typed and calls `hostid.Canon` |
| `correlation.canonAddr/canonAddrs` (device addresses, named senders) | own parser (keeps names lower-cased) | `hostid.Canon` |
| `Device.Addrs` carried `mgmt_host` text | name mixed into address list | `Device.Host` + `Aliases`; `Addrs` only addresses |
| `netendpoint.SafeHost` (path labels, search `netAddress`) | own parser | validation as before, canonical form from `hostid.Canon` |
| `registry.HostKey` (duplicate registration, retarget) | own parser, no unmap, no IDN | **not edited here** (HA/registry owner): it already unmaps IPv4-mapped IPv6 (`net.IP.String()`); it differs from `hostid.Key` for brackets (`[2001:db8::1]`), zones (`fe80::1%eth0`), zero-padded octets and IDN; documented as the one remaining copy, `hostid.Key` is the drop-in |
| search `address` filter | SQL ILIKE on `netAddress`, interface address | unchanged (text search by design); host aliases are listed in the device hit |
| alarm/metric host -> device | by vdcm id (no host compare) | n/a |
| actions, notifications | by vdcm id | n/a |

## 7. Scenario matrix

`D` = device, `G` = HA group, W = wire, L = label. "Engine decides" is the rule of section 5 plus the existing rules.

| # | Scenario | Expected path | Engine decides by | What could go wrong |
|---|---|---|---|---|
| 1 | Pair a/a, same feed on both (SRT listener :P each, called by FQDN or IP from one upstream) | upstream stage, then one pair stage (both side by side), no link between them | links upstream -> each by W; twin edge (channel/name/input key); no intra-group link | callers by FQDN not resolved: fixed by hostid |
| 2 | Pair a/s, same feed | as 1; backup hop inactive, quiet | pair mode from group | role-only (no group) pairs keep the lone-hop warning |
| 3 | Pool (N + spare), same feed | pool stage | group | label between members: rejected like pairs (same group) |
| 4 | Implicit pair, no group (declared main/backup) | two devices, parallel only if the service reaches both in one stage | P3 (label symmetric) refuses label links; no join without a group | a one-sided label (accidental asymmetry) still links; validator cannot know they are twins; documented risk, fix = create the group |
| 5 | Devices registered by IP / FQDN / mixed | identical picture | hostid aliases | a name that nobody registered and DNS cannot resolve: name form only, no link |
| 6 | Same feed via multicast on both | upstream -> pair | W udp, two receivers = two links, one group = legs | none |
| 7 | Same feed via SRT caller on both (both call the same far server) | no link; both inputs origin (or linked to the server device if monitored) | W to server only | none |
| 8 | Same feed via RIST / UDP unicast / HTTP pull | as 7 | W | HTTP pull from a localhost URL: P6, device-local |
| 9 | One device fails over | picture unchanged; active leg moves | path assignLegs | no |
| 10 | Relay main -> backup (A's SRT caller dials B's listener, B forwards) | chain A -> B, honest, note `group_internal`; for a/a no "on backup" | W intra-group accepted | the same config on both listeners makes the name join think they are twins: the proven link wins (stage chain, `linked`) |
| 11 | Backup fed from main's output by multicast (A emits G, B listens G) | chain, as 10 | W | A and B both emit G and listen G: symmetry, dropped, diagnostic |
| 12 | Cascade encoder pair -> packager pair (two groups) | stage 1 pair, stage 2 pair, links across; each device links to both devices of the next pair (legs) | W | the Pylon corpus; unchanged |
| 13 | Renamed service on the devices (TSX -> OCI) | same picture; labels may disagree between source and outputs | labels are never wiring | asymmetric label between twins: fixed by P2 |
| 14 | Renamed device, device re-IP | picture follows the registry/discovery within one cycle | match forms from the snapshot | stale `Addrs` until discovery; keys follow the same cycle |
| 15 | DNS change (name moves to another device) | link moves after the second agreeing lookup | resolver anti-flap | transient: old answer kept (stale) |
| 16 | Partial inventory (device answers empty) | services keep their rows (2 missed cycles) | existing | no |
| 17 | Duplicate private IPs at two sites (192.0.2.71 on both) | an IP literal caller links to both (ambiguous across groups, legs inside a group); a name resolves to its own device only | `Owners` has 2 -> not a single owner | the IP is ambiguous by nature; name is the cure |
| 18 | Devices of two different groups share a feed | two services or one service with two pair stages by the feed key | links | unchanged |
| 19 | Three devices (pair + a lone device with the same names) | the lone device is not joined by name (not a pair); label rules apply | name join needs exactly two | documented |
| 20 | Service with several outputs, one cascaded | the cascaded output has a link, the others are deliveries | W per output | none |
| 21 | IPv6 (global literal, link-local) | global literal is an address; link-local never maps a name to a device | hostid flags link-local | none |
| 22 | Port 0, wildcard, localhost URL | no cross-device key | P6 | none |

## 8. Algorithm

```
ComputeLinks(snapshot):
  table := hostid.Build(devices, snapshot.Hosts)                     # pure
  eff   := rules.Effective(entity)                                   # as before
  forms := for each effective key: table.Forms(key, entity.device)   # match forms, P4 P6
  index outputs by form; skip non-identifying forms (> maxEndpoints holders)
  for each input: candidates by form, minus same device, minus not complementary, minus rejected
     class each candidate: W if any protocol key, else L          # P1
     L-only candidates: drop when a W candidate exists (as before)
     R1: sender and receiver in one HA group:
           L-only and not pinned            -> drop  (same_group_label)
           W: keep as relay unless both ways / twin key (same_group_cycle, same_group_twin_key)
     R2: L-only, not pinned, and the receiver's device also matches the sender's inputs by label -> drop (label_symmetric)
  score, resolve (single / legs / ambiguous) as before
ComputeServices:  unchanged, plus the name twin of the pair (nametwin.go) with its review fixes
path.Build: unchanged stages, then Validate(graph) -> violations -> downgrade -> diagnostics
```

## 9. Invariants enforced at run time

Checked by `path.Checked` on every graph the path builder makes (legacy and groups model, stored versions, the live feed, the shadow), and, for the link
rules, by the invariant sweep `TestInvariantsHoldOnEveryCorpus` (and `CheckOutput` in the property tests) over every corpus in both models:

| Code | Statement | Action |
|---|---|---|
| `link_same_group_label` | no usable link between two devices of one HA group whose evidence is label-only and not pinned (the path's `Link.Label`, set from the stored explanation) | the link is left out of the drawing before the build |
| `pair_split` | two devices of one `pair` group that are hops of one graph and sit at different stages have a connection between them | reported |
| `link_cycle` | no two devices are linked both ways | reported |
| `active_active_on_backup` | an active/active pair whose two devices are on the service never yields a `backup_leg` protection reason | reported |
| `stage_gap` | stage numbers are 1..n | reported |

In the correlation the same statements are rules, not findings: `same_group_label`, `label_symmetric`, `same_group_cycle`, `same_group_twin_key` (section 5).

Downgrade = `Build` again with the offending links removed (once; a second violation is only reported). The stored graph carries `diagnostics: [{code, detail}]`
(absent when empty: no hash change for healthy services). The service API returns it; the Path tab shows "Path check: <detail>"; the monitor alarm
`path_inconsistent` (category `equipment`... see section 12) is raised per affected service device by `internal/pathcheck` and clears when the next build is clean.

## 10. Test plan

1. `internal/hostid`: normalisation table (case, trailing dot, brackets, IDN, IPv4-mapped, zones, leading zeros, link-local, junk), `Build` owners and duplicates, `Forms` per key type, resolver with fake DNS (TTL, negative, backoff, stale-if-error, anti-flap, timeout, queue cap, concurrency under `-race`, never blocks `Observe`).
2. Rule unit tests (`links_pair_test.go`): the 22 scenarios of section 7 as table tests on small hand-built snapshots, including each fate in Explain.
3. Corpus fixtures from lab data, sanitised: `pair_oci_fqdn` (exact reproduction: Source + the two pair devices, FQDN callers, asymmetric labels), `pair_oci_labels_symmetric`, `pair_relay_wire`, `pair_dup_private_ip`, `pair_fqdn_mixed`; goldens in both models.
4. Existing corpora: pure invariant sweep (no intra-group label link; every golden changes only where listed).
5. Property tests: shuffle of every slice and of the order of devices, repeated runs, random partial inventory (drop entities, drop keys, drop a device): determinism, no flapping between consecutive runs, invariants hold.
6. Integration on a fresh scratch PostgreSQL per package run: correlation -> service sync -> path versions -> health, both redundancy models, both pair modes, the owner scenario, a rename cycle, DNS change.
7. Web: a pair stage draws side by side with no link; the diagnostics text; no "on backup" text for active_active.
8. Replay harness (`cmd/pathreplay -mode db`): lab export into a scratch database, real engines, per-service diff old/new of ids, members, stages, links, health; every intended difference listed in section 13.


## 11. What was built

| Part | Where |
|---|---|
| Host identity: canonical form of a host, key splitting, owner table (registered host, aliases, interface addresses, DNS answers, short names, duplicates, link-local), match forms | `internal/hostid` (`canon.go`, `keyhost.go`, `table.go`) |
| Asynchronous resolver: bounded pool, timeouts, negative cache with back-off, stale-if-error, anti-flap, `OnChange` | `internal/hostid/resolver.go`, wired once per process in `cmd/vdcm-monitor/redundancy.go` (`redWiring.hosts`) and into the correlation fingerprint (`engine.go`) |
| Evidence rules: label versus wire, same-group rule, symmetric label, twin-key, cycle, loopback and port 0, shared addresses, owner restriction of a name | `internal/correlation/hosts.go`, `links.go` (two phases) |
| Explain: `hosts` (name -> addresses -> devices -> DNS state), new fates and summary sentences, `via` of the evidence | `explain.go`, `trace.go`, `links.go` |
| Path check: links the evidence cannot carry are left out of the drawing, findings in `Graph.diagnostics`, shared by the legacy and the groups builder, the live feed and the shadow | `internal/path/check.go` (`Checked`, `BuildChecked`), `store.go`, `feed.go` |
| Monitor alarm `path_inconsistent` (warning, category redundancy) per finding, cleared when the next stored path is clean | `internal/pathcheck`, started next to the redundancy engine in `cmd/vdcm-monitor/main.go` |
| One host normaliser: `correlation.canonAddr`, the adapter's `canonHost`, `netendpoint.SafeHost` now call `hostid.Canon` | those files |
| Web: `diagnostics` in the path model, the "Path check" note | `web/src/api/path.ts`, `web/src/features/path/PathPanel.tsx` |
| Replay harness: export reader, loader into a scratch database, the real engines, per-service diff | `test/labexport`, `cmd/pathreplay`; `cmd/corrfixture -json` reads the same export |
| Fixture sanitiser keeps device hosts and aliases as `dev-NN.lab.invalid` and HA groups as `ha-N` | `internal/correlation/corpus.go` |
| Review fixes of the pair name join (section 14) | `identity.go`, `nametwin.go`, `services.go`, `dryrun.go`, `appsettings/redundancy_model.go` |

Not changed: `registry.HostKey` (the HA/registry lane owns it: it is the last copy of the normaliser; `hostid.Key` is a drop-in), the SQL
`ILIKE` of the search `address` filter (a text search by design), the adapter's discovery-time DNS lookups (removed: `Resolve` is no longer
passed, the table replaces it; stored keys therefore hold the host as the device wrote it and the resolved forms are computed per run).

## 12. The decisions behind the rules (and the switch)

- **Label between twins**: dropped, no switch. There is no reading of a label between the two devices of one declared group that is a
  chain, and an operator who really relays by label alone pins the link (a pin always wins).
- **Wire between twins**: kept (relay). The alternative, dropping every intra-group link, would hide real daisy chains and cascades main -> backup; it
  was rejected because the evidence (an address-specific protocol key, not a loop, not the twin's own output) is the same evidence every other link
  rests on.
- **Symmetric label between non-twins**: dropped. A chain that is real has a wire; a label that names no direction is no chain.
- **Names**: a registered host or alias is exact; DNS only decides when no device claims the name; two devices claiming one name give a link to each
  (a fan-out), an address two sites share gives an ambiguous link for the review queue.
- **One new switch, for the host identity only.** `redundancy_model.hostFormsOff` (default off = the host identity is **on**; inverted like
  `pairNameJoinOff`; a PUT without the key keeps the stored value). On, keys match as stored, text against text, exactly as before this work: no
  registered-name or DNS forms, no loopback or port-0 rule, no pending-name retention. `pairNameJoinOff` is untouched in meaning. The label and group
  rules (section 5) and the path check have **no** switch: "off" would mean drawing a pair as a chain again, and the review of this work found
  no legitimate topology they break (a label-only chain whose labels run both ways has no direction; it needs a wire or a pin).

## 13. Proof

### 13.1 Replay of the lab (2026-11-14 export, `redundancy_model = groups`, real engines in a scratch database)

`cmd/pathreplay -export DIR -db`: the export (15 devices, 1037 entities, 109 live services, 45 links) is loaded with the ids of the lab, the
correlation engine, the Syncer of every device, the correlation engine again, the path store run, and every service is compared with the stored
state. The pure run (`pathreplay` without `-db`) reproduces the lab first: 45 computed links = 45 stored, 109 services = 109.

Intended differences (the complete list; 107 of the 109 services are identical in id, name, members and picture):

| Service | Before | After |
|---|---|---|
| `OCI` (`e67a5deb`) | two stages, `us-east` then `us-west` (leg backup, active), two links east -> west (`:26000`, `:0`), protection reason `backup_leg` (WARNING, PROTECTED, ON BACKUP), 14 members | stage 1 the device `Source`; stage 2 the pair `oci`, **both devices side by side**, `haGroup.mode = active_active`, **no link between them**, links Source -> us-east (`192.0.2.71:10000`) and Source -> us-west (`198.51.100.17:10000`) found through the FQDN, no protection reason, no diagnostic; 30 members (the pair, `Source`'s segment and the transcoder `xCoder 01` that the same output feeds) |
| `Soccer` (`1b87c76b`) | live, Source + xCoder 01 | **retired WITHOUT a forward**: on the device `Source` one input is processed by two processing services, `Soccer` and `OCI`, and the single-device builder makes ONE segment of it (the stored `Soccer` row already held the `OCI` processing and outputs), so the link into the pair joins that segment to the pair. The OCI row (older) keeps its id; `Soccer` is retired by the `reconcile` veto (`identity.go`: both rows hold delivery members and the names differ), so its masks, silences, maintenance windows, tags and SLA curve do not follow and no `merged` event is written. `cmd/corrplan` says `NOT OK` for exactly this one retire. A latent property of the service model, exposed by the correct link, not a new rule; the owner decides what to do (section 15, decision 2) |

A further round of the engines writes nothing, except one pre-existing disagreement (section 15, finding 1) that is the same with the name join off and
in the stored state of the lab.

With the name join off the replay is identical (the pair is also joined by the channel twin; the join adds no edge): the name join would have changed
nothing about this failure, as section 2 says.

### 13.2 Tests added

| Level | Tests |
|---|---|
| `internal/hostid` | 14 test functions: Canon table (case, trailing dot, brackets, IDN, IPv4-mapped, zone, zero-padded octets, link-local, junk), host/port split, key split with round trip, owners (registered, alias, short, DNS, stale, negative, pending, duplicate, link-local), forms, order independence, digest, the resolver with a fake DNS and a fake clock (positive/negative TTL, back-off, stale-if-error, anti-flap, timeout, bounds, concurrency under `-race`, never blocks) |
| rules (`pair_robust_test.go`) | 18 tests on hand-built snapshots: asymmetric and symmetric labels in a pair, a pool, symmetric label of non-twins, a real one-way label chain kept, relay by wire and by FQDN, both ways, twin outputs, the pair fed by callers by name / IP / mixed / unknown / case and trailing dot, DNS states, the public address of a gateway, duplicate private addresses, loopback and port 0, IPv6, determinism under 40 shuffles, re-IP, short names |
| corpus (`pair_robust_corpus_test.go`, 7 tests) | the lab fixtures `pair_oci_fqdn` and `pair_oci_pair_only` (goldens in both models), invariants on **every corpus** in both models, the owner case exactly, without host identity, with DNS alone, determinism with shuffles, 25 random partial inventories per corpus (entities, keys and devices dropped), no flapping when links are fed back |
| path (`check_test.go`, 10 tests) | the owner picture (one pair stage, no link, diagnostic) in both modes, a relay by wire stays a chain, a pin is drawn, unrelated devices unchanged, a clean graph byte-identical, pair never split, cycle, order independence, groups model, three goldens |
| name join review fixes (`nametwin_review_test.go`, 6 tests) | S1 stream id and SSM source, S2 override, S3 two sticky cases and the cut-off, M1 pure rule |
| integration (fresh scratch database per test) | the whole pipeline for the owner case (correlation, Syncer, path store) in both models and both modes; the pair alone; the feed by names through the real resolver (pending, answer, outage, expiry); M1 in both models with a case-different name and an operator name on either row; M2 through the HTTP handler; `path_inconsistent` raise and clear |
| web | `PairStage.test.tsx` (5 tests, 8 cases with the two views): both devices side by side, A/A, no Links section, no backup text, the Path check note, no note on a clean path |
| harness | `test/labexport` unit tests; `cmd/pathreplay` |

Existing corpora and goldens: **unchanged** (every `*.golden.txt` of the 13 older corpora, `go test ./internal/correlation` without `-update`).
New goldens: `pair_oci_fqdn`, `pair_oci_pair_only` (both models), and the corrplan goldens of `pair_oci_pair_only` and `pair_name_twin_tsx` (which lacked one). `pair_oci_fqdn` has no corrplan golden: its settled legacy state is not stable (finding 1 of section 15), so the corrplan corpus test skips it.

## 14. The review of the pair name join (an internal note that is not part of this repository), folded in

| Item | Done |
|---|---|
| M1 | `reconcile` no longer vetoes the forward of a name twin: names are compared folded, and an operator's name on either row is the same programme when the merge comes from a name twin (`XService.NameTwins`). Test in both models |
| M2 | `PUT /settings/redundancy-model`: `pairNameJoinOff` omitted keeps the stored value (`*bool`); test through the handler; API_SPEC, DESIGN_PAIR_NAME_JOIN and REDUNDANCY_ROLLOUT updated |
| S1 | the address key has the SRT/RIST stream id and the UDP sender |
| S2 | `same_service` override edges count as "the other keys win" (also in Explain) |
| S3 | an established join (a stored service holds both) survives an ambiguous name and an input that cannot be read for a cycle; a real change of name or input still splits |
| S4 | stale comment fixed; `Correlation()` wiring test (kill switch and resolver); `DryRun`/corrplan read the kill switch; corrplan golden for `pair_name_twin_tsx` |
| S5 | documented in DESIGN_PAIR_NAME_JOIN section 5: the SLA/KPI curve of the retired row is not merged into the keeper |

## 15. Findings outside this work, risks and what the owner has to decide

Findings (not fixed here):

1. **Legacy model and groups model: the Syncer and the correlation engine disagree about a few services every cycle.** In the lab data replay:
   `Syncast Sport` (groups model: the role of the backup source flips between `leg` and `source` after every engine run; the lab's stored state
   already holds the `leg` role), and in the legacy model `APBOT`, `OCI`. Reproduced with the callers by plain IP and with the name join off: not caused by
   this work. It costs an update and an event per cycle.
2. `registry.HostKey` is a copy of the host normaliser. It already unmaps IPv4-mapped IPv6; it does not fold brackets, zones, zero-padded octets or IDN. Two
   registrations of one device written `[2001:db8::1]` and `2001:db8::1` (or `Bücher.Example` and its punycode) are still two devices to the registry and one to
   `hostid`. Switching it to `hostid.Key` is one line in the registry lane.
3. The vDCM source object of `us-east` still carries `channelId TSX` while its services say `OCI` (the owner renamed the services only). Harmless now
   (labels are not wiring), but the labels of one service on one device are inconsistent.

Risks:

- A segment that holds several programmes (the device `Source`: `Soccer` and `OCI`) joins them into one service as soon as one link joins the segment. That
  is how the service builder always worked; the FQDN feed makes it visible for the first time in this lab (table 13.1).
- Role-only pairs (declared main and backup, no HA group, the lab's MUX 01 and MUX 02) get no protection from the same-group rule: a label between them is
  refused only when it matches both ways. The path check cannot know they are twins. The cure is to create the group.
- A name that two devices claim (the same FQDN registered twice with different ports, a short name that two FQDNs share) stands for both: two links, one per
  device. It is deterministic and visible in Explain, and it is an operator mistake to fix.
- DNS is the monitor container's view. A split-horizon name that resolves differently for the devices and for the monitor is matched by the registry
  (host, aliases) first, which are the operator's facts; DNS is used only for names no device claims.
- The resolver adds at most four DNS lookups at a time and about one per name every ten minutes; names are only those in keys and registered hosts.

Decisions for the owner:

1. **Is a relay inside an HA group a chain to draw?** Built as yes (a wire proves it, drawn honestly). The alternative is to treat every link inside a
   group as an error and draw the pair; say so and the rule becomes one condition in `labelFate`/`dropGroupWires`.
2. **`Soccer` disappears into `OCI` without a forward** (table 13.1): the owner decides. Do not relax the `reconcile` veto for it (a mask on `Soccer` would
   then silence the whole merged service including the cloud pair) and do not use a `never_merge` override as the mitigation (tried: it splits the pair's two
   devices into different services). Before the deploy: read-only SQL for masks, silences, windows, tags, notification routes, open alarms and incidents,
   `kpi_daily` of `1b87c76b` and `e67a5deb`; re-create what targets `Soccer` on `OCI` after the deploy, or hold.

   *Update 2026-11-14: implemented, see `docs/DESIGN_PROGRAMME_LEVEL.md`. With the programme split (default on) the replay shows `Soccer` kept (own id, 11 members) and `OCI` = Source -> pair, no service retired or created; the text below is the design note it started from.* The cause is the segment model, not the correlation: `internal/service/build.go` unions every processing
   service that hangs off one input (the `processes` / `routes` union), so a fan-out of one input into two differently named chains is one segment. The fix is
   programme-level components: such a fan-out forms two services that share the input (the model already has `programmesOfSources`), and a link into the shared
   segment joins only the programme it carries. In the live lab it affects exactly one service (`Soccer`/`OCI`); the other multi-input segments are alternates
   or `#n` variants of one programme.
3. Deploying dark has no meaning for this change: `pairNameJoinOff = true` changes nothing for it (verified by the replay), and the only new switch,
   `hostFormsOff`, would hide the feed by FQDN (and with it the `Soccer`/`OCI` merge). The first run changes the path of `OCI` either way. The expected first-run
   plan is the table in 13.1 as changed by the programme split: no service retired or created, `Soccer` and `OCI` change their members.

## 16. Second review (an internal note that is not part of this repository): what was fixed

| Item | Fix | Tests |
|---|---|---|
| M1 | documentation only (13.1, 15): `Soccer` is retired without a forward; follow-up design note | none (owner's decision) |
| S1 restart flap | a stored link whose evidence rests on a DNS answer (`via dns <name>`) is kept while that name is `pending` in the table and a key still carries it (`correlation.waitsForDNS`, `run.go`); it goes when the name is answered and leads elsewhere, does not resolve, or no key names it. A link a registered name supports waits for nothing | pure: `TestStoredDNSLinkSurvivesAPendingName`; integration: `TestRestartDoesNotFlapLinksThatOnlyDNSSupports` (no link, service or event written by the first run after a restart, nor after the answers) |
| S2 digest / OnChange | the fingerprint digests only usable addresses of names a device is registered under and addresses a device owns (`hostid.Digest` with `Relevance`); the state (ok, stale) is not part of it; `OnChange` fires on a change of the usable addresses only | `TestDigestIgnoresWhatNoDeviceCanMatch`, `TestResolverTransientFailureDoesNotTellAnyone` |
| S3 shared address | ambiguous only when one output reaches the same listening key on devices of two groups (the receiver listens there); an address a second site owns without a listener there changes nothing; many callers of one listener are no ambiguity | `TestSharedAddressWithoutAListenerStaysAnAutoLink`, `TestDuplicatePrivateAddresses...` |
| S4 non-member in a pair stage | `haGroup.devices` (set only when the stage holds a device outside the group; a stage of members alone keeps its hash); the web gives the A/A mode per hop (`hopActiveActive`) | path `TestPairStageThatHoldsANonMemberListsTheGroupDevices` + golden `checked_pair_with_sibling`; web `PairStage.test.tsx` |
| S5 doc contradictions | fixed above: 13.1, `registry.HostKey`, short names, one list of wire key types (`correlation.ProtocolKey`, no `st2110`), the switch statement | |
| S6 reverse label | `label_reverse`: a label-only candidate whose reverse direction between the two devices has a wire is dropped; `link_cycle` is a finding on the Path tab and raises no alarm | `TestReverseLabelNextToAWireIsNoLink`; `pathcheck` skips the code |
| S7 switch | `redundancy_model.hostFormsOff` (default on, kept when omitted from the PUT), engine, fingerprint (`hf-off`), `DryRun`, wiring | `TestHostFormsOffMatchesKeysAsStored`, `TestHostFormsKillSwitchThroughTheEngine`, `TestPutWithoutTheKillSwitchKeepsIt` |
| S8 resolver | answers applied and announced per chunk of 64 names; a name whose answers keep changing becomes the union of the answers seen (bounded 32); `DryRunHosts` takes a DNS table (the plain dry run, and so `cmd/corrplan`, has none and does not predict DNS-only links) | `TestResolverAnnouncesPerChunk`, `TestResolverRotatingNameBecomesTheUnion` |
| S9 twin key | compared by match forms | `TestTwinLoopWrittenWithANameIsRecognised` |

Known limits left: leading-zero IPv4 is read as decimal (a Unix `inet_aton` reads octal); a hot relay inside a group is not shown as a note on the Path tab yet.

## 16. Addendum 2026-11-21: a label can point up a whole chain (service "Eunet")

Found on the lab by the owner's report "discovery path fails for the Eunet channel": the S6 rule (`label_reverse`, section 5 and the review) only sees a wire
between the SAME two devices. In a chain of three or more hops the label of the last hop matches the input of the first hop although no wire joins those two devices,
and a TS file input, which has no network upstream at all, matched the outputs of the chain that it starts. Full evidence, replay and proof:
an internal note that is not part of this repository. Three additions, none of which touches a wire, a pinned link or the group rules of section 5:

| Rule | Where | Statement | Fate / code |
|---|---|---|---|
| origin | `correlation/links.go` (`originOnlyInput`, `vdcm.OriginOnlySource`) | an input of type TS file or tuner is an origin: no candidate becomes a link (ASI and SDI are not in the list) | `origin_input`, resolution `origin` |
| loop | `correlation/loops.go` | a label-only, unpinned candidate is dropped when the stream of the input already reaches its output (in-device main routes, then the resolved `auto`/`pinned` wire links); the input is resolved again | `label_loop` |
| path check | `path/check.go` | links into a TS file/tuner input, and label-only unpinned links inside a loop of devices, are left out of the drawing; a loop of three or more devices is reported (two were already) | `link_into_origin`, `link_label_loop`, `link_cycle` |

The path check is the second wall for stored links written by an older engine. A loop of wires is a configuration, not a finding the check can cut: it is drawn as stored
and reported as `link_cycle`. Invariant added to section 9: no link ends at a TS file or tuner input (`TestNoLinkEndsAtAFileInput`).
