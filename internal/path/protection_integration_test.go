//go:build integration

package path

import (
	"context"
	"encoding/json"
	"math/rand"
	"os"
	"testing"

	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/store"
)

// TestProtectionJSONPathAgreesWithGo runs the jsonpath of the alarm engine and the Go evaluation of the
// Services notes and the redundancy alarms over the same graphs, in every mode, with and without ProtectionOpts.SkipInputs.
func TestProtectionJSONPathAgreesWithGo(t *testing.T) {
	d := os.Getenv("VDCM_TEST_DATABASE_URL")
	if d == "" {
		t.Skip("VDCM_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	if err := store.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	pool, err := store.Open(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	graphs := []Graph{
		labPair(true, true, true), labPair(true, true, false), labPair(false, true, true), labPair(false, true, false),
		labPair(true, false, true), labPair(true, false, false), labPair(false, false, false), {}, {Stages: []Stage{{}}},
		aaGraph(labPair(true, true, true)), aaGraph(labPair(true, true, false)), aaGraph(labPair(false, true, true)), aaGraph(labPair(false, true, false)),
		aaGraph(labPair(true, false, true)), aaGraph(labPair(true, false, false)), aaGraph(labPair(false, false, false)),
	}
	rng := rand.New(rand.NewSource(20261106))
	for i := 0; i < 3000; i++ {
		graphs = append(graphs, randomGraph(rng))
	}
	protectedCount := map[string]int{}
	for i, g := range graphs {
		raw, err := json.Marshal(g)
		if err != nil {
			t.Fatal(err)
		}
		for _, mode := range []string{appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup, appsettings.ProtectionOff} {
			want := Protected(g, mode)
			got := false
			if jp := ProtectedJSONPath(mode); jp != "" {
				if err := pool.QueryRow(ctx, `SELECT jsonb_path_exists($1::jsonb, $2::jsonpath)`, raw, jp).Scan(&got); err != nil {
					t.Fatal(err)
				}
			}
			if got != want {
				t.Fatalf("graph %d mode %s: jsonpath says %v, Go says %v\n%s", i, mode, got, want, raw)
			}
			if want {
				protectedCount[mode]++
			}
			// The groups model: the backup inputs are the groups' business (ProtectionOpts.SkipInputs). Both forms
			// of the rule must still agree.
			skip := ProtectionOpts{SkipInputs: true}
			wantSkip := len(ProtectionReasonsOpts(g, mode, skip)) > 0
			gotSkip := false
			if jp := ProtectedJSONPathOpts(mode, skip); jp != "" {
				if err := pool.QueryRow(ctx, `SELECT jsonb_path_exists($1::jsonb, $2::jsonpath)`, raw, jp).Scan(&gotSkip); err != nil {
					t.Fatal(err)
				}
			}
			if gotSkip != wantSkip {
				t.Fatalf("graph %d mode %s with SkipInputs: jsonpath says %v, Go says %v\n%s", i, mode, gotSkip, wantSkip, raw)
			}
			if wantSkip {
				protectedCount[mode+"/skip"]++
			}
			if wantSkip && !want {
				t.Fatalf("graph %d mode %s: skipping the inputs cannot protect more", i, mode)
			}
		}
	}
	// The generator must exercise both outcomes, or the comparison proves nothing.
	for _, mode := range []string{appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup} {
		if n := protectedCount[mode]; n < 100 || n > len(graphs)-100 {
			t.Fatalf("mode %s: %d of %d graphs protected, the generator is not mixed enough", mode, n, len(graphs))
		}
	}
	for _, mode := range []string{appsettings.ProtectionFailover, appsettings.ProtectionAnyBackup} {
		if n := protectedCount[mode+"/skip"]; n < 100 || n >= protectedCount[mode] {
			t.Fatalf("mode %s with SkipInputs: %d graphs protected of %d without; the generator must show both outcomes", mode, n, protectedCount[mode])
		}
	}
	if protectedCount[appsettings.ProtectionFailover] >= protectedCount[appsettings.ProtectionAnyBackup] {
		t.Fatal("failover must protect strictly fewer graphs than any_backup")
	}
}
