package scrape

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"strings"

	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

// maxSalvage bounds how many unparsable lines Parse will drop before it gives
// up. A device that emits one odd line must not lose a whole scrape, but a
// body that is mostly garbage (an HTML error page) must fail quickly.
const maxSalvage = 20

// ErrNotPrometheus is returned for bodies that are not Prometheus text.
var ErrNotPrometheus = errors.New("body is not Prometheus text exposition")

// Parse reads the Prometheus text exposition format. It accepts untyped
// families, sample timestamps, escaped label values, NaN and the infinities.
// Lines that the strict parser rejects are dropped one by one (up to
// maxSalvage) and counted in the second result.
func Parse(body []byte) (map[string]*Family, int, error) {
	if looksLikeMarkup(body) {
		return nil, 0, fmt.Errorf("%w: starts with markup", ErrNotPrometheus)
	}
	if len(body) > 0 && body[len(body)-1] != '\n' {
		body = append(append(make([]byte, 0, len(body)+1), body...), '\n')
	}
	skipped, copied := 0, false
	for {
		parser := expfmt.NewTextParser(model.UTF8Validation)
		mfs, err := parser.TextToMetricFamilies(bytes.NewReader(body))
		if err == nil {
			if len(mfs) == 0 {
				return nil, skipped, fmt.Errorf("%w: no metrics", ErrNotPrometheus)
			}
			return convertFamilies(mfs), skipped, nil
		}
		var pe expfmt.ParseError
		if !errors.As(err, &pe) || pe.Line <= 0 || skipped >= maxSalvage {
			return nil, skipped, fmt.Errorf("%w: %v", ErrNotPrometheus, err)
		}
		if !copied { // never modify the caller's slice
			body, copied = bytes.Clone(body), true
		}
		if !blankLine(body, pe.Line) {
			return nil, skipped, fmt.Errorf("%w: %v", ErrNotPrometheus, err)
		}
		skipped++
	}
}

func looksLikeMarkup(body []byte) bool {
	t := bytes.TrimLeft(body, " \t\r\n")
	return len(t) > 0 && t[0] == '<'
}

// blankLine overwrites the 1-based line n with spaces, keeping line numbers
// stable. It reports whether the line had anything to erase.
func blankLine(body []byte, n int) bool {
	start := 0
	for i := 1; i < n; i++ {
		j := bytes.IndexByte(body[start:], '\n')
		if j < 0 {
			return false
		}
		start += j + 1
	}
	end := bytes.IndexByte(body[start:], '\n')
	if end < 0 {
		end = len(body) - start
	}
	if end == 0 {
		return false
	}
	for i := start; i < start+end; i++ {
		body[i] = ' '
	}
	return true
}

func convertFamilies(mfs map[string]*dto.MetricFamily) map[string]*Family {
	out := make(map[string]*Family, len(mfs))
	for name, mf := range mfs {
		f := &Family{
			Name: name,
			Help: mf.GetHelp(),
			Type: strings.ToLower(mf.GetType().String()),
		}
		for _, m := range mf.GetMetric() {
			f.Samples = appendMetric(f.Samples, name, mf.GetType(), m)
		}
		out[name] = f
	}
	return out
}

func labelMap(m *dto.Metric, extra int) map[string]string {
	lm := make(map[string]string, len(m.GetLabel())+extra)
	for _, lp := range m.GetLabel() {
		lm[lp.GetName()] = lp.GetValue()
	}
	return lm
}

func appendMetric(dst []Sample, name string, t dto.MetricType, m *dto.Metric) []Sample {
	ts := m.GetTimestampMs()
	one := func(n string, lm map[string]string, v float64) Sample {
		return Sample{Name: n, Labels: lm, Value: v, TimestampMs: ts}
	}
	switch t {
	case dto.MetricType_COUNTER:
		return append(dst, one(name, labelMap(m, 0), m.GetCounter().GetValue()))
	case dto.MetricType_GAUGE:
		return append(dst, one(name, labelMap(m, 0), m.GetGauge().GetValue()))
	case dto.MetricType_SUMMARY:
		s := m.GetSummary()
		for _, q := range s.GetQuantile() {
			lm := labelMap(m, 1)
			lm["quantile"] = fmtFloat(q.GetQuantile())
			dst = append(dst, one(name, lm, q.GetValue()))
		}
		dst = append(dst, one(name+"_sum", labelMap(m, 0), s.GetSampleSum()))
		return append(dst, one(name+"_count", labelMap(m, 0), float64(s.GetSampleCount())))
	case dto.MetricType_HISTOGRAM, dto.MetricType_GAUGE_HISTOGRAM:
		return appendHistogram(dst, name, m, one)
	default: // untyped
		return append(dst, one(name, labelMap(m, 0), m.GetUntyped().GetValue()))
	}
}

func appendHistogram(dst []Sample, name string, m *dto.Metric, one func(string, map[string]string, float64) Sample) []Sample {
	h := m.GetHistogram()
	for _, b := range h.GetBucket() {
		lm := labelMap(m, 1)
		lm["le"] = leString(b.GetUpperBound())
		v := b.GetCumulativeCountFloat()
		if v == 0 {
			v = float64(b.GetCumulativeCount())
		}
		dst = append(dst, one(name+"_bucket", lm, v))
	}
	count := h.GetSampleCountFloat()
	if count == 0 {
		count = float64(h.GetSampleCount())
	}
	dst = append(dst, one(name+"_sum", labelMap(m, 0), h.GetSampleSum()))
	return append(dst, one(name+"_count", labelMap(m, 0), count))
}

func leString(v float64) string {
	if math.IsInf(v, 1) {
		return "+Inf"
	}
	return fmtFloat(v)
}
