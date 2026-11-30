package scrape

import (
	"math"
	"strings"
	"testing"
)

func TestParseRealCapturesMatchIndependentParser(t *testing.T) {
	for _, ip := range labDevices {
		for _, port := range []string{"9123", "9103"} {
			t.Run(ip+"/"+port, func(t *testing.T) {
				body := loadCapture(t, ip, port)
				fams, skipped, err := Parse(body)
				if err != nil || skipped != 0 {
					t.Fatalf("Parse: skipped=%d err=%v", skipped, err)
				}
				raw := rawParse(t, body)
				want := map[string]int{}
				for _, r := range raw {
					want[r.id()]++
				}
				got := 0
				for _, f := range fams {
					for _, s := range f.Samples {
						got++
						id := rawSample{name: s.Name, labels: s.Labels, value: s.Value, ts: s.TimestampMs}.id()
						if want[id] == 0 {
							t.Fatalf("sample not in the raw file: %s", id)
						}
						want[id]--
					}
				}
				if got != len(raw) {
					t.Fatalf("samples = %d, raw lines = %d", got, len(raw))
				}
				for id, n := range want {
					if n != 0 {
						t.Fatalf("raw sample not parsed: %s", id)
					}
				}
			})
		}
	}
}

func TestParseDecoderEscapedHostIDAndTimestamps(t *testing.T) {
	snap := snapshotOf(t, "192.0.2.100", "9123", SourceService)
	bbo := snap.Samples("vdcm_bbo_video_in_gauge")
	if len(bbo) == 0 {
		t.Fatal("no vdcm_bbo_video_in_gauge samples")
	}
	for _, s := range bbo {
		if got := s.Label("host_id"); got != `CS\ vDCM-xCoder-02` {
			t.Fatalf("bbo host_id = %q, want a single backslash before the space", got)
		}
		if s.TimestampMs < 1_700_000_000_000 {
			t.Fatalf("bbo sample without its own timestamp: %+v", s)
		}
	}
	// The heartbeat of the same device is escaped differently (no backslash).
	hb := snap.Samples("vdcm_heartbeat")
	if len(hb) != 1 || hb[0].Label("host_id") != "CX vDCM-xCoder-02" || hb[0].TimestampMs != 0 {
		t.Fatalf("heartbeat = %+v", hb)
	}
	ts, ok := bbo[0].Time()
	if !ok || ts.Year() != 2026 {
		t.Fatalf("Time() = %v, %v", ts, ok)
	}
}

func TestParseLabelValuesWithSpecials(t *testing.T) {
	text := `# TYPE x gauge
x{a="with space",b="say \"hi\"",c="brace } and {",d="back\\slash",e="line\nbreak",f="a,b=c"} 1
x{a="",b=" "} 2
`
	snap := parseText(t, text)
	ss := snap.Samples("x")
	if len(ss) != 2 {
		t.Fatalf("samples = %d", len(ss))
	}
	want := map[string]string{
		"a": "with space", "b": `say "hi"`, "c": "brace } and {",
		"d": `back\slash`, "e": "line\nbreak", "f": "a,b=c",
	}
	for k, v := range want {
		if ss[0].Labels[k] != v {
			t.Errorf("label %s = %q, want %q", k, ss[0].Labels[k], v)
		}
	}
	if ss[1].Labels["b"] != " " {
		t.Errorf("blank label = %q", ss[1].Labels["b"])
	}
}

func TestParseValuesTimestampsAndTypes(t *testing.T) {
	text := `# HELP g A gauge.
# TYPE g gauge
g{k="nan"} NaN
g{k="inf"} +Inf
g{k="ninf"} -Inf
g{k="exp"} 1.7939454874460273e+09
g{k="ts"} 5 1793945938201
untyped_no_type 7
# TYPE s summary
s{quantile="0.5"} 2
s_sum 10
s_count 4
# TYPE h histogram
h_bucket{le="1"} 1
h_bucket{le="+Inf"} 3
h_sum 5
h_count 3
`
	snap := parseText(t, text)
	byK := map[string]Sample{}
	for _, s := range snap.Samples("g") {
		byK[s.Label("k")] = s
	}
	if !math.IsNaN(byK["nan"].Value) || !math.IsInf(byK["inf"].Value, 1) || !math.IsInf(byK["ninf"].Value, -1) {
		t.Errorf("NaN/Inf: %+v", byK)
	}
	if byK["exp"].Value != 1.7939454874460273e+09 || byK["ts"].TimestampMs != 1793945938201 {
		t.Errorf("exp/ts: %+v %+v", byK["exp"], byK["ts"])
	}
	if f := snap.Families["g"]; f.Type != "gauge" || f.Help != "A gauge." {
		t.Errorf("family g = %+v", f)
	}
	if f := snap.Families["untyped_no_type"]; f == nil || f.Type != "untyped" || f.Samples[0].Value != 7 {
		t.Errorf("untyped family = %+v", f)
	}
	if n := len(snap.Samples("s")); n != 3 {
		t.Errorf("summary samples = %d, want quantile+sum+count", n)
	}
	if n := len(snap.Samples("h")); n != 4 {
		t.Errorf("histogram samples = %d, want 2 buckets+sum+count", n)
	}
	if snap.SampleCount() != 5+1+3+4 {
		t.Errorf("SampleCount = %d", snap.SampleCount())
	}
}

func TestParseSalvagesOneBadLine(t *testing.T) {
	text := "# TYPE ok gauge\nok 1\nbad{a=\"x\\q\"} 2\nok{b=\"c\"} 3\n"
	fams, skipped, err := Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 1 || len(fams["ok"].Samples) != 2 {
		t.Fatalf("skipped=%d samples=%d", skipped, len(fams["ok"].Samples))
	}
}

func TestParseNoTrailingNewlineAndInput(t *testing.T) {
	in := []byte("m 1\nm{a=\"b\"} 2")
	keep := string(in)
	fams, _, err := Parse(in)
	if err != nil || len(fams["m"].Samples) != 2 {
		t.Fatalf("fams=%v err=%v", fams, err)
	}
	if string(in) != keep {
		t.Fatal("Parse modified its input")
	}
}

func TestParseRejectsNonMetrics(t *testing.T) {
	for name, body := range map[string]string{
		"html":    "<html><body>404</body></html>",
		"empty":   "",
		"garbage": strings.Repeat("this is not a metric\n", 100),
		"comment": "# only a comment\n",
	} {
		if _, _, err := Parse([]byte(body)); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
}
