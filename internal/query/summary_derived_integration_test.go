//go:build integration

package query

import (
	"context"
	"slices"
	"testing"
)

// While a backup service is on air the main service's summary (alarm count, worst issue) counts the alarms of the
// chain, each alarm once, and the free-text search of the alarm list finds them by the main service's name: the
// alarm_impact 'service' rows the incident engine writes without a service_member (service.DerivedImpactSQL).
func TestServiceSummaryAndSearchIncludeDerivedAlarms(t *testing.T) {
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
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := e.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	// Channel 1 carries the TS Loss (the chain), channel 2 its own PTS Error (a member alarm), channel 3 has none.
	chain := one(`SELECT id::text FROM alarm WHERE vdcm_id=$1::uuid AND name='TS Loss'`, e.id)
	own := one(`SELECT id::text FROM alarm WHERE vdcm_id=$1::uuid AND name='PTS Error'`, e.id)
	svc := func(name string) string {
		return one(`SELECT id::text FROM service WHERE anchor_key LIKE $1 AND name=$2`, e.id+":%", name)
	}
	ch1, ch2, ch3 := svc("Channel 1"), svc("Channel 2"), svc("Channel 3")
	// Words of q are matched one by one, so the names get words no other text of the alarms contains.
	exec(`UPDATE service SET name=CASE id WHEN $1::uuid THEN 'Jackpot' WHEN $2::uuid THEN 'FIESTA' ELSE 'Zulu' END WHERE id = ANY($3::uuid[])`, ch1, ch2, []string{ch1, ch2, ch3})

	summary := func(id string) (n int, worst string) {
		t.Helper()
		var list svcList
		if code := e.get("/api/v1/services?vdcmId="+e.id+"&limit=100", &list); code != 200 || list.Total != 6 {
			t.Fatalf("services: %d total=%d", code, list.Total)
		}
		for _, it := range list.Items {
			if it.ID == id {
				if it.WorstIssue != nil {
					worst = it.WorstIssue.Title + "/" + it.WorstIssue.Severity
				}
				return it.AlarmCount, worst
			}
		}
		t.Fatalf("service %s not listed", id)
		return
	}
	if n, w := summary(ch2); n != 1 || w != "PTS Error/minor" {
		t.Fatalf("channel 2 before: %d %q", n, w)
	}
	if n, w := summary(ch3); n != 0 || w != "" {
		t.Fatalf("channel 3 before: %d %q", n, w)
	}
	qlist := func(q string) alarmRows { return e.alarmList("state=open&q=" + q) }
	if got := qlist("fiesta").names(); !slices.Equal(got, []string{"PTS Error"}) {
		t.Fatalf("search before: %v", got)
	}

	// Channel 1 is the backup of channels 2 and 3 and on air: the chain alarm is derived for both. The member alarm of
	// channel 2 also has an impact row (the engine writes one for every alarm): it is not a second alarm.
	exec(`INSERT INTO alarm_impact (alarm_id, service_id, impact) VALUES ($1::uuid,$2::uuid,'service'), ($1::uuid,$3::uuid,'service'), ($4::uuid,$2::uuid,'service')`,
		chain, ch2, ch3, own)
	if n, w := summary(ch2); n != 2 || w != "TS Loss/critical" {
		t.Errorf("channel 2 with the chain alarm (a member alarm that has an impact row counts once): %d %q", n, w)
	}
	if n, w := summary(ch3); n != 1 || w != "TS Loss/critical" {
		t.Errorf("channel 3 with only the chain alarm: %d %q", n, w)
	}
	if n, w := summary(ch1); n != 1 || w != "TS Loss/critical" {
		t.Errorf("the backup service keeps its alarm: %d %q", n, w)
	}
	var detail struct{ Service serviceSummary }
	if code := e.get("/api/v1/services/"+ch2, &detail); code != 200 || detail.Service.AlarmCount != 2 || detail.Service.WorstIssue == nil || detail.Service.WorstIssue.Title != "TS Loss" {
		t.Errorf("detail of channel 2: %d %+v", code, detail)
	}
	// The search finds the chain alarm by the name of the main service, once, and paging counts it once.
	if got := qlist("fiesta").names(); !slices.Equal(got, []string{"PTS Error", "TS Loss"}) {
		t.Errorf("search by the main service name: %v", got)
	}
	if got := qlist("zulu").names(); !slices.Equal(got, []string{"TS Loss"}) {
		t.Errorf("search by the name of a service that has only the derived alarm: %v", got)
	}
	if got := qlist("jackpot").names(); !slices.Equal(got, []string{"TS Loss"}) {
		t.Errorf("search by the backup service name: %v", got)
	}
	both := e.alarmList("state=open&limit=1&q=fiesta")
	if both.Total != 2 || len(both.Items) != 1 || both.NextCursor == "" {
		t.Errorf("paging of a search that reaches the chain alarm through its derived service: %+v", both)
	}
	// A redundancy impact is not a derived service, and a retired service is not searched.
	exec(`UPDATE alarm_impact SET impact='redundancy' WHERE alarm_id=$1::uuid AND service_id=$2::uuid`, chain, ch3)
	if got := qlist("zulu").names(); len(got) != 0 {
		t.Errorf("a redundancy impact must not match: %v", got)
	}
	if n, _ := summary(ch3); n != 0 {
		t.Errorf("a redundancy impact must not count: %d", n)
	}
	exec(`UPDATE alarm_impact SET impact='service' WHERE alarm_id=$1::uuid AND service_id=$2::uuid`, chain, ch3)
	exec(`UPDATE service SET retired_at=now() WHERE id=$1::uuid`, ch3)
	if got := qlist("zulu").names(); len(got) != 0 {
		t.Errorf("a retired service is not searched: %v", got)
	}
	exec(`UPDATE service SET retired_at=NULL WHERE id=$1::uuid`, ch3)

	// The backup goes back to standby: the main services are back to their own alarms.
	exec(`DELETE FROM alarm_impact WHERE alarm_id=$1::uuid`, chain)
	if n, w := summary(ch2); n != 1 || w != "PTS Error/minor" {
		t.Errorf("channel 2 after: %d %q", n, w)
	}
}
