package vdcm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// PID structure and per-PID bit rates of one input or output (docs/DESIGN_PID_LIST.md).
//
//	GET /api/v2/Sources/{id}/Pids            input TS
//	GET /api/v2/InputServices/{id}/Pids      input service
//	GET /api/v2/OutputTSs/{id}/Pids          output TS
//	GET /api/v2/OutputServices/{id}/Pids     output service
//	GET /api/v2/<same family>/{id}/Bitrates?includePids=true
//	GET /api/v2/{Sources|OutputTSs}/{id}/Bitrates?includePids=true&includeServices=true&includeServicePids=true
//
// Every method here is a read-only GET on the ordinary read client. The same
// URLs accept a PUT (OutputTSs/{id}/Pids) and Sources/OutputTSs have a
// Bitrates/Reset: neither is reachable, the client allow-list refuses any
// method but GET and the write allow-list does not name them
// (TestPIDPathsAreReadOnly). The bit rate query string is exactly includePids=true, except for a TS (an input TS, a
// Source, and an output TS), which asks for the three flags the API document names for both: includePids (top-level
// pidBitrates), includeServices and includeServicePids (pidBitrates inside serviceBitrates[]). Lab finding: the top-level
// list of an output TS holds only the system PIDs (PAT, CAT, SDT...); the rates of the PMT, ES and PCR PIDs are in
// serviceBitrates[].pidBitrates. So both places are read. The service kinds (InputServices, OutputServices) have only
// includePids in the document and keep exactly that. Never anything else.

const (
	// MaxPIDBytes bounds what the adapter reads for one PID or bit rate answer. An MPTS with 100 PIDs is about
	// 20 KB; the bound only stops a runaway device.
	MaxPIDBytes = 8 << 20

	pidsQueryFull   = "?full=true"
	bitratesIncPIDs = "/Bitrates?includePids=true"
	// bitratesTSQuery is the bit rate query of an input TS and of an output TS: all three flags are documented for both
	// (BitratesSources, BitratesOutputTSs).
	bitratesTSQuery  = "/Bitrates?includePids=true&includeServices=true&includeServicePids=true"
	pidsPathSuffix   = "/Pids"
	maxPIDValue      = 8191 // a PID is 13 bits
	componentTagNone = 0xFF // "the component tag value if present, else 0xFF"
)

// PIDRef addresses the entity a PID list is asked for.
type PIDRef struct {
	Kind     Kind
	NativeID string
}

// pidFamily is the device resource family of an entity kind that has a PID list, "" for every other kind.
func pidFamily(k Kind) string {
	switch k {
	case KindSource:
		return pathSources
	case KindInputService:
		return pathInputServices
	case KindOutputTS:
		return pathOutputTSs
	case KindOutputService:
		return pathOutputServices
	}
	return ""
}

// HasPIDList reports whether the vDCM offers a PID list for entities of this kind: input TS, input service, output
// TS and output service. Processing services, profiles, packagers, decode and loop-through outputs have none.
func HasPIDList(k Kind) bool { return pidFamily(k) != "" }

// pidEntityPath is the resource path of one entity, or "" when the kind has no list or the id cannot be a device
// resource id (it is put into a path, so anything with a slash, a dot-segment or a query is refused).
func pidEntityPath(ref PIDRef) string {
	fam := pidFamily(ref.Kind)
	id := strings.TrimSpace(ref.NativeID)
	if fam == "" || id == "" || len(id) > 128 {
		return ""
	}
	for _, r := range id {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '-', r == '_':
		default:
			return ""
		}
	}
	return fam + "/" + url.PathEscape(id)
}

// PIDsPath is the device path of the PID list of an entity ("" when it has none). Exported for tests and docs.
func PIDsPath(ref PIDRef) string {
	if p := pidEntityPath(ref); p != "" {
		return p + pidsPathSuffix
	}
	return ""
}

// PIDBitratesPath is the device path of the per-PID bit rates of an entity ("" when it has none).
func PIDBitratesPath(ref PIDRef) string {
	p := pidEntityPath(ref)
	switch {
	case p == "":
		return ""
	case ref.Kind == KindSource, ref.Kind == KindOutputTS:
		return p + bitratesTSQuery
	}
	return p + bitratesIncPIDs
}

// ---- results ------------------------------------------------------------

