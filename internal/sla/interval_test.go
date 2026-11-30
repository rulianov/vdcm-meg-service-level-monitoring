package sla

import (
	"math"
	"testing"
	"time"
)

var day0 = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)

func at(h, m, s int) time.Time {
	return day0.Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute + time.Duration(s)*time.Second)
}
func atDay(d, h int) time.Time { return day0.AddDate(0, 0, d).Add(time.Duration(h) * time.Hour) }
func sp(a, b time.Time) Span   { return Span{a, b} }
func st(state string, a, b time.Time) StateSpan {
	return StateSpan{State: state, From: a, To: b}
}

const week = 7 * 24 * time.Hour

func TestNormalizeMergesOverlapsAndTouching(t *testing.T) {
	got := Normalize([]Span{
		sp(at(5, 0, 0), at(6, 0, 0)),
		sp(at(1, 0, 0), at(2, 0, 0)),
		sp(at(2, 0, 0), at(3, 0, 0)),   // touches the previous one
		sp(at(2, 30, 0), at(2, 45, 0)), // inside
		sp(at(9, 0, 0), at(9, 0, 0)),   // empty
		sp(at(8, 0, 0), at(7, 0, 0)),   // inverted
	})
	want := []Span{sp(at(1, 0, 0), at(3, 0, 0)), sp(at(5, 0, 0), at(6, 0, 0))}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if !got[i].From.Equal(want[i].From) || !got[i].To.Equal(want[i].To) {
			t.Fatalf("span %d: got %v want %v", i, got[i], want[i])
		}
	}
}

func TestNormalizeCutsToWholeSeconds(t *testing.T) {
	got := Normalize([]Span{sp(at(1, 0, 0).Add(900*time.Millisecond), at(1, 0, 10).Add(400*time.Millisecond))})
	if len(got) != 1 || got[0].Seconds() != 10 {
		t.Fatalf("got %v", got)
	}
}

func TestIntersect(t *testing.T) {
	a := sp(at(1, 0, 0), at(3, 0, 0))
	if g := Intersect(a, sp(at(2, 0, 0), at(5, 0, 0))); g.Seconds() != 3600 {
		t.Fatalf("overlap: %v", g)
	}
	if g := Intersect(a, sp(at(3, 0, 0), at(5, 0, 0))); !g.Empty() {
		t.Fatalf("touching spans share nothing: %v", g)
	}
	if g := Intersect(a, sp(at(0, 0, 0), at(9, 0, 0))); g.Seconds() != 7200 {
		t.Fatalf("contained: %v", g)
	}
}

func sum(t *testing.T, period Span, asOf time.Time, states []StateSpan, cov, mnt []Span) Summary {
	t.Helper()
	return Compute(period, asOf, week, states, cov, mnt)
}

func full(from, to time.Time) []Span { return []Span{sp(from, to)} }

func TestSimpleDayWithOneOutage(t *testing.T) {
	period := sp(atDay(0, 0), atDay(1, 0))
	states := []StateSpan{
		st(OK, atDay(0, 0), at(10, 0, 0)),
		st(Alarm, at(10, 0, 0), at(10, 30, 0)),
		st(OK, at(10, 30, 0), time.Time{}),
	}
	s := sum(t, period, atDay(2, 0), states, full(atDay(-1, 0), atDay(3, 0)), nil)
	if s.OK != 86400-1800 || s.Alarm != 1800 || s.Warning+s.Unknown+s.Maintenance+s.Unmonitored != 0 {
		t.Fatalf("%+v", s)
	}
	if s.Outages != 1 || s.Restored != 1 || s.RestoredSeconds != 1800 || s.Longest != 1800 {
		t.Fatalf("%+v", s)
	}
	a, ok := s.Availability(Policy{})
	if !ok || math.Abs(a-(86400.0-1800)/86400) > 1e-12 {
		t.Fatalf("availability %v %v", a, ok)
	}
	if m, ok := s.MTTR(); !ok || m != 1800 {
		t.Fatalf("mttr %v", m)
	}
}

func TestWarningCountsAsAvailable(t *testing.T) {
	period := sp(atDay(0, 0), atDay(0, 4))
	states := []StateSpan{st(OK, atDay(0, 0), atDay(0, 1)), st(Warning, atDay(0, 1), atDay(0, 4))}
	s := sum(t, period, atDay(1, 0), states, full(atDay(0, 0), atDay(1, 0)), nil)
	a, _ := s.Availability(Policy{})
	if a != 1 || s.Warning != 3*3600 {
		t.Fatalf("%+v %v", s, a)
	}
}

