package pids

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func TestDescribeType(t *testing.T) {
	cases := []struct {
		name  string
		num   *int
		descr string
		text  string
		role  string
	}{
		{"owner: Dolby Digital by the device's word", ip(0x81), "DVB_DolbyDigitalAudio", "Dolby Digital audio (AC-3)", RoleAudio},
		{"ATSC Dolby Digital", ip(0x81), "ATSC_DolbyDigitalAudio", "Dolby Digital audio (AC-3)", RoleAudio},
		{"owner: MPEG-2 video", ip(0x02), "MPEG2_Video", "MPEG-2 video", RoleVideo},
		{"H.264", ip(0x1B), "MPEG_H264_Video", "H.264 video", RoleVideo},
		{"HEVC", ip(0x24), "MPEG_H265_Video", "HEVC (H.265) video", RoleVideo},
		{"AAC ADTS", ip(0x0F), "MPEG_AAC_Audio_ADTS", "AAC audio (ADTS)", RoleAudio},
		{"AAC LATM", ip(0x11), "MPEG_AAC_Audio_LATM", "AAC audio (LATM)", RoleAudio},
		{"MPEG-1 audio", ip(0x03), "MPEG1_Layer2Audio", "MPEG-1 audio", RoleAudio},
		{"MPEG-2 audio", ip(0x04), "MPEG2_Layer2Audio", "MPEG-2 audio (Layer 2)", RoleAudio},
		{"private data decided by the device: subtitles", ip(0x06), "DVB_Subtitles", "DVB subtitles", RoleData},
		{"private data decided by the device: teletext", ip(0x06), "DVB_EBU_TXT", "EBU teletext", RoleData},
		{"SCTE-35", ip(0x86), "SCTE35", "SCTE-35", RoleData},
		{"the device's word wins over the number", ip(0x06), "DVB_DolbyDigitalAudio", "Dolby Digital audio (AC-3)", RoleAudio},
		{"case does not matter", ip(2), "mpeg2_video", "MPEG-2 video", RoleVideo},
		{"unknown description with the word video", ip(0x99), "NEW_Fancy_Video", "NEW Fancy Video", RoleVideo},
		{"unknown description with the word audio", nil, "Next_Audio", "Next Audio", RoleAudio},
		{"unknown description falls back to the number's role", ip(0x1B), "Whatever", "Whatever", RoleVideo},
		{"unknown description and no number", nil, "Whatever", "Whatever", RoleData},
		{"number only: AC-3", ip(0x81), "", "Dolby Digital audio (AC-3)", RoleAudio},
		{"number only: E-AC-3", ip(0x87), "", "Dolby Digital Plus audio (E-AC-3)", RoleAudio},
		{"number only: private PES", ip(0x06), "", "Private data (PES)", RoleData},
		{"number only: metadata in PES", ip(0x15), "", "Metadata", RoleData},
		{"number only: VVC", ip(0x33), "", "VVC (H.266) video", RoleVideo},
		{"number only: user private", ip(0xC5), "", "User private", RoleData},
		{"number only: reserved", ip(0x70), "", "Reserved", RoleData},
		{"nothing", nil, "", "", RoleData},
		{"spaces around the description", ip(2), "  MPEG2_Video  ", "MPEG-2 video", RoleVideo},
	}
	for _, tc := range cases {
		text, role := describeType(tc.num, tc.descr)
		if text != tc.text || role != tc.role {
			t.Errorf("%s: got (%q, %s), want (%q, %s)", tc.name, text, role, tc.text, tc.role)
		}
	}
}

