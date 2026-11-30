package vdcm

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestParseDpiStatusSources(t *testing.T) {
	cases := []struct {
		name, body string
		source     string
		raw        string
		next       int64
		err        int
		servers    []string
	}{
		{"primary", `{"source":"Primary","error":0,"nextSpliceInterval":30,"adServers":["192.0.2.12:1112"]}`,
			SpliceSourcePrimary, "Primary", 30, 0, []string{"192.0.2.12:1112"}},
		{"insertion", `{"source":"Insertion","error":1,"nextSpliceInterval":3}`, SpliceSourceInsertion, "Insertion", 3, 1, nil},
		{"alternate", `{"source":"Alternate"}`, SpliceSourceAlternate, "Alternate", 0, 0, nil},
		{"lower case and spaces", `{"source":" insertion "}`, SpliceSourceInsertion, "insertion", 0, 0, nil},
		{"unknown enum is kept raw", `{"source":"Bumper"}`, "", "Bumper", 0, 0, nil},
		{"error as a string, next as a float", `{"source":"Primary","error":"7","nextSpliceInterval":2.9}`, SpliceSourcePrimary, "Primary", 2, 7, nil},
		{"nulls and wrong types", `{"source":null,"error":null,"nextSpliceInterval":{"a":1},"adServers":"x"}`, "", "", 0, 0, nil},
		{"ad servers skip blanks", `{"source":"Primary","adServers":["a:1","",null,"b:2"]}`, SpliceSourcePrimary, "Primary", 0, 0, []string{"a:1", "b:2"}},
		{"empty object", `{}`, "", "", 0, 0, nil},
		{"empty body", ``, "", "", 0, 0, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st, err := ParseDpiStatus([]byte(c.body))
			if err != nil {
				t.Fatal(err)
			}
			if st.Source != c.source || st.SourceRaw != c.raw || st.NextSpliceInterval != c.next || st.Error != c.err {
				t.Fatalf("got %+v", st)
			}
			if strings.Join(st.AdServers, ",") != strings.Join(c.servers, ",") {
				t.Fatalf("adServers %v, want %v", st.AdServers, c.servers)
			}
		})
	}
}

func TestParseDpiStatusRejectsGarbage(t *testing.T) {
	for _, body := range []string{`not json`, `[1,2]`, `"x"`} {
		if _, err := ParseDpiStatus([]byte(body)); !errors.Is(err, ErrDecode) {
			t.Errorf("%q: err = %v, want ErrDecode", body, err)
		}
	}
}

func TestParseSpliceConfig(t *testing.T) {
	cases := []struct {
		name, body string
		want       SpliceConfig
		enabled    bool
		dpi, lss   bool
	}{
		{"ad insertion", `{"dpi":{"mode":"AdInsertion","paused":false,"outputSpliceName":"Splice1","adInsertion":{"options":{}}},"lss":{"mode":"Disabled","poisBaseUrl":"http://1.2.3.4:8080"}}`,
			SpliceConfig{DPIMode: "AdInsertion", SpliceName: "Splice1", LSSMode: "Disabled"}, true, true, false},
		{"lss only", `{"dpi":{"mode":"Disabled"},"lss":{"mode":"Enabled"}}`,
			SpliceConfig{DPIMode: "Disabled", LSSMode: "Enabled"}, true, false, true},
		{"paused lpi", `{"dpi":{"mode":"LPI","paused":true,"outputSpliceName":"LPI-1"}}`,
			SpliceConfig{DPIMode: "LPI", Paused: true, SpliceName: "LPI-1"}, true, true, false},
		{"both disabled", `{"dpi":{"mode":"Disabled"},"lss":{"mode":"Disabled"}}`,
			SpliceConfig{DPIMode: "Disabled", LSSMode: "Disabled"}, false, false, false},
		{"no dpi or lss block", `{"pidSyncDelay":[]}`, SpliceConfig{}, false, false, false},
		{"null blocks", `{"dpi":null,"lss":null}`, SpliceConfig{}, false, false, false},
		{"wrong types", `{"dpi":"AdInsertion","lss":[1]}`, SpliceConfig{}, false, false, false},
		{"paused as a string, mode None", `{"dpi":{"mode":"None","paused":"true"}}`,
			SpliceConfig{DPIMode: "None", Paused: true}, false, false, false},
		{"mode in other case", `{"dpi":{"mode":"disabled"},"lss":{"mode":"ENABLED"}}`,
			SpliceConfig{DPIMode: "disabled", LSSMode: "ENABLED"}, true, false, true},
		{"empty body", ``, SpliceConfig{}, false, false, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ParseSpliceConfig([]byte(c.body))
			if err != nil {
				t.Fatal(err)
			}
			if got != c.want {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
			if got.Enabled() != c.enabled || got.DPIEnabled() != c.dpi || got.LSSEnabled() != c.lss {
				t.Fatalf("enabled %v dpi %v lss %v", got.Enabled(), got.DPIEnabled(), got.LSSEnabled())
			}
		})
	}
	if _, err := ParseSpliceConfig([]byte(`oops`)); !errors.Is(err, ErrDecode) {
		t.Fatalf("garbage: %v", err)
	}
}

