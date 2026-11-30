#!/usr/bin/env python3
"""Builds the redundancy corpus cases of internal/correlation/testdata/corpus (REDUNDANCY_DELTAS.md 6.3, WP9).

The cases are written by cmd/corrfixture (-json), so they carry exactly the sanitised format of the older corpus
files. Two kinds:

  lab        a slice of the real lab, taken from a read-only export of its tables (needs --lab DIR), with the
             entities that are not part of the case left out. Where a case drops a group, the attributes that pointed
             into it (backupCount, backupOf, backupIndex) are removed too, so no entity refers to a missing one.
  synthetic  built here, in the shape the adapter writes (attributes and keys copied from lab entities), with the
             documentation addresses 192.0.2.0/24 (the sanitiser maps them to 10.200.x.y).

Export of the lab (SELECT only; run on the host through ssh, one file per query, the result of json_agg):
  ent   select json_agg(t) from (select e.id::text id, e.vdcm_id::text vdcm_id, e.kind, e.native_id, e.name, e.protocol,
          e.attrs from entity e join vdcm v on v.id=e.vdcm_id where e.removed_at is null and v.removed_at is null) t
  edge  select json_agg(t) from (select d.from_entity::text from_id, d.to_entity::text to_id, d.kind from entity_edge d
          join entity f on f.id=d.from_entity join entity t on t.id=d.to_entity
          where f.removed_at is null and t.removed_at is null) t
  key   select json_agg(t) from (select k.entity_id::text entity_id, k.key_type, k.key_value, k.direction, k.attrs
          from correlation_key k join entity e on e.id=k.entity_id join vdcm v on v.id=e.vdcm_id
          where e.removed_at is null and v.removed_at is null) t
  vdcm  select json_agg(t) from (select v.id::text id, v.name, v.mgmt_host, coalesce(v.ha_group_id::text,'') ha_group_id
          from vdcm v where v.removed_at is null) t
  ifs   select json_agg(t) from (select i.vdcm_id::text vdcm_id, i.ip_addresses from vdcm_interface i) t

Usage (from the repository root):
  test/corpusgen/redundancy_corpus.py --lab /path/to/export      # all cases
  test/corpusgen/redundancy_corpus.py                            # the synthetic cases only
  options: --only name[,name]  --out DIR (default internal/correlation/testdata/corpus)

New files have no golden: see "Adding goldens" in docs/TEST_PLAN.md (go test ./internal/correlation -update).
"""
import argparse
import collections
import json
import os
import subprocess
import sys
import tempfile
import uuid

NS = uuid.UUID("6f1c0d5e-0000-4000-8000-000000000001")


def uid(*parts):
    return str(uuid.uuid5(NS, "/".join(str(p) for p in parts)))


# ---------------------------------------------------------------------------------------------------------------
# raw export model
# ---------------------------------------------------------------------------------------------------------------
class Raw:
    def __init__(self):
        self.ent, self.edge, self.key, self.vdcm, self.ifs = [], [], [], [], []

    def write(self, d):
        os.makedirs(d, exist_ok=True)
        for n in ("ent", "edge", "key", "vdcm", "ifs"):
            with open(os.path.join(d, n + ".json"), "w") as f:
                json.dump(getattr(self, n), f, indent=0, sort_keys=True)


# ---------------------------------------------------------------------------------------------------------------
# lab slices
# ---------------------------------------------------------------------------------------------------------------
CARRY = {"contains", "routes", "processes", "ts_routes", "packages"}


