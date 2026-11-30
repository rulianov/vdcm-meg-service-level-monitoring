package vdcm

import (
	"encoding/json"
	"strings"

	"vdcm-monitor/internal/netendpoint"
)

// tsFacts are the facts about an output TS that its services need.
type tsFacts struct {
	protocol  string
	outputTyp string
	metricTS  string
	iface     string
	channelID string
}

// outTransport merges the two layouts of output transport settings: an
// OutputTS has interface, targetIp and targetUdp at the top; a loop-through TS
// nests them in the settings of its type.
type outTransport struct {
	iface     string
	vlan      int
	targetIP  string
	targetUDP int
}

func transportOf(d outputTSDTO) outTransport {
	t := outTransport{iface: d.Interface.trimmed(), targetIP: d.TargetIP.trimmed()}
	if d.TargetUDP != nil {
		t.targetUDP = d.TargetUDP.int()
	}
	if d.VLAN != nil && d.VLAN.VlanID != nil {
		t.vlan = d.VLAN.VlanID.int()
	}
	if x := d.Xgress; x != nil {
		t.iface = orDefault(t.iface, x.Interface.trimmed())
		t.targetIP = orDefault(t.targetIP, x.TargetIP.trimmed())
		if t.targetUDP == 0 {
			t.targetUDP = x.TargetUDP.int()
		}
		if t.vlan == 0 {
			t.vlan = x.VlanID.int()
		}
	}
	for _, p := range []*srtOutputDTO{d.SRT, d.RIST} {
		if p != nil {
			t.iface = orDefault(t.iface, p.Interface.trimmed())
			if t.targetUDP == 0 {
				t.targetUDP = p.TargetUDP.int()
			}
		}
	}
	if z := d.Zixi; z != nil {
		t.iface = orDefault(t.iface, z.Interface.trimmed())
		if t.targetUDP == 0 {
			t.targetUDP = z.TargetUDP.int()
		}
	}
	return t
}

func (b *builder) addOutputTSs() {
	for _, it := range b.s.outputTSs.items {
		b.addOutputTS(it.v, it.raw, KindOutputTS, "")
	}
}

// addOutputTS maps an output TS or loop-through TS. why is non-empty for a stub
// built from an embedded copy.
func (b *builder) addOutputTS(d outputTSDTO, raw json.RawMessage, kind Kind, why string) Ref {
	ref := Ref{kind, d.ID.trimmed()}
	if ref.NativeID == "" || b.has(ref) {
		return ref
	}
	e, f := b.mapOutputTS(d, raw, kind)
	if why != "" {
		b.markDetailUnavailable(&e, why)
	}
	b.add(e)
	b.tsFacts[ref.NativeID] = f
	return ref
}

