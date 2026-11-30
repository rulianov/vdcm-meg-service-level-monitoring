// Owner: WP11 (docs/REDUNDANCY_DELTAS.md 4.2). Northbound recovery: the alarms the device keeps on its Status
// pages after northbound reporting was switched off for them (guide p.1105, p.1107). They are missing from
// AlarmHistory?type=open but come with {Xgress,vMFP,Node}/Status?openAlarms=FromLevel.
//
// No call is added. The 30 s status loop already reads those three resources; while the setting is on, the same three
// calls carry the query parameter, and the alarms in their answers are kept here, per client, for the alarm loop to
// pick up (Client.StatusAlarms). The read-only rule holds: only GET, no alarm setting is changed.
//
// The client is shared by the status loop and the alarm loops (monitor.ClientPool hands out one per vDCM), which is
// what lets the two meet here without a new loop and without a signature change in the health package.
package vdcm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"runtime"
	"sync"
	"time"
	"weak"
)

// statusAlarmsQuery is the query that makes a Status resource list its open alarms (API doc: openAlarms, default
// None; FromLevel lists the alarms of the resource itself and everything below it).
const statusAlarmsQuery = "?openAlarms=FromLevel"

// StatusAlarmsMaxAge is how long a successful read of a Status resource counts as current: three status ticks
// (30 s) and a little more. A snapshot older than that is "not read" and makes the set incomplete.
const StatusAlarmsMaxAge = 100 * time.Second

// statusRefusalFor is how long a device that answered 400 or 422 to the query parameter is left alone.
const statusRefusalFor = time.Hour

// statusSrc is one of the three Status resources that list alarms.
type statusSrc struct {
	name string // resource name, for messages and the snapshot key
	app  string // the app string its alarms carry in the history: XGRESS, VMFP, Node
}

var (
	statusXgress = statusSrc{"Xgress", "XGRESS"}
	statusVMFP   = statusSrc{"vMFP", "VMFP"}
	statusNode   = statusSrc{"Node", "Node"}
	statusAll    = []statusSrc{statusXgress, statusVMFP, statusNode}
)

// StatusAlarmsInfo describes the set returned by Client.StatusAlarms.
type StatusAlarmsInfo struct {
	// Enabled is false when the client does not read the alarms (the setting is off): the set is empty and says
	// nothing about the device.
	Enabled bool
	// Incomplete is true when at least one of the three resources has no current successful read: not read yet,
	// older than StatusAlarmsMaxAge, or the last attempt failed. The set is then not a statement about what is
	// closed: callers must not clear anything because an alarm is missing from it.
	Incomplete bool
	// Seq counts the successful reads. It changes when the status loop delivered something new since the caller
	// last looked, so a caller that is called more often than the status loop does not count one observation twice.
	Seq uint64
	// Reason names the resources that make the set incomplete, for logs.
	Reason string
}

type statusSnap struct {
	alarms []RawAlarm
	okAt   time.Time // of the last successful read; zero: never
	failed bool      // the latest attempt failed
	why    string
	// refusedUntil: the device rejected the query parameter (400, 422); plain calls until then.
	refusedUntil time.Time
}

type statusAlarmState struct {
	mu   sync.Mutex
	on   bool
	seq  uint64
	snap map[string]*statusSnap
}

// statusStates maps a client (weakly, so a closed and dropped client takes its state with it) to its state.
var statusStates sync.Map // weak.Pointer[Client] -> *statusAlarmState

func statusStateOf(c *Client, create bool) *statusAlarmState {
	key := weak.Make(c)
	if v, ok := statusStates.Load(key); ok {
		return v.(*statusAlarmState)
	}
	if !create {
		return nil
	}
	st := &statusAlarmState{snap: map[string]*statusSnap{}}
	actual, loaded := statusStates.LoadOrStore(key, st)
	if !loaded {
		runtime.AddCleanup(c, func(k weak.Pointer[Client]) { statusStates.Delete(k) }, key)
	}
	return actual.(*statusAlarmState)
}

