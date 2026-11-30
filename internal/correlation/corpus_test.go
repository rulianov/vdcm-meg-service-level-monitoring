package correlation

import (
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// The regression corpus (testdata/corpus, written by cmd/corrfixture from a real installation, sanitised): every
// topology is replayed through Run and the result is compared with a golden summary. A rule that changes a link, a
// service or the class of an input shows up here as a diff to review; `go test ./internal/correlation -update`
// accepts it. Devices are numbered by the sorted name of the original: in pylon_backup_source dev-01/02 are the
// two gateways (main, backup), dev-03/04 the two encoders (main, backup); in srt_listener_any dev-01 is the device
// with the SRT listeners (output side) and dev-02 the one with the SRT callers.
var updateGolden = flag.Bool("update", false, "rewrite the corpus golden files")

func loadCorpus(t *testing.T, name string) Corpus {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "corpus", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var c Corpus
	if err := json.Unmarshal(b, &c); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return c
}

func corpusNames(t *testing.T) []string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join("testdata", "corpus", "*.json"))
	var n []string
	for _, f := range files {
		n = append(n, strings.TrimSuffix(filepath.Base(f), ".json"))
	}
	sort.Strings(n)
	if len(n) == 0 {
		t.Fatal("no corpus files")
	}
	return n
}