// mapOutputTS builds the entity of an output TS or loop-through TS.
func (b *builder) mapOutputTS(d outputTSDTO, raw json.RawMessage, kind Kind) (Entity, tsFacts) {
	t := transportOf(d)
	typ := strings.ToUpper(d.OutputType.trimmed())
	f := tsFacts{protocol: outputProtocol(typ), outputTyp: typ, iface: t.iface, channelID: d.ChannelID.trimmed()}
	e := Entity{Kind: kind, NativeID: d.ID.trimmed(), SwRef: d.SwRef.trimmed(), Name: d.Name.trimmed(), Protocol: f.protocol,
		Raw: raw, Attrs: map[string]any{"outputType": d.OutputType.trimmed()}}
	if e.Name != "" {
		e.Attrs["nameSource"] = "device"
	}
	attrSet(e.Attrs, "interface", t.iface)
	e.Attrs["vlanId"] = t.vlan
	attrSet(e.Attrs, "targetIp", t.targetIP)
	if t.targetUDP > 0 {
		e.Attrs["targetUdp"] = t.targetUDP
	}
	switch {
	case typ == "XGRESS":
		f.metricTS = metricTSLabel(false, t.targetIP, t.targetUDP)
	case localOutputType(typ):
		f.metricTS = metricTSLabel(true, "", t.targetUDP)
	case typ == "HTTP":
		// A TS-over-HTTP output has no port; the exporter labels it ":0"
		// (seen on 203.0.113.103, the only HTTP output of the captures).
		f.metricTS = ":0"
	}
	attrSet(e.Attrs, "metricTS", f.metricTS)
	attrSet(e.Attrs, "channelId", f.channelID)
	attrSet(e.Attrs, "tags", []string(d.Tags))
	if d.TSID != nil {
		e.Attrs["TSID"] = d.TSID.int64()
	}
	if d.ONID != nil {
		e.Attrs["ONID"] = d.ONID.int64()
	}
	attrSet(e.Attrs, "streaming", d.Streaming.trimmed())
	attrSet(e.Attrs, "outputProtocol", d.OutputProtocol.trimmed())
	attrSet(e.Attrs, "rateMode", d.RateMode.trimmed())
	if d.Rate > 0 {
		e.Attrs["rate"] = d.Rate.int64()
	}
	if kind == KindOutputTS {
		n := b.svcsOfTS[e.NativeID]
		e.Attrs["serviceCount"] = n
		e.Attrs["spts"] = n == 1
	}
	keys := b.outputKeys(&e, &f, d, t, typ)
	keys = append(keys, channelIDKey(f.channelID, b.ph, DirOut, 0)...)
	keys = append(keys, tsIdentKey(optInt(d.ONID), optInt(d.TSID), DirOut)...)
	e.Keys = dedupeKeys(keys)
	if e.Name == "" {
		e.Name = joinLabel(f.protocol, firstNonEmpty(f.metricTS, t.iface))
		e.Attrs["nameSource"] = "generated"
	}
	return e, f
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if v != "" {
			return v
		}
	}
	return ""
}

// outputKeys builds the protocol keys of an output and fills the
// protocol-specific attributes.
func (b *builder) outputKeys(e *Entity, f *tsFacts, d outputTSDTO, t outTransport, typ string) []Key {
	switch typ {
	case "XGRESS":
		return b.xgressOutputKeys(e, d, t)
	case "SRT":
		return b.peerOutputKeys(e, KeySRT, d, d.SRT, t)
	case "RIST":
		return b.peerOutputKeys(e, KeyRIST, d, d.RIST, t)
	case "ZIXI":
		if d.Zixi == nil {
			return nil
		}
		z := d.Zixi.Target
		attrSet(e.Attrs, "streamName", z.StreamName.trimmed())
		attrSet(e.Attrs, "destination", z.Destination.trimmed())
		b.setNetEndpoint(e, netendpoint.Facts{Protocol: "ZIXI", Dir: netendpoint.Out, Host: z.Destination.trimmed(),
			RemotePort: z.DestinationUDP.int()}, nil, "")
		return zixiKeys(z.StreamName.trimmed(), z.Destination.trimmed(), z.DestinationUDP.int(), DirOut)
	case "RTMP":
		if d.RTMP == nil {
			return nil
		}
		attrSet(e.Attrs, "destinationUrl", stripUserinfo(d.RTMP.DestinationURL.trimmed()))
		return rtmpOutputKeys(d.RTMP.DestinationURL.trimmed(), d.RTMP.StreamKey.trimmed())
	case "HTTP":
		return b.httpOutputKeys(e, d)
	}
	return nil
}

func (b *builder) xgressOutputKeys(e *Entity, d outputTSDTO, t outTransport) []Key {
	sender := b.ifs.Primary(t.iface, t.vlan)
	if o := d.SourceIPAddress.trimmed(); o != "" && !strings.EqualFold(o, "interface") && isIPAddr(o) {
		sender = canonHost(o)
	}
	attrSet(e.Attrs, "sender", sender)
	return udpKeys(udpEndpoint{Interface: t.iface, VLAN: t.vlan, Group: t.targetIP, Port: t.targetUDP,
		Senders: nonEmptyList(sender), Dir: DirOut}, b.ifs)
}

