package vdcm

import (
	"encoding/json"
	"strings"
)

// arrayRaws splits the array member key of a raw JSON object.
func arrayRaws(raw json.RawMessage, key string) []json.RawMessage {
	var out []json.RawMessage
	if sub := subRaw(raw, key); sub != nil {
		_ = json.Unmarshal(sub, &out)
	}
	return out
}

// addPackagers maps packagers, their formats and the output TSs they read.
// The packager reads its input streams from output SPTSs through
// ats[].outputTSId; an empty or all-zero id falls back to outputTSName.
func (b *builder) addPackagers() {
	for _, it := range b.s.outputTSs.items {
		if n := it.v.Name.trimmed(); n != "" {
			b.outputTSByName[n] = it.v.ID.trimmed()
		}
	}
	for _, it := range b.s.packagers.items {
		b.addPackager(it.v, it.raw)
	}
}

func (b *builder) addPackager(p packagerDTO, raw json.RawMessage) {
	ref := Ref{KindPackager, p.ID.trimmed()}
	if ref.NativeID == "" || b.has(ref) {
		return
	}
	e := Entity{Kind: KindPackager, NativeID: ref.NativeID, SwRef: p.SwRef.trimmed(), Name: p.Name.trimmed(), Raw: raw,
		Attrs: map[string]any{"groupId": p.Name.trimmed(), "inputStreamCount": len(p.ATS), "formatCount": len(p.Formats),
			"blocks": []string{"packaging"}}}
	attrSet(e.Attrs, "interface", p.Interface.trimmed())
	attrSet(e.Attrs, "packagerType", p.Type.trimmed())
	attrSet(e.Attrs, "processingMode", p.ProcessingMode.trimmed())
	attrSet(e.Attrs, "segmentationBoundaries", p.SegmentationBoundary.trimmed())
	if h := p.HighAvailability; h != nil {
		attrSet(e.Attrs, "haMode", h.Mode.trimmed())
		attrSet(e.Attrs, "synchronizationId", h.ID.trimmed())
	}
	b.add(e)
	for _, a := range p.ATS {
		if tsID := b.packagedTSID(a); tsID != "" {
			b.packagedTS[tsID] = true
			b.edge(ref, Ref{KindOutputTS, tsID}, EdgePackages, nil,
				map[string]any{"inputStream": a.Name.trimmed(), "inputStreamId": a.ID.trimmed()})
		}
	}
	raws := arrayRaws(raw, "formats")
	for i, f := range p.Formats {
		var fr json.RawMessage
		if i < len(raws) {
			fr = raws[i]
		}
		b.addPackagerFormat(ref, p, f, fr)
	}
}

// packagedTSID resolves the output TS an input stream reads.
func (b *builder) packagedTSID(a packagerATSDTO) string {
	if id := a.OutputTSID.trimmed(); id != "" && id != zeroUUID {
		return id
	}
	if n := a.OutputTSName.trimmed(); n != "" {
		return b.outputTSByName[n]
	}
	return ""
}

// formatBody picks the settings block that matches the format type.
func (f packagerFormatDTO) body() *packagerFormatBodyDTO {
	switch strings.ToUpper(f.Type.trimmed()) {
	case "HLS":
		if f.HLS != nil {
			return f.HLS
		}
	case "HLS_MP4":
		if f.HLSMP4 != nil {
			return f.HLSMP4
		}
	case "DASH_ISO":
		if f.DashISO != nil {
			return f.DashISO
		}
	case "CMAF":
		if f.CMAF != nil {
			return f.CMAF
		}
	}
	for _, x := range []*packagerFormatBodyDTO{f.HLS, f.HLSMP4, f.DashISO, f.HSS, f.CIF, f.CMAF} {
		if x != nil {
			return x
		}
	}
	return nil
}

// presentationExts lists presentation names with the manifest extension they
// are published under.
type presentation struct {
	name string
	ext  string
}

func (f packagerFormatDTO) presentations() []presentation {
	body := f.body()
	if body == nil {
		return nil
	}
	var out []presentation
	add := func(list []packagerPresentationDTO, ext string) {
		for _, p := range list {
			if n := p.Name.trimmed(); n != "" {
				out = append(out, presentation{n, ext})
			}
		}
	}
	switch strings.ToUpper(f.Type.trimmed()) {
	case "DASH_ISO":
		add(body.Presentations, ".mpd")
	case "HLS", "HLS_MP4":
		add(body.Presentations, ".m3u8")
	case "CMAF":
		add(body.DashPresentations, ".mpd")
		add(body.HLSPresentations, ".m3u8")
	default:
		add(body.Presentations, "")
	}
	return out
}

// publishState normalises the publish enum: "Auto_Paused" becomes "auto_paused".
func publishState(s string) string { return strings.ToLower(strings.TrimSpace(s)) }