class Lab:
    def __init__(self, d):
        load = lambda n: json.load(open(os.path.join(d, n + ".json")))
        self.ent = {e["id"]: e for e in load("ent")}
        self.edges = load("edge")
        self.keys = collections.defaultdict(list)
        for k in load("key"):
            self.keys[k["entity_id"]].append(k)
        self.vdcm = {v["id"]: v for v in load("vdcm")}
        self.ifs = load("ifs")
        self.adj = collections.defaultdict(set)
        for e in self.edges:
            if e["kind"] in CARRY:
                self.adj[e["from_id"]].add(e["to_id"])
                self.adj[e["to_id"]].add(e["from_id"])

    def find(self, dev, kind, name, protocol=None, ts=None):
        r = [i for i, e in self.ent.items()
             if self.vdcm[e["vdcm_id"]]["name"] == dev and e["kind"] == kind and e["name"] == name
             and (protocol is None or e["protocol"] == protocol)
             and (ts is None or e["attrs"].get("metricTS") == ts)]
        if len(r) != 1:
            sys.exit("lab: %s %s %r %s -> %d matches" % (dev, kind, name, protocol, len(r)))
        return r[0]

    def closure(self, seeds):
        seen, todo = set(seeds), list(seeds)
        while todo:
            for n in self.adj[todo.pop()]:
                if n not in seen:
                    seen.add(n)
                    todo.append(n)
        return seen

    def upstream(self, ids):
        """The output TSs of other devices that the sources in ids receive (same srt or udp key), and their closure."""
        outs = collections.defaultdict(list)
        for i, e in self.ent.items():
            if e["kind"] in ("output_ts", "output_ltts"):
                for k in self.keys[i]:
                    if k["direction"] == "out" and k["key_type"] in ("udp", "srt"):
                        outs[k["key_value"]].append((i, k["attrs"].get("sender", "")))
        seeds = set()
        for i in ids:
            e = self.ent[i]
            if e["kind"] != "source":
                continue
            for k in self.keys[i]:
                if k["direction"] == "in" and k["key_type"] in ("udp", "srt"):
                    want = k["attrs"].get("sender", "")
                    for o, sender in outs.get(k["key_value"], []):
                        if self.ent[o]["vdcm_id"] != e["vdcm_id"] and (not want or not sender or want == sender):
                            seeds.add(o)
        return self.closure(seeds) if seeds else set()

    def slice(self, seeds, strip=()):
        ids = self.closure(seeds)
        ids |= self.upstream(ids)
        r = Raw()
        devs = set()
        for i in sorted(ids):
            e = json.loads(json.dumps(self.ent[i]))
            for (match, attrs) in strip:
                if match(e):
                    for a in attrs:
                        e["attrs"].pop(a, None)
            r.ent.append(e)
            devs.add(e["vdcm_id"])
            r.key.extend(self.keys[i])
        r.edge = [e for e in self.edges if e["from_id"] in ids and e["to_id"] in ids]
        r.vdcm = [self.vdcm[d] for d in sorted(devs)]
        r.ifs = [x for x in self.ifs if x["vdcm_id"] in devs]
        return r


def lab_cases(lab):
    X, S = "xCoder 01", "Source"
    tgp = lab.find(X, "processing_service", "The Gold Plaza")
    jeo = lab.find(X, "input_service", "Jackpot", "UDP")
    soc_in = lab.find(X, "input_service", "Soccer", "UDP")
    soc_out = lab.find(X, "output_service", "Soccer", "SRT")
    fiesta = lab.find(X, "input_service", "FIESTA", "UDP")
    nova = lab.find(X, "input_service", "Nova Tournament", "SRT")
    main_srt = lambda e: e["kind"] == "source" and e["name"] == "SRT caller 198.51.100.102:55010"
    jeo_src = lambda e: e["kind"] == "source" and e["name"] == "233.30.1.4:50000 (Data1)"
    drop_group = [(main_srt, ["backupCount"])]
    cases = {}
    cases["svc_alternate_backup"] = (
        lab.slice([tgp, jeo], strip=drop_group + [(jeo_src, ["backupOf", "backupIndex"])]),
        "Lab shape of REDUNDANCY_DESIGN.md section 1: a processing service with an SRT main input "
        "and a backup input service of ANOTHER programme (a UDP source on another group; edge backup). dev-01 is the "
        "sender device, dev-02 the receiver. Left out of the lab slice: the TS backup of the main, the other "
        "programmes.")
    cases["out_alternate"] = (
        lab.slice([tgp, soc_in, soc_out], strip=drop_group),
        "Lab shape: an output service fed by a processing service, with a backup that is a "
        "pass-through input service of another programme (edge backup), which also has its own pass-through output. "
        "dev-01 is the sender device, dev-02 the receiver. Left out of the lab slice: the other programmes.")
    cases["shared_backup"] = (
        lab.slice([tgp, jeo, fiesta], strip=drop_group),
        "Lab shape: one backup source in two groups. Source 233.30.1.4 is the TS backup of another main "
        "(edge ts_backup, a UDP main that also loops through to an output_ltts) and is also the input of a service "
        "that is the backup service of the processing service of the SRT main (edge backup). dev-01 is the sender "
        "device, dev-02 the receiver. Left out of the lab slice: the pass-through alternate, the SRT main's own TS "
        "backup.")
    cases["gold_plaza_lab"] = (
        lab.slice([tgp, jeo, soc_in, soc_out, fiesta, nova]),
        "The channel of REDUNDANCY_DESIGN.md section 1 with all three layers at once, as in the lab: an SRT main with "
        "a TS backup that carries another programme, a backup service on the processing service, a pass-through "
        "backup on the output service, and a second main whose TS backup is the backup service's source. dev-01 is "
        "the sender device, dev-02 the receiver. The acceptance topology of REDUNDANCY_DESIGN.md section 4.")
    return cases


