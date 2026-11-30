package timeline

import (
	"reflect"
	"testing"
	"time"
)

func TestWorstBandsTakesTheWorstMemberAtEveryMoment(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 11, 9, 10, m, 0, 0, time.UTC) }
	a := []Band{{"OK", at(0), at(20)}, {"ALARM", at(20), at(30)}, {"OK", at(30), at(60)}}
	b := []Band{{"OK", at(0), at(10)}, {"WARNING", at(10), at(25)}, {"OK", at(25), at(60)}}
	got := WorstBands([][]Band{a, b})
	want := []Band{{"OK", at(0), at(10)}, {"WARNING", at(10), at(20)}, {"ALARM", at(20), at(30)}, {"OK", at(30), at(60)}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
	if one := WorstBands([][]Band{a}); !reflect.DeepEqual(one, a) {
		t.Fatalf("one member is returned as it is: %+v", one)
	}
}

func TestWorstBandsRanksUnmonitoredAboveMaintenance(t *testing.T) {
	at := func(m int) time.Time { return time.Date(2026, 11, 9, 10, m, 0, 0, time.UTC) }
	got := WorstBands([][]Band{{{"MAINTENANCE", at(0), at(10)}}, {{"UNMONITORED", at(0), at(10)}}})
	if len(got) != 1 || got[0].Cat != "UNMONITORED" {
		t.Fatalf("%+v", got)
	}
}
