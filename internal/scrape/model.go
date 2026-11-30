// Package scrape fetches the two Prometheus endpoints of a vDCM, turns the
// text into typed samples and observations, and reduces them for storage
// (docs/ARCHITECTURE.md §5.2, docs/API_SPEC.md §8).
//
// One scrape flows through four steps:
//
//	Scraper -> Snapshot -> Extract* -> Differ -> Sink.Observations
//	                    \-> Reduce  ---------> Sink.Samples
//
// The package holds no database, VictoriaMetrics or collector code: the Sink
// interface is the only outlet, and Loop returns plain closures that the
// collector supervisor can run.
package scrape

import (
	"strconv"
	"time"
)

// Source says which of the two endpoints a snapshot, observation or sample
// came from. The values are the `source` label of stored series.
type Source string

const (
	// SourceService is the application endpoint (http://host:9123/), the
	// vdcm_* families.
	SourceService Source = "svc"
	// SourceHost is the node_exporter endpoint (http://host:9103/metrics).
	SourceHost Source = "host"
)

// Sample is one parsed series value.
type Sample struct {
	Name   string
	Labels map[string]string
	Value  float64
	// TimestampMs is the exposition timestamp in milliseconds since the Unix
	// epoch, or 0 when the line carried none (the sink then stamps the scrape
	// time).
	TimestampMs int64
}

// Time returns the exposition timestamp and whether the sample had one.
func (s Sample) Time() (time.Time, bool) {
	if s.TimestampMs == 0 {
		return time.Time{}, false
	}
	return time.UnixMilli(s.TimestampMs).UTC(), true
}

// Label returns a label value, or "" when absent.
func (s Sample) Label(name string) string { return s.Labels[name] }

// Family is one metric family as declared by a "# TYPE" line (or an untyped
// family when no TYPE line was seen). Summary and histogram families are
// flattened: their samples are named name, name_sum, name_count or
// name_bucket, so Samples always matches the lines of the exposition.
type Family struct {
	Name    string
	Help    string
	Type    string // counter, gauge, untyped, summary, histogram, gauge_histogram
	Samples []Sample
}

// Snapshot is one parsed scrape.
type Snapshot struct {
	// ScrapedAt is the monitor-clock time at which the response headers
	// arrived. Samples without their own timestamp belong to this instant.
	ScrapedAt time.Time
	Source    Source
	Families  map[string]*Family
	// Bytes is the size of the decoded (gunzipped) body.
	Bytes int
	// Duration is the time from sending the request to the end of the body.
	Duration time.Duration
	// SkippedLines counts exposition lines that could not be parsed and were
	// dropped so that the rest of the scrape could still be used.
	SkippedLines int
}

// Samples returns the samples of a family, or nil when it is absent.
func (s *Snapshot) Samples(family string) []Sample {
	if f := s.Families[family]; f != nil {
		return f.Samples
	}
	return nil
}

// SampleCount is the number of series values in the snapshot.
func (s *Snapshot) SampleCount() int {
	n := 0
	for _, f := range s.Families {
		n += len(f.Samples)
	}
	return n
}

// fmtFloat renders a value canonically (NaN and the infinities included) for
// state strings and keys.
func fmtFloat(v float64) string { return strconv.FormatFloat(v, 'g', -1, 64) }
