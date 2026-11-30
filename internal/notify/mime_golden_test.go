package notify

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// addedMIMEHeaders are the headers the refactor adds to a default-configured message (design 6.6), plus Message-ID, whose
// domain changed from the host name to the From domain. They are the only expected difference from the code that existed
// before buildMIME.
var addedMIMEHeaders = map[string]bool{
	"message-id": true, "references": true, "in-reply-to": true, "importance": true, "x-priority": true,
	"x-vdcm-delivery": true, "x-vdcm-event": true, "x-vdcm-severity": true, "x-vdcm-alarm-id": true,
}

// stripHeaders removes the named header lines (only lines of the header block: up to the first empty line).
func stripHeaders(t *testing.T, data string, names map[string]bool) string {
	t.Helper()
	head, body, ok := strings.Cut(data, "\r\n\r\n")
	if !ok {
		t.Fatalf("no header block:\n%s", data)
	}
	var keep []string
	for _, l := range strings.Split(head, "\r\n") {
		if k, _, found := strings.Cut(l, ":"); found && names[strings.ToLower(k)] {
			continue
		}
		keep = append(keep, l)
	}
	return strings.Join(keep, "\r\n") + "\r\n\r\n" + body
}

func headerLines(data string) map[string]string {
	head, _, _ := strings.Cut(data, "\r\n\r\n")
	out := map[string]string{}
	for _, l := range strings.Split(head, "\r\n") {
		if k, v, ok := strings.Cut(l, ": "); ok {
			out[strings.ToLower(k)] = v
		}
	}
	return out
}

// TestMIMEUnchangedExceptTheListedHeaders compares the bytes that go over the wire with the ones recorded from the code
// before buildMIME existed (testdata/mime_baseline). With the default configuration the only differences are the headers
// of addedMIMEHeaders; the Message-ID differs only in its domain.
func TestMIMEUnchangedExceptTheListedHeaders(t *testing.T) {
	for _, c := range mimeCases() {
		t.Run(c.name, func(t *testing.T) {
			old, err := os.ReadFile(filepath.Join("testdata", "mime_baseline", c.name+".eml"))
			if err != nil {
				t.Fatal(err)
			}
			got := sendOverSMTP(t, c).data
			if a, b := stripHeaders(t, string(old), addedMIMEHeaders), stripHeaders(t, got, addedMIMEHeaders); a != b {
				t.Errorf("the message changed beyond the expected headers.\n--- before ---\n%s\n--- after ---\n%s", a, b)
			}
			oldID, newID := headerLines(string(old))["message-id"], headerLines(got)["message-id"]
			stem := func(id string) string { return id[:strings.LastIndex(id, "@")] }
			if stem(oldID) != stem(newID) || !strings.HasSuffix(newID, "@example.com>") {
				t.Errorf("Message-ID %q -> %q: only the domain may change, to the From domain", oldID, newID)
			}
		})
	}
}

// TestGoldenMIME pins the complete message as it is now, headers included.
func TestGoldenMIME(t *testing.T) {
	for _, c := range mimeCases() {
		golden(t, filepath.Join("mime", c.name+".eml"), sendOverSMTP(t, c).data)
	}
}

// What the added headers say for each event: the contract of design 6.6.
func TestMIMEAddedHeaders(t *testing.T) {
	want := map[string]struct {
		importance string
		thread     bool
		event, sev string
	}{
		"opened":            {"", true, "open", "major"},
		"resolved":          {"", true, "cleared", "major"},
		"repeat":            {"", true, "repeat", "major"},
		"flapping":          {"", true, "flapping", "minor"},
		"grouped":           {"high", false, "open", "critical"},
		"grouped-mixed":     {"high", false, "open", "critical"},
		"backup":            {"", true, "open", "warning"},
		"test":              {"", false, "test", "major"},
		"critical-open":     {"high", true, "open", "critical"},
		"critical-repeat":   {"high", true, "repeat", "critical"},
		"critical-flapping": {"high", true, "flapping", "critical"},
		"critical-cleared":  {"", true, "cleared", "critical"},
	}
	uuid := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	for _, c := range mimeCases() {
		w, ok := want[c.name]
		if !ok {
			continue
		}
		h := headerLines(sendOverSMTP(t, c).data)
		if h["importance"] != w.importance || (w.importance == "high") != (h["x-priority"] == "1") {
			t.Errorf("%s: importance %q x-priority %q", c.name, h["importance"], h["x-priority"])
		}
		if h["x-vdcm-event"] != w.event || h["x-vdcm-severity"] != w.sev || h["x-vdcm-delivery"] != mimeCaseID(indexOfCase(c.name)+1) {
			t.Errorf("%s: event %q severity %q delivery %q", c.name, h["x-vdcm-event"], h["x-vdcm-severity"], h["x-vdcm-delivery"])
		}
		if has := h["references"] != ""; has != w.thread || (h["in-reply-to"] != "") != w.thread || (h["x-vdcm-alarm-id"] != "") != w.thread {
			t.Errorf("%s: thread root present=%v want %v (%v)", c.name, has, w.thread, h)
		}
		if w.thread && (!uuid.MatchString(h["x-vdcm-alarm-id"]) || h["references"] != "<alarm."+h["x-vdcm-alarm-id"]+"@example.com>" || h["references"] != h["in-reply-to"]) {
			t.Errorf("%s: references %q alarm id %q", c.name, h["references"], h["x-vdcm-alarm-id"])
		}
		for _, bad := range []string{"precedence", "list-id", "bcc", "cc", "reply-to"} {
			if _, found := h[bad]; found {
				t.Errorf("%s: unexpected header %s", c.name, bad)
			}
		}
	}
}

func indexOfCase(name string) int {
	for i, c := range mimeCases() {
		if c.name == name {
			return i
		}
	}
	return -1
}
