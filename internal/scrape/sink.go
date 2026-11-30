package scrape

import "sync"

// Sink receives what a scrape produced. Implementations arrive later (the
// observation writer in M2-03/M2-06, the remote-write sink in M3-01). Both
// methods are called from the scrape loops, possibly for several vDCMs at
// once, so implementations must be safe for concurrent use and should hand
// the data to a buffer rather than block: a slow sink delays the next scrape
// of that vDCM. The slices belong to the sink after the call.
type Sink interface {
	// Observations delivers the changes of one scrape. full is true for the
	// periodic full snapshot (see Differ). It is not called for a scrape that
	// changed nothing.
	Observations(vdcmID string, obs []Observation, full bool)
	// Samples delivers the reduced series of one scrape (see Reduce).
	Samples(vdcmID string, s []Sample)
}

// ObservationCall is one recorded Observations call.
type ObservationCall struct {
	VDCMID string
	Obs    []Observation
	Full   bool
}

// SampleCall is one recorded Samples call.
type SampleCall struct {
	VDCMID  string
	Samples []Sample
}

// RecordingSink is a Sink that keeps every call, for tests.
type RecordingSink struct {
	mu   sync.Mutex
	obs  []ObservationCall
	samp []SampleCall
}

// Observations implements Sink.
func (r *RecordingSink) Observations(vdcmID string, obs []Observation, full bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.obs = append(r.obs, ObservationCall{VDCMID: vdcmID, Obs: obs, Full: full})
}

// Samples implements Sink.
func (r *RecordingSink) Samples(vdcmID string, s []Sample) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.samp = append(r.samp, SampleCall{VDCMID: vdcmID, Samples: s})
}

// ObservationCalls returns a copy of the recorded Observations calls.
func (r *RecordingSink) ObservationCalls() []ObservationCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]ObservationCall(nil), r.obs...)
}

// SampleCalls returns a copy of the recorded Samples calls.
func (r *RecordingSink) SampleCalls() []SampleCall {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]SampleCall(nil), r.samp...)
}

var _ Sink = (*RecordingSink)(nil)