// Every name of the device's streamTypeDescr enum has a row in the table (the API document lists them).
func TestDescrTableCoversTheDocumentedEnum(t *testing.T) {
	enum := []string{"MPEG_Reserved", "MPEG1_Video", "MPEG2_Video", "MPEG1_Layer2Audio", "MPEG2_Layer2Audio", "MPEG_PrivateSections",
		"MPEG_PES_PrivateData", "MPEG_13522_MHEG", "MPEG_DSM_CC", "MPEG_ITU_T_Rec_H_222_1", "MPEG_ISO_IEC_13818_6_TypeA",
		"MPEG_ISO_IEC_13818_6_TypeB", "MPEG_ISO_IEC_13818_6_TypeC", "MPEG_ISO_IEC_13818_6_TypeD", "MPEG_Auxiliary", "MPEG_AAC_Audio_ADTS",
		"MPEG4_Part2Video", "MPEG_AAC_Audio_LATM", "MPEG4_SL_PacketizedStream1", "MPEG4_SL_PacketizedStream2",
		"MPEG_SynchronizedDownloadProtocol", "MPEG_MetadataIn_PES_Packets", "MPEG_MetadataInMetadataSections",
		"MPEG_MetadataInDataCarousel", "MPEG_MetadataInObjectCarousel", "MPEG_MetadataInSyncDownloadProtocol", "MPEG_IPMP_Stream",
		"MPEG_H264_Video", "DVB_EBU_TXT", "DVB_DolbyDigitalAudio", "DVB_DolbyDigitalPlusAudio", "DVB_Subtitles", "DCII_MPEG2_Video",
		"ATSC_DolbyDigitalAudio", "ATSC_DolbyDigitalPlusAudio", "ETV_IntegratedSignalingStream", "ETV_Generic_BIF", "ETV_BIF", "NA_VBI",
		"DVB_VBI", "SCTE35", "ApplicationInformationTable", "InvalidEsType", "UserPrivate", "Reserved", "SDI_Video", "SDI_Audio",
		"MPEG_H265_Video", "SMPTE_2038_ANC_Data", "MPEG-H_3D_audio", "VIDEO_AVS+", "DVB_Dolby_AC4_audio", "VIDEO_AVS2", "SMPTE_AES3_Audio",
		"VIDEO_MPEG_H266", "VIDEO_AVS3", "VIDEO_JPEG_XS", "AV1_Video", "DVB_TTML_Subtitles", "AUDIO_VIVID"}
	for _, name := range enum {
		text, role := describeType(nil, name)
		if text == "" || role == "" {
			t.Errorf("%s: (%q, %q)", name, text, role)
		}
		if _, ok := descrTable[strings.ToLower(name)]; !ok {
			t.Errorf("%s is not in the table", name)
		}
	}
}

func TestScrambledState(t *testing.T) {
	yes, no := true, false
	cases := []struct {
		name  string
		flag  *bool
		prop  *int
		state string
	}{
		{"input clear", &no, nil, Clear},
		{"input scrambled", &yes, nil, Scrambled},
		{"nothing known", nil, nil, Unknown},
		{"output present, clear", nil, ip(1), Clear},
		{"output scrambled", nil, ip(1 | 2), Scrambled},
		{"output scrambled at input and left so", nil, ip(1 | 16), Scrambled},
		{"output descrambled", nil, ip(1 | 4 | 16), Descrambled},
		{"output descramble failed wins", nil, ip(1 | 4 | 8 | 16), DescrambleFailed},
		{"output descramble failed alone", nil, ip(8), DescrambleFailed},
		{"output property 0", nil, ip(0), Clear},
		{"the property wins over the flag", &no, ip(2), Scrambled},
	}
	for _, tc := range cases {
		if got := scrambledState(tc.flag, tc.prop); got != tc.state {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.state)
		}
	}
}

func TestMissingAtInput(t *testing.T) {
	if missingAtInput(nil) != nil {
		t.Error("the input side has no such statement")
	}
	if m := missingAtInput(ip(1)); m == nil || *m {
		t.Errorf("bit 0 set reads as present: %v", m)
	}
	if m := missingAtInput(ip(2)); m == nil || !*m {
		t.Errorf("bit 0 clear reads as missing: %v", m)
	}
}

func TestLanguage(t *testing.T) {
	cases := []struct {
		in   vdcm.PIDLanguage
		want Language
	}{
		{vdcm.PIDLanguage{Code: "ENG", AudioType: ip(0)}, Language{Code: "eng", AudioType: ip(0), AudioTypeText: "undefined"}},
		{vdcm.PIDLanguage{Code: "SPA", AudioType: ip(2)}, Language{Code: "spa", AudioType: ip(2), AudioTypeText: "hearing impaired"}},
		{vdcm.PIDLanguage{Code: "deu", AudioType: ip(3)}, Language{Code: "deu", AudioType: ip(3), AudioTypeText: "visual impaired commentary"}},
		{vdcm.PIDLanguage{Code: "fra", AudioType: ip(1)}, Language{Code: "fra", AudioType: ip(1), AudioTypeText: "clean effects"}},
		{vdcm.PIDLanguage{Code: "ENG", AudioType: ip(4)}, Language{Code: "eng", AudioType: ip(4), AudioTypeText: "undefined"}}, // the doc's own example value
		{vdcm.PIDLanguage{Code: "ENG"}, Language{Code: "eng", AudioTypeText: "undefined"}},
	}
	for _, tc := range cases {
		if got := language(tc.in); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%+v: %+v, want %+v", tc.in, got, tc.want)
		}
	}
}