// PIDPoint is a PMT or PCR PID. Property is the output side's pidProperty bit field, nil on the input side.
type PIDPoint struct {
	PID      int
	Property *int
}

// PIDSource is where an output PID comes from: an input TS and its PID.
type PIDSource struct {
	SourceID string
	// URL is the source URL as the device writes it, without user information and with query values masked.
	URL string
	PID *int
}

// PIDCA is an ECM, EMM or unreferenced PID. Fields the device did not send are nil.
type PIDCA struct {
	PID        *int
	CASystemID *int
	Property   *int
	Source     *PIDSource
}

// PIDLanguage is one language entry of an elementary stream.
type PIDLanguage struct {
	// Code is langCode as the device wrote it (upper case ENG).
	Code      string
	AudioType *int
}

// PIDES is one elementary stream of a programme.
type PIDES struct {
	PID int
	// SourcePID is the input PID an output stream came from (output side only).
	SourcePID *int
	// ComponentTag is nil when the device sent none or 0xFF ("not present").
	ComponentTag *int
	// StreamType is the numeric stream type; nil when the device sent none.
	StreamType *int
	// Descr is streamTypeDescr as given, an enum of the device ("DVB_DolbyDigitalAudio").
	Descr string
	// Scrambled is the input side's flag; nil when absent.
	Scrambled *bool
	// Property is the output side's pidProperty bit field; nil when absent.
	Property  *int
	Languages []PIDLanguage
	ECM       []PIDCA
}

// PIDProgram is one service of the TS (or the one service of a service entity).
type PIDProgram struct {
	ServiceUUID string
	// SID is inputSID or outputSID; nil when absent.
	SID  *int
	Name string
	PMT  *PIDPoint
	PCR  *PIDPoint
	ECM  []PIDCA
	// Streams are the elementary streams in the order the device gave them.
	Streams []PIDES
}

// PIDCustom is a configured extra service PID of an output TS.
type PIDCustom struct {
	OutputSID  *int
	StreamType *int
	PID        *int
	Source     *PIDSource
}

// PIDStructure is the PID list of one entity.
type PIDStructure struct {
	Programs     []PIDProgram
	EMM          []PIDCA
	Unreferenced []PIDCA
	Custom       []PIDCustom
	// Dropped counts entries that could not be used (a stream with no readable PID, an unusable PID value).
	Dropped int
}

// PIDRates are the four figures the device keeps per PID or per TS, in Mbit/s, since its last reset. A nil value
// was not in the answer.
type PIDRates struct {
	Current, Avg, Min, Max *float64
}

// Any reports whether at least one figure is present.
func (r PIDRates) Any() bool { return r.Current != nil || r.Avg != nil || r.Min != nil || r.Max != nil }

// PIDRate is one row of pidBitrates. A PID can appear twice (PCR and the video stream on the same PID); both rows
// are kept in the device's order, told apart by Name and ESType.
type PIDRate struct {
	PID    int
	Name   string
	ESType string
	PIDRates
}

// PIDBitrates is the answer of Bitrates (includePids=true; for a TS also includeServices and includeServicePids).
type PIDBitrates struct {
	// PIDs are the rows of the top-level pidBitrates followed by the rows of serviceBitrates[].pidBitrates that are not
	// already among them (a TS answer may carry the PID rates in either place; on the lab's output TS the top level holds
	// only the system PIDs).
	PIDs []PIDRate
	// Total is totalBitrates (input TS) or bitrates (a service); Payload is payloadBitrates (output TS); Stuffing is
	// stuffingBitrates. Each is zero (Any false) when the device did not send it.
	Total, Payload, Stuffing PIDRates
	Dropped                  int
	// Keys are the names of the top-level members of the answer, sorted, at most maxBitrateKeys, for the debug log
	// only (never a value).
	Keys []string
}

// ---- calls --------------------------------------------------------------