// SetStatusAlarms switches the reading of Status alarms on or off for this client. It is cheap and may be called
// every few seconds. Off (the default) leaves every Status call exactly as it was: same URL, no parsing. Switching
// off drops what was read.
func (c *Client) SetStatusAlarms(on bool) {
	st := statusStateOf(c, on)
	if st == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.on == on {
		return
	}
	st.on = on
	if !on {
		st.snap = map[string]*statusSnap{}
	}
}

// StatusAlarmsEnabled reports the switch of SetStatusAlarms.
func (c *Client) StatusAlarmsEnabled() bool {
	st := statusStateOf(c, false)
	if st == nil {
		return false
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.on
}

func (st *statusAlarmState) enabled() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.on
}

// StatusAlarms returns the alarms the last reads of the three Status resources listed, as RawAlarms with App
// XGRESS, VMFP or Node (by resource), Status "" and the identification, behaviour and device time as given.
// It makes no request: the status loop's calls fill it (see the package comment). The error is reserved and nil.
//
// A resource that the release or the account does not offer (403, 404, 410), or that ignores the parameter, adds
// nothing and is not an error. Any other failure of a resource sets Incomplete; its last good alarms are still
// returned while they are current.
func (c *Client) StatusAlarms(_ context.Context) ([]RawAlarm, StatusAlarmsInfo, error) {
	st := statusStateOf(c, false)
	if st == nil {
		return nil, StatusAlarmsInfo{}, nil
	}
	now := c.clock.Now()
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.on {
		return nil, StatusAlarmsInfo{}, nil
	}
	info := StatusAlarmsInfo{Enabled: true, Seq: st.seq}
	var out []RawAlarm
	seen := map[string]bool{}
	for _, src := range statusAll {
		s := st.snap[src.name]
		switch {
		case s == nil || s.okAt.IsZero():
			info.mark(src.name + ": not read yet")
		case now.Sub(s.okAt) > StatusAlarmsMaxAge:
			info.mark(src.name + ": last read " + now.Sub(s.okAt).Truncate(time.Second).String() + " ago")
		default:
			for _, a := range s.alarms {
				if k := a.IdentityKey(); !seen[k] {
					seen[k] = true
					out = append(out, a)
				}
			}
			if s.failed {
				info.mark(src.name + ": " + s.why)
			}
		}
	}
	return out, info, nil
}

func (i *StatusAlarmsInfo) mark(why string) {
	i.Incomplete = true
	if i.Reason != "" {
		i.Reason += "; "
	}
	i.Reason += why
}

// ---- the hooks in the Status calls --------------------------------------------

// statusFetch is fetch for a Status resource. With the switch off it is fetch. With it on, the same single call
// carries the query parameter and its answer's alarms are recorded.
func statusFetch[T any](ctx context.Context, c *Client, src statusSrc, path string) (T, error) {
	st := statusStateOf(c, false)
	if st == nil || !st.enabled() {
		return fetch[T](ctx, c, path)
	}
	var v T
	if st.refused(src, c.clock.Now()) {
		return plainStatus[T](ctx, c, st, src, path)
	}
	resp, err := c.Get(ctx, path+statusAlarmsQuery)
	if err != nil {
		switch {
		case queryRefused(err):
			// An older release that rejects an unknown parameter: do not lose the status for it. One plain call
			// now (the only extra call this feature ever makes), then plain calls for an hour.
			st.refuse(src, c.clock.Now())
			return plainStatus[T](ctx, c, st, src, path)
		case errors.Is(err, ErrForbidden), errors.Is(err, ErrNotSupported):
			st.record(src, nil, c.clock.Now(), "") // not offered here: silently nothing
		default:
			st.fail(src, err)
		}
		return v, err
	}
	if err := decodeTolerant(resp.Body, &v); err != nil {
		st.fail(src, err)
		return v, err
	}
	alarms, perr := ParseStatusAlarms(resp.Body, src.app)
	if perr != nil {
		st.fail(src, perr) // the status itself is good and is returned; the alarm part is not trusted
		return v, nil
	}
	st.record(src, alarms, c.clock.Now(), "")
	return v, nil
}

