package alarm

import "time"

// deviceTimeLayout is vDCM's generationTime format ("2026/11/05 21:41:23"),
// which carries no time zone (docs/OPEN_QUESTIONS.md V-6).
const deviceTimeLayout = "2006/01/02 15:04:05"

// ParseDeviceTime converts a device-local generationTime to UTC given the
// device's offset from UTC in seconds (for example -28800 for PST).
func ParseDeviceTime(raw string, offsetSeconds int) (time.Time, bool) {
	t, err := time.ParseInLocation(deviceTimeLayout, raw, time.FixedZone("device", offsetSeconds))
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}