// PIDs reads the PID list of an input TS, input service, output TS or output service. Kinds without a list and
// unusable ids are ErrNotSupported without any request. The device may answer the services of a TS as bare references
// when `full` is not asked for (docs/DESIGN_PID_LIST.md section 8, risk 2): in that case the call is repeated once
// with full=true.
func (c *Client) PIDs(ctx context.Context, ref PIDRef) (PIDStructure, error) {
	p := PIDsPath(ref)
	if p == "" {
		return PIDStructure{}, fmt.Errorf("%w: no PID list for %q", ErrNotSupported, ref.Kind)
	}
	ctx = withRequestOpts(ctx, requestOpts{maxBytes: MaxPIDBytes, noRetry: true})
	resp, err := c.Get(ctx, p)
	if err != nil {
		return PIDStructure{}, err
	}
	st, bare, err := decodePIDs(resp.Body)
	if err != nil {
		return PIDStructure{}, err
	}
	if bare && (ref.Kind == KindSource || ref.Kind == KindOutputTS) {
		resp, err = c.Get(ctx, p+pidsQueryFull)
		if err != nil {
			return PIDStructure{}, err
		}
		if st, _, err = decodePIDs(resp.Body); err != nil {
			return PIDStructure{}, err
		}
	}
	return st, nil
}

// PIDBitrates reads the per-PID bit rates of an entity (Bitrates?includePids=true; for an input TS or an output TS also
// includeServices=true&includeServicePids=true).
func (c *Client) PIDBitrates(ctx context.Context, ref PIDRef) (PIDBitrates, error) {
	p := PIDBitratesPath(ref)
	if p == "" {
		return PIDBitrates{}, fmt.Errorf("%w: no PID bit rates for %q", ErrNotSupported, ref.Kind)
	}
	ctx = withRequestOpts(ctx, requestOpts{maxBytes: MaxPIDBytes, noRetry: true})
	resp, err := c.Get(ctx, p)
	if err != nil {
		return PIDBitrates{}, err
	}
	return decodePIDBitrates(resp.Body)
}

// ---- tolerant decoding --------------------------------------------------

// pidInt is a tolerant integer that remembers whether the payload had one: a JSON number, a decimal string, a
// "0x" hex string. null, objects, lists and text that is not a number leave it unset.
type pidInt struct {
	v   int
	set bool
}

// UnmarshalJSON implements json.Unmarshaler. It never fails.
func (o *pidInt) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	var s string
	if b[0] == '"' {
		if json.Unmarshal(b, &s) != nil {
			return nil
		}
	} else if b[0] == '{' || b[0] == '[' {
		return nil
	} else {
		s = string(b)
	}
	if n, ok := parseInt(s); ok {
		o.v, o.set = n, true
	}
	return nil
}

func parseInt(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	if len(s) > 2 && (s[:2] == "0x" || s[:2] == "0X") {
		n, err := strconv.ParseInt(s[2:], 16, 32)
		if err != nil {
			return 0, false
		}
		return int(n), true
	}
	if n, err := strconv.ParseInt(s, 10, 32); err == nil {
		return int(n), true
	}
	// 481.0, 4.81e2
	if f, err := strconv.ParseFloat(s, 64); err == nil && f == float64(int64(f)) && f >= -1<<31 && f < 1<<31 {
		return int(f), true
	}
	return 0, false
}

func (o pidInt) ptr() *int {
	if !o.set {
		return nil
	}
	v := o.v
	return &v
}

// pid is the value as a PID: nil unless it is within 0..8191.
func (o pidInt) pid() *int {
	if !o.set || o.v < 0 || o.v > maxPIDValue {
		return nil
	}
	v := o.v
	return &v
}

// pidPointDTO is a PMT or PCR given as a bare number (input side, older output side) or as {pid, pidProperty}.
type pidPointDTO struct {
	PID      pidInt
	Property pidInt
}

// UnmarshalJSON implements json.Unmarshaler. It never fails.
func (p *pidPointDTO) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '{' {
		var o struct {
			PID      pidInt `json:"pid"`
			Property pidInt `json:"pidProperty"`
		}
		if json.Unmarshal(b, &o) != nil {
			return nil
		}
		p.PID, p.Property = o.PID, o.Property
		return nil
	}
	return p.PID.UnmarshalJSON(b)
}

func (p pidPointDTO) point() *PIDPoint {
	pid := p.PID.pid()
	if pid == nil {
		return nil
	}
	return &PIDPoint{PID: *pid, Property: p.Property.ptr()}
}

type pidCADTO struct {
	PID        pidInt        `json:"pid"`
	CASystem   pidInt        `json:"caSystem_id"`
	CASystemID pidInt        `json:"caSystemId"`
	Property   pidInt        `json:"pidProperty"`
	Source     *pidSourceDTO `json:"source"`
}

