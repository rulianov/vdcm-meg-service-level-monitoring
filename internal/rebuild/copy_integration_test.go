//go:build integration

package rebuild

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// TestPlanOnACopy prints the dry runs of a rebuild on the database VDCM_REBUILD_COPY_DSN names (a copy of an installation loaded into a
// scratch database: docs/DESIGN_REBUILD_DISCOVERY.md section 8), and with VDCM_REBUILD_COPY_RUN=1 runs the rebuild there twice. It
// never reads a device. Point it only at a database of your own.
func TestPlanOnACopy(t *testing.T) {
	dsn := os.Getenv("VDCM_REBUILD_COPY_DSN")
	if dsn == "" {
		t.Skip("VDCM_REBUILD_COPY_DSN not set")
	}
	ctx := context.Background()
	pool, err := store.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var model string
	_ = pool.QueryRow(ctx, `SELECT coalesce((SELECT value->>'model' FROM app_setting WHERE key = 'redundancy_model'), 'legacy')`).Scan(&model)
	mf := func(context.Context) string { return model }
	clk := clock.Real{}
	eng := &correlation.Engine{Pool: pool, Clock: clk, Model: mf}
	svc := &Service{Pool: pool, Clock: clk, Engine: eng, Paths: &path.Store{Pool: pool, Clock: clk, Model: mf},
		Syncer: &service.Syncer{Pool: pool, Clock: clk, Model: mf}, Model: mf}
	for _, o := range []Options{{}, {Regroup: true}} {
		p, err := svc.Plan(ctx, o)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.MarshalIndent(struct {
			Options  Options
			Confirm  string
			Services ServicesPlan
			Paths    PathsPlan
			Notes    []string
		}{p.Options, p.ConfirmWith, p.Services, p.Paths, p.Notes}, "", " ")
		t.Logf("plan %+v:\n%s", o, b)
	}
	if os.Getenv("VDCM_REBUILD_COPY_RUN") != "1" {
		return
	}
	for i := 0; i < 2; i++ {
		p, err := svc.Plan(ctx, Options{Regroup: true})
		if err != nil {
			t.Fatal(err)
		}
		j, err := svc.Start(ctx, &auth.Principal{Username: "copy-test"}, StartRequest{Options: Options{Regroup: true}, Digest: p.Digest, Confirm: p.ConfirmWith})
		if err != nil {
			t.Fatal(err)
		}
		svc.Wait()
		j, err = svc.Get(ctx, j.ID)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := json.MarshalIndent(struct {
			State  string
			Error  string
			Steps  []Step
			Result *Result
		}{j.State, j.Error, j.Steps, j.Result}, "", " ")
		t.Logf("run %d:\n%s", i+1, b)
	}
}
