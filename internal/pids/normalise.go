package pids

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Roles of a PID.
const (
	RolePMT   = "pmt"
	RolePCR   = "pcr"
	RoleVideo = "video"
	RoleAudio = "audio"
	RoleData  = "data"
	RoleECM   = "ecm"
	RoleEMM   = "emm"
	RoleUnref = "unreferenced"
	// RoleCustom is a configured extra service PID of an output TS.
	RoleCustom = "custom"
)

// Scrambled states.
const (
	Clear            = "clear"
	Scrambled        = "scrambled"
	Descrambled      = "descrambled"
	DescrambleFailed = "descramble_failed"
	Unknown          = "unknown"
)

// pidProperty bits of the output side (the API document, OutputServicePids_pmtPid).
const (
	propPresentInInput  = 1 << 0 // "PID present in input TS or not"
	propScrambled       = 1 << 1
	propDescrambled     = 1 << 2
	propDescrambleFail  = 1 << 3
	propScrambledAtIn   = 1 << 4
	presentBitMeansHere = true // polarity of bit 0 is not stated by the document: verify on a device (design section 9, item 3)
)

type typeInfo struct {
	text string
	role string
}

// descrTable is the device's streamTypeDescr enum (the API document) with the monitor's wording and role. Keys are
// lower case. The device text wins over the number: only the device saw the descriptors, and 0x06 and 0x81 mean
// different things in different streams.
var descrTable = map[string]typeInfo{
	"mpeg_reserved":                       {"Reserved", RoleData},
	"mpeg1_video":                         {"MPEG-1 video", RoleVideo},
	"mpeg2_video":                         {"MPEG-2 video", RoleVideo},
	"mpeg1_layer2audio":                   {"MPEG-1 audio", RoleAudio},
	"mpeg2_layer2audio":                   {"MPEG-2 audio (Layer 2)", RoleAudio},
	"mpeg_privatesections":                {"Private sections", RoleData},
	"mpeg_pes_privatedata":                {"Private data (PES)", RoleData},
	"mpeg_13522_mheg":                     {"MHEG", RoleData},
	"mpeg_dsm_cc":                         {"DSM-CC", RoleData},
	"mpeg_itu_t_rec_h_222_1":              {"ITU-T H.222.1", RoleData},
	"mpeg_iso_iec_13818_6_typea":          {"DSM-CC type A", RoleData},
	"mpeg_iso_iec_13818_6_typeb":          {"DSM-CC type B", RoleData},
	"mpeg_iso_iec_13818_6_typec":          {"DSM-CC type C", RoleData},
	"mpeg_iso_iec_13818_6_typed":          {"DSM-CC type D", RoleData},
	"mpeg_auxiliary":                      {"Auxiliary", RoleData},
	"mpeg_aac_audio_adts":                 {"AAC audio (ADTS)", RoleAudio},
	"mpeg4_part2video":                    {"MPEG-4 part 2 video", RoleVideo},
	"mpeg_aac_audio_latm":                 {"AAC audio (LATM)", RoleAudio},
	"mpeg4_sl_packetizedstream1":          {"MPEG-4 SL packetized stream", RoleData},
	"mpeg4_sl_packetizedstream2":          {"MPEG-4 SL packetized stream", RoleData},
	"mpeg_synchronizeddownloadprotocol":   {"Synchronized download protocol", RoleData},
	"mpeg_metadatain_pes_packets":         {"Metadata in PES", RoleData},
	"mpeg_metadatainmetadatasections":     {"Metadata in sections", RoleData},
	"mpeg_metadataindatacarousel":         {"Metadata in data carousel", RoleData},
	"mpeg_metadatainobjectcarousel":       {"Metadata in object carousel", RoleData},
	"mpeg_metadatainsyncdownloadprotocol": {"Metadata in download protocol", RoleData},
	"mpeg_ipmp_stream":                    {"IPMP stream", RoleData},
	"mpeg_h264_video":                     {"H.264 video", RoleVideo},
	"dvb_ebu_txt":                         {"EBU teletext", RoleData},
	"dvb_dolbydigitalaudio":               {"Dolby Digital audio (AC-3)", RoleAudio},
	"dvb_dolbydigitalplusaudio":           {"Dolby Digital Plus audio (E-AC-3)", RoleAudio},
	"dvb_subtitles":                       {"DVB subtitles", RoleData},
	"dcii_mpeg2_video":                    {"DCII MPEG-2 video", RoleVideo},
	"atsc_dolbydigitalaudio":              {"Dolby Digital audio (AC-3)", RoleAudio},
	"atsc_dolbydigitalplusaudio":          {"Dolby Digital Plus audio (E-AC-3)", RoleAudio},
	"etv_integratedsignalingstream":       {"ETV integrated signaling", RoleData},
	"etv_generic_bif":                     {"ETV generic BIF", RoleData},
	"etv_bif":                             {"ETV BIF", RoleData},
	"na_vbi":                              {"VBI (North America)", RoleData},
	"dvb_vbi":                             {"VBI (DVB)", RoleData},
	"scte35":                              {"SCTE-35", RoleData},
	"applicationinformationtable":         {"Application information table", RoleData},
	"invalidestype":                       {"Invalid stream type", RoleData},
	"userprivate":                         {"User private", RoleData},
	"reserved":                            {"Reserved", RoleData},
	"sdi_video":                           {"SDI video", RoleVideo},
	"sdi_audio":                           {"SDI audio", RoleAudio},
	"mpeg_h265_video":                     {"HEVC (H.265) video", RoleVideo},
	"smpte_2038_anc_data":                 {"SMPTE 2038 ancillary data", RoleData},
	"mpeg-h_3d_audio":                     {"MPEG-H 3D audio", RoleAudio},
	"video_avs+":                          {"AVS+ video", RoleVideo},
	"dvb_dolby_ac4_audio":                 {"Dolby AC-4 audio", RoleAudio},
	"video_avs2":                          {"AVS2 video", RoleVideo},
	"smpte_aes3_audio":                    {"SMPTE AES3 audio", RoleAudio},
	"video_mpeg_h266":                     {"VVC (H.266) video", RoleVideo},
	"video_avs3":                          {"AVS3 video", RoleVideo},
	"video_jpeg_xs":                       {"JPEG XS video", RoleVideo},
	"av1_video":                           {"AV1 video", RoleVideo},
	"dvb_ttml_subtitles":                  {"DVB TTML subtitles", RoleData},
	"audio_vivid":                         {"Audio Vivid", RoleAudio},
}