func TestOutageCrossingMidnightIsSplitAndCountedOnce(t *testing.T) {
	states := []StateSpan{
		st(OK, atDay(0, 0), at(23, 0, 0)),
		st(Alarm, at(23, 0, 0), atDay(1, 2)),
		st(OK, atDay(1, 2), time.Time{}),
	}
	cov := full(atDay(0, 0), atDay(5, 0))
	d0 := sum(t, sp(atDay(0, 0), atDay(1, 0)), atDay(5, 0), states, cov, nil)
	d1 := sum(t, sp(atDay(1, 0), atDay(2, 0)), atDay(5, 0), states, cov, nil)
	if d0.Alarm != 3600 || d1.Alarm != 2*3600 {
		t.Fatalf("split: %d %d", d0.Alarm, d1.Alarm)
	}
	// It started on day 0 and was restored on day 1, with its full length.
	if d0.Outages != 1 || d1.Outages != 0 {
		t.Fatalf("outages: %d %d", d0.Outages, d1.Outages)
	}
	if d0.Restored != 0 || d1.Restored != 1 || d1.RestoredSeconds != 3*3600 {
		t.Fatalf("restored: %+v %+v", d0, d1)
	}
	// And the two days add up to the two-day figure.
	both := sum(t, sp(atDay(0, 0), atDay(2, 0)), atDay(5, 0), states, cov, nil)
	var acc Summary
	acc.Add(d0)
	acc.Add(d1)
	if acc.Alarm != both.Alarm || acc.OK != both.OK || acc.Outages != both.Outages || acc.Restored != both.Restored || acc.RestoredSeconds != both.RestoredSeconds {
		t.Fatalf("days %+v vs period %+v", acc, both)
	}
}

func TestOutageEndingExactlyAtMidnightIsRestoredOnTheNewDay(t *testing.T) {
	states := []StateSpan{
		st(Alarm, atDay(0, 20), atDay(1, 0)),
		st(OK, atDay(1, 0), time.Time{}),
	}
	cov := full(atDay(0, 0), atDay(5, 0))
	d0 := sum(t, sp(atDay(0, 0), atDay(1, 0)), atDay(5, 0), states, cov, nil)
	d1 := sum(t, sp(atDay(1, 0), atDay(2, 0)), atDay(5, 0), states, cov, nil)
	if d0.Outages != 1 || d0.Restored != 0 {
		t.Fatalf("day 0: %+v", d0)
	}
	if d1.Outages != 0 || d1.Restored != 1 || d1.RestoredSeconds != 4*3600 || d1.Alarm != 0 {
		t.Fatalf("day 1: %+v", d1)
	}
}

func TestOpenOutageAtPeriodEnd(t *testing.T) {
	states := []StateSpan{st(OK, atDay(0, 0), atDay(0, 10)), st(Alarm, atDay(0, 10), time.Time{})}
	cov := full(atDay(0, 0), atDay(5, 0))
	// The period ends in the middle of the outage and "now" is later.
	s := sum(t, sp(atDay(0, 0), atDay(0, 12)), atDay(3, 0), states, cov, nil)
	if s.Alarm != 2*3600 || s.Outages != 1 || s.Restored != 0 {
		t.Fatalf("%+v", s)
	}
	if len(s.Runs) != 1 || !s.Runs[0].Open || s.Runs[0].Restored {
		t.Fatalf("run %+v", s.Runs)
	}
	if _, ok := s.MTTR(); ok {
		t.Fatal("no outage was restored, so there is no MTTR")
	}
}

func TestPeriodEndingInTheFutureIsCutAtAsOf(t *testing.T) {
	states := []StateSpan{st(OK, atDay(0, 0), time.Time{})}
	cov := full(atDay(0, 0), atDay(1, 0))
	s := sum(t, sp(atDay(0, 0), atDay(10, 0)), atDay(0, 6), states, cov, nil)
	if s.OK != 6*3600 || s.Unmonitored != 0 {
		t.Fatalf("the future is neither OK nor unmonitored: %+v", s)
	}
}