// plainStatus is the plain call for a device that rejects the parameter. What it can say about alarms is
// nothing, which is an answer and not an outage: it keeps the resource's snapshot current and empty.
func plainStatus[T any](ctx context.Context, c *Client, st *statusAlarmState, src statusSrc, path string) (T, error) {
	v, err := fetch[T](ctx, c, path)
	if err == nil {
		st.record(src, nil, c.clock.Now(), "")
	}
	return v, err
}

// statusOptional is optional (device.go) for a Status resource: soft errors become a warning, hard ones are returned.
func statusOptional[T any](ctx context.Context, c *Client, src statusSrc, path string, warnings *[]string) (v T, ok bool, err error) {
	v, err = statusFetch[T](ctx, c, src, path)
	switch {
	case err == nil:
		return v, true, nil
	case isSoftError(err):
		*warnings = append(*warnings, fmt.Sprintf("%s: %v", path, err))
		return v, false, nil
	default:
		return v, false, fmt.Errorf("vdcm: GET %s: %w", path, err)
	}
}

// queryRefused reports an answer that blames the request itself (bad request, unprocessable), as opposed to a
// resource that is missing, forbidden or failing.
func queryRefused(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && (se.Status == 400 || se.Status == 422)
}

func (st *statusAlarmState) refused(src statusSrc, now time.Time) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	s := st.snap[src.name]
	return s != nil && now.Before(s.refusedUntil)
}

func (st *statusAlarmState) slot(src statusSrc) *statusSnap {
	s := st.snap[src.name]
	if s == nil {
		s = &statusSnap{}
		st.snap[src.name] = s
	}
	return s
}

// refuse records that the device rejects the parameter, for statusRefusalFor.
func (st *statusAlarmState) refuse(src statusSrc, now time.Time) {
	st.mu.Lock()
	defer st.mu.Unlock()
	s := st.slot(src)
	s.refusedUntil = now.Add(statusRefusalFor)
}

func (st *statusAlarmState) record(src statusSrc, alarms []RawAlarm, at time.Time, why string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.on { // switched off while the call was in flight
		return
	}
	s := st.slot(src)
	s.alarms, s.okAt, s.failed, s.why = alarms, at, false, why
	st.seq++
}

// fail keeps the last good alarms and marks the resource as not read this time.
func (st *statusAlarmState) fail(src statusSrc, err error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if !st.on {
		return
	}
	s := st.slot(src)
	s.failed, s.why = true, "read failed: "+err.Error()
}

// ---- parsing --------------------------------------------------------------------

// ParseStatusAlarms reads the alarms[] of the body of a Status answer; app is XGRESS, VMFP or Node (the resource's).
// It reads the alarms[] of a Status answer. The element shape is the history's
// (identification{typeID,boardNr,portNr,tsRef,subID1,subID2}, text, subject, severity, behaviour, generationTime,
// measureDetail), except that the capture has no app, number or status: App is the resource's, Number 0 and Status ""
// (open). A missing alarms key is an empty list: a release that ignores the parameter, or one that omits an empty
// list. Entries that say "Cleared" are dropped.
func ParseStatusAlarms(body []byte, app string) ([]RawAlarm, error) {
	var env struct {
		Alarms []json.RawMessage `json:"alarms"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, fmt.Errorf("%w: status alarms: %v", ErrDecode, err)
	}
	out := make([]RawAlarm, 0, len(env.Alarms))
	seen := make(map[string]bool, len(env.Alarms))
	for _, m := range env.Alarms {
		var d alarmDTO
		if err := json.Unmarshal(m, &d); err != nil {
			return nil, fmt.Errorf("%w: status alarm: %v", ErrDecode, err)
		}
		a := d.toRaw(m)
		a.App, a.Number = app, 0
		if a.IsClear() {
			continue
		}
		if k := a.IdentityKey(); !seen[k] {
			seen[k] = true
			out = append(out, a)
		}
	}
	return out, nil
}
