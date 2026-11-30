package devicetag

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"vdcm-monitor/internal/auth"
)

func TestNormalize(t *testing.T) {
	long40 := strings.Repeat("é", MaxTagRunes)
	for name, c := range map[string]struct {
		in   []string
		want []string
	}{
		"nil":                {nil, []string{}},
		"trim and drop":      {[]string{"  Lab ", "", "   ", "\t"}, []string{"Lab"}},
		"collapse":           {[]string{"Dallas   DC\t1", " a \n b "}, []string{"Dallas DC 1", "a b"}},
		"first spelling":     {[]string{"Lab", "lab", "LAB", "lAb"}, []string{"Lab"}},
		"collapse then dup":  {[]string{"A  B", "a b"}, []string{"A B"}},
		"order kept":         {[]string{"zeta", "Alpha", "mid"}, []string{"zeta", "Alpha", "mid"}},
		"40 characters":      {[]string{long40}, []string{long40}},
		"unicode case":       {[]string{"Zürich", "ZÜRICH"}, []string{"Zürich"}},
		"comma stays a char": {[]string{"a,b"}, []string{"a,b"}},
	} {
		got, err := Normalize(c.in)
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %#v %v, want %#v", name, got, err, c.want)
		}
	}
}

func TestNormalizeLimits(t *testing.T) {
	var twenty []string
	for i := 0; i < MaxTagsPerDevice; i++ {
		twenty = append(twenty, "t"+strings.Repeat("x", i))
	}
	if _, err := Normalize(twenty); err != nil {
		t.Errorf("20 tags are fine: %v", err)
	}
	// Duplicates and empties do not count towards the cap.
	if _, err := Normalize(append(append([]string{}, twenty...), "T"+strings.Repeat("x", 3), "", " ")); err != nil {
		t.Errorf("repeats and empties are dropped before counting: %v", err)
	}
	_, err := Normalize(append(append([]string{}, twenty...), "one-more"))
	var le *LimitError
	if !errors.As(err, &le) || !strings.Contains(err.Error(), "at most 20 tags") {
		t.Errorf("21 tags: %v", err)
	}
	_, err = Normalize([]string{strings.Repeat("x", MaxTagRunes+1)})
	if !errors.As(err, &le) || !strings.Contains(err.Error(), "at most 40 characters") {
		t.Errorf("41 characters: %v", err)
	}
	// The cap counts characters, not bytes, and is checked after the clean-up.
	if _, err = Normalize([]string{"  " + strings.Repeat("x", MaxTagRunes) + "  "}); err != nil {
		t.Errorf("padding does not count: %v", err)
	}
	if _, err = Normalize([]string{"a\x01b"}); err == nil || !strings.Contains(err.Error(), "control") {
		t.Errorf("control characters: %v", err)
	}
}

func TestUnionIsSortedAndDeduplicated(t *testing.T) {
	got := Union([]string{"lab", "Dallas"}, nil, []string{"LAB", "austin ", ""}, []string{"Dallas"})
	if want := []string{"austin", "Dallas", "LAB"}; !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v (a tie between spellings goes to the alphabetically first)", got, want)
	}
	// The spelling most lists use wins, whatever the order of the lists.
	for _, lists := range [][][]string{
		{{"Lab"}, {"lab"}, {"lab"}},
		{{"lab"}, {"Lab"}, {"lab"}},
		{{"lab", "Lab"}, {"lab"}}, // one list naming both spellings votes once for each
	} {
		if got := Union(lists...); !reflect.DeepEqual(got, []string{"lab"}) {
			t.Errorf("%v: %v", lists, got)
		}
	}
	if got := Union(); got == nil || len(got) != 0 {
		t.Errorf("no tags is an empty, non-nil list: %#v", got)
	}
	if !Has([]string{"Lab"}, " lab ") || Has([]string{"Lab"}, "labs") {
		t.Error("Has ignores case and spaces")
	}
}

