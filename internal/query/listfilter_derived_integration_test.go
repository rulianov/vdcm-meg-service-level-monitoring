//go:build integration

package query

import (
	"context"
	"slices"
	"testing"
)

// While a backup service is on air, the alarms of its chain are listed under the main service as well: the
// alarm_impact 'service' rows the incident engine writes without a service_member (service.DerivedImpactSQL).
func TestAlarmListsOfAServiceIncludeDerivedAlarms(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	one := func(sql string, args ...any) string {
		t.Helper()
		var s string
		if err := e.pool.QueryRow(ctx, sql, args...).Scan(&s); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return s
	}
	// The alarm of channel 1 (the backup chain) and channel 2's service (the main).
	chain := one(`SELECT id::text FROM alarm WHERE vdcm_id=$1::uuid AND name='TS Loss'`, e.id)
	backup := one(`SELECT m.service_id::text FROM alarm a JOIN service_member m ON m.entity_id=a.entity_id WHERE a.id=$1::uuid LIMIT 1`, chain)
	main := one(`SELECT id::text FROM service WHERE anchor_key LIKE $1 AND id::text <> $2 ORDER BY name LIMIT 1`, e.id+":%", backup)
	own := one(`SELECT a.id::text FROM alarm a JOIN service_member m ON m.entity_id=a.entity_id WHERE a.vdcm_id=$1::uuid AND m.service_id=$2::uuid AND a.id<>$3::uuid LIMIT 1`, e.id, main, chain)

	list := func(svc string) []string { return e.alarmList("state=open&serviceId=" + svc).names() }
	count := func(svc string) int { return e.alarmList("state=open&limit=1&serviceId=" + svc).Total }
	if got := list(main); !slices.Equal(got, []string{one(`SELECT name FROM alarm WHERE id=$1::uuid`, own)}) {
		t.Fatalf("main service before: %v", got)
	}
	if got := list(backup); !slices.Equal(got, []string{"TS Loss"}) {
		t.Fatalf("backup service: %v", got)
	}

	// The backup goes on air: the engine derives the main service for the chain alarm.
	if _, err := e.pool.Exec(ctx, `INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,'service')`, chain, main); err != nil {
		t.Fatal(err)
	}
	if got := list(main); !slices.Equal(got, []string{"PTS Error", "TS Loss"}) {
		t.Fatalf("main service with the chain alarm: %v", got)
	}
	if got := list(backup); !slices.Equal(got, []string{"TS Loss"}) {
		t.Fatalf("backup service must keep its alarm: %v", got)
	}
	// Paging and the total keep counting each alarm once, whatever the number of services that reach it.
	if n := count(main); n != 2 {
		t.Errorf("total for the main service = %d, want 2", n)
	}
	first := e.alarmList("state=open&limit=1&serviceId=" + main)
	if len(first.Items) != 1 || first.NextCursor == "" {
		t.Fatalf("first page: %+v", first)
	}
	second := e.alarmList("state=open&limit=1&cursor=" + first.NextCursor + "&serviceId=" + main)
	if len(second.Items) != 1 || second.Items[0].ID == first.Items[0].ID {
		t.Errorf("second page: %+v", second)
	}
	// The listing of both services together lists the alarm once.
	if got := e.alarmList("state=open&serviceId=" + main + "&serviceId=" + backup).names(); !slices.Equal(got, []string{"PTS Error", "TS Loss"}) {
		t.Errorf("both services: %v", got)
	}
	// A redundancy row is not a derived service.
	if _, err := e.pool.Exec(ctx, `UPDATE alarm_impact SET impact='redundancy' WHERE alarm_id=$1::uuid AND service_id=$2::uuid`, chain, main); err != nil {
		t.Fatal(err)
	}
	if got := list(main); len(got) != 1 {
		t.Errorf("a redundancy impact must not list the alarm: %v", got)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE alarm_impact SET impact='service' WHERE alarm_id=$1::uuid AND service_id=$2::uuid`, chain, main); err != nil {
		t.Fatal(err)
	}

	// The issues of the service and the services of the alarm.
	var issues struct {
		Items []struct{ Name string }
		Total int
	}
	if code := e.get("/api/v1/services/"+main+"/issues", &issues); code != 200 || issues.Total != 2 {
		t.Errorf("issues of the main service: %d %+v", code, issues)
	}
	var detail struct {
		Alarm struct{ Services []struct{ ID string } }
	}
	if code := e.get("/api/v1/alarms/"+chain, &detail); code != 200 || len(detail.Alarm.Services) != 2 {
		t.Errorf("services of the chain alarm: %d %+v", code, detail)
	}
	var listed struct {
		Items []struct {
			ID       string
			Services []struct{ ID string }
		}
	}
	e.get("/api/v1/alarms?state=open&vdcmId="+e.id+"&serviceId="+main, &listed)
	for _, it := range listed.Items {
		if want := map[bool]int{true: 2, false: 1}[it.ID == chain]; len(it.Services) != want {
			t.Errorf("alarm %s lists %d services, want %d", it.ID, len(it.Services), want)
		}
	}
}