func spliceFake(t *testing.T, status int, body string, hits *atomic.Int32, paths *[]string) *Client {
	t.Helper()
	f := newFake(t)
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/api/v2/OutputServices/") {
			return false
		}
		hits.Add(1)
		f.mu.Lock()
		*paths = append(*paths, r.Method+" "+r.URL.Path)
		f.mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
		return true
	}
	return f.client(t)
}

func TestClientDpiStatusNotOfferedIsNotAnError(t *testing.T) {
	for _, status := range []int{http.StatusForbidden, http.StatusNotFound, http.StatusGone, http.StatusConflict} {
		var hits atomic.Int32
		var paths []string
		c := spliceFake(t, status, `{"error":"x"}`, &hits, &paths)
		st, offered, err := c.DpiStatus(context.Background(), "svc-1")
		if err != nil || offered || st.Source != "" {
			t.Errorf("status %d: %+v offered=%v err=%v", status, st, offered, err)
		}
		cfg, offered, err := c.SpliceConfig(context.Background(), "svc-1")
		if err != nil || offered || cfg != (SpliceConfig{}) {
			t.Errorf("status %d config: %+v offered=%v err=%v", status, cfg, offered, err)
		}
	}
}

func TestClientDpiStatusOtherFailuresAreErrors(t *testing.T) {
	cases := map[int]error{
		http.StatusInternalServerError:   ErrEndpointFailed,
		http.StatusServiceUnavailable:    ErrBusy,
		http.StatusTooManyRequests:       ErrBusy,
		http.StatusBadRequest:            ErrDecode,
		http.StatusLoopDetected:          ErrEndpointFailed,
		http.StatusNotImplemented:        ErrEndpointFailed,
		http.StatusRequestEntityTooLarge: ErrDecode,
	}
	for status, want := range cases {
		var hits atomic.Int32
		var paths []string
		c := spliceFake(t, status, `{}`, &hits, &paths)
		_, offered, err := c.DpiStatus(context.Background(), "svc-1")
		if offered || !errors.Is(err, want) {
			t.Errorf("status %d: offered=%v err=%v, want %v", status, offered, err, want)
		}
	}
}

func TestClientDpiStatusReadsAndEscapes(t *testing.T) {
	var hits atomic.Int32
	var paths []string
	c := spliceFake(t, 200, `{"source":"Insertion","error":2,"nextSpliceInterval":9,"adServers":["a:1"]}`, &hits, &paths)
	st, offered, err := c.DpiStatus(context.Background(), "a b/c")
	if err != nil || !offered {
		t.Fatalf("offered=%v err=%v", offered, err)
	}
	if st.Source != SpliceSourceInsertion || st.Error != 2 || st.NextSpliceInterval != 9 || len(st.AdServers) != 1 {
		t.Fatalf("%+v", st)
	}
	if len(paths) != 1 || paths[0] != "GET /api/v2/OutputServices/a b/c/Processing/DpiStatus" {
		t.Fatalf("paths %q", paths)
	}
}

func TestClientSpliceConfigReadsProcessing(t *testing.T) {
	var hits atomic.Int32
	var paths []string
	c := spliceFake(t, 200, `{"dpi":{"mode":"AdInsertion","outputSpliceName":"S1"},"lss":{"mode":"Disabled"}}`, &hits, &paths)
	cfg, offered, err := c.SpliceConfig(context.Background(), "11111111-1111-1111-1111-111111111111")
	if err != nil || !offered || cfg.DPIMode != "AdInsertion" || cfg.SpliceName != "S1" || cfg.LSSEnabled() {
		t.Fatalf("%+v offered=%v err=%v", cfg, offered, err)
	}
	if paths[0] != "GET /api/v2/OutputServices/11111111-1111-1111-1111-111111111111/Processing" {
		t.Fatalf("path %q", paths[0])
	}
}

func TestSpliceReadsAreGetOnly(t *testing.T) {
	var hits atomic.Int32
	var paths []string
	c := spliceFake(t, 200, `{}`, &hits, &paths)
	_, _, _ = c.DpiStatus(context.Background(), "x")
	_, _, _ = c.SpliceConfig(context.Background(), "x")
	for _, p := range paths {
		if !strings.HasPrefix(p, "GET ") {
			t.Fatalf("non-GET request %q", p)
		}
	}
}