# ---------------------------------------------------------------------------------------------------------------
# synthetic builder (attribute and key shapes copied from lab entities)
# ---------------------------------------------------------------------------------------------------------------
class Syn:
    def __init__(self):
        self.r = Raw()
        self.n = collections.Counter()
        self.dev = {}

    def device(self, name, mgmt, addrs):
        did = uid("dev", name)
        self.dev[name] = did
        self.r.vdcm.append({"id": did, "name": name, "mgmt_host": mgmt, "ha_group_id": ""})
        self.r.ifs.append({"vdcm_id": did, "ip_addresses": addrs})
        return name

    def _ent(self, dev, kind, name, proto, attrs, keys=(), native=None):
        self.n[(dev, kind)] += 1
        native = native or "%s-%04d" % (kind[:3], self.n[(dev, kind)])
        eid = uid(dev, kind, native)
        self.r.ent.append({"id": eid, "vdcm_id": self.dev[dev], "kind": kind, "native_id": native, "name": name,
                           "protocol": proto, "attrs": attrs})
        for kt, kv, d, ka in keys:
            self.r.key.append({"entity_id": eid, "key_type": kt, "key_value": kv, "direction": d, "attrs": ka})
        return eid, native

    def edge(self, a, b, kind):
        self.r.edge.append({"from_id": a, "to_id": b, "kind": kind})

    # --- sources and input services ---
    def tsfile_source(self, dev, file, prog, port):
        attrs = {"ONID": 65281, "TSID": 1, "fileName": file, "metricTS": ":%d" % port, "protocol": "TSFILE",
                 "channelId": prog, "inputType": "TSFILE", "streaming": True, "targetUdp": port, "nameSource": "device"}
        return self._ent(dev, "source", file, "TSFILE", attrs,
                         [("channel_id", prog.lower().replace(" ", "-"), "in", {"scope": "stream"}),
                          ("ts_ident", "65281:1", "in", {})])

    def udp_source(self, dev, group, sender, mode="NonRevertive", backup_count=None, backup_of=None, index=None,
                   port=50000):
        attrs = {"ONID": 1, "TSID": 1, "sender": sender, "vlanId": 0, "metricTS": "%s:%d" % (group, port),
                 "protocol": "UDP", "targetIp": group, "inputType": "XGRESS", "interface": "Data1", "targetUdp": port,
                 "nameSource": "generated", "tsStandard": "Default", "sptsRoutingMode": "Default"}
        if backup_of is None:
            attrs["tsBackupMode"] = mode
            attrs["activeBackupTS"] = 0
        else:
            attrs["backupOf"] = backup_of
            attrs["backupIndex"] = index
        if backup_count:
            attrs["backupCount"] = backup_count
        return self._ent(dev, "source", "%s:%d (Data1)" % (group, port), "UDP", attrs,
                         [("ts_ident", "1:1", "in", {}), ("udp", "udp:%s:%d" % (group, port), "in", {"sender": sender})])

    def input_service(self, dev, src, name, sid, proto="UDP", sender=None, group=None, port=50000, tsfile_port=None):
        sattrs = next(e for e in self.r.ent if e["id"] == src[0])["attrs"]
        attrs = {"metricTS": sattrs["metricTS"], "sourceId": src[1], "inputType": "XGRESS", "serviceId": sid,
                 "sourceProtocol": proto, "serviceUserName": name, "serviceSystemName": name}
        if proto == "UDP":
            attrs["sender"] = sattrs["sender"]
            attrs["interface"] = "Data1"
        keys = [("svc_ident", "name:" + name.lower(), "in", {}), ("svc_ident", "sid:%d" % sid, "in", {})]
        if proto == "TSFILE":
            keys.append(("channel_id", name.lower().replace(" ", "-"), "in", {"scope": "stream"}))
        e = self._ent(dev, "input_service", name, proto, attrs, keys)
        self.edge(src[0], e[0], "contains")
        return e

    def processing(self, dev, name, inp):
        attrs = {"blocks": ["transcoding"], "family": "linear_transcode", "usertag": name, "flowName": name,
                 "channelId": name, "processingType": "HD_Transcode"}
        e = self._ent(dev, "processing_service", name, "", attrs,
                      [("channel_id", name.lower(), "", {"scope": "stream"})])
        self.edge(inp[0], e[0], "processes")
        return e

    def output_ts(self, dev, group, sender, spts=True, count=1, port=50000):
        attrs = {"ONID": 1, "TSID": 1, "rate": 20000000, "spts": spts, "sender": sender, "metricTS": "%s:%d" % (group, port),
                 "rateMode": "CBR", "targetIp": group, "interface": "Data1", "streaming": "On", "targetUdp": port,
                 "nameSource": "generated", "outputType": "XGRESS", "serviceCount": count, "outputProtocol": "RTP"}
        return self._ent(dev, "output_ts", "UDP %s:%d" % (group, port), "UDP", attrs,
                         [("ts_ident", "1:1", "out", {}), ("udp", "udp:%s:%d" % (group, port), "out", {"sender": sender})])

    def output_service(self, dev, ots, name, sid, upstream, origin="processed"):
        ta = next(e for e in self.r.ent if e["id"] == ots[0])["attrs"]
        pt = next(e for e in self.r.ent if e["id"] == upstream[0])
        attrs = {"sid": sid, "blocks": ["transcoding"] if origin == "processed" else ["passthrough"], "origin": origin,
                 "metricTS": ta["metricTS"], "interface": "Data1", "outputTsId": ots[1], "outputType": "XGRESS",
                 "upstreamId": upstream[1], "upstreamKind": "processed" if origin == "processed" else "input",
                 "upstreamEntityKind": pt["kind"]}
        e = self._ent(dev, "output_service", name, "UDP", attrs,
                      [("svc_ident", "name:" + name.lower() + " out", "out", {}), ("svc_ident", "sid:%d" % sid, "out", {})])
        self.edge(ots[0], e[0], "contains")
        self.edge(upstream[0], e[0], "routes")
        return e

    def output_ltts(self, dev, src, group, sender, port=50000):
        attrs = {"sender": sender, "vlanId": 0, "metricTS": "%s:%d" % (group, port), "sourceId": src[1], "targetIp": group,
                 "interface": "Data1", "targetUdp": port, "nameSource": "generated", "outputType": "XGRESS"}
        e = self._ent(dev, "output_ltts", "UDP %s:%d" % (group, port), "UDP", attrs,
                      [("udp", "udp:%s:%d" % (group, port), "out", {"sender": sender})])
        self.edge(src[0], e[0], "ts_routes")
        return e

    def gateway_chain(self, dev, prog, sid, group, sender, file, port, ots=None):
        """TSFILE source -> input service -> processing service -> output service in an output TS (a new one unless ots)."""
        src = self.tsfile_source(dev, file, prog, port)
        isvc = self.input_service(dev, src, prog, sid, proto="TSFILE")
        proc = self.processing(dev, prog, isvc)
        ots = ots or self.output_ts(dev, group, sender)
        self.output_service(dev, ots, prog, sid, proc)
        return ots

    def ts_backup(self, main, backups):
        for b in backups:
            self.edge(main[0], b[0], "ts_backup")


