package vdcm

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func fp(v float64) *float64 { return &v }

// The owner's example (the GUI tree of docs/DESIGN_PID_LIST.md section 2.2): one programme, PMT 480, PCR 481,
// ES 201 and 202 Dolby Digital (eng, spa), ES 481 MPEG-2 video, no unreferenced and no EMM PIDs.
const ownerExamplePIDs = `{
  "services": [{
    "serviceUUID": "00010000-0000-0009-0000-000100000001", "inputSID": 1, "serviceName": "ULTRA Champions League",
    "pmt": 480, "pcr": 481, "ecm": [],
    "es": [
      {"pid": 201, "componentTag": 255, "streamType": 129, "streamTypeDescr": "DVB_DolbyDigitalAudio", "scrambled": false,
       "language": [{"langCode": "ENG", "audioType": 0}], "ecm": []},
      {"pid": 202, "componentTag": 255, "streamType": 129, "streamTypeDescr": "DVB_DolbyDigitalAudio", "scrambled": false,
       "language": [{"langCode": "SPA", "audioType": 0}], "ecm": []},
      {"pid": 481, "componentTag": 1, "streamType": 2, "streamTypeDescr": "MPEG2_Video", "scrambled": false, "language": [], "ecm": []}
    ]}],
  "emm_pids": [], "unref_pids": []
}`

func TestDecodePIDsOwnerExample(t *testing.T) {
	st, bare, err := decodePIDs([]byte(ownerExamplePIDs))
	if err != nil || bare {
		t.Fatalf("err %v bare %v", err, bare)
	}
	want := PIDStructure{Programs: []PIDProgram{{
		ServiceUUID: "00010000-0000-0009-0000-000100000001", SID: ip(1), Name: "ULTRA Champions League",
		PMT: &PIDPoint{PID: 480}, PCR: &PIDPoint{PID: 481},
		Streams: []PIDES{
			{PID: 201, StreamType: ip(0x81), Descr: "DVB_DolbyDigitalAudio", Scrambled: boolp(false), Languages: []PIDLanguage{{Code: "ENG", AudioType: ip(0)}}},
			{PID: 202, StreamType: ip(0x81), Descr: "DVB_DolbyDigitalAudio", Scrambled: boolp(false), Languages: []PIDLanguage{{Code: "SPA", AudioType: ip(0)}}},
			{PID: 481, ComponentTag: ip(1), StreamType: ip(2), Descr: "MPEG2_Video", Scrambled: boolp(false)},
		},
	}}}
	if !reflect.DeepEqual(st, want) {
		t.Fatalf("got  %+v\nwant %+v", st, want)
	}
}

func TestDecodePIDsMPTS(t *testing.T) {
	body := `{
	 "services": [
	  {"inputSID": 1, "serviceName": "One", "pmt": 100, "pcr": 101, "ecm": [{"pid": 188, "caSystem_id": 143}],
	   "es": [{"pid": "101", "streamType": "27", "streamTypeDescr": "MPEG_H264_Video", "scrambled": true,
	           "ecm": [{"pid": 178, "caSystem_id": 143}]},
	          {"pid": "0x66", "streamType": 15, "streamTypeDescr": "MPEG_AAC_Audio_ADTS", "language": [{"langCode": "DEU", "audioType": 4}]}]},
	  {"inputSID": 2, "serviceName": "Two", "pmt": 200, "pcr": 200, "es": [{"pid": 201, "streamType": 36, "streamTypeDescr": "MPEG_H265_Video"}]},
	  {"inputSID": 3, "pmt": 300, "es": []}
	 ],
	 "emm_pids": [{"pid": 109, "caSystem_id": 168}, {"pid": null}],
	 "unref_pids": [{"pid": 117}, {"pid": 8192}]
	}`
	st, bare, err := decodePIDs([]byte(body))
	if err != nil || bare {
		t.Fatalf("err %v bare %v", err, bare)
	}
	if len(st.Programs) != 3 {
		t.Fatalf("programmes: %+v", st.Programs)
	}
	one := st.Programs[0]
	if len(one.Streams) != 2 || one.Streams[0].PID != 101 || one.Streams[1].PID != 0x66 {
		t.Errorf("string and hex PIDs: %+v", one.Streams)
	}
	if one.Streams[0].Scrambled == nil || !*one.Streams[0].Scrambled || *one.Streams[0].StreamType != 27 {
		t.Errorf("scrambled / string stream type: %+v", one.Streams[0])
	}
	if len(one.ECM) != 1 || *one.ECM[0].PID != 188 || *one.ECM[0].CASystemID != 143 || *one.Streams[0].ECM[0].PID != 178 {
		t.Errorf("ecm: %+v %+v", one.ECM, one.Streams[0].ECM)
	}
	if got := one.Streams[1].Languages; len(got) != 1 || got[0].Code != "DEU" || *got[0].AudioType != 4 {
		t.Errorf("language keeps the raw audio type: %+v", got)
	}
	if st.Programs[2].PCR != nil || st.Programs[2].PMT == nil || st.Programs[2].PMT.PID != 300 {
		t.Errorf("a programme with no PCR and no streams: %+v", st.Programs[2])
	}
	if len(st.EMM) != 1 || *st.EMM[0].PID != 109 || *st.EMM[0].CASystemID != 168 {
		t.Errorf("emm: %+v", st.EMM)
	}
	if len(st.Unreferenced) != 1 || *st.Unreferenced[0].PID != 117 {
		t.Errorf("unreferenced: %+v", st.Unreferenced)
	}
	if st.Dropped != 2 {
		t.Errorf("an EMM with no PID and a PID of 8192 are dropped and counted: %d", st.Dropped)
	}
}