// numberInfo is the fallback when the device sends a number with no, or an unknown, description (ISO/IEC 13818-1
// stream types plus the usual 0x80-0xFF assignments).
func numberInfo(t int) typeInfo {
	switch t {
	case 0x01:
		return typeInfo{"MPEG-1 video", RoleVideo}
	case 0x02:
		return typeInfo{"MPEG-2 video", RoleVideo}
	case 0x03:
		return typeInfo{"MPEG-1 audio", RoleAudio}
	case 0x04:
		return typeInfo{"MPEG-2 audio", RoleAudio}
	case 0x05:
		return typeInfo{"Private sections", RoleData}
	case 0x06:
		return typeInfo{"Private data (PES)", RoleData}
	case 0x07:
		return typeInfo{"MHEG", RoleData}
	case 0x08, 0x0A, 0x0B, 0x0C, 0x0D:
		return typeInfo{"DSM-CC", RoleData}
	case 0x09:
		return typeInfo{"ITU-T H.222.1", RoleData}
	case 0x0E:
		return typeInfo{"Auxiliary", RoleData}
	case 0x0F:
		return typeInfo{"AAC audio (ADTS)", RoleAudio}
	case 0x10:
		return typeInfo{"MPEG-4 part 2 video", RoleVideo}
	case 0x11:
		return typeInfo{"AAC audio (LATM)", RoleAudio}
	case 0x12, 0x13:
		return typeInfo{"MPEG-4 SL packetized stream", RoleData}
	case 0x14:
		return typeInfo{"Synchronized download protocol", RoleData}
	case 0x15, 0x16, 0x17, 0x18, 0x19:
		return typeInfo{"Metadata", RoleData}
	case 0x1A:
		return typeInfo{"IPMP stream", RoleData}
	case 0x1B:
		return typeInfo{"H.264 video", RoleVideo}
	case 0x24:
		return typeInfo{"HEVC (H.265) video", RoleVideo}
	case 0x2D, 0x2E:
		return typeInfo{"MPEG-H 3D audio", RoleAudio}
	case 0x33:
		return typeInfo{"VVC (H.266) video", RoleVideo}
	case 0x42:
		return typeInfo{"AVS video", RoleVideo}
	case 0x81:
		return typeInfo{"Dolby Digital audio (AC-3)", RoleAudio}
	case 0x86:
		return typeInfo{"SCTE-35", RoleData}
	case 0x87:
		return typeInfo{"Dolby Digital Plus audio (E-AC-3)", RoleAudio}
	}
	if t >= 0x80 && t <= 0xFF {
		return typeInfo{"User private", RoleData}
	}
	return typeInfo{"Reserved", RoleData}
}