func (b *builder) addPackagerFormat(pkg Ref, p packagerDTO, f packagerFormatDTO, raw json.RawMessage) {
	id := f.ID.trimmed()
	if id == "" {
		return
	}
	proto := formatProtocol(f.Type.trimmed())
	e := Entity{Kind: KindPackagerFormat, NativeID: id, Name: joinLabel(p.Name.trimmed(), proto), Protocol: proto, Raw: raw,
		Attrs: map[string]any{"packagerId": pkg.NativeID, "formatType": f.Type.trimmed(), "publish": f.Publish.trimmed(),
			"publishState": publishState(f.Publish.trimmed())}}
	pres := f.presentations()
	var names []string
	for _, p := range pres {
		names = appendUnique(names, p.name)
	}
	attrSet(e.Attrs, "presentations", names)
	var pub, store []string
	if body := f.body(); body != nil {
		for _, s := range body.Servers {
			if u := stripUserinfo(s.PublishingURL.trimmed()); u != "" {
				pub = appendUnique(pub, u)
			}
			if u := stripUserinfo(s.StorageURL.trimmed()); u != "" {
				store = appendUnique(store, u)
			}
		}
		for _, s := range body.Servers {
			for _, pr := range pres {
				e.Keys = append(e.Keys, abrURLPublishKeys(s.PublishingURL.trimmed(), pr.name, pr.ext)...)
			}
		}
	}
	attrSet(e.Attrs, "publishingUrls", pub)
	attrSet(e.Attrs, "storageUrls", store)
	e.Keys = dedupeKeys(e.Keys)
	b.add(e)
	b.edge(pkg, e.Ref(), EdgeContains, nil, nil)
}

// ---- functional blocks -------------------------------------------------------------

// addBlocks derives the functional-block hints of ARCHITECTURE 5.3 from the
// graph: pass-through, protocol conversion, descrambling, transcoding,
// encoding, ABR, packaging and decoding. They are stored as Attrs["blocks"].
func (b *builder) addBlocks() {
	for i := range b.ents {
		e := &b.ents[i]
		switch e.Kind {
		case KindOutputService:
			b.outputServiceBlocks(e)
		case KindProcessingService:
			if blocks := processingBlocks(attrString(e.Attrs, "family")); len(blocks) > 0 {
				e.Attrs["blocks"] = blocks
			}
		case KindDecodeOutput:
			e.Attrs["blocks"] = []string{"decoding"}
		}
	}
}

func attrString(m map[string]any, k string) string {
	s, _ := m[k].(string)
	return s
}

func processingBlocks(family string) []string {
	switch family {
	case famABR, famABREnc:
		return []string{"abr"}
	case famLinearTr:
		return []string{"transcoding"}
	case famLinearEn:
		return []string{"encoding"}
	case famDecode:
		return []string{"decoding"}
	}
	return nil
}

func (b *builder) outputServiceBlocks(e *Entity) {
	var blocks []string
	up := b.upstreamOf[e.NativeID]
	switch up.kind {
	case "input":
		blocks = append(blocks, "passthrough")
		if src := b.entity(up.ref); src != nil && src.Protocol != "" && e.Protocol != "" && src.Protocol != e.Protocol {
			blocks = append(blocks, "protocol_conversion")
		}
	case "descrambled":
		blocks = append(blocks, "descrambling")
	case "processed":
		blocks = append(blocks, b.processedBlocks(up.ref)...)
	}
	if b.packagedTS[attrString(e.Attrs, "outputTsId")] {
		blocks = append(blocks, "packaging")
	}
	if len(blocks) > 0 {
		e.Attrs["blocks"] = blocks
	}
	e.Attrs["origin"] = outputOrigin(up.kind, blocks)
}

// outputOrigin is the stable form of upstreamKind that readers (the path, the
// metrics labels) use: where the signal of an output service comes from.
// upstreamKind stays as it is, with its extra value "virtual".
func outputOrigin(upstreamKind string, blocks []string) string {
	switch upstreamKind {
	case "input":
		return "passthrough"
	case "descrambled":
		return "descrambled"
	case "processed":
		for _, bl := range blocks {
			if bl == "decoding" {
				return "decoded"
			}
		}
		return "processed"
	}
	return "unknown"
}

// processedBlocks names the processing behind a routed profile or processing
// service.
func (b *builder) processedBlocks(ref Ref) []string {
	owner := b.entity(ref)
	if owner == nil {
		return nil
	}
	if owner.Kind == KindProfile {
		if o := b.entity(Ref{KindProcessingService, attrString(owner.Attrs, "ownerId")}); o != nil {
			owner = o
		} else {
			return []string{"abr"}
		}
	}
	return processingBlocks(attrString(owner.Attrs, "family"))
}
