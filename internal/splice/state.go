package splice

import (
	"strings"
	"time"

	"vdcm-monitor/internal/redgroup"
)

// The states of a channel, as stored and as redgroup.SpliceState.State carries them. "" is unknown.
const (
	StateUnknown   = ""
	StatePrimary   = "primary"
	StateInsertion = "insertion"
	StateAlternate = "alternate"
)

// Timing of the live state.
const (
	// RecentChange is how long after a state change a service still counts as "in a splice": a backup transition
	// within this time of a splice starting or ending may have interrupted it (docs/REDUNDANCY_DELTAS.md section 3).
	RecentChange = 10 * time.Second
	// FreshFor is how long a polled state is trusted. A device is polled every PollInterval and a device with more
	// than DefaultPerTick channels in turn, so five minutes covers 200 channels per device. A state older than this
	// is not "insertion" any more for the purpose of DuringSplice and Splicing.
	FreshFor = 5 * time.Minute
)

// Fresh reports whether the state was observed within FreshFor of now.
func Fresh(s redgroup.SpliceState, now time.Time) bool {
	return !s.ObservedAt.IsZero() && now.Sub(s.ObservedAt) <= FreshFor
}

// InInsertion reports whether the channel shows content other than its primary: insertion now (fresh state). An
// alternate (seamless alternates) is a program switch, not an insertion, and does not count.
func InInsertion(s redgroup.SpliceState, now time.Time) bool {
	return s.State == StateInsertion && Fresh(s, now)
}

// Splicing reports whether any of the channels of a service is in insertion (the UI flag `splicing`).
func Splicing(states []redgroup.SpliceState, now time.Time) bool {
	for _, s := range states {
		if InInsertion(s, now) {
			return true
		}
	}
	return false
}

// DuringSplice reports whether a backup transition seen at now should be flagged "may interrupt a splice": a channel
// of the service is in insertion, or changed to a known state within RecentChange (a splice that just started or just
// ended). It is state only; the redundancy engine adds the note and the finding detail.
//
// A channel first seen by the monitor starts with Since = that moment, so within RecentChange of the first poll it
// counts as changed. That is a short, harmless over-warning after a restart.
func DuringSplice(states []redgroup.SpliceState, now time.Time) bool {
	for _, s := range states {
		if InInsertion(s, now) {
			return true
		}
		if s.State != StateUnknown && !s.Since.IsZero() {
			if d := now.Sub(s.Since); d >= 0 && d <= RecentChange {
				return true
			}
		}
	}
	return false
}

// Change is a state change of one channel, passed to Loops.OnChange.
type Change struct {
	VDCMID          string
	ServiceEntityID string // the output service
	Name            string
	From, To        string
	Error           int
	At              time.Time
}

// disabledMode is true for a mode that is empty or Disabled (or None).
func disabledMode(m string) bool {
	m = strings.TrimSpace(m)
	return m == "" || strings.EqualFold(m, "Disabled") || strings.EqualFold(m, "None")
}