func TestDecodePIDsOutputSide(t *testing.T) {
	body := `{
	 "services": [{"serviceUUID": "u-1", "outputSID": 7, "serviceName": "Out",
	   "pmtPid": {"pid": 110, "pidProperty": 1}, "pcrPid": {"pid": 111, "pidProperty": 3},
	   "pmt": 999, "pcr": 998,
	   "ecm": [{"pid": 188, "caSystem_id": 143, "pidProperty": 2}],
	   "es": [{"pid": 159, "sourcePid": 400, "streamType": 8, "streamTypeDescr": "MPEG2_Layer2Audio", "pidProperty": 5,
	           "language": [{"langCode": "eng"}], "ecm": []},
	          {"pid": 111, "sourcePid": 401, "streamType": 2, "streamTypeDescr": "MPEG2_Video", "pidProperty": 9}]}],
	 "emm_pids": [{"pid": null, "caSystem_id": 168, "fixedPidRemap": false,
	               "source": {"sourceId": "0001fffc-0000-0003-0000-000000000007", "sourceUrl": "https://user:pw@10.0.0.1:8443/api/v2/Sources/x?token=abc", "pid": 109}}],
	 "unref_pids": [{"pid": 120, "source": {"sourceId": "s-2", "pid": 117}}, {"pid": null, "source": {"sourceId": "s-3", "pid": 118}}],
	 "custom_service_pids": [{"outputSID": 7, "streamType": 6, "preferredOutputPid": 700}, {"outputSID": 7, "streamType": 134, "source": {"sourceId": "s-1", "pid": 500}}]
	}`
	st, _, err := decodePIDs([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	p := st.Programs[0]
	if *p.SID != 7 || p.PMT.PID != 110 || *p.PMT.Property != 1 || p.PCR.PID != 111 || *p.PCR.Property != 3 {
		t.Errorf("the object forms win over the deprecated flat numbers: %+v %+v", p.PMT, p.PCR)
	}
	if *p.ECM[0].Property != 2 {
		t.Errorf("ecm property: %+v", p.ECM)
	}
	es := p.Streams[0]
	if es.PID != 159 || *es.SourcePID != 400 || *es.Property != 5 || es.Scrambled != nil || es.Languages[0].AudioType != nil {
		t.Errorf("output stream: %+v", es)
	}
	e := st.EMM[0]
	if e.PID != nil || *e.CASystemID != 168 || e.Source == nil || *e.Source.PID != 109 {
		t.Fatalf("emm with no output PID and its source: %+v", e)
	}
	if strings.Contains(e.Source.URL, "pw") || strings.Contains(e.Source.URL, "abc") || strings.Contains(e.Source.URL, "user") {
		t.Errorf("source URL leaks credentials or a token: %q", e.Source.URL)
	}
	if len(st.Unreferenced) != 2 || *st.Unreferenced[0].PID != 120 || st.Unreferenced[1].PID != nil || *st.Unreferenced[1].Source.PID != 118 {
		t.Errorf("unreferenced: %+v", st.Unreferenced)
	}
	if len(st.Custom) != 2 || *st.Custom[0].PID != 700 || *st.Custom[1].Source.PID != 500 || *st.Custom[1].StreamType != 134 {
		t.Errorf("custom: %+v", st.Custom)
	}
}

func TestDecodePIDsInputServiceShapes(t *testing.T) {
	one := `{"serviceUUID": "u", "inputSID": 5, "serviceName": "Svc", "pmt": 50, "pcr": 51, "es": [{"pid": 51, "streamType": 2}]}`
	for name, body := range map[string]string{
		"the service object itself": one,
		"a services list":           `{"services": [` + one + `]}`,
		"a bare list":               `[` + one + `]`,
	} {
		st, bare, err := decodePIDs([]byte(body))
		if err != nil || bare || len(st.Programs) != 1 || *st.Programs[0].SID != 5 || len(st.Programs[0].Streams) != 1 {
			t.Errorf("%s: %+v bare=%v err=%v", name, st, bare, err)
		}
	}
}

// Empty and odd payloads never panic and never fail the whole answer; only text that is not JSON does.
func TestDecodePIDsOddPayloads(t *testing.T) {
	ok := []string{
		`{}`, `[]`, `null`, `"text"`, `12`, `true`, `{"services": null}`, `{"services": "x"}`, `{"services": {}}`,
		`{"services": [null, 5, "a", [], {}]}`, `{"services": [{"es": "x", "pmt": {"pid": "z"}, "pcr": [1]}]}`,
		`{"services": [{"inputSID": 1, "es": [null, 3, {"pid": -1}, {"pid": 99999}, {"pid": {"a": 1}}, {"pid": 1e3, "language": "x"}]}]}`,
		`{"emm_pids": "x", "unref_pids": {"a": 1}, "custom_service_pids": [1, null, {"source": 3}]}`,
		`{"services": [{"inputSID": "1", "serviceName": 7, "es": [{"pid": "17", "scrambled": "true", "streamTypeDescr": {"x": 1}}]}]}`,
		`{"services": [{"es": [{"pid": 1.5}]}]}`,
	}
	for _, body := range ok {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("panic on %s: %v", body, r)
				}
			}()
			if _, _, err := decodePIDs([]byte(body)); err != nil {
				t.Errorf("%s: %v", body, err)
			}
		}()
	}
	for _, body := range []string{``, `not json`, `{"services": [`, `<html>`} {
		if _, _, err := decodePIDs([]byte(body)); !errors.Is(err, ErrDecode) {
			t.Errorf("%q should be ErrDecode, got %v", body, err)
		}
	}
	st, _, _ := decodePIDs([]byte(`{"services": [{"inputSID": "1", "serviceName": 7, "es": [{"pid": "17", "scrambled": "true", "streamTypeDescr": {"x": 1}}]}]}`))
	if len(st.Programs) != 1 || *st.Programs[0].SID != 1 || st.Programs[0].Streams[0].PID != 17 || !*st.Programs[0].Streams[0].Scrambled {
		t.Errorf("wrong JSON types decode to what they can: %+v", st)
	}
}

