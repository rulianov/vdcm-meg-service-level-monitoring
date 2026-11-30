//go:build integration

package query

import (
	"context"
	"net/http"
	"reflect"
	"testing"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/platform/clock"
)

// The notes of a protected service follow the protection mode: the lab pair on its backup input with a
// hot standby is explained by the carrying hop only; any_backup names the standby too.
func TestServiceNotesFollowTheProtectionMode(t *testing.T) {
	e := setup(t)
	ctx := context.Background()
	st := &appsettings.Store{Pool: e.pool}
	t.Cleanup(func() { _, _ = e.pool.Exec(ctx, `DELETE FROM app_setting WHERE key = 'protection'`) })
	cache := &appsettings.ProtectionCache{Store: st}
	mux := http.NewServeMux()
	(&Handlers{Pool: e.pool, Auth: fakeGuard{}, Clock: clock.Real{}, Settings: st, Protection: cache}).Register(mux)
	e.mux = mux

	var id string
	if err := e.pool.QueryRow(ctx, `SELECT id::text FROM service WHERE name='Channel 6' AND anchor_key LIKE $1`, e.id+":%").Scan(&id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `UPDATE service SET protected = true WHERE id::text=$1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.pool.Exec(ctx, `INSERT INTO service_path (service_id, version, graph) VALUES ($1::uuid, 1, $2::jsonb)`, id, labGraph(true, true, true)); err != nil {
		t.Fatal(err)
	}
	notesOf := func() []string {
		t.Helper()
		var d struct{ Service struct{ Notes []string } }
		if code := e.get("/api/v1/services/"+id, &d); code != 200 {
			t.Fatalf("%d", code)
		}
		var l struct {
			Items []struct {
				Name  string
				Notes []string
			}
		}
		e.get("/api/v1/services?vdcmId="+e.id, &l)
		for _, it := range l.Items {
			if it.Name == "Channel 6" && !reflect.DeepEqual(it.Notes, d.Service.Notes) {
				t.Fatalf("list %q and detail %q disagree", it.Notes, d.Service.Notes)
			}
		}
		return d.Service.Notes
	}
	if got, want := notesOf(), []string{"MUX 01 takes its backup input IN 233.33.1.2:50000"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("failover: got %q, want %q", got, want)
	}
	if err := st.SetProtection(ctx, appsettings.Protection{Mode: appsettings.ProtectionAnyBackup}, "t"); err != nil {
		t.Fatal(err)
	}
	cache.Invalidate()
	if got, want := notesOf(), []string{"MUX 01 takes its backup input IN 233.33.1.2:50000", "MUX 02 is the backup leg and it is active"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("any_backup: got %q, want %q", got, want)
	}
}