func TestGroupCountsDistinctDevicesAndPicksTheSpelling(t *testing.T) {
	pairs := []Pair{
		{"d1", "Lab"}, {"d2", "lab"}, {"d3", "lab"}, // lab: 3 devices, "lab" is the most frequent spelling
		{"d1", "premium"}, {"d1", "PREMIUM"}, // one device, two spellings: counts once; the tie goes to the first alphabetically
		{"d4", "Zebra"}, {"d5", "zebra"}, // tie: alphabetically first spelling ("Zebra" < "zebra")
		{"d6", "alpha"}, {"d7", "  "}, {"d7", ""},
	}
	got := Group(pairs)
	want := []Count{{"alpha", 1}, {"lab", 3}, {"PREMIUM", 1}, {"Zebra", 2}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got := Group(nil); got == nil || len(got) != 0 {
		t.Errorf("no tags: empty, non-nil: %#v", got)
	}
}

// ---- resolver ----------------------------------------------------------------------------------------

// memSource holds devices with tags; Devices follows the SQL of PGStore.
type memSource struct{ devices map[string][]string }

func (m memSource) Devices(_ context.Context, tags []string, none bool) ([]string, error) {
	want := map[string]bool{}
	for _, t := range tags {
		want[Key(t)] = true
	}
	out := []string{}
	for id, ts := range m.devices {
		match := false
		clean := 0
		for _, t := range ts {
			if strings.TrimSpace(t) != "" {
				clean++
			}
			if want[Key(t)] {
				match = true
			}
		}
		if match || (none && clean == 0) {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out, nil
}

func newSource() memSource {
	return memSource{devices: map[string][]string{
		"d1": {"Dallas", "lab"}, "d2": {"dallas"}, "d3": {"Austin", "premium"}, "d4": {}, "d5": nil,
	}}
}

func TestSelectIsCaseAndSpaceInsensitive(t *testing.T) {
	r := NewResolver(newSource())
	for _, in := range []string{"Dallas", "dallas", "DALLAS", "  dAlLaS ", "dallas\t"} {
		ids, err := r.Resolve(context.Background(), []string{in})
		if err != nil || !reflect.DeepEqual(ids, []string{"d1", "d2"}) {
			t.Errorf("%q: %v %v, want d1 d2", in, ids, err)
		}
	}
}

func TestSelectUnknownTagMatchesNothingAndIsNotAnError(t *testing.T) {
	r := NewResolver(newSource())
	sel, err := r.Select(context.Background(), []string{"Houston"})
	if err != nil || !sel.On() || sel.DeviceIDs == nil || len(sel.DeviceIDs) != 0 || sel.IDs() == nil {
		t.Fatalf("an unknown tag selects an empty, non-nil list (so callers filter and do not treat it as no filter): %+v %v", sel, err)
	}
	if got := sel.Names(); !reflect.DeepEqual(got, []string{"Houston"}) {
		t.Errorf("names: %v", got)
	}
}

func TestSelectNoneAndSeveralValuesAreORed(t *testing.T) {
	r := NewResolver(newSource())
	ids, err := r.Resolve(context.Background(), []string{"none"})
	if err != nil || !reflect.DeepEqual(ids, []string{"d4", "d5"}) {
		t.Errorf("none: %v %v", ids, err)
	}
	ids, _ = r.Resolve(context.Background(), []string{"Austin", "NONE", "austin"})
	if !reflect.DeepEqual(ids, []string{"d3", "d4", "d5"}) {
		t.Errorf("Austin + none (a repeat counts once): %v", ids)
	}
	ids, _ = r.Resolve(context.Background(), []string{"lab", "premium"})
	if !reflect.DeepEqual(ids, []string{"d1", "d3"}) {
		t.Errorf("two tags are ORed: %v", ids)
	}
	sel, _ := r.Select(context.Background(), []string{"none", "dallas", "Austin", "DALLAS"})
	if got := sel.Names(); !reflect.DeepEqual(got, []string{"Austin", "dallas", "none"}) {
		t.Errorf("names are the tags as asked (first spelling), sorted, then none: %v", got)
	}
}

func TestSelectNoValueMeansNoFilter(t *testing.T) {
	r := NewResolver(newSource())
	for _, in := range [][]string{nil, {}, {""}, {"  "}} {
		ids, err := r.Resolve(context.Background(), in)
		if err != nil || ids != nil {
			t.Errorf("%q: %#v %v, want nil (no filter)", in, ids, err)
		}
	}
	sel, _ := r.FromQuery(context.Background(), url.Values{})
	if sel.On() || sel.IDs() != nil || len(sel.Names()) != 0 {
		t.Errorf("an empty query must not filter: %+v", sel)
	}
	var nilSel *Selection
	if nilSel.On() || nilSel.IDs() != nil {
		t.Error("a nil selection must not filter")
	}
	sel, _ = r.FromQuery(context.Background(), url.Values{"deviceTag": {"lab"}, "location": {"x"}})
	if !sel.On() || !reflect.DeepEqual(sel.DeviceIDs, []string{"d1"}) {
		t.Errorf("only deviceTag is read: %+v", sel)
	}
}

func TestSelectRejectsTooManyValues(t *testing.T) {
	var vals []string
	for i := 0; i <= MaxFilterNames; i++ {
		vals = append(vals, "n"+strings.Repeat("x", i))
	}
	_, err := NewResolver(newSource()).Resolve(context.Background(), vals)
	if !errors.As(err, new(TooManyError)) {
		t.Fatalf("want TooManyError, got %v", err)
	}
	rec := httptest.NewRecorder()
	if !WriteProblem(rec, httptest.NewRequest("GET", "/api/v1/alarms?deviceTag=x", nil), err) || rec.Code != 400 ||
		!strings.Contains(rec.Body.String(), `"field":"deviceTag"`) {
		t.Errorf("too many: %d %s", rec.Code, rec.Body)
	}
	if WriteProblem(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil), nil) {
		t.Error("no error, nothing written")
	}
	rec = httptest.NewRecorder()
	WriteProblem(rec, httptest.NewRequest("GET", "/", nil), errors.New("database down"))
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "database down") {
		t.Errorf("other errors are 500 without their text: %d %s", rec.Code, rec.Body)
	}
}

// ---- GET /api/v1/device-tags ------------------------------------------------------------------------------

type fakeLister struct {
	tags     []Count
	untagged int
	err      error
}

func (f fakeLister) List(context.Context) ([]Count, int, error) { return f.tags, f.untagged, f.err }

type openAuth struct{ min *auth.Role }

func (a openAuth) Require(min auth.Role, next http.HandlerFunc) http.Handler {
	*a.min = min
	return next
}

func TestListEndpointShape(t *testing.T) {
	var min auth.Role
	mux := http.NewServeMux()
	(&Handlers{Store: fakeLister{tags: []Count{{"Lab", 8}, {"premium", 2}}, untagged: 3}, Auth: openAuth{&min}}).Register(mux)
	if min != auth.RoleViewer {
		t.Errorf("any authenticated role may read the tags: %v", min)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/device-tags", nil))
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var got struct {
		Tags     []Count `json:"tags"`
		Untagged int     `json:"untagged"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Untagged != 3 || !reflect.DeepEqual(got.Tags, []Count{{"Lab", 8}, {"premium", 2}}) {
		t.Errorf("%+v %v", got, err)
	}
	if !strings.Contains(rec.Body.String(), `{"tag":"Lab","devices":8}`) {
		t.Errorf("shape: %s", rec.Body)
	}
	// Nothing in use: an empty list, not null.
	mux = http.NewServeMux()
	(&Handlers{Store: fakeLister{untagged: 0}, Auth: openAuth{&min}}).Register(mux)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/device-tags", nil))
	if !strings.Contains(rec.Body.String(), `"tags":[]`) || !strings.Contains(rec.Body.String(), `"untagged":0`) {
		t.Errorf("empty: %s", rec.Body)
	}
	// There is nothing to create or delete.
	for _, m := range []string{"POST", "PATCH", "DELETE", "PUT"} {
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(m, "/api/v1/device-tags", nil))
		if rec.Code != 405 && rec.Code != 404 {
			t.Errorf("%s must not be served: %d", m, rec.Code)
		}
	}
	// A failure is a 500 without the error text.
	mux = http.NewServeMux()
	(&Handlers{Store: fakeLister{err: errors.New("db down")}, Auth: openAuth{&min}}).Register(mux)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/api/v1/device-tags", nil))
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "db down") {
		t.Errorf("%d %s", rec.Code, rec.Body)
	}
}

func TestMergeKeepsOrderDedupesAndCaps(t *testing.T) {
	got := Merge([]string{" Sports ", "news"}, []string{"SPORTS", "", "  ", "Alpha  Beta"}, nil, []string{"NEWS", "alpha beta", "Last"})
	if want := []string{"Sports", "news", "Alpha Beta", "Last"}; !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	if got := Merge(); got == nil || len(got) != 0 {
		t.Errorf("no lists: %#v, want an empty non-nil list", got)
	}
	var a, b []string
	for i := 0; i < 15; i++ {
		a, b = append(a, fmt.Sprintf("a%02d", i)), append(b, fmt.Sprintf("b%02d", i))
	}
	got = Merge(a, b)
	if len(got) != MaxTagsPerDevice || !slices.Equal(got[:15], a) || got[15] != "b00" || got[19] != "b04" {
		t.Errorf("30 tags: %v", got)
	}
	if _, err := Normalize(got); err != nil {
		t.Errorf("a merged list is always valid for storage: %v", err)
	}
}