func nonEmptyList(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

// peerOutputKeys covers SRT and RIST outputs, including a dual-streaming
// backup leg.
func (b *builder) peerOutputKeys(e *Entity, kt KeyType, d outputTSDTO, p *srtOutputDTO, t outTransport) []Key {
	if p == nil {
		return nil
	}
	mode := orDefault(p.Mode.trimmed(), "Caller")
	tg := p.Target
	attrSet(e.Attrs, "mode", mode)
	if tg.ReceptionPort.int() > 0 {
		e.Attrs["receptionPort"] = tg.ReceptionPort.int()
	}
	if !isUnsetAddr(tg.DestinationIP.trimmed()) {
		e.Attrs["destination"] = hostPort(tg.DestinationIP.trimmed(), tg.DestinationUDP.int())
	}
	attrSet(e.Attrs, "listenInterface", tg.Interface.trimmed())
	attrSet(e.Attrs, "dualStreaming", p.DualStreaming.trimmed())
	if p.MaxClients > 0 {
		e.Attrs["maxClients"] = p.MaxClients.int()
	}
	e.Attrs["connectedClients"] = p.ConnectedClients.int()
	// A listener bound to Any owns every data address of the device, so a caller that dials any of them reaches it;
	// without a listen interface the output's own interface is the best statement there is.
	listenIface := tg.Interface.trimmed()
	if listenIface == "" {
		listenIface = t.iface
	}
	ep := peerEndpoint{Type: kt, Mode: mode, RemoteHost: tg.DestinationIP.trimmed(), RemotePort: tg.DestinationUDP.int(),
		LocalPort: tg.ReceptionPort.int(), Interface: listenIface, VLAN: tg.VlanID.int(),
		IPOverrule: tg.SourceIPOverule.trimmed(), StreamID: p.StreamID.trimmed(), Dir: DirOut}
	keys := peerKeys(ep, b.ifs, b.opts.Resolve)
	var backup *netendpoint.Facts
	if bs := p.BackupStream; bs != nil && strings.EqualFold(p.DualStreaming.trimmed(), "Enabled") {
		bk := ep
		bk.Mode = orDefault(bs.Mode.trimmed(), mode)
		bk.RemoteHost, bk.RemotePort = bs.Target.DestinationIP.trimmed(), bs.Target.DestinationUDP.int()
		bk.LocalPort, bk.StreamID, bk.Leg = bs.Target.ReceptionPort.int(), bs.StreamID.trimmed(), "backup"
		keys = append(keys, peerKeys(bk, b.ifs, b.opts.Resolve)...)
		nb := bk // the endpoint shown has the backup target's own interface and address when it has them
		nb.Interface = orDefault(bs.Target.Interface.trimmed(), ep.Interface)
		nb.IPOverrule = orDefault(bs.Target.SourceIPOverule.trimmed(), ep.IPOverrule)
		f := b.peerLegFacts(nb, string(kt))
		backup = &f
	}
	shown := ep
	if !listenerFollowsTSInterface {
		shown.Interface = tg.Interface.trimmed()
	}
	b.setNetEndpoint(e, b.peerLegFacts(shown, string(kt)), backup, p.Profile.trimmed())
	return keys
}

func (b *builder) httpOutputKeys(e *Entity, d outputTSDTO) []Key {
	if d.HTTP == nil {
		return nil
	}
	var urls []string
	for _, s := range d.HTTP.Servers {
		if u := s.URL.trimmed(); u != "" {
			urls = append(urls, stripUserinfo(u))
		}
	}
	attrSet(e.Attrs, "streamName", d.HTTP.StreamName.trimmed())
	attrSet(e.Attrs, "serverUrls", urls)
	return httpTSOutputKeys(urls, d.HTTP.StreamName.trimmed())
}

// ensureOutputTS returns the output TS of an embedded copy, creating a stub when
// the OutputTSs list is unavailable.
func (b *builder) ensureOutputTS(d *outputTSDTO) Ref {
	if d == nil || d.ID.trimmed() == "" {
		return Ref{}
	}
	ref := Ref{KindOutputTS, d.ID.trimmed()}
	if !b.has(ref) && b.failedKinds[KindOutputTS] {
		return b.addOutputTS(*d, nil, KindOutputTS, "OutputTSs list unavailable")
	}
	return ref
}

// ---- output services and routings -----------------------------------------------

// subRaw returns the member key of a raw JSON object.
func subRaw(raw json.RawMessage, key string) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m[key]
}

