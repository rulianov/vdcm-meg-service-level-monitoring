package alarmtimeline

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// maxPIDsPerAlarm bounds what one alarm can contribute, so a malformed detail
// cannot blow up a response.
const maxPIDsPerAlarm = 16

var (
	// A PID is a 13-bit number; the device writes it in decimal. Hex with a 0x prefix is tolerated.
	pidValueRE = regexp.MustCompile(`^(?:0[xX][0-9a-fA-F]{1,4}|[0-9]{1,5})$`)
	// "Board 2, UserTag novax, Service 153, PID 503" (the VMFP subject).
	subjectPIDRE = regexp.MustCompile(`(?i)\bPID\s+(0[xX][0-9a-fA-F]{1,4}|[0-9]{1,5})\b`)
)

// ExtractPIDs returns the PIDs an alarm is about, as the device writes them,
// sorted and without repeats. The measure detail wins (XGRESS alarms carry
// `PID: ["481"]` there, and so do VMFP ones); the subject text is the fallback
// for alarms whose detail has no PID. Anything that does not look like a PID
// is dropped: the result is shown to operators and used as a series key.
//
// measureDetail is the JSON object stored as detail.measureDetail, a map of
// key to list of strings. Values that are a plain string or a number are
// accepted too, and the key is matched ignoring case.
func ExtractPIDs(subject string, measureDetail []byte) []string {
	seen := map[string]bool{}
	var out []string
	add := func(v string) {
		v = strings.TrimSpace(v)
		if !pidValueRE.MatchString(v) || seen[v] || len(out) >= maxPIDsPerAlarm {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(measureDetail) > 0 {
		var obj map[string]json.RawMessage
		if json.Unmarshal(measureDetail, &obj) == nil {
			for k, raw := range obj {
				if !strings.EqualFold(k, "pid") {
					continue
				}
				var list []json.RawMessage
				if json.Unmarshal(raw, &list) != nil {
					list = []json.RawMessage{raw}
				}
				for _, item := range list {
					var s string
					if json.Unmarshal(item, &s) == nil {
						add(s)
						continue
					}
					var n json.Number
					if json.Unmarshal(item, &n) == nil {
						add(n.String())
					}
				}
			}
		}
	}
	if len(out) == 0 {
		for _, m := range subjectPIDRE.FindAllStringSubmatch(subject, maxPIDsPerAlarm) {
			add(m[1])
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if len(out[a]) != len(out[b]) {
			return len(out[a]) < len(out[b])
		}
		return out[a] < out[b]
	})
	return out
}
