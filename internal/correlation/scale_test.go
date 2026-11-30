package correlation

import (
	"fmt"
	"testing"
	"time"
)

// bigScenario has 200 vDCMs and 10,000 services: devices 0-99 are gateways
// with 50 services each; devices 100-199 are transcoders, each fed by one
// gateway, with 50 services each.
func bigScenario() *scenario {
	s := newScenario()
	const perDevice = 50
	for d := 0; d < 200; d++ {
		s.device(fmt.Sprintf("D%03d", d), fmt.Sprintf("10.%d.0.1", d))
	}
	for d := 0; d < 100; d++ {
		for j := 0; j < perDevice; j++ {
			group := fmt.Sprintf("233.%d.%d.1", d, j)
			s.chain(fmt.Sprintf("D%03d", d), fmt.Sprintf("svc %d/%d", d, j), 1, nil, []Key{udpOut(group, 50000, fmt.Sprintf("10.%d.0.1", d))})
			s.chain(fmt.Sprintf("D%03d", d+100), fmt.Sprintf("svc %d/%d", d, j), 1, []Key{udpIn(group, 50000, fmt.Sprintf("10.%d.0.1", d))}, nil)
		}
	}
	return s
}

func TestFullRunUnderOneSecond(t *testing.T) {
	s := bigScenario()
	snap := s.snapshot()
	start := time.Now()
	out := Run(snap)
	took := time.Since(start)
	// 10,000 services on the devices, joined in pairs across the link.
	if len(out.Links) != 5000 {
		t.Errorf("links: %d", len(out.Links))
	}
	if len(out.Services.Services) != 5000 {
		t.Errorf("services: %d", len(out.Services.Services))
	}
	budget := time.Second
	if raceEnabled {
		budget = 10 * time.Second // the race detector slows this by an order of magnitude
	}
	t.Logf("200 vDCMs, 10000 device services joined into %d, %d links: %v", len(out.Services.Services), len(out.Links), took)
	if took > budget {
		t.Errorf("full run took %v, budget %v", took, budget)
	}
}

func BenchmarkFullRun(b *testing.B) {
	snap := bigScenario().snapshot()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Run(snap)
	}
}