type pidSourceDTO struct {
	SourceID  str    `json:"sourceId"`
	SourceURL str    `json:"sourceUrl"`
	PID       pidInt `json:"pid"`
}

func (s *pidSourceDTO) source() *PIDSource {
	if s == nil {
		return nil
	}
	out := &PIDSource{SourceID: s.SourceID.trimmed(), URL: displayURL(s.SourceURL.trimmed()), PID: s.PID.pid()}
	if out.SourceID == "" && out.URL == "" && out.PID == nil {
		return nil
	}
	return out
}

func (c pidCADTO) ca() PIDCA {
	ca := c.CASystem
	if !ca.set {
		ca = c.CASystemID
	}
	return PIDCA{PID: c.PID.pid(), CASystemID: ca.ptr(), Property: c.Property.ptr(), Source: c.Source.source()}
}

type pidLanguageDTO struct {
	LangCode  str    `json:"langCode"`
	AudioType pidInt `json:"audioType"`
}

type pidESDTO struct {
	PID          pidInt           `json:"pid"`
	SourcePID    pidInt           `json:"sourcePid"`
	ComponentTag pidInt           `json:"componentTag"`
	StreamType   pidInt           `json:"streamType"`
	Descr        str              `json:"streamTypeDescr"`
	Scrambled    *flag            `json:"scrambled"`
	Property     pidInt           `json:"pidProperty"`
	Language     []pidLanguageDTO `json:"language"`
	ECM          []pidCADTO       `json:"ecm"`
}

type pidServiceDTO struct {
	ServiceUUID str         `json:"serviceUUID"`
	InputSID    pidInt      `json:"inputSID"`
	OutputSID   pidInt      `json:"outputSID"`
	Name        str         `json:"serviceName"`
	PMT         pidPointDTO `json:"pmt"`
	PMTPid      pidPointDTO `json:"pmtPid"`
	PCR         pidPointDTO `json:"pcr"`
	PCRPid      pidPointDTO `json:"pcrPid"`
	ECM         []pidCADTO  `json:"ecm"`
	ES          []pidESDTO  `json:"es"`
}

// detailed reports whether the entry carries content, as opposed to a bare reference ({"id": ...}).
func (s pidServiceDTO) detailed() bool {
	return len(s.ES) > 0 || len(s.ECM) > 0 || s.PMT.PID.set || s.PMTPid.PID.set || s.PCR.PID.set || s.PCRPid.PID.set ||
		s.InputSID.set || s.OutputSID.set || s.Name.trimmed() != ""
}

type pidCustomDTO struct {
	OutputSID          pidInt        `json:"outputSID"`
	StreamType         pidInt        `json:"streamType"`
	PreferredOutputPid pidInt        `json:"preferredOutputPid"`
	Source             *pidSourceDTO `json:"source"`
}

type pidsDTO struct {
	Services []json.RawMessage `json:"services"`
	EMM      []pidCADTO        `json:"emm_pids"`
	Unref    []pidCADTO        `json:"unref_pids"`
	Custom   []pidCustomDTO    `json:"custom_service_pids"`
}

