package alarm

import (
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

func TestIdentityText(t *testing.T) {
	for _, c := range []struct{ key, want string }{
		{"XGRESS|933|1|0|1|65535|65535", "type 933, board 1, port 0, TS ref 1"},
		{"XGRESS|9|1|65532|6|65535|65535", "type 9, board 1, port 65532, TS ref 6"},
		{"Node|847|0|65535|4294967295|65535|65535", "type 847, board 0"},
		{"VMFP|55|2|65534|3|153|503", "type 55, board 2, port 65534, TS ref 3, sub-ID 1 153, sub-ID 2 503"},
		{"status|loss|abc", ""},
		{"XGRESS|x|1|0|1|65535|65535", ""},
		{"", ""},
	} {
		if got := IdentityText(c.key); got != c.want {
			t.Errorf("IdentityText(%q) = %q, want %q", c.key, got, c.want)
		}
	}
}

// The text is built from the key the adapter builds; the two must stay in step.
func TestIdentityTextMatchesTheAdapterKey(t *testing.T) {
	a := vdcm.RawAlarm{App: "XGRESS", TypeID: 933, Board: 1, Port: 0, TSRef: 1, Sub1: 65535, Sub2: 65535}
	if got := IdentityText(a.IdentityKey()); got != "type 933, board 1, port 0, TS ref 1" {
		t.Fatalf("%q", got)
	}
}
