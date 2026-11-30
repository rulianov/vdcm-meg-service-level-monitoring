package vdcm

import (
	"encoding/json"
	"strconv"
	"strings"
)

// countServices counts, per source and per output TS, how many services the
// stream carries. A stream with more than one service scopes its channel_id
// key by service ID.
func (b *builder) countServices() {
	for _, it := range b.s.inputs.items {
		if src := it.v.Source; src != nil && src.ID.trimmed() != "" {
			b.svcsOfSource[src.ID.trimmed()]++
		}
	}
	seen := map[string]bool{}
	for _, it := range b.s.routings.items {
		os := it.v.OutputService
		if os == nil || os.OutputTS == nil || os.ID.trimmed() == "" || seen[os.ID.trimmed()] {
			continue
		}
		seen[os.ID.trimmed()] = true
		b.svcsOfTS[os.OutputTS.ID.trimmed()]++
	}
}

// ---- input services --------------------------------------------------------------

func (d inputServiceDTO) settings() *svcSettingsDTO {
	switch strings.ToUpper(d.InputType.trimmed()) {
	case "ABR2TS":
		if d.ABR2TS != nil {
			return d.ABR2TS
		}
	case "XGRESS":
		if d.Xgress != nil {
			return d.Xgress
		}
	}
	for _, s := range []*svcSettingsDTO{d.Xgress, d.ABR2TS, d.ASI, d.SDI, d.ISDBT, d.ATSC1, d.DVBT, d.DVBS2} {
		if s != nil {
			return s
		}
	}
	return nil
}

func (b *builder) addInputServices() {
	for _, it := range b.s.inputs.items {
		b.addInputService(it.v, it.raw, false)
	}
}

// addInputService maps one input service. stub is true when it was found
// embedded in another payload because the InputServices list is unavailable.
func (b *builder) addInputService(d inputServiceDTO, raw json.RawMessage, stub bool) Ref {
	ref := Ref{KindInputService, d.ID.trimmed()}
	if ref.NativeID == "" || b.has(ref) {
		return ref
	}
	srcID := ""
	if d.Source != nil {
		srcID = d.Source.ID.trimmed()
		if !b.has(Ref{KindSource, srcID}) && b.failedKinds[KindSource] {
			if e, ok := b.addSource(*d.Source, nil); ok {
				b.markDetailUnavailable(&e, "Sources list unavailable")
				*b.entity(e.Ref()) = e
			}
		}
	}
	f := b.facts[srcID]
	st := d.settings()
	if st == nil {
		st = &svcSettingsDTO{}
	}
	sid := 0
	if st.ServiceID != nil {
		sid = st.ServiceID.int()
	}
	userName, sysName := st.ServiceUserName.trimmed(), st.ServiceSystemName.trimmed()
	e := Entity{Kind: KindInputService, NativeID: ref.NativeID, SwRef: d.SwRef.trimmed(), Raw: raw,
		Name: inputServiceName(userName, sysName), Protocol: f.protocol, Attrs: map[string]any{
			"inputType": d.InputType.trimmed(), "sourceId": srcID,
		}}
	if sid > 0 {
		e.Attrs["serviceId"] = sid
	}
	attrSet(e.Attrs, "serviceUserName", userName)
	attrSet(e.Attrs, "serviceSystemName", sysName)
	attrSet(e.Attrs, "syncId", st.SyncID.trimmed())
	attrSet(e.Attrs, "metricTS", f.metricTS)
	attrSet(e.Attrs, "interface", f.iface)
	attrSet(e.Attrs, "sender", f.sender)
	attrSet(e.Attrs, "sourceProtocol", f.protocol)
	if stub {
		b.markDetailUnavailable(&e, "InputServices list unavailable")
	}
	e.Keys = b.inputServiceKeys(f, srcID, sid, userName, sysName, st.SyncID.trimmed())
	b.add(e)
	b.edge(Ref{KindSource, srcID}, ref, EdgeContains, nil, nil)
	return ref
}

// inputServiceName prefers the operator's service name, but not vDCM's
// default "Program <sid>", which says nothing: then the name the stream
// announces (SDT/VCT) is used.
func inputServiceName(userName, systemName string) string {
	if userName == "" || (systemName != "" && isDefaultProgramName(userName)) {
		return orDefault(systemName, userName)
	}
	return userName
}