func TestAlarmPIDs(t *testing.T) {
	set := alarmPIDs([]Alarm{
		{ID: "a2", PIDs: []string{"481", "0x1E2", " 17 "}},
		{ID: "a1", PIDs: []string{"481", "481"}},
		{ID: "a3", PIDs: []string{"abc", "-1", "9000", "0x", "12abc", "", "0xZZ"}},
		{ID: "a4"},
	})
	want := pidSet{481: {"a1", "a2"}, 0x1E2: {"a2"}, 17: {"a2"}}
	if !reflect.DeepEqual(set, want) {
		t.Errorf("%v, want %v", set, want)
	}
}

func build(t *testing.T, body string) (programs []Program, unref, emm []CA, custom []Custom) {
	t.Helper()
	st := decodeWithAdapter(t, body)
	return buildPrograms(st)
}

// decodeWithAdapter runs a body through the real adapter (fake device) so that the tests of the normaliser see what
// the adapter really hands over.
func decodeWithAdapter(t *testing.T, body string) vdcm.PIDStructure {
	t.Helper()
	d := newDevice(t)
	d.set(func(d *fakeDevice) { d.body["pids"] = body })
	st, err := d.client(t).PIDs(t.Context(), vdcm.PIDRef{Kind: vdcm.KindSource, NativeID: "x1"})
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestBuildProgramsOwnerExample(t *testing.T) {
	programs, unref, emm, custom := build(t, ownerPIDs)
	if len(programs) != 1 || len(unref) != 0 || len(emm) != 0 || len(custom) != 0 {
		t.Fatalf("%+v %v %v %v", programs, unref, emm, custom)
	}
	p := programs[0]
	if *p.SID != 1 || p.Name != "ULTRA Champions League" || p.PMT.PID != 480 || p.PMT.Hex != "0x01E0" || p.PCR.PID != 481 {
		t.Errorf("programme: %+v", p)
	}
	type row struct {
		pid  int
		role []string
		typ  string
		lang string
	}
	var got []row
	for _, s := range p.Streams {
		r := row{pid: s.PID, role: s.Role, typ: s.TypeText}
		if len(s.Languages) > 0 {
			r.lang = s.Languages[0].Code
		}
		got = append(got, r)
	}
	want := []row{
		{480, []string{RolePMT}, "", ""},
		{201, []string{RoleAudio}, "Dolby Digital audio (AC-3)", "eng"},
		{202, []string{RoleAudio}, "Dolby Digital audio (AC-3)", "spa"},
		{481, []string{RolePCR, RoleVideo}, "MPEG-2 video", ""},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("rows:\n got  %+v\n want %+v", got, want)
	}
	for _, s := range p.Streams {
		if s.PID != 480 && (s.Scrambled != Clear || s.StreamTypeHex == "" || s.DeviceType == "") {
			t.Errorf("stream %d: %+v", s.PID, s)
		}
	}
	if p.Streams[1].StreamTypeHex != "0x81" || p.Streams[3].StreamTypeHex != "0x02" || p.Streams[1].DeviceType != "DVB_DolbyDigitalAudio" {
		t.Errorf("type facts kept as given: %+v %+v", p.Streams[1], p.Streams[3])
	}
}

func TestBuildProgramsMPTS(t *testing.T) {
	body := `{"services": [
	  {"inputSID": 1, "serviceName": "One", "pmt": 100, "pcr": 101, "ecm": [{"pid": 188, "caSystem_id": 2305}],
	   "es": [{"pid": 101, "streamType": 27, "streamTypeDescr": "MPEG_H264_Video", "scrambled": true, "ecm": [{"pid": 178, "caSystem_id": 2305}]},
	          {"pid": 102, "streamType": 15, "streamTypeDescr": "MPEG_AAC_Audio_ADTS", "scrambled": true}]},
	  {"inputSID": 2, "serviceName": "Two", "pmt": 200, "pcr": 250, "es": [{"pid": 201, "streamType": 36, "streamTypeDescr": "MPEG_H265_Video"}]},
	  {"inputSID": 3, "serviceName": "Three", "es": [{"pid": 301, "streamType": 134, "streamTypeDescr": "SCTE35"}]}],
	  "emm_pids": [{"pid": 109, "caSystem_id": 168}], "unref_pids": [{"pid": 117}]}`
	programs, unref, emm, _ := build(t, body)
	if len(programs) != 3 {
		t.Fatalf("%d programmes", len(programs))
	}
	one := programs[0]
	if len(one.Streams) != 3 || one.Streams[0].Role[0] != RolePMT || !reflect.DeepEqual(one.Streams[1].Role, []string{RolePCR, RoleVideo}) ||
		one.Streams[2].Scrambled != Scrambled {
		t.Errorf("one: %+v", one.Streams)
	}
	if one.ECM[0].Hex != "0x00BC" || one.ECM[0].CASystemHex != "0x0901" || !reflect.DeepEqual(one.ECM[0].Role, []string{RoleECM}) ||
		one.Streams[1].ECM[0].PID == nil || *one.Streams[1].ECM[0].PID != 178 {
		t.Errorf("ecm: %+v %+v", one.ECM, one.Streams[1].ECM)
	}
	// The PCR rides on PID 250, which carries no stream: its own row, after the streams.
	two := programs[1]
	last := two.Streams[len(two.Streams)-1]
	if len(two.Streams) != 3 || last.PID != 250 || !reflect.DeepEqual(last.Role, []string{RolePCR}) || last.StreamType != nil || last.TypeText != "" {
		t.Errorf("two: %+v", two.Streams)
	}
	// No PMT, no PCR: only the streams.
	three := programs[2]
	if three.PMT != nil || three.PCR != nil || len(three.Streams) != 1 || three.Streams[0].Role[0] != RoleData || three.Streams[0].TypeText != "SCTE-35" {
		t.Errorf("three: %+v", three)
	}
	if len(emm) != 1 || emm[0].Role[0] != RoleEMM || emm[0].Hex != "0x006D" || *emm[0].CASystemID != 168 || len(unref) != 1 || unref[0].Role[0] != RoleUnref || *unref[0].PID != 117 {
		t.Errorf("emm %+v unref %+v", emm, unref)
	}
}

func TestBuildProgramsOutputSide(t *testing.T) {
	body := `{"services": [{"serviceUUID": "os-1", "outputSID": 7, "serviceName": "Out",
	   "pmtPid": {"pid": 110, "pidProperty": 1}, "pcrPid": {"pid": 111, "pidProperty": 1},
	   "es": [{"pid": 111, "sourcePid": 401, "streamType": 2, "streamTypeDescr": "MPEG2_Video", "pidProperty": 1 },
	          {"pid": 159, "sourcePid": 400, "streamType": 129, "streamTypeDescr": "ATSC_DolbyDigitalAudio", "pidProperty": 19},
	          {"pid": 160, "sourcePid": 402, "streamType": 129, "streamTypeDescr": "ATSC_DolbyDigitalAudio", "pidProperty": 21},
	          {"pid": 161, "sourcePid": 403, "streamType": 129, "streamTypeDescr": "ATSC_DolbyDigitalAudio", "pidProperty": 13},
	          {"pid": 162, "sourcePid": 404, "streamType": 6, "streamTypeDescr": "DVB_Subtitles", "pidProperty": 0}]}],
	  "emm_pids": [{"pid": null, "caSystem_id": 168, "source": {"sourceId": "s-1", "sourceUrl": "srt://u:p@h:1234?passphrase=x", "pid": 109}}],
	  "unref_pids": [{"pid": 120, "source": {"sourceId": "s-1", "pid": 117}}],
	  "custom_service_pids": [{"outputSID": 7, "streamType": 134, "preferredOutputPid": 700}]}`
	programs, unref, emm, custom := build(t, body)
	p := programs[0]
	if p.PMT.PIDProperty == nil || *p.PMT.PIDProperty != 1 {
		t.Errorf("pmt property: %+v", p.PMT)
	}
	by := map[int]Stream{}
	for _, s := range p.Streams {
		by[s.PID] = s
	}
	if s := by[111]; !reflect.DeepEqual(s.Role, []string{RolePCR, RoleVideo}) || *s.SourcePID != 401 || s.Scrambled != Clear || *s.MissingAtInput {
		t.Errorf("111: %+v", s)
	}
	if s := by[159]; s.Scrambled != Scrambled || *s.SourcePID != 400 || *s.PIDProperty != 19 {
		t.Errorf("159 (scrambled at input and output): %+v", s)
	}
	if s := by[160]; s.Scrambled != Descrambled {
		t.Errorf("160: %+v", s)
	}
	if s := by[161]; s.Scrambled != DescrambleFailed {
		t.Errorf("161: %+v", s)
	}
	if s := by[162]; !*s.MissingAtInput || s.Scrambled != Clear || s.TypeText != "DVB subtitles" {
		t.Errorf("162: %+v", s)
	}
	if emm[0].PID != nil || emm[0].Hex != "" || *emm[0].Source.PID != 109 || emm[0].Source.SourceID != "s-1" {
		t.Errorf("emm: %+v", emm[0])
	}
	if b, _ := json.Marshal(emm); strings.Contains(string(b), "passphrase=x") || strings.Contains(string(b), "u:p") {
		t.Errorf("the source URL leaks: %s", b)
	}
	if *unref[0].PID != 120 || *unref[0].Source.PID != 117 {
		t.Errorf("unref: %+v", unref)
	}
	if len(custom) != 1 || *custom[0].PID != 700 || custom[0].Hex != "0x02BC" || custom[0].TypeText != "SCTE-35" || custom[0].Role[0] != RoleCustom || *custom[0].OutputSID != 7 {
		t.Errorf("custom: %+v", custom)
	}
}

func TestMarkAlarms(t *testing.T) {
	programs, unref, emm, custom := build(t, `{"services": [{"inputSID": 1, "pmt": 100, "pcr": 101, "ecm": [{"pid": 188}],
	  "es": [{"pid": 101, "streamType": 2, "ecm": [{"pid": 178}]}, {"pid": 102, "streamType": 3}]}],
	  "emm_pids": [{"pid": 109}], "unref_pids": [{"pid": 117}]}`)
	markAlarms(alarmPIDs([]Alarm{
		{ID: "cc", PIDs: []string{"101"}}, {ID: "pmt", PIDs: []string{"100"}}, {ID: "unref", PIDs: []string{"117"}},
		{ID: "emm", PIDs: []string{"109"}}, {ID: "ecm", PIDs: []string{"188", "178"}}, {ID: "none"},
	}), programs, unref, emm, custom)
	ids := func(s Stream) []string { return s.AlarmIDs }
	st := programs[0].Streams
	if !reflect.DeepEqual(ids(st[0]), []string{"pmt"}) || !reflect.DeepEqual(ids(st[1]), []string{"cc"}) || len(ids(st[2])) != 0 {
		t.Errorf("streams: %+v", st)
	}
	if !reflect.DeepEqual(programs[0].ECM[0].AlarmIDs, []string{"ecm"}) || !reflect.DeepEqual(st[1].ECM[0].AlarmIDs, []string{"ecm"}) ||
		!reflect.DeepEqual(unref[0].AlarmIDs, []string{"unref"}) || !reflect.DeepEqual(emm[0].AlarmIDs, []string{"emm"}) {
		t.Errorf("ecm/unref/emm: %+v %+v %+v", programs[0].ECM, unref, emm)
	}
	// A row with an alarm id always has a list (never null) in the JSON.
	b, _ := json.Marshal(programs)
	if strings.Contains(string(b), `"alarmIds":null`) {
		t.Errorf("alarmIds must never be null: %s", b)
	}
}

// Empty and odd payloads give an answer with empty lists, never null lists and never a panic.
func TestBuildProgramsEmptyAndOdd(t *testing.T) {
	for _, body := range []string{`{}`, `[]`, `null`, `{"services": []}`, `{"services": [{"id": "x"}]}`, `{"services": [null, 5, {"es": 3}]}`, `"text"`} {
		programs, unref, emm, custom := build(t, body)
		b, err := json.Marshal(map[string]any{"programs": programs, "unref": unref, "emm": emm, "custom": custom})
		if err != nil || strings.Contains(string(b), "null") {
			t.Errorf("%s: %s %v", body, b, err)
		}
	}
	// A programme with nothing in it is still a programme.
	programs, _, _, _ := build(t, `{"services": [{"inputSID": 9}]}`)
	if len(programs) != 1 || *programs[0].SID != 9 || len(programs[0].Streams) != 0 || programs[0].PMT != nil {
		t.Errorf("%+v", programs)
	}
}