func TestOutageStartedBeforeThePeriodIsNotCountedAgainButItsTimeIs(t *testing.T) {
	states := []StateSpan{
		st(Alarm, atDay(0, 22), atDay(1, 3)),
		st(OK, atDay(1, 3), time.Time{}),
	}
	cov := full(atDay(0, 0), atDay(5, 0))
	s := sum(t, sp(atDay(1, 0), atDay(2, 0)), atDay(5, 0), states, cov, nil)
	if s.Alarm != 3*3600 || s.Outages != 0 || s.Restored != 1 || s.RestoredSeconds != 5*3600 {
		t.Fatalf("%+v", s)
	}
}

func TestGapWhileMonitorWasDownIsUnmonitoredNotOK(t *testing.T) {
	// The state interval stays open (OK) while the monitor is stopped from
	// 06:00 to 09:00. Those three hours must not count as up.
	period := sp(atDay(0, 0), atDay(1, 0))
	states := []StateSpan{st(OK, atDay(0, 0), time.Time{})}
	cov := []Span{sp(atDay(0, 0), atDay(0, 6)), sp(atDay(0, 9), atDay(2, 0))}
	s := sum(t, period, atDay(2, 0), states, cov, nil)
	if s.Unmonitored != 3*3600 || s.OK != 21*3600 {
		t.Fatalf("%+v", s)
	}
	a, _ := s.Availability(Policy{})
	if a != 1 {
		t.Fatalf("the monitored time was all fine: %v", a)
	}
}

func TestAlarmSpanningAGapSplitsIntoTwoOutagesAndIsNeverRestored(t *testing.T) {
	period := sp(atDay(0, 0), atDay(1, 0))
	states := []StateSpan{st(OK, atDay(0, 0), atDay(0, 1)), st(Alarm, atDay(0, 1), atDay(0, 20)), st(OK, atDay(0, 20), time.Time{})}
	cov := []Span{sp(atDay(0, 0), atDay(0, 5)), sp(atDay(0, 8), atDay(2, 0))}
	s := sum(t, period, atDay(2, 0), states, cov, nil)
	if s.Alarm != (4+12)*3600 || s.Unmonitored != 3*3600 {
		t.Fatalf("%+v", s)
	}
	// Two runs; the first ended because the monitor stopped, the second was restored.
	if s.Outages != 2 || s.Restored != 1 || s.RestoredSeconds != 12*3600 {
		t.Fatalf("%+v", s)
	}
}

func TestNoCoverageAtAllMeansNoFigure(t *testing.T) {
	s := sum(t, sp(atDay(0, 0), atDay(1, 0)), atDay(2, 0), []StateSpan{st(OK, atDay(-3, 0), time.Time{})}, nil, nil)
	if s.Unmonitored != 86400 || s.Monitored() != 0 {
		t.Fatalf("%+v", s)
	}
	if _, ok := s.Availability(Policy{}); ok {
		t.Fatal("a subject nobody watched has no availability, not 100 %")
	}
}

func TestTimeBeforeTheFirstRecordedStateIsUnmonitored(t *testing.T) {
	states := []StateSpan{st(OK, atDay(0, 12), time.Time{})}
	s := sum(t, sp(atDay(0, 0), atDay(1, 0)), atDay(2, 0), states, full(atDay(0, 0), atDay(3, 0)), nil)
	if s.Unmonitored != 12*3600 || s.OK != 12*3600 {
		t.Fatalf("%+v", s)
	}
}

func TestMaintenanceIsExcludedFromTheDenominator(t *testing.T) {
	// 24 h: 2 h of ALARM, of which 1 h lies in a maintenance window, and
	// another 3 h of OK that are in maintenance.
	period := sp(atDay(0, 0), atDay(1, 0))
	states := []StateSpan{
		st(OK, atDay(0, 0), atDay(0, 8)),
		st(Alarm, atDay(0, 8), atDay(0, 10)),
		st(OK, atDay(0, 10), time.Time{}),
	}
	mnt := []Span{sp(atDay(0, 9), atDay(0, 10)), sp(atDay(0, 14), atDay(0, 17))}
	s := sum(t, period, atDay(2, 0), states, full(atDay(0, 0), atDay(3, 0)), mnt)
	if s.Maintenance != 4*3600 || s.Alarm != 3600 || s.OK != 19*3600 {
		t.Fatalf("%+v", s)
	}
	a, _ := s.Availability(Policy{})
	if math.Abs(a-19.0/20) > 1e-12 {
		t.Fatalf("excluded: %v", a)
	}
	a, _ = s.Availability(Policy{IncludeMaintenance: true})
	if math.Abs(a-23.0/24) > 1e-12 {
		t.Fatalf("included: %v", a)
	}
	// The alarm inside the window does not make an outage of its own.
	if s.Outages != 1 {
		t.Fatalf("outages %d", s.Outages)
	}
}

