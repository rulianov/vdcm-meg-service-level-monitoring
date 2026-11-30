package correlation

import (
	"strings"
	"testing"
)

// S3 of the review: a dismissal note leaves the package scrubbed like its audit row.
func TestDismissalNoteIsRedactedOnTheWayOut(t *testing.T) {
	for _, secret := range []string{"SECRETVALUE9", "hunter2hunter2"} {
		for _, note := range []string{
			"see https://h.example/x?token=" + secret,
			"rtmp://live.example/app/key?sig=" + secret,
			"login ftp://user:" + secret + "@host/x",
			"Authorization: Bearer " + secret + "ABCD",
		} {
			if got := redactNote(note); strings.Contains(got, secret) {
				t.Errorf("%q leaks: %q", note, got)
			}
		}
	}
	if got := redactNote("two sites, same sources"); got != "two sites, same sources" {
		t.Errorf("a plain note is unchanged: %q", got)
	}
}