func TestCorpusGoldens(t *testing.T) {
	for _, name := range corpusNames(t) {
		t.Run(name, func(t *testing.T) {
			got := Golden(loadCorpus(t, name).Snapshot())
			path := filepath.Join("testdata", "corpus", name+".golden.txt")
			if *updateGolden {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			if string(want) != got {
				t.Errorf("%s differs from the golden file (review, then run with -update)\n--- got ---\n%s", name, firstLines(got, 60))
			}
		})
	}
}

func firstLines(s string, n int) string {
	l := strings.Split(s, "\n")
	if len(l) > n {
		l = append(l[:n], "...")
	}
	return strings.Join(l, "\n")
}

// The corpus never changes with the order of its slices.
func TestCorpusIsOrderIndependent(t *testing.T) {
	for _, name := range corpusNames(t) {
		snap := loadCorpus(t, name).Snapshot()
		want := Golden(snap)
		for seed := int64(1); seed <= 2; seed++ {
			if got := Golden(rngShuffle(snap, seed)); got != want {
				t.Errorf("%s: golden depends on input order (seed %d)", name, seed)
			}
		}
	}
}

// The sanitiser keeps nothing that names the site: no unicast address outside 10.200/16, no word of the lab.
func TestCorpusIsSanitised(t *testing.T) {
	for _, name := range corpusNames(t) {
		b, err := os.ReadFile(filepath.Join("testdata", "corpus", name+".json"))
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range ipv4.FindAllString(string(b), -1) {
			if strings.HasPrefix(m, "10.200.") || strings.HasPrefix(m, "23") || strings.HasPrefix(m, "22") || m == "0.0.0.0" {
				continue // sanitised unicast, multicast
			}
			if strings.Count(m, ".") == 3 && !strings.HasPrefix(m, "10.200.") {
				if first := m[:strings.IndexByte(m, '.')]; first != "233" && first != "234" && first != "232" && first != "239" {
					t.Errorf("%s holds the address %s", name, m)
				}
			}
		}
		for _, w := range []string{"Pylon", "Vendor", "Gridcast", "xCoder", "password", "passphrase"} {
			if strings.Contains(string(b), w) {
				t.Errorf("%s contains %q", name, w)
			}
		}
	}
}

func TestSanitiseKeepsEqualityAndDropsNames(t *testing.T) {
	s := newScenario().device("a", "192.0.2.1", "fe80::1").device("b", "192.0.2.2")
	c := s.chain("a", "Secret Show", 1, []Key{udpIn("233.1.1.1", 1, "192.0.2.5")}, []Key{udpOut("233.1.1.2", 1, "192.0.2.1")})
	c2 := s.chain("b", "secret show", 1, []Key{udpIn("233.1.1.2", 1, "192.0.2.1")}, nil)
	s.byID(c.ots.ID).Attrs["userName"] = "Secret Show"
	s.byID(c.isvc.ID).Attrs["channelId"] = "Secret"
	_ = c2
	got := Sanitise("x", "", s.snapshot())
	b, _ := MarshalCorpus(got)
	if strings.Contains(strings.ToLower(string(b)), "secret") || strings.Contains(string(b), "192.0.2.") || strings.Contains(string(b), "fe80") {
		t.Errorf("sanitised corpus still names the site:\n%s", b)
	}
	var names []string
	for _, e := range got.Entities {
		if e.Kind == "input_service" {
			names = append(names, e.Name)
		}
	}
	if len(names) != 2 || names[0] != names[1] {
		t.Errorf("one programme written with two spellings must get one name, got %v", names)
	}
	if a, b := Run(s.snapshot()), Run(got.Snapshot()); len(a.Links) != len(b.Links) || len(a.Services.Services) != len(b.Services.Services) {
		t.Errorf("sanitising changed the result: %d/%d links, %d/%d services", len(a.Links), len(b.Links), len(a.Services.Services), len(b.Services.Services))
	}
}

// R-Any: a listener bound to Any is keyed on every address of its device, so a caller that dials any of them finds
// it. The corpus was exported after the lab was rediscovered with the fixed adapter, so it carries those keys and both
// callers are linked. The same topology with the keys the adapter wrote before the fix (the output's own interface
// only) is the documented miss: no link.
func TestSRTListenerOnAnyIsFoundByACallerOfAnyAddress(t *testing.T) {
	snap := loadCorpus(t, "srt_listener_any").Snapshot()
	out := Run(snap)
	if len(out.Links) != 2 {
		t.Fatalf("links = %d (%v), want the two callers linked", len(out.Links), linkNames(out))
	}
	for _, l := range out.Links {
		if l.Status != StatusAuto || l.Rule != "srt" {
			t.Errorf("link %+v", l)
		}
	}

	// Before the fix a listener on Any carried only the key of its own interface, so the addresses a caller dials were
	// not among its keys: take away every listener key that equals the address a caller dials.
	old := loadCorpus(t, "srt_listener_any").Snapshot()
	dialled := map[string]bool{}
	for i := range old.Entities {
		for _, k := range old.Entities[i].Keys {
			if k.Type == "srt" && k.Direction == DirIn {
				dialled[k.Value] = true
			}
		}
	}
	trimmed := 0
	for i := range old.Entities {
		e := &old.Entities[i]
		if e.Kind != "output_ts" || e.attr("mode") != "Listener" || !strings.EqualFold(e.attr("listenInterface"), "any") {
			continue
		}
		var kept []Key
		for _, k := range e.Keys {
			if k.Type == "srt" && k.Direction == DirOut && dialled[k.Value] {
				continue
			}
			kept = append(kept, k)
		}
		trimmed += len(e.Keys) - len(kept)
		e.Keys = kept
	}
	if trimmed == 0 {
		t.Fatal("no listener key on Any matches a caller's address in the corpus")
	}
	if n := len(Run(old).Links); n != 0 {
		t.Fatalf("links with the pre-fix keys = %d, want 0 (the documented miss)", n)
	}
}

// groupsSnapshot is the corpus snapshot run under the groups model (docs/REDUNDANCY_DESIGN.md section 3).
func groupsSnapshot(c Corpus) Snapshot {
	snap := c.Snapshot()
	snap.Model = anchorModelGroups
	return snap
}

// TestCorpusGoldensGroups is TestCorpusGoldens under the groups model: the golden files are <name>.groups.golden.txt.
// The legacy goldens stay what they were (the default model is byte for byte unchanged); the difference between the two
// files of a corpus is what the flip to groups would change, reviewed line by line.
func TestCorpusGoldensGroups(t *testing.T) {
	for _, name := range corpusNames(t) {
		t.Run(name, func(t *testing.T) {
			got := Golden(groupsSnapshot(loadCorpus(t, name)))
			path := filepath.Join("testdata", "corpus", name+".groups.golden.txt")
			if *updateGolden {
				if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				return
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("%v (run with -update to create it)", err)
			}
			if string(want) != got {
				t.Errorf("%s differs from the groups golden file (review, then run with -update)\n--- got ---\n%s", name, firstLines(got, 60))
			}
		})
	}
}

// The groups model never depends on the order of the corpus slices either.
func TestCorpusIsOrderIndependentGroups(t *testing.T) {
	for _, name := range corpusNames(t) {
		snap := groupsSnapshot(loadCorpus(t, name))
		want := Golden(snap)
		for seed := int64(1); seed <= 2; seed++ {
			if got := Golden(rngShuffle(snap, seed)); got != want {
				t.Errorf("%s: groups golden depends on input order (seed %d)", name, seed)
			}
		}
	}
}
