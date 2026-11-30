package vdcm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// Sentinel values vDCM uses in alarm identification for "not applicable".
const (
	naPort  = 65535
	naSub   = 65535
	naTSRef = 4294967295
)

// RawAlarm is one alarm message as reported by a vDCM, normalised but not
// interpreted. Raw keeps the original JSON so a mapping bug can be fixed and
// replayed without polling again.
type RawAlarm struct {
	Number int // message number; 0 in the open set

	App     string // Node, XGRESS, VMFP (may be extended)
	Source  string
	Text    string // alarm name
	Subject string

	TypeID int
	Board  int
	Port   int
	TSRef  int64
	Sub1   int
	Sub2   int // the PID for PID-level alarms

	Severity  string // Critical, Major, Minor, Warning, Cleared, Information, Indeterminate
	Status    string // Open, Closed
	Behaviour string
	Class     string

	// DeviceTime is the raw generationTime string ("2026/11/05 21:41:23"), in
	// device local time. In the open set it is the time of the query, not the
	// time the alarm was raised.
	DeviceTime string

	Detail       map[string][]string
	MeasureValue float64
	MeasureUnit  string

	Raw json.RawMessage
}

type alarmDTO struct {
	Number         int     `json:"number"`
	App            string  `json:"app"`
	Source         string  `json:"source"`
	Text           string  `json:"text"`
	Subject        string  `json:"subject"`
	GenerationTime string  `json:"generationTime"`
	Behaviour      string  `json:"behaviour"`
	Class          string  `json:"class"`
	Status         string  `json:"status"`
	Severity       string  `json:"severity"`
	MeasureDetail  string  `json:"measureDetail"`
	MeasureValue   float64 `json:"measureValue"`
	MeasureUnit    string  `json:"measureUnit"`
	Identification struct {
		TypeID int   `json:"typeID"`
		Board  int   `json:"boardNr"`
		Port   int   `json:"portNr"`
		TSRef  int64 `json:"tsRef"`
		Sub1   int   `json:"subID1"`
		Sub2   int   `json:"subID2"`
	} `json:"identification"`
}

func (d alarmDTO) toRaw(raw json.RawMessage) RawAlarm {
	return RawAlarm{
		Number: d.Number, App: d.App, Source: d.Source, Text: d.Text, Subject: d.Subject,
		TypeID: d.Identification.TypeID, Board: d.Identification.Board, Port: d.Identification.Port,
		TSRef: d.Identification.TSRef, Sub1: d.Identification.Sub1, Sub2: d.Identification.Sub2,
		Severity: d.Severity, Status: d.Status, Behaviour: d.Behaviour, Class: d.Class,
		DeviceTime: d.GenerationTime, Detail: ParseMeasureDetail(d.MeasureDetail),
		MeasureValue: d.MeasureValue, MeasureUnit: d.MeasureUnit, Raw: raw,
	}
}

// IsClear reports whether the message closes an alarm.
func (a RawAlarm) IsClear() bool {
	return strings.EqualFold(a.Status, "Closed") || strings.EqualFold(a.Severity, "Cleared")
}

// IdentityKey identifies the alarm subject; a raise and its clear share it.
func (a RawAlarm) IdentityKey() string {
	return fmt.Sprintf("%s|%d|%d|%d|%d|%d|%d", a.App, a.TypeID, a.Board, a.Port, a.TSRef, a.Sub1, a.Sub2)
}

// SwRef derives the sw_ref of the resource the alarm concerns:
// "board-port-tsRef-service-". Not-applicable parts are left empty, so a source
// alarm with boardNr 1, portNr 65532, tsRef 6 gives "1-65532-6--". The
// correspondence was verified on the lab captures (docs/OPEN_QUESTIONS.md V-7).
func (a RawAlarm) SwRef() string {
	port := strconv.Itoa(a.Port)
	if a.Port == naPort {
		port = ""
	}
	ts := strconv.FormatInt(a.TSRef, 10)
	if a.TSRef == naTSRef {
		ts = ""
	}
	sub := strconv.Itoa(a.Sub1)
	if a.Sub1 == naSub {
		sub = ""
	}
	return fmt.Sprintf("%d-%s-%s-%s-", a.Board, port, ts, sub)
}

// ParseMeasureDetail parses vDCM's "key=value=;key=value=;" detail string.
// Keys may repeat (for example several Cause entries), so values are lists.
func ParseMeasureDetail(s string) map[string][]string {
	out := map[string][]string{}
	for _, part := range strings.Split(s, "=;") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		k, v, found := strings.Cut(part, "=")
		k = strings.TrimSpace(k)
		if !found || k == "" {
			continue
		}
		out[k] = append(out[k], strings.TrimSpace(v))
	}
	return out
}

// First returns the first value for key, or "".
func (a RawAlarm) First(key string) string {
	if v := a.Detail[key]; len(v) > 0 {
		return v[0]
	}
	return ""
}