func isDefaultProgramName(s string) bool {
	rest, ok := strings.CutPrefix(strings.ToLower(strings.TrimSpace(s)), "program ")
	if !ok || rest == "" {
		return false
	}
	for _, r := range rest {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func (b *builder) inputServiceKeys(f srcFacts, srcID string, sid int, userName, sysName, syncID string) []Key {
	scope := 0
	if b.svcsOfSource[srcID] > 1 {
		scope = sid
	}
	keys := syncIDKey(syncID)
	keys = append(keys, svcIdentKeys(sid, []string{sysName, userName}, DirIn)...)
	keys = append(keys, channelIDKey(f.channelID, b.ph, DirIn, scope)...)
	return keys
}

// ensureInputService returns the input service for an embedded copy, creating
// a stub when the InputServices list is unavailable.
func (b *builder) ensureInputService(d *inputServiceDTO) Ref {
	if d == nil || d.ID.trimmed() == "" {
		return Ref{}
	}
	ref := Ref{KindInputService, d.ID.trimmed()}
	if !b.has(ref) && b.failedKinds[KindInputService] {
		return b.addInputService(*d, nil, true)
	}
	return ref
}

// ---- descrambling --------------------------------------------------------------

// addDescrambling maps descrambled service IDs to the input service they come
// from, so that routings and processing services that name a descrambled
// service are linked to the input service behind it. The edges carry
// descrambled=true. No lab device has descrambling configured; this follows
// the documented model only.
func (b *builder) addDescrambling() {
	for _, it := range b.s.descrambling.items {
		in := it.v.InputService
		if in == nil || in.ID.trimmed() == "" {
			continue
		}
		for _, o := range it.v.Outputs {
			if id := o.DescrambledServiceID.trimmed(); id != "" {
				b.descrambled[id] = b.ensureInputService(in)
			}
		}
	}
}

// ---- processing services ---------------------------------------------------------

// processing families, named after the list they come from.
const (
	famABR      = "abr"
	famABREnc   = "abr_encode"
	famLinearTr = "linear_transcode"
	famLinearEn = "linear_encode"
	famDecode   = "decode"
)

func (b *builder) addProcessing() {
	for _, fam := range []struct {
		l      *listing[processingServiceDTO]
		family string
	}{
		{&b.s.abr, famABR}, {&b.s.abrEncode, famABREnc}, {&b.s.linearTrans, famLinearTr},
		{&b.s.linearEncode, famLinearEn}, {&b.s.decode, famDecode},
	} {
		for _, it := range fam.l.items {
			b.addProcessingService(it.v, it.raw, fam.family)
		}
	}
}

func (b *builder) addProcessingService(d processingServiceDTO, raw json.RawMessage, family string) {
	p := d.Processing
	if p == nil {
		p = &processingDTO{}
	}
	id := orDefault(d.ID.trimmed(), p.ID.trimmed())
	ref := Ref{KindProcessingService, id}
	if id == "" || b.has(ref) {
		return
	}
	userName := ""
	if p.ServiceSetting != nil {
		userName = p.ServiceSetting.UserName.trimmed()
	}
	e := Entity{Kind: KindProcessingService, NativeID: id, SwRef: orDefault(d.SwRef.trimmed(), p.SwRef.trimmed()),
		Name: orDefault(userName, d.Name.trimmed()), Raw: raw,
		Attrs: map[string]any{"family": family, "processingType": p.ProcessingType.trimmed()}}
	attrSet(e.Attrs, "flowName", d.Name.trimmed())
	attrSet(e.Attrs, "userName", userName)
	attrSet(e.Attrs, "usertag", userName)
	attrSet(e.Attrs, "channelId", p.ChannelID.trimmed())
	attrSet(e.Attrs, "externalIdentifier", d.ExternalIdentifier.trimmed())
	if p.ServiceBackup != nil {
		attrSet(e.Attrs, "serviceBackupMode", p.ServiceBackup.Mode.trimmed())
		b.svcPolicy[id] = serviceBackupPolicy(p.ServiceBackup)
	}
	e.Keys = channelIDKey(p.ChannelID.trimmed(), b.ph, DirNone, 0)
	b.registerProcessingIDs(ref, p)
	b.linkProcessingInput(ref, d)
	b.addProfiles(&e, ref, p, raw)
	b.add(e)
	b.edgeProfiles(ref, p)
	switch family {
	case famDecode:
		b.addDecodeOutputs(ref, d, raw, p)
	default:
		for _, o := range d.Outputs {
			if o.OutputService != nil {
				b.procOutputs = append(b.procOutputs, procOutput{owner: ref, profileID: o.VideoProfileID.trimmed(),
					pipOrMain: o.ProcessingServiceID.trimmed(), os: o.OutputService})
			}
		}
	}
}

// registerProcessingIDs records every id that names a processing service. For
// linear services the flow id, processing.id and videoSettings.serviceId are
// the same UUID (V-11); decode processing adds its own serviceId.
func (b *builder) registerProcessingIDs(ref Ref, p *processingDTO) {
	reg := func(id string) {
		if id != "" {
			if b.procAlias == nil {
				b.procAlias = map[string]Ref{}
			}
			b.procAlias[id] = ref
		}
	}
	reg(ref.NativeID)
	reg(p.ID.trimmed())
	reg(p.ServiceID.trimmed())
	if p.VideoSettings != nil && p.VideoSettings.ServiceID.trimmed() != "" && len(p.VideoSettings.Profiles) == 0 {
		reg(p.VideoSettings.ServiceID.trimmed())
	}
	if p.PipSettings != nil && p.PipSettings.ServiceID.trimmed() != "" {
		b.pipOwner[p.PipSettings.ServiceID.trimmed()] = ref
	}
}

// linkProcessingInput adds the edge from the configured input service.
func (b *builder) linkProcessingInput(ref Ref, d processingServiceDTO) {
	var up Ref
	attrs := map[string]any{"role": "main"}
	switch {
	case d.InputService != nil && d.InputService.ID.trimmed() != "":
		up = b.ensureInputService(d.InputService)
	case d.DescrambledService != nil && d.DescrambledService.DescrambledServiceID.trimmed() != "":
		if r, ok := b.descrambled[d.DescrambledService.DescrambledServiceID.trimmed()]; ok {
			up = r
			attrs["descrambled"] = true
		}
	}
	if up.NativeID == "" {
		return
	}
	b.mainInput[ref.NativeID] = up.NativeID
	b.edge(up, ref, EdgeProcesses, nil, attrs)
}

func (b *builder) addProfiles(owner *Entity, ref Ref, p *processingDTO, raw json.RawMessage) {
	if p.VideoSettings == nil {
		return
	}
	raws := rawArrayAt(raw, "processing", "videoSettings", "profiles")
	n := 0
	for i, pr := range p.VideoSettings.Profiles {
		id := orDefault(pr.ServiceID.trimmed(), ref.NativeID+"/"+pr.ProfileID.trimmed())
		if pr.ProfileID.trimmed() == "" && pr.ServiceID.trimmed() == "" {
			continue
		}
		n++
		b.profileOwner[id] = ref
		b.profileByName[ref.NativeID+"/"+pr.ProfileID.trimmed()] = Ref{KindProfile, id}
		pe := b.profileEntity(id, ref, pr)
		if i < len(raws) {
			pe.Raw = raws[i]
		}
		b.add(pe)
	}
	if n > 0 {
		owner.Attrs["profileCount"] = n
	}
}

func (b *builder) profileEntity(id string, owner Ref, pr profileDTO) Entity {
	h, v, kbps := pr.HResolution.int(), pr.VResolution.int(), pr.EsRate.int()
	fr := pr.FrameRate.trimmed()
	e := Entity{Kind: KindProfile, NativeID: id, SwRef: pr.SwRef.trimmed(), Name: pr.ProfileID.trimmed(),
		Attrs: map[string]any{"ownerId": owner.NativeID, "profileId": pr.ProfileID.trimmed()}}
	attrSet(e.Attrs, "codec", pr.Codec.trimmed())
	if h > 0 && v > 0 {
		e.Attrs["hResolution"], e.Attrs["vResolution"] = h, v
		e.Attrs["ladder"] = ladderLabel(h, v, fr, kbps)
	}
	attrSet(e.Attrs, "frameRate", fr)
	if kbps > 0 {
		e.Attrs["esRateKbps"] = kbps
	}
	attrSet(e.Attrs, "rateMode", pr.RateMode.trimmed())
	attrSet(e.Attrs, "h26xProfile", pr.Profile.trimmed())
	attrSet(e.Attrs, "level", pr.Level.trimmed())
	attrSet(e.Attrs, "audioProfiles", []string(pr.AudioProfiles))
	attrSet(e.Attrs, "metricProfileIds", profileMetricIDs(h, v, fr, kbps))
	return e
}

// ladderLabel is "1920x1080p29.97 @ 6000 kbps", the form vDCM puts in the
// names of ABR output services.
func ladderLabel(h, v int, frameRate string, kbps int) string {
	return strconv.Itoa(h) + "x" + strconv.Itoa(v) + "p" + frameRate + " @ " + strconv.Itoa(kbps) + " kbps"
}

func (b *builder) edgeProfiles(owner Ref, p *processingDTO) {
	if p.VideoSettings == nil {
		return
	}
	for _, pr := range p.VideoSettings.Profiles {
		id := orDefault(pr.ServiceID.trimmed(), owner.NativeID+"/"+pr.ProfileID.trimmed())
		b.edge(owner, Ref{KindProfile, id}, EdgeContains, nil, map[string]any{"profileId": pr.ProfileID.trimmed()})
	}
}

// rawArrayAt follows object members of a raw JSON value and returns the array
// at the end of the path.
func rawArrayAt(raw json.RawMessage, keys ...string) []json.RawMessage {
	cur := raw
	for _, k := range keys {
		if cur = subRaw(cur, k); cur == nil {
			return nil
		}
	}
	var out []json.RawMessage
	_ = json.Unmarshal(cur, &out)
	return out
}

// outputRaws splits the outputs[] array of a raw service item.
func outputRaws(raw json.RawMessage) []json.RawMessage {
	var s struct {
		Outputs []json.RawMessage `json:"outputs"`
	}
	if json.Unmarshal(raw, &s) != nil {
		return nil
	}
	return s.Outputs
}

// addDecodeOutputs maps the outputs[] of a decode service. A decode chain has
// no output service and no output TS (confirmed on the lab decoder), so each
// decode output is a delivery point of its own, fed by the decode processing.
func (b *builder) addDecodeOutputs(owner Ref, d processingServiceDTO, raw json.RawMessage, p *processingDTO) {
	raws := outputRaws(raw)
	for i, o := range d.Outputs {
		id := o.ID.trimmed()
		if id == "" {
			continue
		}
		e := Entity{Kind: KindDecodeOutput, NativeID: id, SwRef: o.SwRef.trimmed(),
			Name: orDefault(o.UserName.trimmed(), o.Interface.trimmed()), Protocol: decodeOutputProtocol(o.OutputType.trimmed()),
			Attrs: map[string]any{"processingId": owner.NativeID}}
		if i < len(raws) {
			e.Raw = raws[i]
		}
		attrSet(e.Attrs, "interface", o.Interface.trimmed())
		attrSet(e.Attrs, "outputType", o.OutputType.trimmed())
		attrSet(e.Attrs, "streaming", o.Streaming.trimmed())
		attrSet(e.Attrs, "channelId", o.ChannelID.trimmed())
		attrSet(e.Attrs, "nmosUUID", o.NmosUUID.trimmed())
		e.Keys = channelIDKey(o.ChannelID.trimmed(), b.ph, DirOut, 0)
		b.add(e)
		b.edge(owner, Ref{KindDecodeOutput, id}, EdgeProcesses, nil, map[string]any{"role": "decode_output"})
	}
}

// ---- alternates of processing services ---------------------------------------------

// processingFamilyOf maps the processingType of BulkAlternates to a family.
func processingFamilyOf(t string) string {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "transcoding", "audioonlytranscoding", "transcode":
		return famLinearTr
	case "encoding", "audioonlyencoding", "encode":
		return famLinearEn
	case "multirestranscoding":
		return famABR
	case "multiresencoding":
		return famABREnc
	case "decoding", "decode":
		return famDecode
	}
	return ""
}

// addProcessingAlternates reads ProcessingServices/BulkAlternates. It supplies
// the active state of each input leg, the alternate and backup edges, and, for
// processing services whose list failed, the services themselves (ID, name,
// type and input), marked detailUnavailable.
func (b *builder) addProcessingAlternates() {
	for _, it := range b.s.procAlts.items {
		a := it.v
		id := a.ProcessingServiceID.trimmed()
		if id == "" {
			continue
		}
		ref, ok := b.procAlias[id]
		if !ok {
			ref = b.reconstructProcessing(a, it.raw)
		}
		b.linkAlternates(ref, a.AlternateSources)
	}
}

func (b *builder) reconstructProcessing(a processingAlternatesDTO, raw json.RawMessage) Ref {
	id := a.ProcessingServiceID.trimmed()
	ref := Ref{KindProcessingService, id}
	name := ""
	var sid *num
	if a.ProcessingService != nil {
		name, sid = a.ProcessingService.Name.trimmed(), a.ProcessingService.SID
	}
	e := Entity{Kind: KindProcessingService, NativeID: id, Name: name, Raw: raw,
		Attrs: map[string]any{"processingType": a.ProcessingType.trimmed(), "bulkProcessingType": a.ProcessingType.trimmed()}}
	attrSet(e.Attrs, "family", processingFamilyOf(a.ProcessingType.trimmed()))
	attrSet(e.Attrs, "userName", name)
	attrSet(e.Attrs, "usertag", name)
	if sid != nil {
		e.Attrs["sid"] = sid.int()
	}
	reason := "not in any processing list"
	if b.processingListsFailed() {
		reason = "processing list unavailable; rebuilt from ProcessingServices/BulkAlternates"
	}
	b.markDetailUnavailable(&e, reason)
	b.add(e)
	if b.procAlias == nil {
		b.procAlias = map[string]Ref{}
	}
	b.procAlias[id] = ref
	return ref
}

// linkAlternates adds the input edges of a processing service from its
// alternateSources. The configured input (or, without it, the first entry) is
// the main leg and uses the processes edge; the others are alternates. Backups
// of any entry are backup edges.
func (b *builder) linkAlternates(owner Ref, alts []alternateSourceDTO) {
	main := b.mainInput[owner.NativeID]
	for i, alt := range alts {
		srcID := alt.SourceServiceID.trimmed()
		if isVirtualID(srcID) {
			continue // a virtual alternate has no input: no edge, and nothing unresolved (it is a virtual leg of the group)
		}
		up, ok := b.resolveUpstream(srcID)
		if !ok {
			b.unresolved++
			continue
		}
		isMain := srcID == main || (main == "" && i == 0)
		kind := EdgeAlternate
		if isMain {
			kind = EdgeProcesses
		}
		b.edge(up, owner, kind, activeFromState(alt.ActiveState.trimmed()), altAttrs(alt, isMain))
		for _, bk := range alt.BackupServices {
			bup, ok := b.resolveUpstream(bk.BackupServiceID.trimmed())
			if !ok {
				b.unresolved++
				continue
			}
			b.edge(bup, owner, EdgeBackup, activeFromState(bk.ActiveState.trimmed()),
				map[string]any{"of": up.NativeID, "alternateSourceId": altID(alt)})
		}
	}
}

func altID(a alternateSourceDTO) int {
	if a.AlternateSourceID == nil {
		return -1
	}
	return a.AlternateSourceID.int()
}

func altAttrs(a alternateSourceDTO, main bool) map[string]any {
	m := map[string]any{"alternateSourceId": altID(a)}
	if main {
		m["role"] = "main"
	}
	attrSet(m, "alternateSourceName", a.AlternateSourceName.trimmed())
	return m
}

// resolveUpstream finds the entity an alternate, backup or merged service ID
// names: an input service, a descrambled service (mapped to its input
// service), an ABR profile or a processing service.
func (b *builder) resolveUpstream(id string) (Ref, bool) {
	if id == "" || id == zeroUUID {
		return Ref{}, false
	}
	if r := (Ref{KindInputService, id}); b.has(r) {
		return r, true
	}
	if r, ok := b.descrambled[id]; ok {
		return r, true
	}
	if _, ok := b.profileOwner[id]; ok {
		return Ref{KindProfile, id}, true
	}
	if r, ok := b.procAlias[id]; ok {
		return r, true
	}
	if r, ok := b.pipOwner[id]; ok {
		return r, true
	}
	if b.failedKinds[KindInputService] {
		// The InputServices list is unavailable; the ID can only be an input
		// service (or one of the kinds resolved above).
		return Ref{KindInputService, id}, true
	}
	return Ref{}, false
}

const zeroUUID = "00000000-0000-0000-0000-000000000000"