func TestDecodePIDsBareReferences(t *testing.T) {
	_, bare, err := decodePIDs([]byte(`{"services": [{"id": "00010000-0000-0009-0000-000100000001"}, {"id": "x"}]}`))
	if err != nil || !bare {
		t.Fatalf("a list of references is bare: %v %v", bare, err)
	}
	_, bare, _ = decodePIDs([]byte(`{"services": []}`))
	if bare {
		t.Error("an empty list is an empty answer, not references")
	}
}

func TestDecodePIDBitrates(t *testing.T) {
	cases := []struct {
		name string
		body string
		want PIDBitrates
	}{
		{"numbers", `{"totalBitrates": [20.0, 19.9, 19.8, 20.1], "stuffingBitrates": [1.3, 1.6, 1.3, 6.5],
		  "pidBitrates": [{"pid": 1440, "name": "ES", "esType": "AAC audio (ADTS)", "bitrates": [0.136864, 0.13429, 0.0, 0.14288]}]}`,
			PIDBitrates{Total: PIDRates{fp(20), fp(19.9), fp(19.8), fp(20.1)}, Stuffing: PIDRates{fp(1.3), fp(1.6), fp(1.3), fp(6.5)},
				PIDs: []PIDRate{{PID: 1440, Name: "ES", ESType: "AAC audio (ADTS)", PIDRates: PIDRates{fp(0.136864), fp(0.13429), fp(0), fp(0.14288)}}}}},
		{"strings", `{"pidBitrates": [{"pid": "17", "name": "ES", "bitrates": ["2.1", "3,5", " 6.454 ", "23.111"]}]}`,
			PIDBitrates{PIDs: []PIDRate{{PID: 17, Name: "ES", PIDRates: PIDRates{fp(2.1), fp(3.5), fp(6.454), fp(23.111)}}}}},
		{"the document's own example shape", `{"payloadBitrates": ["[2.1, 3.5, 6.454, 23.111]", "[1, 1, 1, 1]"],
		  "pidBitrates": [{"pid": 6, "name": "name", "bitrates": ["[2.1, 3.5, 6.454, 23.111]", "[2.1, 3.5, 6.454, 23.111]"]}]}`,
			PIDBitrates{Payload: PIDRates{fp(2.1), fp(3.5), fp(6.454), fp(23.111)},
				PIDs: []PIDRate{{PID: 6, Name: "name", PIDRates: PIDRates{fp(2.1), fp(3.5), fp(6.454), fp(23.111)}}}}},
		{"a PID twice keeps both rows in order", `{"pidBitrates": [
		  {"pid": 1424, "name": "PCR", "esType": "--", "bitrates": [0, 0, 0, 0]},
		  {"pid": 1424, "name": "ES", "esType": "H264 video", "bitrates": [1.5, 1.4, 1.0, 2.0]}]}`,
			PIDBitrates{PIDs: []PIDRate{
				{PID: 1424, Name: "PCR", ESType: "--", PIDRates: PIDRates{fp(0), fp(0), fp(0), fp(0)}},
				{PID: 1424, Name: "ES", ESType: "H264 video", PIDRates: PIDRates{fp(1.5), fp(1.4), fp(1), fp(2)}}}}},
		{"missing figures stay missing", `{"pidBitrates": [{"pid": 5}, {"pid": 6, "bitrates": [1.5]}, {"pid": 7, "bitrates": null},
		  {"pid": 8, "bitrates": ["x", null, 3, 4]}]}`,
			PIDBitrates{PIDs: []PIDRate{
				{PID: 5}, {PID: 6, PIDRates: PIDRates{Current: fp(1.5)}}, {PID: 7},
				{PID: 8, PIDRates: PIDRates{Max: nil, Min: fp(3)}}}}},
		{"a service answer", `{"bitrates": [18.6, 18.3, 13.4, 18.6], "pidBitrates": []}`,
			PIDBitrates{Total: PIDRates{fp(18.6), fp(18.3), fp(13.4), fp(18.6)}}},
		{"no PID is dropped", `{"pidBitrates": [{"name": "ES", "bitrates": [1,1,1,1]}, {"pid": -3}, {"pid": 70000}, 5, null]}`,
			PIDBitrates{Dropped: 5}},
		{"odd", `{"pidBitrates": "x", "totalBitrates": {"a": 1}}`, PIDBitrates{}},
		{"empty", `{}`, PIDBitrates{}},
	}
	for _, tc := range cases {
		got, err := decodePIDBitrates([]byte(tc.body))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		got.Keys = nil // the member names are checked in TestDecodePIDBitratesKeys
		// {"pid": 8, "bitrates": ["x", null, 3, 4]} reads as nil, nil, 3, 4
		if tc.name == "missing figures stay missing" {
			tc.want.PIDs[3].PIDRates = PIDRates{Min: fp(3), Max: fp(4)}
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s:\n got  %+v\n want %+v", tc.name, got, tc.want)
		}
	}
	for _, body := range []string{``, `nope`, `{"pidBitrates": [`} {
		if _, err := decodePIDBitrates([]byte(body)); !errors.Is(err, ErrDecode) {
			t.Errorf("%q should be ErrDecode, got %v", body, err)
		}
	}
}

