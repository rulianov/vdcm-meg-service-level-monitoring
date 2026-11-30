package main

import (
	"context"
	"errors"
	"io/fs"
	"sort"
	"strings"
	"testing"

	"vdcm-monitor/internal/alarm"
	"vdcm-monitor/internal/appsettings"
	"vdcm-monitor/internal/collector"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/incident"
	"vdcm-monitor/internal/path"
	"vdcm-monitor/internal/redstore"
	"vdcm-monitor/internal/redundancy"
	"vdcm-monitor/internal/service"
	"vdcm-monitor/internal/store"
)

// With no setting stored (here: no store at all) every reader the wiring hands out answers the default model, groups (the model the
// lab runs; an internal note that is not part of this repository section 9), and every follow-up switch false.
func TestWiringAnswersTheDefaultModel(t *testing.T) {
	ctx := context.Background()
	w := newRedWiring(nil)

	syncer := w.Syncer(&service.Syncer{})
	engine := w.Correlation(&correlation.Engine{})
	ps := w.PathStore(&path.Store{})
	red := w.Redundancy(&redundancy.Engine{})
	inc := w.Incident(&incident.Engine{}, ps)

	for name, model := range map[string]func(context.Context) string{
		"syncer": syncer.Model, "correlation": engine.Model, "path": ps.Model, "redundancy": red.Model, "incident": inc.Model,
	} {
		if model == nil {
			t.Errorf("%s: no Model", name)
			continue
		}
		if got := model(ctx); got != "groups" {
			t.Errorf("%s: Model() = %q by default", name, got)
		}
	}
	if ps.Facts == nil || inc.Facts == nil || inc.PathCurrent == nil {
		t.Errorf("the group facts and the current path are not wired: path.Facts %v incident.Facts %v PathCurrent %v", ps.Facts != nil, inc.Facts != nil, inc.PathCurrent != nil)
	}
	if red.Splice != nil {
		t.Error("the redundancy engine's Splice hook must stay nil (it reads splice.LoadForServices)")
	}
	// The kill switch of the pair name join and the DNS resolver are wired into the correlation engine: the join is on by
	// default, and every engine of the process reads the one resolver, whose change triggers a run.
	if engine.NameJoinOff == nil || engine.NameJoinOff(ctx) {
		t.Error("the pair name join must be wired and on by default")
	}
	if engine.ProgrammeSplitOff == nil || engine.ProgrammeSplitOff(ctx) || engine.FallbackNamesOff == nil || engine.FallbackNamesOff(ctx) ||
		syncer.ProgrammeSplitOff == nil || syncer.ProgrammeSplitOff(ctx) || syncer.FallbackNamesOff == nil || syncer.FallbackNamesOff(ctx) {
		t.Error("the programme split and the fallback names must be wired into the engine and the Syncer, and on by default")
	}
	if engine.GenericNameJoinOff == nil || engine.GenericNameJoinOff(ctx) {
		t.Error("the safe pairing of linked services must be wired and on by default")
	}
	if engine.HostFormsOff == nil || engine.HostFormsOff(ctx) {
		t.Error("the host identity switch must be wired and the host identity on by default")
	}
	if engine.Hosts == nil || engine.Hosts != w.hosts || engine.Hosts.OnChange == nil {
		t.Error("the host resolver is not wired into the correlation engine")
	}
	if w.StatusAlarms()(ctx) {
		t.Error("statusAlarms is on by default")
	}
	if w.SpliceEnabled()() {
		t.Error("spliceMonitor is on by default")
	}
	alarm.UseCatalogueV2.Store(true) // whatever an earlier test left
	defer alarm.UseCatalogueV2.Store(false)
	w.applyCatalogue(ctx)
	if alarm.UseCatalogueV2.Load() {
		t.Error("catalogueV2 is on by default")
	}
}

// legacyWiring is the wiring of an installation that saved the legacy model.
func legacyWiring() *redWiring {
	w := newRedWiring(nil)
	w.cache = appsettings.FixedRedundancyModel(appsettings.RedundancyModel{Model: appsettings.ModelLegacy})
	return w
}

// The state loop does nothing while the model is legacy, and runs by default (groups); the wrapper keeps the loops of the
// factory and their names.
func TestStateLoopsAreOffInLegacy(t *testing.T) {
	w := legacyWiring()
	calls := 0
	f := w.notLegacy(func(collector.Target) []collector.Loop {
		return []collector.Loop{{Name: "redundancy_state", Run: func(context.Context) error { calls++; return nil }}}
	})
	loops := f(collector.Target{ID: "x"})
	if len(loops) != 1 || loops[0].Name != "redundancy_state" {
		t.Fatalf("loops: %+v", loops)
	}
	if err := loops[0].Run(context.Background()); err != nil || calls != 0 {
		t.Errorf("the loop ran in legacy: calls %d err %v", calls, err)
	}
	g := newRedWiring(nil).notLegacy(func(collector.Target) []collector.Loop {
		return []collector.Loop{{Name: "redundancy_state", Run: func(context.Context) error { calls++; return nil }}}
	})(collector.Target{ID: "x"})
	if err := g[0].Run(context.Background()); err != nil || calls != 1 {
		t.Errorf("the loop does not run in the default model: calls %d err %v", calls, err)
	}
}

// The factories the wiring registers carry the loops by their names.
func TestLoopNames(t *testing.T) {
	w := newRedWiring(nil)
	names := map[string]bool{}
	for _, l := range w.StateLoops(nil, nil, nil, nil)(collector.Target{ID: "d"}) {
		names[l.Name] = true
	}
	for _, l := range w.SpliceLoops(nil, nil, nil)(collector.Target{ID: "d"}) {
		names[l.Name] = true
	}
	var got []string
	for n := range names {
		got = append(got, n)
	}
	sort.Strings(got)
	if strings.Join(got, ",") != "redundancy_state,splice_discover,splice_poll" {
		t.Errorf("loops: %v", got)
	}
}

// Migrations 00029 (redundancy groups) and 00030 (splice channels) are in the embedded set, so that auto-migrate applies
// them on start.
func TestMigrationsAreEmbedded(t *testing.T) {
	have := map[string]bool{}
	entries, err := fs.ReadDir(store.Migrations(), "migrations")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		have[e.Name()] = true
	}
	for _, n := range []string{"00029_redundancy_groups.sql", "00030_splice_channels.sql"} {
		if !have[n] {
			t.Errorf("%s is not embedded", n)
		}
	}
}

// A manual switch reads the redundancy state of the device at once, but not in the legacy model: no request reaches a
// device before the owner switches to shadow or groups.
func TestStateNowIsOffInLegacy(t *testing.T) {
	w := legacyWiring()
	reads := 0
	l := &redstore.Loops{Reader: func(context.Context, string) (redstore.Reader, error) { reads++; return nil, errors.New("no device") }}
	if w.StateNow(l)(context.Background(), "d") || reads != 0 {
		t.Errorf("legacy model: %d reads", reads)
	}
}