func (b *builder) addRoutings() {
	for _, it := range b.s.routings.items {
		r := it.v
		if r.OutputService == nil || r.OutputService.ID.trimmed() == "" {
			continue
		}
		up, attrs := b.routingUpstream(r)
		b.addOutputService(*r.OutputService, it.raw, up, attrs, "")
	}
}

// routingUpstream finds what an output service is routed from: exactly one of
// an input service, a descrambled service or a processed service.
func (b *builder) routingUpstream(r routingDTO) (upstreamRef, map[string]any) {
	switch {
	case r.InputService != nil && r.InputService.ID.trimmed() != "":
		return upstreamRef{ref: b.ensureInputService(r.InputService), kind: "input"}, nil
	case r.DescrambledService != nil && r.DescrambledService.DescrambledServiceID.trimmed() != "":
		id := r.DescrambledService.DescrambledServiceID.trimmed()
		if ref, ok := b.descrambled[id]; ok {
			return upstreamRef{ref: ref, kind: "descrambled"}, map[string]any{"descrambled": true, "descrambledServiceId": id}
		}
		b.unresolved++
		return upstreamRef{kind: "descrambled"}, map[string]any{"descrambledServiceId": id}
	case r.ProcessedService != nil && r.ProcessedService.SourceID.trimmed() != "":
		ref, attrs, ok := b.resolveProcessed(r.ProcessedService.SourceID.trimmed(), r.ProcessedService.SourceURL.trimmed())
		if !ok {
			b.unresolved++
			return upstreamRef{kind: "processed"}, nil
		}
		return upstreamRef{ref: ref, kind: "processed"}, attrs
	}
	return upstreamRef{kind: "virtual"}, nil
}

// resolveProcessed maps a processedService.sourceId to an entity. For ABR it is
// a profile serviceId and the URL only names the collection, so the owner is
// found through the profile index. For linear services it is the processing
// service ID; a PIP service ID belongs to its linear service. When the lists
// that would know the ID failed, a stub is created from the URL hint.
func (b *builder) resolveProcessed(id, rawURL string) (Ref, map[string]any, bool) {
	if _, ok := b.profileOwner[id]; ok {
		return Ref{KindProfile, id}, nil, true
	}
	if r, ok := b.procAlias[id]; ok {
		return r, nil, true
	}
	if r, ok := b.pipOwner[id]; ok {
		return r, map[string]any{"pip": true}, true
	}
	hint := collectionHint(rawURL)
	switch {
	case strings.HasPrefix(hint, "abr") && b.failedKinds[KindProfile]:
		e := Entity{Kind: KindProfile, NativeID: id, Attrs: map[string]any{"ownerUnresolved": true}}
		b.markDetailUnavailable(&e, "ABR list unavailable")
		b.add(e)
		return e.Ref(), nil, true
	case b.failedKinds[KindProcessingService] && hint != "" && !strings.HasPrefix(hint, "abr"):
		e := Entity{Kind: KindProcessingService, NativeID: id,
			Attrs: map[string]any{"family": familyOfCollection(hint)}}
		b.markDetailUnavailable(&e, "processing list unavailable; rebuilt from routing")
		b.add(e)
		if b.procAlias == nil {
			b.procAlias = map[string]Ref{}
		}
		b.procAlias[id] = e.Ref()
		return e.Ref(), nil, true
	}
	return Ref{}, nil, false
}

// collectionHint returns the lower-case collection name in a routing's
// sourceUrl ("abrservices", "lineartranscodeservices"), or "".
func collectionHint(rawURL string) string {
	p := strings.ToLower(urlPathOf(rawURL))
	for _, c := range []string{"abrencodeservices", "abrservices", "lineartranscodeservices", "linearencodeservices", "decodeservices"} {
		if strings.Contains(p, "/"+c) {
			return c
		}
	}
	return ""
}

func familyOfCollection(hint string) string {
	switch hint {
	case "lineartranscodeservices":
		return famLinearTr
	case "linearencodeservices":
		return famLinearEn
	case "decodeservices":
		return famDecode
	}
	return ""
}