const srcQ = "/Bitrates?includePids=true&includeServices=true&includeServicePids=true"

// A Source's PID rates may come top-level, nested in serviceBitrates[].pidBitrates, or both.
func TestDecodePIDBitratesSourceShapes(t *testing.T) {
	row := func(pid int, name, es string, cur float64) PIDRate {
		return PIDRate{PID: pid, Name: name, ESType: es, PIDRates: PIDRates{Current: fp(cur), Avg: fp(cur), Min: fp(cur), Max: fp(cur)}}
	}
	cases := []struct {
		name string
		body string
		want []PIDRate
	}{
		{"top-level only", `{"totalBitrates": [20, 20, 20, 20], "pidBitrates": [
		  {"pid": 481, "name": "ES", "bitrates": [1.5, 1.5, 1.5, 1.5]}, {"pid": 201, "name": "ES", "bitrates": [0.4, 0.4, 0.4, 0.4]}]}`,
			[]PIDRate{row(481, "ES", "", 1.5), row(201, "ES", "", 0.4)}},
		{"nested only", `{"totalBitrates": [20, 20, 20, 20], "serviceBitrates": [
		  {"inputServiceUuid": "a", "serviceName": "One", "bitrates": [2, 2, 2, 2], "pidBitrates": [
		    {"pid": 481, "name": "ES", "esType": "H264 video", "bitrates": [1.5, 1.5, 1.5, 1.5]}]},
		  {"inputServiceUuid": "b", "serviceName": "Two", "pidBitrates": [
		    {"pid": 201, "name": "ES", "esType": "AAC audio", "bitrates": ["0.4", "0.4", "0.4", "0.4"]}]}]}`,
			[]PIDRate{row(481, "ES", "H264 video", 1.5), row(201, "ES", "AAC audio", 0.4)}},
		{"both, a row in both places is kept once, top-level rows first", `{"pidBitrates": [
		  {"pid": 481, "name": "ES", "esType": "H264 video", "bitrates": [1.5, 1.5, 1.5, 1.5]},
		  {"pid": 0, "name": "PAT", "bitrates": [0.1, 0.1, 0.1, 0.1]}],
		  "serviceBitrates": [
		  {"pidBitrates": [{"pid": 481, "name": "ES", "esType": "H264 video", "bitrates": [9, 9, 9, 9]},
		                   {"pid": 201, "name": "ES", "esType": "AAC audio", "bitrates": [0.4, 0.4, 0.4, 0.4]}]},
		  {"pidBitrates": [{"pid": 201, "name": "ES", "esType": "AAC audio", "bitrates": [0.4, 0.4, 0.4, 0.4]},
		                   {"pid": 481, "name": "PCR", "esType": "--", "bitrates": [0, 0, 0, 0]}]}]}`,
			[]PIDRate{row(481, "ES", "H264 video", 1.5), row(0, "PAT", "", 0.1), row(201, "ES", "AAC audio", 0.4), row(481, "PCR", "--", 0)}},
		{"odd nested entries never fail", `{"serviceBitrates": [null, 5, "x", {"pidBitrates": "x"}, {"pidBitrates": [null, {"pid": 70000}, {"pid": 7}]}]}`,
			[]PIDRate{{PID: 7}}},
	}
	for _, tc := range cases {
		got, err := decodePIDBitrates([]byte(tc.body))
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		if !reflect.DeepEqual(got.PIDs, tc.want) {
			t.Errorf("%s:\n got  %+v\n want %+v", tc.name, got.PIDs, tc.want)
		}
	}
}

