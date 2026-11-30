package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// tagMem is the memory store with the tag and product behaviour of the PostgreSQL one.
type tagMem struct{ *memStore }

func (m *tagMem) Create(ctx context.Context, v *VDCM, read CredInput, priv *CredInput) error {
	if v.Product == "" {
		v.Product = ProductVDCM
	}
	return m.memStore.Create(ctx, v, read, priv)
}

func (m *tagMem) Update(ctx context.Context, id string, p Patch) (*VDCM, error) {
	if _, err := m.memStore.Update(ctx, id, p); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	v := m.vdcms[id]
	if p.Tags != nil {
		v.Tags = *p.Tags
	}
	if p.Product != nil {
		v.Product = *p.Product
	}
	c := *v
	return &c, nil
}

func tagRig(t *testing.T) *rig {
	t.Helper()
	r := newRig(t)
	r.h.Store = &tagMem{r.store}
	r.mux = http.NewServeMux()
	r.h.Register(r.mux)
	return r
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) vdcmBody {
	t.Helper()
	var b vdcmBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("%v: %s", err, rec.Body)
	}
	return b
}

func TestCreateDefaultsToVDCMWithoutTags(t *testing.T) {
	r := tagRig(t)
	rec := r.do("engineer", "POST", "/api/v1/vdcms", valid())
	if rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	b := decodeBody(t, rec)
	if b.Product != "vdcm" || b.Tags == nil || len(b.Tags) != 0 {
		t.Fatalf("product %q tags %#v", b.Product, b.Tags)
	}
	if !strings.Contains(rec.Body.String(), `"tags":[]`) || strings.Contains(rec.Body.String(), `"location`) {
		t.Errorf("the response has tags and no location: %s", rec.Body)
	}
}

func TestCreateNormalisesTags(t *testing.T) {
	r := tagRig(t)
	req := valid()
	req["tags"] = []string{"  Lab ", "lab", "LAB", "", "   ", "Dallas  DC\t1", "dallas dc 1", "premium"}
	req["product"] = "MEG"
	rec := r.do("engineer", "POST", "/api/v1/vdcms", req)
	if rec.Code != 201 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	b := decodeBody(t, rec)
	if got := strings.Join(b.Tags, "|"); got != "Lab|Dallas DC 1|premium" || b.Product != "meg" {
		t.Errorf("tags %q product %q: trimmed, collapsed, de-duplicated keeping the first spelling, order kept", got, b.Product)
	}
	if !strings.Contains(r.auth.audits[0], `"tags":["Lab","Dallas DC 1","premium"]`) {
		t.Errorf("the audit entry names the tags: %s", r.auth.audits[0])
	}
}

func TestTagLimitsAre400WithAClearMessage(t *testing.T) {
	r := tagRig(t)
	var many, tooMany []string
	for i := 0; i < 20; i++ {
		many = append(many, "t"+string(rune('a'+i)))
	}
	tooMany = append(append(tooMany, many...), "one-more")
	long := strings.Repeat("x", 41)
	n := 0
	for name, c := range map[string]struct {
		tags []string
		code int
		msg  string
	}{
		"twenty ok":      {many, 201, ""},
		"twenty-one":     {tooMany, 400, "at most 20 tags"},
		"41 characters":  {[]string{long}, 400, "at most 40 characters"},
		"40 characters":  {[]string{strings.Repeat("é", 40)}, 201, ""},
		"duplicates fit": {append(append([]string{}, many...), "TA", "Tb"), 201, ""},
		"control":        {[]string{"a\x01b"}, 400, "control characters"},
	} {
		req := valid()
		req["tags"] = c.tags
		n++
		req["mgmtHost"] = fmt.Sprintf("10.9.9.%d", n)
		rec := r.do("engineer", "POST", "/api/v1/vdcms", req)
		if rec.Code != c.code || (c.msg != "" && !strings.Contains(rec.Body.String(), c.msg)) {
			t.Errorf("%s: %d %s, want %d containing %q", name, rec.Code, rec.Body, c.code, c.msg)
		}
		if c.code == 400 && !strings.Contains(rec.Body.String(), `"field":"tags"`) {
			t.Errorf("%s: the error names the field: %s", name, rec.Body)
		}
	}
}