func TestMaintenanceBeginningInsideAnOutageEndsItWithoutRestoring(t *testing.T) {
	states := []StateSpan{st(Alarm, atDay(0, 1), time.Time{})}
	mnt := []Span{sp(atDay(0, 3), atDay(0, 5))}
	s := sum(t, sp(atDay(0, 0), atDay(0, 8)), atDay(1, 0), states, full(atDay(0, 0), atDay(1, 0)), mnt)
	if s.Alarm != (2+3)*3600 || s.Maintenance != 2*3600 {
		t.Fatalf("%+v", s)
	}
	if s.Outages != 2 || s.Restored != 0 {
		t.Fatalf("%+v", s)
	}
}

func TestUnknownIsReportedSeparatelyAndOnlyCountsAsDownByPolicy(t *testing.T) {
	states := []StateSpan{st(OK, atDay(0, 0), atDay(0, 6)), st(Unknown, atDay(0, 6), atDay(0, 12)), st(OK, atDay(0, 12), time.Time{})}
	s := sum(t, sp(atDay(0, 0), atDay(1, 0)), atDay(2, 0), states, full(atDay(0, 0), atDay(3, 0)), nil)
	if s.Unknown != 6*3600 {
		t.Fatalf("%+v", s)
	}
	if a, _ := s.Availability(Policy{}); a != 1 {
		t.Fatalf("unknown is left out: %v", a)
	}
	if a, _ := s.Availability(Policy{UnknownAsDown: true}); math.Abs(a-0.75) > 1e-12 {
		t.Fatalf("unknown as down: %v", a)
	}
}

func TestAlarmToUnknownIsNotARestore(t *testing.T) {
	states := []StateSpan{st(Alarm, atDay(0, 1), atDay(0, 2)), st(Unknown, atDay(0, 2), atDay(0, 3)), st(OK, atDay(0, 3), time.Time{})}
	s := sum(t, sp(atDay(0, 0), atDay(1, 0)), atDay(2, 0), states, full(atDay(0, 0), atDay(3, 0)), nil)
	if s.Outages != 1 || s.Restored != 0 {
		t.Fatalf("%+v", s)
	}
}

func TestTwoOutagesGiveTheMeanTimeToRestore(t *testing.T) {
	states := []StateSpan{
		st(OK, atDay(0, 0), at(1, 0, 0)),
		st(Alarm, at(1, 0, 0), at(1, 10, 0)),
		st(OK, at(1, 10, 0), at(5, 0, 0)),
		st(Alarm, at(5, 0, 0), at(5, 50, 0)),
		st(OK, at(5, 50, 0), time.Time{}),
	}
	s := sum(t, sp(atDay(0, 0), atDay(1, 0)), atDay(2, 0), states, full(atDay(0, 0), atDay(3, 0)), nil)
	if s.Outages != 2 || s.Restored != 2 || s.Longest != 3000 {
		t.Fatalf("%+v", s)
	}
	if m, _ := s.MTTR(); m != 1800 {
		t.Fatalf("mttr %v", m)
	}
}

func TestAdjacentAlarmRecordsAreOneOutage(t *testing.T) {
	// Two consecutive intervals of the same state (a re-recorded start) must
	// not split an outage in two.
	states := []StateSpan{st(Alarm, atDay(0, 1), atDay(0, 2)), st(Alarm, atDay(0, 2), atDay(0, 3)), st(OK, atDay(0, 3), time.Time{})}
	s := sum(t, sp(atDay(0, 0), atDay(1, 0)), atDay(2, 0), states, full(atDay(0, 0), atDay(3, 0)), nil)
	if s.Outages != 1 || s.Alarm != 2*3600 {
		t.Fatalf("%+v", s)
	}
}