def case_same_programme_alternate():
    s = Syn()
    s.device("gw-main", "192.0.2.10", ["192.0.2.11"])
    s.device("gw-alt", "192.0.2.12", ["192.0.2.13"])
    s.device("enc", "192.0.2.14", ["192.0.2.15"])
    s.gateway_chain("gw-main", "Prog Alpha", 1, "233.40.1.1", "192.0.2.11", "ALPHA.trp", 25001)
    s.gateway_chain("gw-alt", "Prog Alpha", 1, "233.40.1.2", "192.0.2.13", "ALPHA2.trp", 25002)
    m = s.udp_source("enc", "233.40.1.1", "192.0.2.11")
    a = s.udp_source("enc", "233.40.1.2", "192.0.2.13")
    mi = s.input_service("enc", m, "Prog Alpha", 1)
    ai = s.input_service("enc", a, "Prog Alpha", 1)
    p = s.processing("enc", "Prog Alpha", mi)
    o = s.output_ts("enc", "234.40.9.1", "192.0.2.15")
    s.output_service("enc", o, "Prog Alpha", 1, p)
    s.edge(ai[0], p[0], "alternate")
    return s.r, ("An alternate of the SAME programme: processing service Prog Alpha has the input service Prog Alpha of "
                 "a second sender as its alternate (edge alternate); both senders carry the programme under the same "
                 "name and SID, so the upstream of the alternate must join the owner's service in parallel. dev-01 is the "
                 "receiving encoder, dev-02 the second sender (alternate), dev-03 the main sender.")