// The real capture of a Source's Bitrates?includeServices=true carries the totals and the per-service totals but no
// PID row at all: totals decode, there are no PIDs, and the member names are what the debug log will show.
func TestDecodePIDBitratesRealSourceCapture(t *testing.T) {
	dir := capturePath(t, "192.0.2.103")
	files, _ := filepath.Glob(filepath.Join(dir, "api_v2_Sources_*_Bitrates_includeServices_true.json"))
	if len(files) == 0 {
		t.Skip("lab capture not available")
	}
	body, err := os.ReadFile(files[0])
	if err != nil {
		t.Skip(err)
	}
	got, err := decodePIDBitrates(body)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.PIDs) != 0 || got.Dropped != 0 {
		t.Errorf("no PID rows are in this capture: %+v", got.PIDs)
	}
	if got.Total.Current == nil || *got.Total.Current != 20.000192 || *got.Total.Max != 20.000192 || got.Total.Min == nil || *got.Total.Min != 0 {
		t.Errorf("total: %+v", got.Total)
	}
	if got.Stuffing.Current == nil || *got.Stuffing.Current != 2.80496 || *got.Stuffing.Max != 19.894912 {
		t.Errorf("stuffing: %+v", got.Stuffing)
	}
	if want := []string{"serviceBitrates", "sourceUuid", "stuffingBitrates", "totalBitrates"}; !reflect.DeepEqual(got.Keys, want) {
		t.Errorf("keys %v", got.Keys)
	}
}

// The real answer of the lab's output TS (vDCM-Source-01, ULTRA Champions League): the top-level pidBitrates holds only
// the system PIDs, there is a payload and stuffing, and no serviceBitrates at all.
const labOutputTSBitrates = `{"outputTSUuid": "00010000-0000-0009-0000-000000000001",
  "payloadBitrates": [12.823104, 10.378213, 0.006016, 16.244704], "stuffingBitrates": [7.176896, 9.621787, 3.755296, 19.993984],
  "pidBitrates": [
    {"pid": 0, "name": "PAT", "bitrates": [0.003008, 0.003166, 0.003008, 0.004512]},
    {"pid": 1, "name": "CAT", "bitrates": [0.003008, 0.003166, 0.003008, 0.004512]},
    {"pid": 17, "name": "SDTa", "bitrates": [0.001504, 0.000761, 0, 0.001504]}]}`

func TestDecodePIDBitratesLabOutputTSAnswer(t *testing.T) {
	got, err := decodePIDBitrates([]byte(labOutputTSBitrates))
	if err != nil {
		t.Fatal(err)
	}
	want := []PIDRate{
		{PID: 0, Name: "PAT", PIDRates: PIDRates{fp(0.003008), fp(0.003166), fp(0.003008), fp(0.004512)}},
		{PID: 1, Name: "CAT", PIDRates: PIDRates{fp(0.003008), fp(0.003166), fp(0.003008), fp(0.004512)}},
		{PID: 17, Name: "SDTa", PIDRates: PIDRates{fp(0.001504), fp(0.000761), fp(0), fp(0.001504)}},
	}
	if !reflect.DeepEqual(got.PIDs, want) {
		t.Errorf("rows: %+v", got.PIDs)
	}
	if got.Payload.Current == nil || *got.Payload.Current != 12.823104 || *got.Payload.Max != 16.244704 || got.Total.Any() {
		t.Errorf("payload %+v total %+v", got.Payload, got.Total)
	}
	if got.Stuffing.Min == nil || *got.Stuffing.Min != 3.755296 {
		t.Errorf("stuffing %+v", got.Stuffing)
	}
}

