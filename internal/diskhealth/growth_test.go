package diskhealth

import (
	"math"
	"testing"
	"time"
)

// linear builds n points over d, free = start - perDay * elapsedDays.
func linear(n int, d time.Duration, start, perDay float64) []Pt {
	pts := make([]Pt, n)
	for i := range pts {
		el := d.Seconds() * float64(i) / float64(n-1)
		pts[i] = Pt{T: 1_700_000_000 + int64(el), V: start - perDay*el/86400}
	}
	return pts
}

func TestSlopeRecoversALine(t *testing.T) {
	pts := linear(97, 24*time.Hour, 100*gib, 2*gib)
	s, ok := SlopePerDay(pts, 24*time.Hour)
	if !ok || math.Abs(s-(-2*gib)) > 1e3 {
		t.Fatalf("slope %v ok=%v, want %v", s, ok, -2*gib)
	}
}

func TestSlopeNeedsEnoughHistory(t *testing.T) {
	if _, ok := SlopePerDay(linear(5, 24*time.Hour, 100, 1), 24*time.Hour); ok {
		t.Error("5 points are too few")
	}
	if _, ok := SlopePerDay(linear(50, time.Hour, 100, 1), 24*time.Hour); ok {
		t.Error("one hour of a 24-hour window is too little coverage")
	}
	same := make([]Pt, 10)
	for i := range same {
		same[i] = Pt{T: 1_700_000_000, V: float64(i)}
	}
	if _, ok := SlopePerDay(same, time.Hour); ok {
		t.Error("points at one instant have no slope")
	}
	nan := linear(20, 24*time.Hour, 100, 1)
	for i := range nan {
		nan[i].V = math.NaN()
	}
	if _, ok := SlopePerDay(nan, 24*time.Hour); ok {
		t.Error("NaN points are dropped")
	}
}

func TestEstimateShrinkingFlatAndGrowing(t *testing.T) {
	free := uint64(40 * gib)
	g, ok := FitGrowth("24 hours", 24*time.Hour, linear(97, 24*time.Hour, 50*gib, 10*gib), free)
	if !ok || g.DaysUntilFull == nil || math.Abs(*g.DaysUntilFull-4) > 0.01 || math.Abs(g.ConsumedPerDay-10*gib) > 1e4 {
		t.Fatalf("shrinking: %+v", g)
	}
	flat, _ := FitGrowth("24 hours", 24*time.Hour, linear(97, 24*time.Hour, 50*gib, 0), free)
	if flat.DaysUntilFull != nil {
		t.Errorf("a flat disk has no time until full: %+v", flat)
	}
	grow, _ := FitGrowth("24 hours", 24*time.Hour, linear(97, 24*time.Hour, 50*gib, -5*gib), free)
	if grow.DaysUntilFull != nil || grow.ConsumedPerDay >= 0 {
		t.Errorf("a disk that gains space has no time until full: %+v", grow)
	}
}

func TestForecastHeadlineIsTheShorterWindow(t *testing.T) {
	d1, d7 := 3.0, 20.0
	f := Estimate([]Growth{{Window: "24 hours", DaysUntilFull: &d1}, {Window: "7 days", DaysUntilFull: &d7}}, nil)
	if f.DaysUntilFull == nil || *f.DaysUntilFull != 3 || f.Basis != "24 hours" {
		t.Fatalf("%+v", f)
	}
	if f.Note == "" {
		t.Error("the forecast says in words that it is an estimate")
	}
	none := Estimate(nil, nil)
	if none.DaysUntilFull != nil || none.Note == "" {
		t.Errorf("no history: %+v", none)
	}
	flat := Estimate([]Growth{{Window: "24 hours"}}, nil)
	if flat.DaysUntilFull != nil || flat.Note == "" {
		t.Errorf("flat: %+v", flat)
	}
	far := 9999.0
	if got := Estimate([]Growth{{Window: "7 days", DaysUntilFull: &far}}, nil); got.DaysUntilFull != nil {
		t.Errorf("beyond five years is no foreseeable end: %+v", got)
	}
}