def case_ts_backup_n3():
    s = Syn()
    s.device("gw-1", "192.0.2.20", ["192.0.2.21"])
    s.device("gw-2", "192.0.2.22", ["192.0.2.23"])
    s.device("enc", "192.0.2.24", ["192.0.2.25"])
    s.gateway_chain("gw-1", "Prog Alpha", 1, "233.41.1.1", "192.0.2.21", "A1.trp", 25001)
    s.gateway_chain("gw-1", "Prog Alpha", 1, "233.41.1.2", "192.0.2.21", "A2.trp", 25002)
    s.gateway_chain("gw-2", "Prog Alpha", 1, "233.41.1.3", "192.0.2.23", "A3.trp", 25003)
    s.gateway_chain("gw-2", "Prog Slate", 1, "233.41.1.4", "192.0.2.23", "SL.trp", 25004)
    m = s.udp_source("enc", "233.41.1.1", "192.0.2.21", mode="Mixed", backup_count=3)
    main_native = m[1]
    b1 = s.udp_source("enc", "233.41.1.2", "192.0.2.21", backup_of=main_native, index=1)
    b2 = s.udp_source("enc", "233.41.1.3", "192.0.2.23", backup_of=main_native, index=2)
    b3 = s.udp_source("enc", "233.41.1.4", "192.0.2.23", backup_of=main_native, index=3)
    s.ts_backup(m, [b1, b2, b3])
    mi = s.input_service("enc", m, "Prog Alpha", 1)
    s.input_service("enc", b1, "Prog Alpha", 1)
    s.input_service("enc", b2, "Prog Alpha", 1)
    s.input_service("enc", b3, "Prog Slate", 1)
    p = s.processing("enc", "Prog Alpha", mi)
    o = s.output_ts("enc", "234.41.9.1", "192.0.2.25")
    s.output_service("enc", o, "Prog Alpha", 1, p)
    return s.r, ("A TS backup group with 3 backups, mode Mixed (the last backup is the fallback): main and backups 1 "
                 "and 2 carry programme Prog Alpha (from two sender devices), backup 3 is the fallback and carries "
                 "ANOTHER programme (Prog Slate). Attributes as the adapter writes them (backupCount, backupOf, "
                 "backupIndex). dev-01 is the receiver, dev-02 the sender of main and backup 1, dev-03 the sender of backups 2 and 3.")