// addOutputService stores an output service and links it to its output TS and
// its upstream. why is non-empty when the service is rebuilt from a secondary
// source.
func (b *builder) addOutputService(os outputServiceDTO, raw json.RawMessage, up upstreamRef, upAttrs map[string]any, why string) {
	ref := Ref{KindOutputService, os.ID.trimmed()}
	if b.has(ref) {
		return
	}
	tsRef := b.ensureOutputTS(os.OutputTS)
	f := b.tsFacts[tsRef.NativeID]
	sid := 0
	if os.SID != nil {
		sid = os.SID.int()
	}
	e := Entity{Kind: KindOutputService, NativeID: ref.NativeID, SwRef: os.SwRef.trimmed(), Name: os.Name.trimmed(),
		Protocol: f.protocol, Raw: raw, Attrs: map[string]any{"outputTsId": tsRef.NativeID, "upstreamKind": up.kind}}
	if sid > 0 {
		e.Attrs["sid"] = sid
	}
	attrSet(e.Attrs, "externalIdentifier", os.ExternalIdentifier.trimmed())
	attrSet(e.Attrs, "outputType", f.outputTyp)
	attrSet(e.Attrs, "metricTS", f.metricTS)
	attrSet(e.Attrs, "interface", f.iface)
	attrSet(e.Attrs, "channelId", f.channelID)
	if up.ref.NativeID != "" {
		e.Attrs["upstreamId"] = up.ref.NativeID
		e.Attrs["upstreamEntityKind"] = string(up.ref.Kind)
	}
	if why != "" {
		b.markDetailUnavailable(&e, why)
	}
	scope := 0
	if b.svcsOfTS[tsRef.NativeID] > 1 {
		scope = sid
	}
	e.Keys = append(svcIdentKeys(sid, []string{e.Name}, DirOut), channelIDKey(f.channelID, b.ph, DirOut, scope)...)
	b.add(e)
	b.upstreamOf[ref.NativeID] = up
	b.edge(tsRef, ref, EdgeContains, nil, nil)
	if up.ref.NativeID != "" {
		attrs := map[string]any{"via": up.kind}
		for k, v := range upAttrs {
			attrs[k] = v
		}
		b.edge(up.ref, ref, EdgeRoutes, nil, attrs)
	}
}

// addProcessingOutputFallback derives output services and their upstream from
// the outputs[] of ABR and linear services. Routings are authoritative; this
// only fills in output services the routing list did not deliver.
func (b *builder) addProcessingOutputFallback() {
	for _, po := range b.procOutputs {
		ref := Ref{KindOutputService, po.os.ID.trimmed()}
		if ref.NativeID == "" {
			continue
		}
		if _, has := b.upstreamOf[ref.NativeID]; has {
			continue
		}
		up, _ := b.outputUpstream(po)
		why := ""
		if !b.has(ref) {
			why = "routing list unavailable; rebuilt from the processing service outputs"
		}
		b.addOutputService(*po.os, nil, up, map[string]any{"source": "processing_outputs"}, why)
	}
}

// outputUpstream finds which profile or processing service feeds the output
// listed in a processing service's outputs[].
func (b *builder) outputUpstream(po procOutput) (upstreamRef, bool) {
	if po.profileID != "" {
		if r, ok := b.profileByName[po.owner.NativeID+"/"+po.profileID]; ok {
			return upstreamRef{ref: r, kind: "processed"}, true
		}
	}
	switch strings.ToLower(po.pipOrMain) {
	case "", "main", "pip":
		return upstreamRef{ref: po.owner, kind: "processed"}, true
	}
	if r, ok := b.procAlias[po.pipOrMain]; ok {
		return upstreamRef{ref: r, kind: "processed"}, true
	}
	if r, ok := b.pipOwner[po.pipOrMain]; ok {
		return upstreamRef{ref: r, kind: "processed"}, true
	}
	return upstreamRef{kind: "processed"}, false
}

// ---- alternates of output services ----------------------------------------------

// addOutputAlternates reads OutputServices/BulkAlternates: the active state of
// the main leg, alternate, backup and merge edges. When the routing list is
// unavailable, it also supplies the output services.
func (b *builder) addOutputAlternates() {
	for _, it := range b.s.outAlts.items {
		a := it.v
		id := a.OutputServiceID.trimmed()
		if id == "" {
			continue
		}
		owner := Ref{KindOutputService, id}
		if !b.has(owner) {
			b.reconstructOutputService(a, it.raw)
		}
		b.linkOutputAlternates(owner, a.AlternateSources)
	}
}