// AlarmCursor remembers how far a vDCM's alarm history has been read. The zero
// value means "not started".
type AlarmCursor struct {
	LatestNumber int
	Started      bool
}

// AlarmPage is the result of one AlarmsSince call.
type AlarmPage struct {
	Alarms []RawAlarm
	Next   AlarmCursor
	// Seeded is true when the call only established the starting cursor and
	// deliberately returned no history.
	Seeded bool
	// Gap is true when the old cursor is no longer in the device buffer, so
	// messages may have been missed; the caller must resynchronise from the
	// open set.
	Gap bool
}

type historyDTO struct {
	LatestNumber int               `json:"latestNumber"`
	Messages     []json.RawMessage `json:"messages"`
}

func parseHistory(body []byte) ([]RawAlarm, int, error) {
	var h historyDTO
	if err := json.Unmarshal(body, &h); err != nil {
		return nil, 0, fmt.Errorf("%w: %v", ErrDecode, err)
	}
	out := make([]RawAlarm, 0, len(h.Messages))
	for _, m := range h.Messages {
		var d alarmDTO
		if err := json.Unmarshal(m, &d); err != nil {
			return nil, 0, fmt.Errorf("%w: alarm message: %v", ErrDecode, err)
		}
		out = append(out, d.toRaw(m))
	}
	return out, h.LatestNumber, nil
}

// OpenAlarms returns the device-wide set of open alarms
// (GET /api/v2/AlarmHistory?type=open). Message numbers are 0 and the device
// time is the time of the query.
func (c *Client) OpenAlarms(ctx context.Context) ([]RawAlarm, error) {
	resp, err := c.Get(ctx, "/api/v2/AlarmHistory?type=open")
	if err != nil {
		return nil, err
	}
	alarms, _, err := parseHistory(resp.Body)
	return alarms, err
}

const (
	historyPath     = "/api/v2/AlarmHistory"
	maxHistoryPages = 20
)

// AlarmsSince returns the alarm messages added since cur. It never replays old
// history: the first call (zero cursor) only seeds the cursor. This avoids the
// replay storm seen in an earlier attempt, where re-reading a 500-message
// history page on every poll created tens of thousands of false alarms.
func (c *Client) AlarmsSince(ctx context.Context, cur AlarmCursor) (AlarmPage, error) {
	if !cur.Started {
		resp, err := c.Get(ctx, historyPath+"?count=0")
		if err != nil {
			return AlarmPage{}, err
		}
		_, latest, err := parseHistory(resp.Body)
		if err != nil {
			return AlarmPage{}, err
		}
		return AlarmPage{Next: AlarmCursor{LatestNumber: latest, Started: true}, Seeded: true}, nil
	}

	resp, err := c.Get(ctx, fmt.Sprintf("%s?count=0&latest=%d", historyPath, cur.LatestNumber))
	if err != nil {
		return AlarmPage{}, err
	}
	_, latest, err := parseHistory(resp.Body)
	if err != nil {
		return AlarmPage{}, err
	}
	if latest == cur.LatestNumber {
		return AlarmPage{Next: cur}, nil
	}

	next, ok := nextLink(resp.Header.Values("Link"))
	if !ok {
		// The number changed but there is no way to read the new messages: the
		// old cursor has rotated out of the buffer.
		return AlarmPage{Next: AlarmCursor{LatestNumber: latest, Started: true}, Gap: true}, nil
	}

	var all []RawAlarm
	for pages := 0; ok; pages++ {
		if pages >= maxHistoryPages {
			return AlarmPage{Alarms: all, Next: AlarmCursor{LatestNumber: latest, Started: true}, Gap: true}, nil
		}
		r, err := c.Get(ctx, next)
		if err != nil {
			return AlarmPage{}, err
		}
		alarms, l, err := parseHistory(r.Body)
		if err != nil {
			return AlarmPage{}, err
		}
		all = append(all, alarms...)
		if l != 0 {
			latest = l
		}
		next, ok = nextLink(r.Header.Values("Link"))
	}
	return AlarmPage{Alarms: all, Next: AlarmCursor{LatestNumber: latest, Started: true}}, nil
}

var linkRE = regexp.MustCompile(`<([^>]*)>\s*;\s*rel\s*=\s*"?([A-Za-z]+)"?`)

// nextLink extracts the path and query of the rel="Next" link (case-insensitive;
// the device capitalises relation names). Only the path and query are kept, so
// a link can never redirect the monitor to another host.
func nextLink(values []string) (string, bool) {
	for _, v := range values {
		for _, m := range linkRE.FindAllStringSubmatch(v, -1) {
			if !strings.EqualFold(m[2], "next") {
				continue
			}
			u, err := url.Parse(m[1])
			if err != nil || u.Path == "" {
				continue
			}
			p := u.Path
			if u.RawQuery != "" {
				p += "?" + u.RawQuery
			}
			return p, true
		}
	}
	return "", false
}