func TestOverlappingStateRecordsTheLaterOneWins(t *testing.T) {
	states := []StateSpan{st(OK, atDay(0, 0), atDay(0, 10)), st(Alarm, atDay(0, 8), atDay(0, 9)), st(OK, atDay(0, 9), time.Time{})}
	s := sum(t, sp(atDay(0, 0), atDay(0, 12)), atDay(2, 0), states, full(atDay(0, 0), atDay(3, 0)), nil)
	if s.Alarm != 3600 || s.OK != 11*3600 {
		t.Fatalf("%+v", s)
	}
}

func TestZeroLengthRecordsAreIgnored(t *testing.T) {
	states := []StateSpan{st(OK, atDay(0, 0), atDay(0, 5)), st(Alarm, atDay(0, 5), atDay(0, 5)), st(OK, atDay(0, 5), time.Time{})}
	s := sum(t, sp(atDay(0, 0), atDay(0, 10)), atDay(2, 0), states, full(atDay(0, 0), atDay(3, 0)), nil)
	if s.Outages != 0 || s.OK != 10*3600 {
		t.Fatalf("%+v", s)
	}
}

func TestSubSecondTimesDoNotLeakIntoTheSums(t *testing.T) {
	states := []StateSpan{
		st(OK, atDay(0, 0), at(1, 0, 0).Add(700*time.Millisecond)),
		st(Alarm, at(1, 0, 0).Add(700*time.Millisecond), at(1, 0, 30).Add(200*time.Millisecond)),
		st(OK, at(1, 0, 30).Add(200*time.Millisecond), time.Time{}),
	}
	s := sum(t, sp(atDay(0, 0), atDay(1, 0)), atDay(2, 0), states, full(atDay(0, 0), atDay(3, 0)), nil)
	if s.Alarm != 30 || s.OK+s.Alarm != 86400 {
		t.Fatalf("%+v", s)
	}
}

func TestEmptyPeriodAndFutureOnlyPeriod(t *testing.T) {
	states := []StateSpan{st(OK, atDay(0, 0), time.Time{})}
	cov := full(atDay(0, 0), atDay(9, 0))
	if s := sum(t, sp(atDay(1, 0), atDay(1, 0)), atDay(5, 0), states, cov, nil); s.Monitored() != 0 || s.Unmonitored != 0 {
		t.Fatalf("%+v", s)
	}
	if s := sum(t, sp(atDay(6, 0), atDay(7, 0)), atDay(5, 0), states, cov, nil); s.Monitored() != 0 || s.Unmonitored != 0 {
		t.Fatalf("a period that has not begun has no time: %+v", s)
	}
}

func TestLookbackLimitsHowFarBackAnOutageIsFollowed(t *testing.T) {
	states := []StateSpan{st(Alarm, atDay(-100, 0), time.Time{})}
	cov := full(atDay(-100, 0), atDay(9, 0))
	period := sp(atDay(0, 0), atDay(1, 0))
	s := Compute(period, atDay(9, 0), 7*24*time.Hour, states, cov, nil)
	if s.Alarm != 86400 {
		t.Fatalf("%+v", s)
	}
	// Documented behaviour: beyond the lookback the outage is taken to start at the edge of the window,
	// which is before the period, so it is still not counted in the period.
	if s.Outages != 0 {
		t.Fatalf("outages %d", s.Outages)
	}
	// With no lookback an outage that is already running is taken to start with the period.
	s = Compute(period, atDay(9, 0), 0, states, cov, nil)
	if s.Outages != 1 {
		t.Fatalf("outages %d", s.Outages)
	}
}

