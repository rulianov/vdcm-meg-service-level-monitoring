package alarm

import (
	"strconv"
	"strings"
)

// naPortNr is the not-applicable port of a vDCM alarm identification (the other sentinels are in bind.go).
const naPortNr = 65535

// IdentityText describes the vDCM identity of an alarm (RawAlarm.IdentityKey,
// "APP|typeID|boardNr|portNr|tsRef|subID1|subID2") in the words an operator can look for on the device:
// "type 933, board 1, port 0, TS ref 1". Parts that are not applicable are left out. The vDCM sends no id of
// its own for an alarm: this identity is what a raise and its clear have in common. The result is empty for a
// key of another shape (the monitor's own alarms).
func IdentityText(key string) string {
	parts := strings.Split(key, "|")
	if len(parts) != 7 {
		return ""
	}
	n := make([]int64, 6)
	for i := range n {
		v, err := strconv.ParseInt(parts[i+1], 10, 64)
		if err != nil || v < 0 {
			return ""
		}
		n[i] = v
	}
	out := []string{"type " + parts[1], "board " + parts[2]}
	if n[2] != naPortNr {
		out = append(out, "port "+parts[3])
	}
	if n[3] != naTSRef {
		out = append(out, "TS ref "+parts[4])
	}
	if n[4] != naSub {
		out = append(out, "sub-ID 1 "+parts[5])
	}
	if n[5] != naSub {
		out = append(out, "sub-ID 2 "+parts[6])
	}
	return strings.Join(out, ", ")
}