func (b *builder) reconstructOutputService(a outputAlternatesDTO, raw json.RawMessage) {
	os := outputServiceDTO{ID: a.OutputServiceID}
	if a.OutputService != nil {
		os.Name, os.SID = a.OutputService.Name, a.OutputService.SID
		os.OutputTS = &outputTSDTO{ID: a.OutputService.OutputTsID}
	}
	why := "not in the routing list"
	if b.failedKinds[KindOutputService] {
		why = "routing list unavailable; rebuilt from OutputServices/BulkAlternates"
	}
	b.addOutputService(os, raw, upstreamRef{kind: "unknown"}, nil, why)
}

func (b *builder) linkOutputAlternates(owner Ref, alts []alternateSourceDTO) {
	routed := b.upstreamOf[owner.NativeID].ref
	for i, alt := range alts {
		if isVirtualID(alt.SourceServiceID.trimmed()) {
			continue // a virtual alternate has no input: no edge, and nothing unresolved (it is a virtual leg of the group)
		}
		up, ok := b.resolveUpstream(alt.SourceServiceID.trimmed())
		if !ok {
			b.unresolved++
			continue
		}
		active := activeFromState(alt.ActiveState.trimmed())
		main := (routed.NativeID != "" && up == routed) || (routed.NativeID == "" && i == 0)
		kind := EdgeAlternate
		if main {
			kind = EdgeRoutes
		}
		b.edge(up, owner, kind, active, altAttrs(alt, main))
		b.linkBackups(owner, up, alt)
		b.linkMerges(owner, alt)
	}
}

func (b *builder) linkBackups(owner, of Ref, alt alternateSourceDTO) {
	for _, bk := range alt.BackupServices {
		bup, ok := b.resolveUpstream(bk.BackupServiceID.trimmed())
		if !ok {
			b.unresolved++
			continue
		}
		b.edge(bup, owner, EdgeBackup, activeFromState(bk.ActiveState.trimmed()),
			map[string]any{"of": of.NativeID, "alternateSourceId": altID(alt)})
	}
}

func (b *builder) linkMerges(owner Ref, alt alternateSourceDTO) {
	for _, m := range alt.MergedServices {
		mup, ok := b.resolveUpstream(m.MergedServiceID.trimmed())
		if !ok {
			b.unresolved++
			continue
		}
		b.edge(mup, owner, EdgeMerge, nil, map[string]any{"alternateSourceId": altID(alt)})
		for _, mb := range m.BackupServices {
			bup, ok := b.resolveUpstream(mb.MergedBackupServiceID.trimmed())
			if !ok {
				b.unresolved++
				continue
			}
			b.edge(bup, owner, EdgeBackup, activeFromState(mb.ActiveState.trimmed()),
				map[string]any{"of": mup.NativeID, "merged": true})
		}
	}
}

// ---- loop-through TSs ----------------------------------------------------------------

// addTSRoutings maps OutputTSRoutings: a whole input TS passed to a
// loop-through output TS.
func (b *builder) addTSRoutings() {
	for _, it := range b.s.tsRoutings.items {
		r := it.v
		if r.OutputLTTS == nil || r.OutputLTTS.ID.trimmed() == "" {
			continue
		}
		ref := b.addOutputTS(*r.OutputLTTS, subRaw(it.raw, "outputLTTS"), KindOutputLTTS, "")
		srcID := ""
		if r.Source != nil {
			srcID = r.Source.ID.trimmed()
			if !b.has(Ref{KindSource, srcID}) && b.failedKinds[KindSource] {
				if e, ok := b.addSource(*r.Source, nil); ok {
					b.markDetailUnavailable(b.entity(e.Ref()), "Sources list unavailable")
				}
			}
		}
		if e := b.entity(ref); e != nil && srcID != "" {
			e.Attrs["sourceId"] = srcID
		}
		b.edge(Ref{KindSource, srcID}, ref, EdgeTSRoutes, nil, nil)
	}
}