// A synthetic month with known outages: the numbers must be exact, equal to
// the sum of the days, and independent of how the month is cut.
func TestSyntheticMonthIsExactAndAdditiveOverDays(t *testing.T) {
	start := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	d := func(day, h, m int) time.Time {
		return start.AddDate(0, 0, day).Add(time.Duration(h)*time.Hour + time.Duration(m)*time.Minute)
	}

	states := []StateSpan{
		st(OK, start, d(2, 10, 0)),
		st(Alarm, d(2, 10, 0), d(2, 10, 45)), // 45 min, restored
		st(OK, d(2, 10, 45), d(9, 23, 30)),
		st(Alarm, d(9, 23, 30), d(10, 1, 30)),  // crosses midnight: 2 h
		st(Warning, d(10, 1, 30), d(12, 0, 0)), // degraded, still available
		st(OK, d(12, 0, 0), d(20, 0, 0)),
		st(Unknown, d(20, 0, 0), d(20, 6, 0)), // 6 h unknown
		st(Alarm, d(20, 6, 0), d(20, 7, 0)),   // 1 h, ended by...
		st(OK, d(20, 7, 0), d(29, 22, 0)),
		st(Alarm, d(29, 22, 0), time.Time{}), // still running at the end of the month
	}
	// The monitor was down for 10 h on day 15 and the service was nominally OK throughout.
	cov := []Span{sp(start, d(15, 4, 0)), sp(d(15, 14, 0), end.AddDate(0, 1, 0))}
	// Maintenance of 2 h on day 5 (OK) and 30 min on day 20 that overlaps the end of the unknown period.
	mnt := []Span{sp(d(5, 1, 0), d(5, 3, 0)), sp(d(20, 5, 30), d(20, 6, 30))}

	period := sp(start, end)
	asOf := end.AddDate(0, 0, 3)
	month := Compute(period, asOf, 31*24*time.Hour, states, cov, mnt)

	if month.Unmonitored != 10*3600 {
		t.Fatalf("unmonitored %d", month.Unmonitored)
	}
	if month.Maintenance != 3*3600 {
		t.Fatalf("maintenance %d", month.Maintenance)
	}
	// Unknown: 6 h minus the 30 min of the window that lies in it.
	if month.Unknown != 5*3600+1800 {
		t.Fatalf("unknown %d", month.Unknown)
	}
	// Alarm: 45 min + 2 h + (1 h minus 30 min inside maintenance) + 2 h at the end of the month.
	wantAlarm := int64(45*60 + 2*3600 + 30*60 + 2*3600)
	if month.Alarm != wantAlarm {
		t.Fatalf("alarm %d want %d", month.Alarm, wantAlarm)
	}
	total := month.OK + month.Warning + month.Alarm + month.Unknown + month.Maintenance + month.Unmonitored
	if total != int64(period.Seconds()) {
		t.Fatalf("every second of the month is somewhere: %d vs %d", total, period.Seconds())
	}
	// Outages: day 2, day 9->10, day 20 (the alarm hour is cut by maintenance but its first half is outside), day 29.
	if month.Outages != 4 {
		t.Fatalf("outages %d", month.Outages)
	}
	// Restored: the first two and the day-20 one (its remaining half hour ended in OK);
	// the one on day 29 is still open.
	if month.Restored != 3 {
		t.Fatalf("restored %d", month.Restored)
	}

	// The month equals the sum of its days, for every figure that is additive.
	var acc Summary
	for day := 0; day < 30; day++ {
		p := sp(start.AddDate(0, 0, day), start.AddDate(0, 0, day+1))
		acc.Add(Compute(p, asOf, 31*24*time.Hour, states, cov, mnt))
	}
	if acc.OK != month.OK || acc.Warning != month.Warning || acc.Alarm != month.Alarm || acc.Unknown != month.Unknown ||
		acc.Maintenance != month.Maintenance || acc.Unmonitored != month.Unmonitored ||
		acc.Outages != month.Outages || acc.Restored != month.Restored || acc.RestoredSeconds != month.RestoredSeconds {
		t.Fatalf("days %+v\nmonth %+v", acc, month)
	}
	// And it does not matter where the month is cut.
	cut := d(13, 7, 0)
	var two Summary
	two.Add(Compute(sp(start, cut), asOf, 31*24*time.Hour, states, cov, mnt))
	two.Add(Compute(sp(cut, end), asOf, 31*24*time.Hour, states, cov, mnt))
	if two.Alarm != month.Alarm || two.Outages != month.Outages || two.Restored != month.Restored || two.Unmonitored != month.Unmonitored {
		t.Fatalf("cut %+v\nmonth %+v", two, month)
	}
}

func TestClassifyMergesAdjacentAndCoversTheWindow(t *testing.T) {
	segs := Classify(Input{
		Window:   sp(atDay(0, 0), atDay(0, 10)),
		States:   []StateSpan{st(OK, atDay(0, 0), atDay(0, 4)), st(OK, atDay(0, 4), time.Time{})},
		Coverage: full(atDay(0, 0), atDay(0, 10)),
	})
	if len(segs) != 1 || segs[0].Cat != OK || segs[0].Seconds() != 10*3600 {
		t.Fatalf("%+v", segs)
	}
}