// describeType gives the monitor's text and role for a stream. The device's description decides when it is in the
// table; an unknown description keeps its words (underscores read as spaces) and takes its role from the words
// video and audio, else from the number; with no description the number's table applies.
func describeType(streamType *int, descr string) (text, role string) {
	d := strings.TrimSpace(descr)
	if d != "" {
		if ti, ok := descrTable[strings.ToLower(d)]; ok {
			return ti.text, ti.role
		}
		text = strings.ReplaceAll(d, "_", " ")
		low := strings.ToLower(d)
		switch {
		case strings.Contains(low, "video"):
			return text, RoleVideo
		case strings.Contains(low, "audio"):
			return text, RoleAudio
		}
		if streamType != nil {
			return text, numberInfo(*streamType).role
		}
		return text, RoleData
	}
	if streamType != nil {
		ti := numberInfo(*streamType)
		return ti.text, ti.role
	}
	return "", RoleData
}

// hexPID writes a PID or a CA system id as 0x%04X.
func hexPID(p int) string { return fmt.Sprintf("0x%04X", p) }

func hexType(t int) string { return fmt.Sprintf("0x%02X", t) }

func orEmpty[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// scrambledState reads the input side's flag or the output side's pidProperty bits. With neither, it is unknown.
// Output side: a failed descrambling wins, then descrambled, then scrambled (also when the stream came in scrambled
// and was left so).
func scrambledState(scrambled *bool, property *int) string {
	if property != nil {
		p := *property
		switch {
		case p&propDescrambleFail != 0:
			return DescrambleFailed
		case p&propDescrambled != 0:
			return Descrambled
		case p&(propScrambled|propScrambledAtIn) != 0:
			return Scrambled
		}
		return Clear
	}
	if scrambled != nil {
		if *scrambled {
			return Scrambled
		}
		return Clear
	}
	return Unknown
}

func missingAtInput(property *int) *bool {
	if property == nil {
		return nil
	}
	present := *property&propPresentInInput != 0
	if !presentBitMeansHere {
		present = !present
	}
	missing := !present
	return &missing
}

var audioTypeText = map[int]string{0: "undefined", 1: "clean effects", 2: "hearing impaired", 3: "visual impaired commentary"}

func language(l vdcm.PIDLanguage) Language {
	out := Language{Code: strings.ToLower(l.Code), AudioType: l.AudioType, AudioTypeText: "undefined"}
	if l.AudioType != nil {
		if t, ok := audioTypeText[*l.AudioType]; ok {
			out.AudioTypeText = t
		}
	}
	return out
}

func origin(s *vdcm.PIDSource) *Origin {
	if s == nil {
		return nil
	}
	return &Origin{SourceID: s.SourceID, URL: s.URL, PID: s.PID}
}

func ca(c vdcm.PIDCA, role string) CA {
	out := CA{PID: c.PID, Role: []string{role}, CASystemID: c.CASystemID, Source: origin(c.Source), AlarmIDs: []string{}}
	if c.PID != nil {
		out.Hex = hexPID(*c.PID)
	}
	if c.CASystemID != nil {
		out.CASystemHex = hexPID(*c.CASystemID)
	}
	return out
}

func cas(in []vdcm.PIDCA, role string) []CA {
	out := make([]CA, 0, len(in))
	for _, c := range in {
		out = append(out, ca(c, role))
	}
	return out
}

func point(p *vdcm.PIDPoint) *Point {
	if p == nil {
		return nil
	}
	return &Point{PID: p.PID, Hex: hexPID(p.PID), PIDProperty: p.Property}
}

// buildPrograms turns the adapter's PID list into the response body. It never fails: what the device did not say is
// null, "unknown" or absent, never invented.
func buildPrograms(in vdcm.PIDStructure) (programs []Program, unref, emm []CA, custom []Custom) {
	programs = make([]Program, 0, len(in.Programs))
	for _, p := range in.Programs {
		out := Program{SID: p.SID, Name: p.Name, serviceUUID: strings.TrimSpace(p.ServiceUUID), PMT: point(p.PMT), PCR: point(p.PCR), ECM: cas(p.ECM, RoleECM), Streams: []Stream{}}
		pcrPID := -1
		if p.PCR != nil {
			pcrPID = p.PCR.PID
		}
		if p.PMT != nil {
			prop := p.PMT.Property
			out.Streams = append(out.Streams, Stream{
				PID: p.PMT.PID, Hex: hexPID(p.PMT.PID), Role: []string{RolePMT}, Languages: []Language{}, Scrambled: scrambledState(nil, prop),
				ECM: []CA{}, PIDProperty: prop, MissingAtInput: missingAtInput(prop), AlarmIDs: []string{},
			})
		}
		pcrCovered := p.PCR == nil
		for _, es := range p.Streams {
			text, role := describeType(es.StreamType, es.Descr)
			s := Stream{
				PID: es.PID, Hex: hexPID(es.PID), Role: []string{role}, StreamType: es.StreamType, TypeText: text, DeviceType: es.Descr,
				Languages: make([]Language, 0, len(es.Languages)), ComponentTag: es.ComponentTag,
				Scrambled: scrambledState(es.Scrambled, es.Property), ECM: cas(es.ECM, RoleECM), SourcePID: es.SourcePID,
				MissingAtInput: missingAtInput(es.Property), PIDProperty: es.Property, AlarmIDs: []string{},
			}
			if es.StreamType != nil {
				s.StreamTypeHex = hexType(*es.StreamType)
			}
			for _, l := range es.Languages {
				s.Languages = append(s.Languages, language(l))
			}
			if es.PID == pcrPID {
				s.Role = []string{RolePCR, role}
				pcrCovered = true
			}
			out.Streams = append(out.Streams, s)
		}
		if !pcrCovered {
			// The PCR rides on a PID that carries no elementary stream of its own.
			prop := p.PCR.Property
			out.Streams = append(out.Streams, Stream{
				PID: p.PCR.PID, Hex: hexPID(p.PCR.PID), Role: []string{RolePCR}, Languages: []Language{}, Scrambled: scrambledState(nil, prop),
				ECM: []CA{}, PIDProperty: prop, MissingAtInput: missingAtInput(prop), AlarmIDs: []string{},
			})
		}
		programs = append(programs, out)
	}
	unref = cas(in.Unreferenced, RoleUnref)
	emm = cas(in.EMM, RoleEMM)
	custom = make([]Custom, 0, len(in.Custom))
	for _, c := range in.Custom {
		cu := Custom{OutputSID: c.OutputSID, PID: c.PID, Role: []string{RoleCustom}, StreamType: c.StreamType, Source: origin(c.Source), AlarmIDs: []string{}}
		if c.PID != nil {
			cu.Hex = hexPID(*c.PID)
		}
		if c.StreamType != nil {
			cu.StreamTypeHex = hexType(*c.StreamType)
			cu.TypeText, _ = describeType(c.StreamType, "")
		}
		custom = append(custom, cu)
	}
	return programs, unref, emm, custom
}

// pidSet maps a PID to the ids of the alarms that name it.
type pidSet map[int][]string

// markAlarms puts the ids of the alarms that name a PID on every row that has the PID.
func markAlarms(set pidSet, programs []Program, unref, emm []CA, custom []Custom) {
	if len(set) == 0 {
		return
	}
	ids := func(pid *int) []string {
		if pid == nil {
			return []string{}
		}
		return append([]string{}, set[*pid]...)
	}
	markCA := func(list []CA) {
		for i := range list {
			list[i].AlarmIDs = ids(list[i].PID)
		}
	}
	for i := range programs {
		p := &programs[i]
		for j := range p.Streams {
			pid := p.Streams[j].PID
			p.Streams[j].AlarmIDs = ids(&pid)
			markCA(p.Streams[j].ECM)
		}
		markCA(p.ECM)
	}
	markCA(unref)
	markCA(emm)
	for i := range custom {
		custom[i].AlarmIDs = ids(custom[i].PID)
	}
}

// alarmPIDs parses the PIDs of the alarms (decimal, or 0x hex as the alarm list tolerates) into a set.
func alarmPIDs(alarms []Alarm) pidSet {
	set := pidSet{}
	for _, a := range alarms {
		for _, s := range a.PIDs {
			s = strings.TrimSpace(s)
			base := 10
			if len(s) > 2 && (s[:2] == "0x" || s[:2] == "0X") {
				s, base = s[2:], 16
			}
			n64, err := strconv.ParseInt(s, base, 32)
			n := int(n64)
			if err != nil || n < 0 || n > 8191 {
				continue
			}
			if !contains(set[n], a.ID) {
				set[n] = append(set[n], a.ID)
			}
		}
	}
	for _, v := range set {
		sort.Strings(v)
	}
	return set
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func rates(r vdcm.PIDRates) Rates {
	return Rates{Current: r.Current, Avg: r.Avg, Min: r.Min, Max: r.Max}
}

func ratesPtr(r vdcm.PIDRates) *Rates {
	if !r.Any() {
		return nil
	}
	out := rates(r)
	return &out
}
