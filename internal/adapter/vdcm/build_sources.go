package vdcm

import (
	"encoding/json"
	"strings"

	"vdcm-monitor/internal/netendpoint"
)

// srcFacts are the facts about a source that services, outputs and edges
// need. They are kept beside the entity so that nothing re-parses Attrs.
type srcFacts struct {
	inputType string
	protocol  string
	metricTS  string
	iface     string
	vlan      int
	sender    string
	channelID string
	name      string
	// urlLegs are the distinct URLs that are set on an ABR2TS HTTP source (ABR_Url, backupUrl, secondaryMainUrl,
	// secondaryBackupUrl, in that order), as the legs of its input_url group. Empty when fewer than two are set.
	urlLegs []urlLeg
}

// urlLeg is one URL of an input_url group: the leg sub and the URL as it may be shown (displayURL: no user information,
// query values masked). The real URL never leaves the builder.
type urlLeg struct {
	sub, name string
}

// urlSlots are the URL settings of an ABR2TS source, in order, with the leg sub of each.
var urlSlots = [...]string{"url:main", "url:backup", "url:secondary_main", "url:secondary_backup"}

// urlLegsOf lists the URLs of an input_url group: a URL is a leg only when it is set and is not the same URL (normalised,
// query included) as an earlier one, so that the number of legs is the number of distinct URLs. urls is in the order of
// urlSlots. Fewer than two legs is no group (nothing to switch between): nil.
func urlLegsOf(urls [len(urlSlots)]string) []urlLeg {
	var legs []urlLeg
	seen := map[string]bool{}
	for i, u := range urls {
		u = strings.TrimSpace(u)
		if u == "" {
			continue
		}
		key := u
		if norm, ok := normalizeURL(u); ok {
			key = norm
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		legs = append(legs, urlLeg{sub: urlSlots[i], name: displayURL(u)})
	}
	if len(legs) < 2 {
		return nil
	}
	return legs
}

func (b *builder) indexSRT() {
	for _, it := range b.s.srt.items {
		if id := it.v.SourceID.trimmed(); id != "" {
			b.srtOverlay[id] = it.v
		}
	}
}

// addSources maps the Sources list.
func (b *builder) addSources() {
	for _, it := range b.s.sources.items {
		b.addSource(it.v, it.raw)
	}
}

// addSource maps one source and stores it. It is also used for sources found
// embedded in other payloads when the Sources list itself failed.
func (b *builder) addSource(d sourceDTO, raw json.RawMessage) (Entity, bool) {
	e, f := b.mapSource(d, raw)
	if !b.add(e) {
		return e, false
	}
	b.facts[e.NativeID] = f
	return e, true
}

// mapSource builds the source entity of any input type.
func (b *builder) mapSource(d sourceDTO, raw json.RawMessage) (Entity, srcFacts) {
	t := strings.ToUpper(d.InputType.trimmed())
	e := Entity{Kind: KindSource, NativeID: d.ID.trimmed(), SwRef: d.SwRef.trimmed(), Raw: raw,
		Attrs: map[string]any{"inputType": d.InputType.trimmed()}}
	f := srcFacts{inputType: t, protocol: sourceProtocol(t, "", "")}
	switch t {
	case "XGRESS":
		b.mapXgressSource(&e, &f, d.Xgress)
	case "SRT":
		b.mapSRTSource(&e, &f, d)
	case "RIST":
		b.mapRISTSource(&e, &f, d.RIST)
	case "ZIXI":
		b.mapZixiSource(&e, &f, d.Zixi)
	case "ABR2TS":
		b.mapABR2TSSource(&e, &f, d.ABR2TS)
	case "TSFILE":
		b.mapTSFileSource(&e, &f, d.TSFile)
	default:
		b.mapOtherSource(&e, &f, otherSettings(d, t))
	}
	e.Protocol = f.protocol
	if e.Name == "" {
		e.Name = f.name
		e.Attrs["nameSource"] = "generated"
	}
	attrSet(e.Attrs, "protocol", f.protocol)
	attrSet(e.Attrs, "metricTS", f.metricTS)
	return e, f
}

// otherSettings picks the generic settings block for the non-IP source types.
func otherSettings(d sourceDTO, t string) *otherSourceDTO {
	switch t {
	case "ASI":
		return d.ASI
	case "SDI":
		return d.SDI
	case "ST2022-6":
		return d.ST20226
	case "ST2110":
		return d.ST2110
	case "NDI":
		return d.NDI
	case "ISDB-T":
		return d.ISDBT
	case "ATSC1":
		return d.ATSC1
	case "ATSC3":
		return d.ATSC3
	case "DVB-T":
		return d.DVBT
	case "DVB-S2":
		return d.DVBS2
	}
	for _, o := range []*otherSourceDTO{d.ASI, d.SDI, d.ST20226, d.ST2110, d.NDI, d.ISDBT, d.ATSC1, d.ATSC3, d.DVBT, d.DVBS2} {
		if o != nil {
			return o
		}
	}
	return nil
}

// srcCommon is what every source settings block shares.
type srcCommon struct {
	tags      strList
	channelID str
	tsid      *num
	onid      *num
	tsBackup  *tsBackupDTO
}

// applyCommon stores the shared attributes and returns the channel_id and
// ts_ident keys.
func (b *builder) applyCommon(e *Entity, f *srcFacts, c srcCommon) []Key {
	ch := c.channelID.trimmed()
	f.channelID = ch
	attrSet(e.Attrs, "channelId", ch)
	attrSet(e.Attrs, "tags", []string(c.tags))
	if c.tsid != nil {
		e.Attrs["TSID"] = c.tsid.int64()
	}
	if c.onid != nil {
		e.Attrs["ONID"] = c.onid.int64()
	}
	if c.tsBackup != nil {
		attrSet(e.Attrs, "tsBackupMode", c.tsBackup.Mode.trimmed())
		e.Attrs["activeBackupTS"] = c.tsBackup.activeIdx()
	}
	keys := channelIDKey(ch, b.ph, DirIn, 0)
	return append(keys, tsIdentKey(optInt(c.onid), optInt(c.tsid), DirIn)...)
}

func (b *builder) mapXgressSource(e *Entity, f *srcFacts, x *xgressSourceDTO) {
	if x == nil {
		x = &xgressSourceDTO{}
	}
	f.iface, f.vlan = x.Interface.trimmed(), x.VlanID.int()
	ip, port := x.TargetIP.trimmed(), x.TargetUDP.int()
	f.metricTS = metricTSLabel(false, ip, port)
	senders := udpSenders(x.SourceIP.trimmed(), x.SourceIPs)
	f.sender = strings.Join(senders, ",")
	f.name = joinLabel(streamLabel(ip, port), "("+f.iface+")")
	e.Attrs["interface"] = f.iface
	e.Attrs["vlanId"] = f.vlan
	attrSet(e.Attrs, "targetIp", ip)
	e.Attrs["targetUdp"] = port
	attrSet(e.Attrs, "sender", f.sender)
	attrSet(e.Attrs, "tsStandard", x.TSStandard.trimmed())
	attrSet(e.Attrs, "sptsRoutingMode", x.SptsRoutingMode.trimmed())
	ep := udpEndpoint{Interface: f.iface, VLAN: f.vlan, Group: ip, Port: port, Senders: senders, Dir: DirIn}
	keys := udpKeys(ep, b.ifs)
	mode, back := decodeXgressHitless(x.HitlessMerge)
	attrSet(e.Attrs, "hitlessMerge", mode)
	if strings.EqualFold(mode, "OtherIP_UDP") && !isUnsetAddr(back.TargetIP.trimmed()) {
		bk := ep
		bk.Group = back.TargetIP.trimmed()
		bk.Senders = udpSenders(back.SourceIP.trimmed(), nil)
		for _, k := range udpKeys(bk, b.ifs) {
			k.Attrs = withAttr(k.Attrs, "leg", "backup")
			keys = append(keys, k)
		}
	}
	keys = append(keys, b.applyCommon(e, f, srcCommon{x.Tags, x.ChannelID, x.TSID, x.ONID, x.TSBackup})...)
	e.Keys = dedupeKeys(keys)
}

// streamLabel renders "ip:port", or "unicast :port" without a group.
func streamLabel(ip string, port int) string {
	if isUnsetAddr(ip) {
		return "unicast " + metricTSLabel(true, "", port)
	}
	return metricTSLabel(false, ip, port)
}

type hitlessSocket struct {
	SourceIP str `json:"sourceIp"`
	TargetIP str `json:"targetIp"`
}

// decodeXgressHitless reads xgressSettings.hitlessMerge, an object of mode and
// backupSocket. Any other shape yields no mode.
func decodeXgressHitless(raw json.RawMessage) (string, hitlessSocket) {
	var h struct {
		Mode         str           `json:"mode"`
		BackupSocket hitlessSocket `json:"backupSocket"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &h) != nil {
		return "", hitlessSocket{}
	}
	return h.Mode.trimmed(), h.BackupSocket
}

func withAttr(m map[string]string, k, v string) map[string]string {
	if m == nil {
		m = map[string]string{}
	}
	m[k] = v
	return m
}

func (b *builder) mapSRTSource(e *Entity, f *srcFacts, d sourceDTO) {
	x := d.SRT
	if x == nil {
		x = &srtSourceDTO{}
	}
	if o, ok := b.srtOverlay[e.NativeID]; ok && x.Source.SourceIP.trimmed() == "" && x.Source.ReceptionPort.int() == 0 {
		x.Source = o.SRTSettings.Source
		if x.Mode == "" {
			x.Mode = o.SRTSettings.Mode
		}
		if x.StreamID == "" {
			x.StreamID = o.SRTSettings.StreamID
		}
	}
	port := x.TargetUDP.int()
	f.metricTS = metricTSLabel(true, "", port)
	mode := orDefault(x.Mode.trimmed(), "Listener")
	s := x.Source
	f.name = joinLabel("SRT", strings.ToLower(mode), srtPeerLabel(mode, s))
	e.Attrs["mode"] = mode
	e.Attrs["targetUdp"] = port
	attrSet(e.Attrs, "sourceIp", s.SourceIP.trimmed())
	if s.SourceUDP.int() > 0 {
		e.Attrs["sourceUdp"] = s.SourceUDP.int()
	}
	if s.ReceptionPort.int() > 0 {
		e.Attrs["receptionPort"] = s.ReceptionPort.int()
	}
	attrSet(e.Attrs, "interface", s.Interface.trimmed())
	f.iface = s.Interface.trimmed()
	e.Attrs["vlanId"] = s.VlanID.int()
	attrSet(e.Attrs, "streamId", x.StreamID.trimmed())
	attrSet(e.Attrs, "receiveMode", x.ReceiveMode.trimmed())
	attrSet(e.Attrs, "receiveState", x.ReceiveState.trimmed())
	attrSet(e.Attrs, "hitlessMerge", x.HitlessMerge.trimmed())
	ep := peerEndpoint{Type: KeySRT, Mode: mode, RemoteHost: s.SourceIP.trimmed(), RemotePort: s.SourceUDP.int(),
		LocalPort: s.ReceptionPort.int(), Interface: s.Interface.trimmed(), VLAN: s.VlanID.int(),
		IPOverrule: s.SourceIPOverule.trimmed(), StreamID: x.StreamID.trimmed(), Dir: DirIn}
	keys := peerKeys(ep, b.ifs, b.opts.Resolve)
	var backup *netendpoint.Facts
	if bs := x.BackupStream; bs != nil && strings.EqualFold(x.HitlessMerge.trimmed(), "Enabled") {
		bk := ep
		bk.Mode, bk.RemoteHost, bk.RemotePort = orDefault(bs.Mode.trimmed(), mode), bs.Source.SourceIP.trimmed(), bs.Source.SourceUDP.int()
		bk.LocalPort, bk.Interface, bk.VLAN = bs.Source.ReceptionPort.int(), bs.Source.Interface.trimmed(), bs.Source.VlanID.int()
		bk.IPOverrule, bk.StreamID, bk.Leg = bs.Source.SourceIPOverule.trimmed(), bs.StreamID.trimmed(), "backup"
		keys = append(keys, peerKeys(bk, b.ifs, b.opts.Resolve)...)
		f := b.peerLegFacts(bk, "SRT")
		backup = &f
	}
	b.setNetEndpoint(e, b.peerLegFacts(ep, "SRT"), backup, "")
	keys = append(keys, b.applyCommon(e, f, srcCommon{x.Tags, x.ChannelID, x.TSID, x.ONID, x.TSBackup})...)
	e.Keys = dedupeKeys(keys)
}

func srtPeerLabel(mode string, s srtEndpointDTO) string {
	if strings.EqualFold(mode, "listener") {
		return metricTSLabel(true, "", s.ReceptionPort.int())
	}
	return hostPort(s.SourceIP.trimmed(), s.SourceUDP.int())
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

func (b *builder) mapRISTSource(e *Entity, f *srcFacts, x *ristSourceDTO) {
	if x == nil {
		x = &ristSourceDTO{}
	}
	port := x.TargetUDP.int()
	f.metricTS = metricTSLabel(true, "", port)
	mode := orDefault(x.Mode.trimmed(), "Listener")
	s := x.Source
	f.name = joinLabel("RIST", strings.ToLower(mode), srtPeerLabel(mode, srtEndpointDTO{SourceIP: s.SourceIP, SourceUDP: s.SourceUDP, ReceptionPort: s.ReceptionPort}))
	e.Attrs["mode"] = mode
	e.Attrs["targetUdp"] = port
	attrSet(e.Attrs, "profile", x.Profile.trimmed())
	attrSet(e.Attrs, "sourceIp", s.SourceIP.trimmed())
	if s.SourceUDP.int() > 0 {
		e.Attrs["sourceUdp"] = s.SourceUDP.int()
	}
	if s.ReceptionPort.int() > 0 {
		e.Attrs["receptionPort"] = s.ReceptionPort.int()
	}
	attrSet(e.Attrs, "interface", s.Interface.trimmed())
	f.iface = s.Interface.trimmed()
	attrSet(e.Attrs, "receiveMode", x.ReceiveMode.trimmed())
	attrSet(e.Attrs, "receiveState", x.ReceiveState.trimmed())
	attrSet(e.Attrs, "hitlessMerge", x.HitlessMerge.trimmed())
	ep := peerEndpoint{Type: KeyRIST, Mode: mode, RemoteHost: s.SourceIP.trimmed(), RemotePort: s.SourceUDP.int(),
		LocalPort: s.ReceptionPort.int(), Interface: s.Interface.trimmed(), Dir: DirIn}
	keys := peerKeys(ep, b.ifs, b.opts.Resolve)
	var backup *netendpoint.Facts
	if bs := x.BackupStream; bs != nil && strings.EqualFold(x.HitlessMerge.trimmed(), "Enabled") {
		bk := ep
		bk.Mode, bk.RemoteHost, bk.RemotePort = orDefault(bs.Mode.trimmed(), mode), bs.Source.SourceIP.trimmed(), bs.Source.SourceUDP.int()
		bk.LocalPort, bk.Interface, bk.Leg = bs.Source.ReceptionPort.int(), bs.Source.Interface.trimmed(), "backup"
		keys = append(keys, peerKeys(bk, b.ifs, b.opts.Resolve)...)
		f := b.peerLegFacts(bk, "RIST")
		backup = &f
	}
	b.setNetEndpoint(e, b.peerLegFacts(ep, "RIST"), backup, x.Profile.trimmed())
	keys = append(keys, b.applyCommon(e, f, srcCommon{x.Tags, x.ChannelID, x.TSID, x.ONID, x.TSBackup})...)
	e.Keys = dedupeKeys(keys)
}

func (b *builder) mapZixiSource(e *Entity, f *srcFacts, x *zixiSourceDTO) {
	if x == nil {
		x = &zixiSourceDTO{}
	}
	f.metricTS = metricTSLabel(true, "", x.TargetUDP.int())
	s := x.Source
	f.name = joinLabel("ZIXI", s.StreamName.trimmed())
	e.Name = s.StreamName.trimmed()
	if e.Name != "" {
		e.Attrs["nameSource"] = "device"
	}
	e.Attrs["targetUdp"] = x.TargetUDP.int()
	attrSet(e.Attrs, "streamType", x.StreamType.trimmed())
	attrSet(e.Attrs, "streamName", s.StreamName.trimmed())
	attrSet(e.Attrs, "sourceIp", s.SourceIP.trimmed())
	attrSet(e.Attrs, "altSourceIps", []string(s.AltSourceIPs))
	attrSet(e.Attrs, "interface", s.Interface.trimmed())
	f.iface = s.Interface.trimmed()
	b.setNetEndpoint(e, netendpoint.Facts{Protocol: "ZIXI", Dir: netendpoint.In, Host: s.SourceIP.trimmed(), RemotePort: s.SourceUDP.int()}, nil, "")
	keys := zixiKeys(s.StreamName.trimmed(), s.SourceIP.trimmed(), s.SourceUDP.int(), DirIn)
	for _, alt := range s.AltSourceIPs {
		keys = append(keys, zixiKeys(s.StreamName.trimmed(), alt, s.SourceUDP.int(), DirIn)[1:]...)
	}
	keys = append(keys, b.applyCommon(e, f, srcCommon{x.Tags, x.ChannelID, x.TSID, x.ONID, x.TSBackup})...)
	e.Keys = dedupeKeys(keys)
}

func (b *builder) mapABR2TSSource(e *Entity, f *srcFacts, x *abr2tsSourceDTO) {
	if x == nil {
		x = &abr2tsSourceDTO{}
	}
	proto := strings.ToUpper(x.Protocol.trimmed())
	f.protocol = abr2tsProtocol(proto, x.ABRURL.trimmed())
	f.metricTS = metricTSLabel(true, "", x.TargetUDP.int())
	f.name = joinLabel(f.protocol, hostLabel(x.ABRURL.trimmed()))
	f.iface = x.Interface.trimmed()
	e.Attrs["targetUdp"] = x.TargetUDP.int()
	attrSet(e.Attrs, "abrProtocol", proto)
	attrSet(e.Attrs, "url", displayURL(x.ABRURL.trimmed())) // the query values are masked: a signed CDN URL carries its token there
	attrSet(e.Attrs, "receiveMode", x.ReceiveMode.trimmed())
	attrSet(e.Attrs, "receiveState", x.ReceiveState.trimmed())
	attrSet(e.Attrs, "interface", f.iface)
	if proto != abrProtoRTMPPull && proto != abrProtoRTMPAccept {
		f.urlLegs = urlLegsOf([len(urlSlots)]string{x.ABRURL.trimmed(), x.BackupURL.trimmed(), x.SecondaryMainURL.trimmed(), x.SecondaryBackupURL.trimmed()})
	}
	var keys []Key
	switch proto {
	case abrProtoTSOverHTTP:
		keys = httpTSSourceKeys(x.ABRURL.trimmed(), x.BackupURL.trimmed(), x.SecondaryMainURL.trimmed(), x.SecondaryBackupURL.trimmed())
	case abrProtoRTMPPull:
		keys = rtmpSourceKeys(x.ABRURL.trimmed(), "")
	case abrProtoRTMPAccept:
		keys = rtmpSourceKeys("", x.StreamKey.trimmed())
	default:
		keys = abrURLSourceKeys(x.ABRURL.trimmed())
		for _, u := range []string{x.BackupURL.trimmed(), x.SecondaryMainURL.trimmed(), x.SecondaryBackupURL.trimmed()} {
			keys = append(keys, abrURLSourceKeys(u)...)
		}
	}
	keys = append(keys, b.applyCommon(e, f, srcCommon{x.Tags, x.ChannelID, x.TSID, x.ONID, x.TSBackup})...)
	e.Keys = dedupeKeys(keys)
}

func (b *builder) mapTSFileSource(e *Entity, f *srcFacts, x *tsfileSourceDTO) {
	if x == nil {
		x = &tsfileSourceDTO{}
	}
	f.metricTS = metricTSLabel(true, "", x.TargetUDP.int())
	e.Name = x.Source.FileName.trimmed()
	f.name = joinLabel("TSFILE", e.Name)
	if e.Name != "" {
		e.Attrs["nameSource"] = "device"
	}
	e.Attrs["targetUdp"] = x.TargetUDP.int()
	attrSet(e.Attrs, "fileName", x.Source.FileName.trimmed())
	e.Attrs["streaming"] = bool(x.Source.Streaming)
	e.Keys = dedupeKeys(b.applyCommon(e, f, srcCommon{x.Tags, x.ChannelID, x.TSID, x.ONID, nil}))
}

func (b *builder) mapOtherSource(e *Entity, f *srcFacts, x *otherSourceDTO) {
	if x == nil {
		x = &otherSourceDTO{}
	}
	f.iface = x.Interface.trimmed()
	switch {
	case x.TargetUDP != nil:
		f.metricTS = metricTSLabel(localSourceType(f.inputType), x.TargetIP.trimmed(), x.TargetUDP.int())
		e.Attrs["targetUdp"] = x.TargetUDP.int()
	}
	attrSet(e.Attrs, "interface", f.iface)
	attrSet(e.Attrs, "targetIp", x.TargetIP.trimmed())
	if x.Frequency > 0 {
		e.Attrs["frequency"] = x.Frequency.int64()
	}
	for _, n := range []string{x.UserName.trimmed(), x.StreamName.trimmed()} {
		if n != "" && e.Name == "" {
			e.Name = n
			e.Attrs["nameSource"] = "device"
		}
	}
	f.name = joinLabel(f.inputType, f.iface, x.UserName.trimmed(), x.StreamName.trimmed())
	e.Keys = dedupeKeys(b.applyCommon(e, f, srcCommon{x.Tags, x.ChannelID, x.TSID, x.ONID, x.TSBackup}))
}

// stripUserinfo removes credentials from a URL kept as an attribute.
func stripUserinfo(raw string) string {
	if norm, ok := normalizeURL(raw); ok {
		return norm
	}
	return raw
}

// addTSBackup reads Sources/Backup: ts_backup edges and the attributes that
// mark main and backup sources.
func (b *builder) addTSBackup() {
	mains := map[string]bool{}
	for _, it := range b.s.backup.items {
		if id := it.v.SourceID.trimmed(); id != "" && len(it.v.TSBackup.BackupTSs) > 0 {
			mains[id] = true
		}
	}
	for _, it := range b.s.backup.items {
		mainID := it.v.SourceID.trimmed()
		tb := it.v.TSBackup
		if mainID == "" || len(tb.BackupTSs) == 0 {
			continue
		}
		main := Ref{KindSource, mainID}
		active := tb.activeIdx()
		if e := b.entity(main); e != nil {
			e.Attrs["tsBackupMode"] = tb.Mode.trimmed()
			e.Attrs["activeBackupTS"] = active
			e.Attrs["backupCount"] = len(tb.BackupTSs)
		}
		for i, bk := range tb.BackupTSs {
			bid := bk.ID.trimmed()
			if bid == "" {
				continue
			}
			if !b.has(Ref{KindSource, bid}) && bk.InputType.trimmed() != "" {
				b.addSource(bk, nil)
			}
			if e := b.entity(Ref{KindSource, bid}); e != nil {
				e.Attrs["backupOf"] = mainID
				e.Attrs["backupIndex"] = i + 1
				if !mains[bid] {
					// The backup's own tsBackup block is its unused default (a620446a said NonRevertive while the
					// edge said Floating): the main's group is the only statement of the mode.
					delete(e.Attrs, "tsBackupMode")
					delete(e.Attrs, "activeBackupTS")
				}
			}
			b.edge(main, Ref{KindSource, bid}, EdgeTSBackup, boolPtr(active == i+1),
				map[string]any{"index": i + 1, "mode": tb.Mode.trimmed(), "activation": tb.BackupActivationMode.trimmed()})
		}
	}
}