// decodePIDs reads a /Pids answer. bare is true when the device listed services but none of them carries content
// (references only). The shapes accepted: the TS object with services[], a bare list of services, and, for an input
// service, the service object itself. Anything else decodes to an empty structure; only a body that is not JSON at
// all is ErrDecode.
func decodePIDs(body []byte) (st PIDStructure, bare bool, err error) {
	body = bytes.TrimSpace(body)
	var probe json.RawMessage
	if err := decodeTolerant(body, &probe); err != nil {
		return PIDStructure{}, false, err
	}
	var rawServices []json.RawMessage
	var services []pidServiceDTO
	switch {
	case len(body) > 0 && body[0] == '[':
		_ = json.Unmarshal(body, &rawServices)
	case len(body) > 0 && body[0] == '{':
		var d pidsDTO
		_ = json.Unmarshal(body, &d)
		rawServices = d.Services
		for _, c := range d.EMM {
			if ca := c.ca(); ca.PID != nil || ca.Source != nil {
				st.EMM = append(st.EMM, ca)
			} else {
				st.Dropped++
			}
		}
		for _, c := range d.Unref {
			if ca := c.ca(); ca.PID != nil || ca.Source != nil {
				st.Unreferenced = append(st.Unreferenced, ca)
			} else {
				st.Dropped++
			}
		}
		for _, c := range d.Custom {
			pc := PIDCustom{OutputSID: c.OutputSID.ptr(), StreamType: c.StreamType.ptr(), PID: c.PreferredOutputPid.pid(), Source: c.Source.source()}
			st.Custom = append(st.Custom, pc)
		}
		if rawServices == nil {
			// An input service answers with the service itself.
			var one pidServiceDTO
			if json.Unmarshal(body, &one) == nil && one.detailed() {
				services = append(services, one)
			}
		}
	}
	listed := len(rawServices) > 0
	for _, raw := range rawServices {
		var s pidServiceDTO
		if json.Unmarshal(raw, &s) != nil {
			st.Dropped++
			continue
		}
		services = append(services, s)
	}
	detailed := 0
	for _, s := range services {
		if s.detailed() {
			detailed++
		}
	}
	bare = listed && detailed == 0
	for _, s := range services {
		if !s.detailed() {
			continue
		}
		st.Programs = append(st.Programs, s.program(&st.Dropped))
	}
	return st, bare, nil
}

func (s pidServiceDTO) program(dropped *int) PIDProgram {
	p := PIDProgram{ServiceUUID: s.ServiceUUID.trimmed(), Name: s.Name.trimmed()}
	if s.InputSID.set {
		p.SID = s.InputSID.ptr()
	} else {
		p.SID = s.OutputSID.ptr()
	}
	pmt, pcr := s.PMTPid, s.PCRPid // the object forms win over the deprecated flat numbers
	if !pmt.PID.set {
		pmt = s.PMT
	}
	if !pcr.PID.set {
		pcr = s.PCR
	}
	p.PMT, p.PCR = pmt.point(), pcr.point()
	for _, e := range s.ECM {
		p.ECM = append(p.ECM, e.ca())
	}
	for _, e := range s.ES {
		pid := e.PID.pid()
		if pid == nil {
			*dropped++
			continue
		}
		es := PIDES{PID: *pid, SourcePID: e.SourcePID.pid(), StreamType: e.StreamType.ptr(), Descr: e.Descr.trimmed(), Property: e.Property.ptr()}
		if e.ComponentTag.set && e.ComponentTag.v != componentTagNone {
			es.ComponentTag = e.ComponentTag.ptr()
		}
		if e.Scrambled != nil {
			v := bool(*e.Scrambled)
			es.Scrambled = &v
		}
		for _, l := range e.Language {
			if code := strings.TrimSpace(string(l.LangCode)); code != "" {
				es.Languages = append(es.Languages, PIDLanguage{Code: code, AudioType: l.AudioType.ptr()})
			}
		}
		for _, c := range e.ECM {
			es.ECM = append(es.ECM, c.ca())
		}
		p.Streams = append(p.Streams, es)
	}
	return p
}

// rateList is the "bitrates" array of the device: [current, average, minimum, maximum]. The numbers may be JSON
// numbers or strings, and the API document's own examples show each element as a string that holds a whole array
// ("[2.1, 3.5, 6.454, 23.111]"), so every element is flattened. Missing and unreadable values stay nil.
type rateList struct{ vals []*float64 }

// UnmarshalJSON implements json.Unmarshaler. It never fails.
func (r *rateList) UnmarshalJSON(b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	var items []json.RawMessage
	if b[0] == '[' {
		if json.Unmarshal(b, &items) != nil {
			return nil
		}
	} else {
		items = []json.RawMessage{b}
	}
	for _, it := range items {
		it = bytes.TrimSpace(it)
		if len(it) == 0 || len(r.vals) >= 4 {
			break
		}
		switch it[0] {
		case '[':
			var inner rateList
			_ = inner.UnmarshalJSON(it)
			r.vals = append(r.vals, inner.vals...)
		case '"':
			var s string
			if json.Unmarshal(it, &s) != nil {
				r.vals = append(r.vals, nil)
				continue
			}
			s = strings.TrimSpace(s)
			if !strings.HasPrefix(s, "[") {
				r.vals = append(r.vals, parseRate(s)) // one figure; a comma in it is a decimal comma
				continue
			}
			for _, part := range strings.Split(strings.Trim(s, "[]"), ",") {
				r.vals = append(r.vals, parseRate(part))
			}
		default:
			r.vals = append(r.vals, parseRate(string(it)))
		}
	}
	if len(r.vals) > 4 {
		r.vals = r.vals[:4]
	}
	return nil
}