def case_loopthrough_mpts():
    s = Syn()
    s.device("up-mux", "192.0.2.30", ["192.0.2.31"])
    s.device("lt", "192.0.2.32", ["192.0.2.33"])
    s.device("tap-a", "192.0.2.34", ["192.0.2.35"])
    s.device("tap-b", "192.0.2.36", ["192.0.2.37"])
    progs = [("Prog Alpha", 1), ("Prog Beta", 2), ("Prog Gamma", 3)]
    for grp, off in (("233.42.1.1", 0), ("233.42.1.2", 10)):
        ots = s.output_ts("up-mux", grp, "192.0.2.31", spts=False, count=3)
        for k, (n, sid) in enumerate(progs):
            s.gateway_chain("up-mux", n, sid, grp, "192.0.2.31", "%s%d.trp" % (n[5:], off), 25000 + off + k, ots=ots)
    m = s.udp_source("lt", "233.42.1.1", "192.0.2.31", backup_count=1)
    b = s.udp_source("lt", "233.42.1.2", "192.0.2.31", backup_of=m[1], index=1)
    s.ts_backup(m, [b])
    for src in (m, b):
        for n, sid in progs:
            s.input_service("lt", src, n, sid)
    s.output_ltts("lt", m, "233.42.9.1", "192.0.2.33")
    # downstream SPTS tap: the device receives the loop-through TS and routes only programme Beta
    t = s.udp_source("tap-a", "233.42.9.1", "192.0.2.33")
    tin = {n: s.input_service("tap-a", t, n, sid) for n, sid in progs}
    p = s.processing("tap-a", "Prog Beta", tin["Prog Beta"])
    o = s.output_ts("tap-a", "234.42.9.2", "192.0.2.35")
    s.output_service("tap-a", o, "Prog Beta", 2, p)
    # a tap that matches nothing: its only service is a programme the MPTS does not carry
    t2 = s.udp_source("tap-b", "233.42.9.1", "192.0.2.33")
    d = s.input_service("tap-b", t2, "Prog Delta", 9)
    p2 = s.processing("tap-b", "Prog Delta", d)
    o2 = s.output_ts("tap-b", "234.42.9.3", "192.0.2.37")
    s.output_service("tap-b", o2, "Prog Delta", 9, p2)
    return s.r, ("A transparent loop-through (output_ltts, ts_routes) of an MPTS with 3 programmes (Alpha, Beta, Gamma) "
                 "from a mux, with a TS backup of the loop-through source (same 3 programmes). Downstream: tap-a "
                 "receives the loop-through TS and routes only Beta (an SPTS tap of one programme); tap-b receives "
                 "it and routes a programme the MPTS does not carry (Delta, SID 9): it must stay unlinked from any "
                 "single programme. dev-01 is the loop-through device, dev-02 tap-a, dev-03 tap-b, dev-04 the mux.")


def case_switched_alternate_virtual():
    s = Syn()
    s.device("gw", "192.0.2.40", ["192.0.2.41"])
    s.device("enc", "192.0.2.42", ["192.0.2.43"])
    s.gateway_chain("gw", "Prog Alpha", 1, "233.43.1.1", "192.0.2.41", "ALPHA.trp", 25001)
    s.gateway_chain("gw", "Prog Beta", 2, "233.43.1.2", "192.0.2.41", "BETA.trp", 25002)
    a = s.udp_source("enc", "233.43.1.1", "192.0.2.41")
    b = s.udp_source("enc", "233.43.1.2", "192.0.2.41")
    ai = s.input_service("enc", a, "Prog Alpha", 1)
    bi = s.input_service("enc", b, "Prog Beta", 2)
    p = s.processing("enc", "Prog Alpha", ai)
    o = s.output_ts("enc", "234.43.9.1", "192.0.2.43")
    s.output_service("enc", o, "Prog Alpha", 1, p)
    s.edge(bi[0], p[0], "alternate")
    return s.r, ("Program switching: processing service Prog Alpha has an alternate input service of ANOTHER programme "
                 "(Prog Beta, edge alternate). The case stands for a group with a real alternate, a virtual alternate "
                 "(no input: it has no entity and no edge, so it is invisible to the correlation) and a switched "
                 "program (activeState of the alternate Active: runtime state, not in the corpus); the adapter, "
                 "path and rule tests carry those two facts. dev-01 is the receiving encoder, dev-02 the sender.")


SYNTHETIC = {
    "same_programme_alternate": case_same_programme_alternate,
    "ts_backup_n3": case_ts_backup_n3,
    "loopthrough_mpts": case_loopthrough_mpts,
    "switched_alternate_virtual": case_switched_alternate_virtual,
}


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--lab", help="directory with the lab export (ent, edge, key, vdcm, ifs .json)")
    ap.add_argument("--out", default="internal/correlation/testdata/corpus")
    ap.add_argument("--only", default="")
    a = ap.parse_args()
    only = set(filter(None, a.only.split(",")))
    cases = {}
    if a.lab:
        for n, (raw, note) in lab_cases(Lab(a.lab)).items():
            cases[n] = (raw, note)
    for n, f in SYNTHETIC.items():
        cases[n] = f()
    tmp = tempfile.mkdtemp(prefix="corpusgen-")
    exe = os.path.join(tmp, "corrfixture")
    subprocess.check_call(["go", "build", "-o", exe, "./cmd/corrfixture"])
    for n, (raw, note) in sorted(cases.items()):
        if only and n not in only:
            continue
        d = os.path.join(tmp, n)
        raw.write(d)
        subprocess.check_call([exe, "-json", d, "-out", a.out, "-slice", n + "=*", "-note", n + "=" + note])


if __name__ == "__main__":
    main()