// The same output TS when the device also nests the PMT, ES and PCR rates under serviceBitrates[].pidBitrates
// (BitratesOutputTSs_serviceBitrates_pidBitrates: pid, name, esType, bitrates): the system rows stay first, the ES rows
// follow, a system row seen again is not repeated.
func TestDecodePIDBitratesOutputTSNestedES(t *testing.T) {
	body := `{"payloadBitrates": [12.8, 10.3, 0.006, 16.2], "pidBitrates": [
	  {"pid": 0, "name": "PAT", "bitrates": [0.003, 0.003, 0.003, 0.004]},
	  {"pid": 17, "name": "SDTa", "bitrates": [0.0015, 0.0007, 0, 0.0015]}],
	  "serviceBitrates": [{"outputServiceUuid": "u", "serviceName": "ULTRA Champions League", "bitrates": [12, 10, 5, 16], "pidBitrates": [
	    {"pid": 0, "name": "PAT", "esType": "--", "bitrates": [0.003, 0.003, 0.003, 0.004]},
	    {"pid": 480, "name": "PMT", "esType": "--", "bitrates": [0.002, 0.002, 0.002, 0.003]},
	    {"pid": 201, "name": "ES", "esType": "AC3 audio", "bitrates": [0.192, 0.192, 0.188, 0.196]},
	    {"pid": 481, "name": "PCR", "esType": "--", "bitrates": [0, 0, 0, 0]},
	    {"pid": 481, "name": "ES", "esType": "MPEG-2 video", "bitrates": [11.2, 10.6, 7.9, 12.3]}]}]}`
	got, err := decodePIDBitrates([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, r := range got.PIDs {
		order = append(order, r.Name+":"+strconv.Itoa(r.PID))
	}
	if want := []string{"PAT:0", "SDTa:17", "PMT:480", "ES:201", "PCR:481", "ES:481"}; !reflect.DeepEqual(order, want) {
		t.Errorf("rows %v", order)
	}
	if got.PIDs[0].ESType != "--" {
		t.Errorf("an empty esType takes the nested one: %+v", got.PIDs[0])
	}
	if got.Payload.Current == nil || *got.Payload.Current != 12.8 || *got.PIDs[5].Current != 11.2 {
		t.Errorf("%+v", got)
	}
}

func TestDecodePIDBitratesKeys(t *testing.T) {
	got, _ := decodePIDBitrates([]byte(`{"zeta": "secret-value", "alpha": 1, "pidBitrates": []}`))
	if want := []string{"alpha", "pidBitrates", "zeta"}; !reflect.DeepEqual(got.Keys, want) {
		t.Errorf("keys %v", got.Keys)
	}
	if got, _ := decodePIDBitrates([]byte(`[1, 2]`)); len(got.Keys) != 0 {
		t.Errorf("a list has no member names: %v", got.Keys)
	}
}

func TestPIDPaths(t *testing.T) {
	const id = "00010000-0000-0009-0000-000000000001"
	cases := []struct {
		kind          Kind
		pids, bitrate string
	}{
		{KindSource, "/api/v2/Sources/" + id + "/Pids", "/api/v2/Sources/" + id + srcQ},
		{KindInputService, "/api/v2/InputServices/" + id + "/Pids", "/api/v2/InputServices/" + id + "/Bitrates?includePids=true"},
		{KindOutputTS, "/api/v2/OutputTSs/" + id + "/Pids", "/api/v2/OutputTSs/" + id + srcQ},
		{KindOutputService, "/api/v2/OutputServices/" + id + "/Pids", "/api/v2/OutputServices/" + id + "/Bitrates?includePids=true"},
	}
	for _, tc := range cases {
		ref := PIDRef{Kind: tc.kind, NativeID: id}
		if !HasPIDList(tc.kind) || PIDsPath(ref) != tc.pids || PIDBitratesPath(ref) != tc.bitrate {
			t.Errorf("%s: %q %q", tc.kind, PIDsPath(ref), PIDBitratesPath(ref))
		}
	}
	for _, k := range []Kind{KindProcessingService, KindProfile, KindOutputLTTS, KindPackager, KindPackagerFormat, KindDecodeOutput, "", "other"} {
		if HasPIDList(k) || PIDsPath(PIDRef{Kind: k, NativeID: id}) != "" || PIDBitratesPath(PIDRef{Kind: k, NativeID: id}) != "" {
			t.Errorf("%q has no PID list", k)
		}
	}
	for _, bad := range []string{"", " ", "../Sources", "a/b", "a?x=1", "a#b", "a b", "a%2Fb", strings.Repeat("a", 129), "ä"} {
		if PIDsPath(PIDRef{Kind: KindSource, NativeID: bad}) != "" {
			t.Errorf("id %q must not be put into a path", bad)
		}
	}
}

// recordPIDs serves canned bodies by path and records every request.
type recordPIDs struct {
	mu    sync.Mutex
	seen  []string
	reply func(path, rawQuery string) (int, string)
}

func (r *recordPIDs) handler(w http.ResponseWriter, req *http.Request) bool {
	if !strings.HasPrefix(req.URL.Path, "/api/v2/") {
		return false
	}
	r.mu.Lock()
	r.seen = append(r.seen, req.Method+" "+req.URL.RequestURI())
	r.mu.Unlock()
	status, body := r.reply(req.URL.Path, req.URL.RawQuery)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(body))
	return true
}

func TestPIDsOnTheWire(t *testing.T) {
	f := newFake(t)
	rec := &recordPIDs{reply: func(p, q string) (int, string) { return 200, ownerExamplePIDs }}
	f.handler = rec.handler
	c := f.client(t)
	st, err := c.PIDs(context.Background(), PIDRef{Kind: KindSource, NativeID: "src-1"})
	if err != nil || len(st.Programs) != 1 || len(st.Programs[0].Streams) != 3 {
		t.Fatalf("%+v %v", st, err)
	}
	if !reflect.DeepEqual(rec.seen, []string{"GET /api/v2/Sources/src-1/Pids"}) {
		t.Errorf("requests %v", rec.seen)
	}
}

func TestPIDsRepeatWithFullOnlyForReferences(t *testing.T) {
	for _, tc := range []struct {
		kind      Kind
		wantCalls int
	}{{KindSource, 2}, {KindOutputTS, 2}, {KindInputService, 1}, {KindOutputService, 1}} {
		f := newFake(t)
		rec := &recordPIDs{reply: func(p, q string) (int, string) {
			if q == "full=true" {
				return 200, ownerExamplePIDs
			}
			return 200, `{"services": [{"id": "00010000-0000-0009-0000-000100000001"}]}`
		}}
		f.handler = rec.handler
		st, err := f.client(t).PIDs(context.Background(), PIDRef{Kind: tc.kind, NativeID: "x1"})
		if err != nil {
			t.Fatal(err)
		}
		if len(rec.seen) != tc.wantCalls {
			t.Errorf("%s: %d requests %v", tc.kind, len(rec.seen), rec.seen)
		}
		if tc.wantCalls == 2 && (len(st.Programs) != 1 || !strings.HasSuffix(rec.seen[1], "/Pids?full=true")) {
			t.Errorf("%s: the second call asks for full=true: %v %+v", tc.kind, rec.seen, st)
		}
		for _, line := range rec.seen {
			if !strings.HasPrefix(line, "GET ") {
				t.Errorf("not a GET: %s", line)
			}
		}
	}
}

func TestPIDBitratesOnTheWireForASource(t *testing.T) {
	f := newFake(t)
	rec := &recordPIDs{reply: func(p, q string) (int, string) {
		return 200, `{"totalBitrates": [20, 20, 20, 20], "serviceBitrates": [{"pidBitrates": [{"pid": 481, "name": "ES", "esType": "H264 video", "bitrates": [11.2, 10.6, 7.9, 12.3]}]}]}`
	}}
	f.handler = rec.handler
	got, err := f.client(t).PIDBitrates(context.Background(), PIDRef{Kind: KindSource, NativeID: "s-1"})
	if err != nil || len(got.PIDs) != 1 || *got.PIDs[0].Current != 11.2 || got.PIDs[0].ESType != "H264 video" {
		t.Fatalf("%+v %v", got, err)
	}
	if !reflect.DeepEqual(rec.seen, []string{"GET /api/v2/Sources/s-1" + srcQ}) {
		t.Errorf("requests %v", rec.seen)
	}
}

func TestPIDBitratesOnTheWire(t *testing.T) {
	f := newFake(t)
	rec := &recordPIDs{reply: func(p, q string) (int, string) {
		return 200, `{"pidBitrates": [{"pid": 481, "name": "ES", "esType": "MPEG-2 video", "bitrates": [11.2, 10.6, 7.9, 12.3]}]}`
	}}
	f.handler = rec.handler
	got, err := f.client(t).PIDBitrates(context.Background(), PIDRef{Kind: KindOutputTS, NativeID: "o-1"})
	if err != nil || len(got.PIDs) != 1 || *got.PIDs[0].Current != 11.2 {
		t.Fatalf("%+v %v", got, err)
	}
	if !reflect.DeepEqual(rec.seen, []string{"GET /api/v2/OutputTSs/o-1" + srcQ}) {
		t.Errorf("requests %v", rec.seen)
	}
}

func TestPIDCallsMapDeviceErrors(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{{403, ErrForbidden}, {404, ErrNotSupported}, {410, ErrNotSupported}, {405, ErrNotSupported}, {409, ErrDecode},
		{429, ErrBusy}, {503, ErrBusy}, {500, ErrEndpointFailed}}
	for _, tc := range cases {
		for name, call := range map[string]func(c *Client) error{
			"pids": func(c *Client) error {
				_, err := c.PIDs(context.Background(), PIDRef{Kind: KindSource, NativeID: "a"})
				return err
			},
			"bitrates": func(c *Client) error {
				_, err := c.PIDBitrates(context.Background(), PIDRef{Kind: KindSource, NativeID: "a"})
				return err
			},
		} {
			f := newFake(t)
			rec := &recordPIDs{reply: func(p, q string) (int, string) { return tc.status, "no" }}
			f.handler = rec.handler
			err := call(f.client(t))
			if !errors.Is(err, tc.want) {
				t.Errorf("%s %d: %v", name, tc.status, err)
			}
			var se *StatusError
			if !errors.As(err, &se) || se.Status != tc.status {
				t.Errorf("%s %d: the status is not carried: %v", name, tc.status, err)
			}
			if len(rec.seen) != 1 {
				t.Errorf("%s %d: a refusal is not retried: %v", name, tc.status, rec.seen)
			}
		}
	}
}

func TestPIDCallsRefuseKindsWithoutAList(t *testing.T) {
	f := newFake(t)
	rec := &recordPIDs{reply: func(p, q string) (int, string) { return 200, `{}` }}
	f.handler = rec.handler
	c := f.client(t)
	if _, err := c.PIDs(context.Background(), PIDRef{Kind: KindProfile, NativeID: "a"}); !errors.Is(err, ErrNotSupported) {
		t.Errorf("PIDs: %v", err)
	}
	if _, err := c.PIDBitrates(context.Background(), PIDRef{Kind: KindOutputLTTS, NativeID: "a"}); !errors.Is(err, ErrNotSupported) {
		t.Errorf("PIDBitrates: %v", err)
	}
	if len(rec.seen) != 0 {
		t.Errorf("no request is made for a kind without a list: %v", rec.seen)
	}
}

// The PID list is read-only: the PUT of OutputTSs/{id}/Pids and every Bitrates/Reset are in no allow-list, the
// read client sends GET only, and the new methods put nothing but includePids=true on a bit rate request (an input TS and an output TS add includeServices and
// includeServicePids, the three flags the API document names for Sources).
func TestPIDPathsAreReadOnly(t *testing.T) {
	const id = "00010000-0000-0009-0000-000000000001"
	var forbidden []string
	for _, fam := range []string{"Sources", "InputServices", "OutputTSs", "OutputServices"} {
		forbidden = append(forbidden, "/api/v2/"+fam+"/"+id+"/Pids", "/api/v2/"+fam+"/"+id+"/Pids?full=true",
			"/api/v2/"+fam+"/"+id+"/Bitrates/Reset", "/api/v2/"+fam+"/"+id+"/Bitrates", "/api/v2/"+fam+"/Pids/Bulk",
			"/api/v2/"+fam+"/Bitrates/Reset")
	}
	forbidden = append(forbidden, "/api/v2/AppSettings/Xgress/Bitrates/Reset")
	for _, p := range forbidden {
		for _, m := range []string{http.MethodPut, http.MethodPost, http.MethodPatch, http.MethodDelete} {
			if writePermitted(m, p) {
				t.Errorf("the write allow-list must not name %s %s", m, p)
			}
			if permitted(m, p) {
				t.Errorf("the read client must not send %s %s", m, p)
			}
		}
	}
	for _, p := range WritePathPatterns {
		if strings.Contains(p, "Pids") || strings.Contains(p, "Bitrates") || strings.Contains(p, "Reset") {
			t.Errorf("documented write resource %q touches PIDs or bit rates", p)
		}
	}
	f := newFake(t)
	c := f.client(t)
	for _, p := range forbidden {
		if _, err := c.do(context.Background(), http.MethodPut, p, true); !errors.Is(err, ErrMethodNotAllowed) {
			t.Errorf("PUT %s through the client: %v", p, err)
		}
		if err := c.write(context.Background(), http.MethodPut, p, nil); !errors.Is(err, ErrMethodNotAllowed) {
			t.Errorf("PUT %s through the writer path: %v", p, err)
		}
	}
	// What the new methods send: GET, the four paths, and includePids=true (or full=true) and nothing else; a Source's
	// and an OutputTS's bit rate request also carries includeServices=true and includeServicePids=true.
	rec := &recordPIDs{reply: func(p, q string) (int, string) {
		if q == "" || q == "includePids=true" || q == "full=true" || (q == srcQ[len("/Bitrates?"):] && (strings.Contains(p, "/Sources/") || strings.Contains(p, "/OutputTSs/"))) {
			return 200, `{"services": [{"id": "x"}], "pidBitrates": []}`
		}
		t.Errorf("unexpected query %q on %s", q, p)
		return 400, ""
	}}
	f.handler = rec.handler
	for _, k := range []Kind{KindSource, KindInputService, KindOutputTS, KindOutputService} {
		ref := PIDRef{Kind: k, NativeID: id}
		_, _ = c.PIDs(context.Background(), ref)
		_, _ = c.PIDBitrates(context.Background(), ref)
	}
	if len(rec.seen) < 8 {
		t.Fatalf("the calls were not made: %v", rec.seen)
	}
	for _, line := range rec.seen {
		method, uri, _ := strings.Cut(line, " ")
		path, query, _ := strings.Cut(uri, "?")
		if method != http.MethodGet {
			t.Errorf("not a GET: %s", line)
		}
		if strings.Contains(path, "Reset") || strings.Contains(path, "Bulk") {
			t.Errorf("forbidden path: %s", line)
		}
		isTS := strings.Contains(path, "/Sources/") || strings.Contains(path, "/OutputTSs/")
		if query != "" && query != "includePids=true" && query != "full=true" && !(isTS && query == srcQ[len("/Bitrates?"):]) {
			t.Errorf("query outside the allowed flags: %s", line)
		}
	}
}
