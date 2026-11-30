package vdcm

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// The lab captures (reference/captures/<ip>) are served back by an httptest
// server so that the full client path is exercised: login, GET, status
// classification, decoding. Tests that use them skip when the directory is
// missing, because the captures are not committed.

var labDevices = []string{"192.0.2.103", "192.0.2.101", "203.0.113.104", "203.0.113.103", "192.0.2.100"}

var nonAlnum = regexp.MustCompile(`[^A-Za-z0-9-]+`)

// captureFileBase maps a request to the file name tools/capture-vdcm.sh
// gives it: non-alphanumeric runs become "_".
func captureFileBase(path, rawQuery string) string {
	s := path
	if rawQuery != "" {
		s += "?" + rawQuery
	}
	return strings.Trim(nonAlnum.ReplaceAllString(s, "_"), "_")
}

// override replaces the response of one URL path.
type override struct {
	status int
	body   []byte
}

// replay serves a capture directory like a vDCM would.
type replay struct {
	*fakeVDCM
	dir string

	mu    sync.Mutex
	over  map[string]override
	edit  map[string]func(json.RawMessage) json.RawMessage
	all   func(map[string]any) // applied to every object of every 200 response
	paths []string             // every GET path (with query) seen
}

func newReplay(t *testing.T, ip string) *replay {
	t.Helper()
	dir := capturePath(t, ip)
	r := &replay{dir: dir, over: map[string]override{}, edit: map[string]func(json.RawMessage) json.RawMessage{}}
	r.fakeVDCM = newFake(t)
	r.fakeVDCM.handler = r.serve
	return r
}

// setStatus makes a URL path answer with a fixed status and body.
func (r *replay) setStatus(path string, status int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.over[path] = override{status: status, body: []byte(`{"code":` + strconv.Itoa(status) + `}`)}
}

// setBody makes a URL path answer 200 with the given body.
func (r *replay) setBody(path, body string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.over[path] = override{status: 200, body: []byte(body)}
}

// editBody rewrites the recorded body of a URL path.
func (r *replay) editBody(path string, f func(json.RawMessage) json.RawMessage) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.edit[path] = f
}

// requested lists the GET paths (with query) received so far.
func (r *replay) requested() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.paths...)
}

func (r *replay) serve(w http.ResponseWriter, req *http.Request) bool {
	if req.Method != http.MethodGet || !strings.HasPrefix(req.URL.Path, "/api/") {
		return false
	}
	r.fakeVDCM.mu.Lock()
	want := r.fakeVDCM.token
	r.fakeVDCM.mu.Unlock()
	if req.Header.Get("Authorization") != want {
		w.WriteHeader(http.StatusUnauthorized)
		return true
	}
	r.mu.Lock()
	r.paths = append(r.paths, req.URL.RequestURI())
	ov, hasOv := r.over[req.URL.Path]
	ed := r.edit[req.URL.Path]
	all := r.all
	r.mu.Unlock()
	status, body := 200, []byte(nil)
	if hasOv {
		status, body = ov.status, ov.body
	} else {
		var ok bool
		status, body, ok = r.readCapture(req)
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return true
		}
	}
	if ed != nil && status == 200 {
		body = ed(body)
	}
	if all != nil && status == 200 {
		body = mutateJSON(body, all)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
	return true
}

// readCapture finds the recorded response: exact request, then the path
// without its query, then any recording of the same path with another query.
func (r *replay) readCapture(req *http.Request) (int, []byte, bool) {
	for _, base := range []string{captureFileBase(req.URL.Path, req.URL.RawQuery), captureFileBase(req.URL.Path, "")} {
		if st, b, ok := r.readFile(base); ok {
			return st, b, true
		}
	}
	prefix := captureFileBase(req.URL.Path, "") + "_"
	matches, _ := filepath.Glob(filepath.Join(r.dir, prefix+"*.json"))
	if len(matches) > 0 {
		base := strings.TrimSuffix(filepath.Base(matches[0]), ".json")
		return r.readFile(base)
	}
	return 0, nil, false
}

func (r *replay) readFile(base string) (int, []byte, bool) {
	body, err := os.ReadFile(filepath.Join(r.dir, base+".json"))
	if err != nil {
		return 0, nil, false
	}
	status := 200
	if h, err := os.ReadFile(filepath.Join(r.dir, base+".headers")); err == nil {
		line, _, _ := strings.Cut(string(h), "\n")
		if f := strings.Fields(line); len(f) >= 2 {
			if n, err := strconv.Atoi(f[1]); err == nil {
				status = n
			}
		}
	}
	return status, body, true
}

// ---- helpers over the raw capture files --------------------------------------

// rawList returns the elements of the list in a capture file, nil when the file
// is an error response or missing.
func rawList(t *testing.T, ip, file, key string) []json.RawMessage {
	t.Helper()
	dir := capturePath(t, ip)
	body, err := os.ReadFile(filepath.Join(dir, file+".json"))
	if err != nil {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(body, &m) != nil {
		return nil
	}
	var out []json.RawMessage
	if json.Unmarshal(m[key], &out) != nil {
		return nil
	}
	return out
}

// jsonField reads a string field of a raw object.
func jsonField(raw json.RawMessage, key string) string {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return ""
	}
	var s string
	_ = json.Unmarshal(m[key], &s)
	return s
}

// jsonPath follows object members and returns the array found at the end.
func jsonPath(raw json.RawMessage, keys ...string) []json.RawMessage {
	cur := raw
	for _, k := range keys {
		var m map[string]json.RawMessage
		if json.Unmarshal(cur, &m) != nil {
			return nil
		}
		cur = m[k]
	}
	var out []json.RawMessage
	_ = json.Unmarshal(cur, &out)
	return out
}

// mutateJSON applies f to every object in a JSON document and re-encodes it.
// A body that is not JSON is returned unchanged.
func mutateJSON(body []byte, f func(map[string]any)) []byte {
	var v any
	if json.Unmarshal(body, &v) != nil {
		return body
	}
	walkJSON(v, f)
	out, err := json.Marshal(v)
	if err != nil {
		return body
	}
	return out
}

func walkJSON(v any, f func(map[string]any)) {
	switch t := v.(type) {
	case map[string]any:
		children := make([]any, 0, len(t))
		for _, c := range t {
			children = append(children, c) // before f, which may add members
		}
		f(t)
		for _, c := range children {
			walkJSON(c, f)
		}
	case []any:
		for _, c := range t {
			walkJSON(c, f)
		}
	}
}

// setAll makes the replay apply f to every object of every successful reply.
func (r *replay) setAll(f func(map[string]any)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.all = f
}

// jsonPathStrings follows object members and returns the string found at the end.
func jsonPathStrings(raw json.RawMessage, keys ...string) []string {
	cur := raw
	for _, k := range keys {
		var m map[string]json.RawMessage
		if json.Unmarshal(cur, &m) != nil {
			return nil
		}
		cur = m[k]
	}
	var s string
	if json.Unmarshal(cur, &s) != nil || s == "" {
		return nil
	}
	return []string{s}
}