func TestCreateRejectsAnUnknownProduct(t *testing.T) {
	r := tagRig(t)
	req := valid()
	req["product"] = "router"
	if rec := r.do("engineer", "POST", "/api/v1/vdcms", req); rec.Code != 422 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(r.store.vdcms) != 0 {
		t.Error("nothing is stored for an invalid request")
	}
}

func TestUpdateReplacesAndNormalisesTags(t *testing.T) {
	r := tagRig(t)
	req := valid()
	req["tags"] = []string{"lab"}
	b := decodeBody(t, r.do("engineer", "POST", "/api/v1/vdcms", req))
	rec := r.do("engineer", "PATCH", "/api/v1/vdcms/"+b.ID, map[string]any{"tags": []string{" Dallas ", "DALLAS", "lab "}, "product": "meg"})
	if rec.Code != 200 {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if got := decodeBody(t, rec); strings.Join(got.Tags, "|") != "Dallas|lab" || got.Product != "meg" {
		t.Fatalf("%+v", got)
	}
	// A PATCH without tags leaves them alone.
	rec = r.do("engineer", "PATCH", "/api/v1/vdcms/"+b.ID, map[string]any{"name": "Renamed"})
	if got := decodeBody(t, rec); strings.Join(got.Tags, "|") != "Dallas|lab" || got.Name != "Renamed" {
		t.Fatalf("untouched tags must stay: %+v", got)
	}
	// An empty list takes them all off.
	rec = r.do("engineer", "PATCH", "/api/v1/vdcms/"+b.ID, map[string]any{"tags": []string{}})
	if got := decodeBody(t, rec); len(got.Tags) != 0 || got.Product != "meg" {
		t.Fatalf("[] clears the tags: %+v", got)
	}
	tooLong := map[string]any{"tags": []string{strings.Repeat("y", 41)}}
	if rec := r.do("engineer", "PATCH", "/api/v1/vdcms/"+b.ID, tooLong); rec.Code != 400 || !strings.Contains(rec.Body.String(), "at most 40 characters") {
		t.Errorf("a long tag: %d %s", rec.Code, rec.Body)
	}
	if rec := r.do("engineer", "PATCH", "/api/v1/vdcms/"+b.ID, map[string]any{"product": "box"}); rec.Code != 422 {
		t.Errorf("bad product: %d", rec.Code)
	}
	if rec := r.do("operator", "PATCH", "/api/v1/vdcms/"+b.ID, map[string]any{"tags": []string{"x"}}); rec.Code != 403 {
		t.Errorf("an operator may not retag a device: %d", rec.Code)
	}
}

func TestFilterFromQueryReadsTagProductAndIgnoresDeviceTag(t *testing.T) {
	h := &Handlers{}
	f, err := h.FilterFromQuery(context.Background(), map[string][]string{"tag": {" LAB ", "edge  site", "", "  "}, "product": {"MEG"}, "deviceTag": {"x"}, "location": {"x"}})
	if err != nil || !slices.Equal(f.Tags, []string{"LAB", "edge site"}) || f.Product != "meg" {
		t.Fatalf("%+v %v", f, err)
	}
	if _, err := h.FilterFromQuery(context.Background(), map[string][]string{"product": {"box"}}); err == nil {
		t.Error("an unknown product is an error")
	}
}

func TestNormalizeTagsDirect(t *testing.T) {
	got, err := NormalizeTags([]string{"B", " a ", "b", "A", ""})
	if err != nil || strings.Join(got, "|") != "B|a" {
		t.Fatalf("%v %v", got, err)
	}
	if got, err = NormalizeTags(nil); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("nil in, empty non-nil out: %#v %v", got, err)
	}
}
