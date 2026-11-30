package diskhealth

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// fakeRunner records the stages the automatic path asks for and answers with scripted results.
type fakeRunner struct {
	mu    sync.Mutex
	calls []Request
	rows  map[string]int64
}

func (f *fakeRunner) run(_ context.Context, req Request) (Action, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req)
	return Action{Stage: req.Stage, DryRun: req.DryRun, Status: "ok", Rows: f.rows[req.Stage]}, nil
}

func (f *fakeRunner) stages() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var s []string
	for _, c := range f.calls {
		s = append(s, c.Stage)
	}
	return strings.Join(s, ",")
}

func newAuto(rows map[string]int64) (*Cleaner, *fakeRunner, *clock.Fake) {
	clk := clock.NewFake(time.Unix(1_700_000_000, 0))
	fr := &fakeRunner{rows: rows}
	return &Cleaner{Runner: fr.run, Clock: clk, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}, fr, clk
}

func TestAutoStepDoesNothingUnlessCritical(t *testing.T) {
	c, fr, _ := newAuto(map[string]int64{StageRetentionNow: 10})
	set := DefaultSettings().Cleanup
	for _, l := range []Level{LevelOK, LevelLow} {
		if c.AutoStep(context.Background(), l, 1<<30, "x", set) {
			t.Errorf("level %v cleaned", l)
		}
	}
	if fr.stages() != "" {
		t.Fatalf("ran %s", fr.stages())
	}
}

func TestAutoStepMasterSwitchOff(t *testing.T) {
	c, fr, _ := newAuto(map[string]int64{StageRetentionNow: 10})
	set := DefaultSettings().Cleanup
	set.Enabled = false
	if c.AutoStep(context.Background(), LevelCritical, 1<<30, "x", set) || fr.stages() != "" {
		t.Fatal("the master switch is off")
	}
}

func TestAutoStepRunsOneChangingStagePerCycleInOrderWithTheGapBetween(t *testing.T) {
	c, fr, clk := newAuto(map[string]int64{StageRetentionNow: 100, StagePathVersions: 50, StageLogs: 20})
	set := DefaultSettings().Cleanup // retention_now, path_versions, logs are on; history and vacuum are off
	ctx := context.Background()

	if !c.AutoStep(ctx, LevelCritical, 1<<30, "x", set) || fr.stages() != StageRetentionNow {
		t.Fatalf("first cycle: %q", fr.stages())
	}
	// Still inside the 30 minutes: the previous stage is given time to free space.
	clk.Advance(29 * time.Minute)
	if c.AutoStep(ctx, LevelCritical, 1<<30, "x", set) || fr.stages() != StageRetentionNow {
		t.Fatalf("inside the gap: %q", fr.stages())
	}
	clk.Advance(2 * time.Minute)
	if !c.AutoStep(ctx, LevelCritical, 1<<30, "x", set) || fr.stages() != StageRetentionNow+","+StagePathVersions {
		t.Fatalf("second stage: %q", fr.stages())
	}
	clk.Advance(31 * time.Minute)
	c.AutoStep(ctx, LevelCritical, 1<<30, "x", set)
	if fr.stages() != StageRetentionNow+","+StagePathVersions+","+StageLogs {
		t.Fatalf("third stage: %q", fr.stages())
	}
	// Everything enabled has run; the off-by-default stages never ran.
	clk.Advance(31 * time.Minute)
	c.AutoStep(ctx, LevelCritical, 1<<30, "x", set)
	if strings.Contains(fr.stages(), StageHistory) || strings.Contains(fr.stages(), StageVacuum) {
		t.Fatalf("a stage that is off ran: %q", fr.stages())
	}
}

func TestAutoStepSkipsAStageThatFoundNothingWithoutWaiting(t *testing.T) {
	c, fr, _ := newAuto(map[string]int64{StageLogs: 7}) // retention_now and path_versions find nothing
	set := DefaultSettings().Cleanup
	if !c.AutoStep(context.Background(), LevelCritical, 1<<30, "x", set) {
		t.Fatal("did not run")
	}
	if fr.stages() != StageRetentionNow+","+StagePathVersions+","+StageLogs {
		t.Fatalf("stages that find nothing must not start the clock: %q", fr.stages())
	}
}