func parseRate(s string) *float64 {
	s = strings.TrimSpace(s)
	if s == "" || s == "null" {
		return nil
	}
	f, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64)
	if err != nil || f != f || f > 1e12 || f < -1e12 { // NaN and absurd values are not figures
		return nil
	}
	return &f
}

func (r rateList) rates() PIDRates {
	at := func(i int) *float64 {
		if i < len(r.vals) {
			return r.vals[i]
		}
		return nil
	}
	return PIDRates{Current: at(0), Avg: at(1), Min: at(2), Max: at(3)}
}

type pidBitrateDTO struct {
	PID      pidInt   `json:"pid"`
	Name     str      `json:"name"`
	ESType   str      `json:"esType"`
	Bitrates rateList `json:"bitrates"`
}

// serviceBitrateDTO is one entry of serviceBitrates (BitratesSources_serviceBitrates); only its pidBitrates are
// used (BitratesSources_serviceBitrates_pidBitrates: pid, name, esType, bitrates).
type serviceBitrateDTO struct {
	PIDs []pidBitrateDTO `json:"pidBitrates"`
}

type bitratesDTO struct {
	Total    rateList            `json:"totalBitrates"`
	Payload  rateList            `json:"payloadBitrates"`
	Bitrates rateList            `json:"bitrates"`
	Stuffing rateList            `json:"stuffingBitrates"`
	PIDs     []pidBitrateDTO     `json:"pidBitrates"`
	Services []serviceBitrateDTO `json:"serviceBitrates"`
}

const (
	maxBitrateKeys   = 24
	maxBitrateKeyLen = 48
)

// sameRateRow reports whether a row read from serviceBitrates[].pidBitrates is one already held: the same PID and
// name, and the same esType (a row whose esType is empty on either side matches, the top-level model has none).
func sameRateRow(a, b PIDRate) bool {
	return a.PID == b.PID && a.Name == b.Name && (a.ESType == b.ESType || a.ESType == "" || b.ESType == "")
}

func decodePIDBitrates(body []byte) (PIDBitrates, error) {
	var out PIDBitrates
	var d bitratesDTO
	if err := decodeTolerant(body, &d); err != nil {
		return out, err
	}
	var members map[string]json.RawMessage
	if json.Unmarshal(bytes.TrimSpace(body), &members) == nil {
		for k := range members {
			if len(k) > maxBitrateKeyLen {
				k = k[:maxBitrateKeyLen]
			}
			out.Keys = append(out.Keys, k)
		}
		sort.Strings(out.Keys)
		if len(out.Keys) > maxBitrateKeys {
			out.Keys = out.Keys[:maxBitrateKeys]
		}
	}
	out.Total = d.Total.rates()
	if !out.Total.Any() {
		out.Total = d.Bitrates.rates()
	}
	out.Payload, out.Stuffing = d.Payload.rates(), d.Stuffing.rates()
	for _, p := range d.PIDs {
		pid := p.PID.pid()
		if pid == nil {
			out.Dropped++
			continue
		}
		out.PIDs = append(out.PIDs, PIDRate{PID: *pid, Name: p.Name.trimmed(), ESType: p.ESType.trimmed(), PIDRates: p.Bitrates.rates()})
	}
	for _, svc := range d.Services {
		for _, p := range svc.PIDs {
			pid := p.PID.pid()
			if pid == nil {
				out.Dropped++
				continue
			}
			row := PIDRate{PID: *pid, Name: p.Name.trimmed(), ESType: p.ESType.trimmed(), PIDRates: p.Bitrates.rates()}
			dup := false
			for i := range out.PIDs {
				if sameRateRow(out.PIDs[i], row) {
					if out.PIDs[i].ESType == "" {
						out.PIDs[i].ESType = row.ESType
					}
					dup = true
					break
				}
			}
			if !dup {
				out.PIDs = append(out.PIDs, row)
			}
		}
	}
	return out, nil
}