func TestAutoStepSwitchesPerStage(t *testing.T) {
	c, fr, clk := newAuto(map[string]int64{StageHistory: 5, StageRetentionNow: 5})
	set := DefaultSettings().Cleanup
	set.Stages[StageRetentionNow] = false
	set.Stages[StagePathVersions] = false
	set.Stages[StageLogs] = false
	set.Stages[StageHistory] = true
	c.AutoStep(context.Background(), LevelCritical, 1<<30, "x", set)
	clk.Advance(time.Hour)
	c.AutoStep(context.Background(), LevelCritical, 1<<30, "x", set)
	if fr.stages() != StageHistory {
		t.Fatalf("%q: only the stage that is on, and only once", fr.stages())
	}
}

func TestAutoStepDryRunIsPassedOnAndEpisodeResets(t *testing.T) {
	c, fr, clk := newAuto(map[string]int64{StageRetentionNow: 100})
	set := DefaultSettings().Cleanup
	set.DryRun = true
	c.AutoStep(context.Background(), LevelCritical, 1<<30, "x", set)
	if len(fr.calls) != 1 || !fr.calls[0].DryRun || fr.calls[0].Trigger != "auto" {
		t.Fatalf("%+v", fr.calls)
	}
	// The disk recovers: the episode ends, and a later critical state starts the stages from the first again.
	c.AutoStep(context.Background(), LevelOK, 100<<30, "x", set)
	clk.Advance(time.Minute)
	c.AutoStep(context.Background(), LevelCritical, 1<<30, "x", set)
	if got := fr.stages(); got != StageRetentionNow+","+StageRetentionNow {
		t.Fatalf("new episode: %q", got)
	}
}

func TestStageTableIsConsistent(t *testing.T) {
	infos := Stages()
	if len(infos) != 5 || infos[0].ID != StageRetentionNow || infos[4].ID != StageVacuum {
		t.Fatalf("%+v", infos)
	}
	// The cheap, plain-delete stages come before the one that rewrites tables and needs room.
	if infos[len(infos)-1].ID != StageVacuum {
		t.Error("the vacuum stage must be last")
	}
	for _, s := range infos {
		if s.Title == "" || s.Description == "" || s.Keeps == "" || s.Effect == "" {
			t.Errorf("%s: every stage explains itself", s.ID)
		}
	}
}

func TestDeleteConditionsNeverReachOpenData(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	set := DefaultSettings().Cleanup
	text := func(ds []del) string {
		var b strings.Builder
		for _, d := range ds {
			b.WriteString(d.table + ": " + d.cond + "\n")
		}
		return b.String()
	}
	// Structural guards: the conditions must be restricted to finished data. The integration test proves them on rows.
	if c := alarmHistoryCond; !strings.Contains(c, "state = 'cleared'") || !strings.Contains(c, "i.state <> 'resolved'") || !strings.Contains(c, "incident_alarm") {
		t.Errorf("alarm history condition: %s", c)
	}
	h := text(historyDeletes(set, now))
	if !strings.Contains(h, "state = 'resolved'") || !strings.Contains(h, "to_at IS NOT NULL") {
		t.Errorf("history: %s", h)
	}
	l := text(logDeletes(set, now))
	if !strings.Contains(l, "status IN ('sent','dead','suppressed')") || strings.Contains(l, "queued") || strings.Contains(l, "'failed'") || strings.Contains(l, "audit_log") {
		t.Errorf("logs: %s", l)
	}
	p := pathDeletes(set, now)
	if len(p) != 1 || !strings.Contains(p[0].cond, "ORDER BY v.version DESC LIMIT $2") || p[0].args[1] != set.PathKeepVersions {
		t.Errorf("paths: %+v", p)
	}
	// No stage may name a table of current state or of users.
	for _, forbidden := range []string{"entity", "service ", "service_member", "users", "session", "audit_log", "vdcm ", "entity_status"} {
		all := h + l + text(p)
		for _, line := range strings.Split(all, "\n") {
			if strings.HasPrefix(line, forbidden) {
				t.Errorf("a stage deletes from %q", forbidden)
			}
		}
	}
}
