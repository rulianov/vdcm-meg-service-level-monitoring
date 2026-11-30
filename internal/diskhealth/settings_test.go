package diskhealth

import "testing"

func TestDefaultSettingsValidateAndAreSafe(t *testing.T) {
	d := DefaultSettings()
	if err := d.Validate(); err != nil {
		t.Fatal(err)
	}
	if !d.Cleanup.Enabled || d.Cleanup.DryRun {
		t.Error("the master switch is on by default, the dry run off")
	}
	want := map[string]bool{StageRetentionNow: true, StagePathVersions: true, StageLogs: true, StageHistory: false, StageVacuum: false}
	for id, on := range want {
		if d.Cleanup.Stages[id] != on {
			t.Errorf("stage %s default %v, want %v", id, d.Cleanup.Stages[id], on)
		}
	}
	for _, st := range Stages() {
		if st.DefaultOn != want[st.ID] {
			t.Errorf("%s: DefaultOn %v disagrees with the settings default", st.ID, st.DefaultOn)
		}
	}
	// The defaults are the ones in the design: warning below 20 % or 10 GiB, critical below 10 % or 5 GiB.
	th := d.Thresholds
	if th.WarnPercentFree != 20 || th.WarnFreeGiB != 10 || th.CriticalPercentFree != 10 || th.CriticalFreeGiB != 5 {
		t.Errorf("%+v", th)
	}
}

func TestValidateRejectsWhatIsWrong(t *testing.T) {
	mod := func(f func(*Settings)) Settings { s := DefaultSettings(); f(&s); return s }
	cases := map[string]Settings{
		"thresholds.criticalPercentFree":  mod(func(s *Settings) { s.Thresholds.CriticalPercentFree = 25 }),
		"thresholds.criticalFreeGiB":      mod(func(s *Settings) { s.Thresholds.CriticalFreeGiB = 10 }),
		"thresholds.warnPercentFree":      mod(func(s *Settings) { s.Thresholds.WarnPercentFree = 95 }),
		"thresholds.warnFreeGiB":          mod(func(s *Settings) { s.Thresholds.WarnFreeGiB = 0 }),
		"unknownMinutes":                  mod(func(s *Settings) { s.UnknownMinutes = 1 }),
		"cleanup.minMinutesBetweenStages": mod(func(s *Settings) { s.Cleanup.MinMinutesBetweenStages = 1 }),
		"cleanup.pathKeepDays":            mod(func(s *Settings) { s.Cleanup.PathKeepDays = 1 }),
		"cleanup.pathKeepVersions":        mod(func(s *Settings) { s.Cleanup.PathKeepVersions = 1 }),
		"cleanup.historyDays":             mod(func(s *Settings) { s.Cleanup.HistoryDays = 0 }),
		"cleanup.vacuumMaxTableMiB":       mod(func(s *Settings) { s.Cleanup.VacuumMaxTableMB = 100000 }),
		"cleanup.stages.nuke":             mod(func(s *Settings) { s.Cleanup.Stages["nuke"] = true }),
	}
	for field, s := range cases {
		ve := s.Validate()
		if ve == nil {
			t.Errorf("%s: accepted", field)
			continue
		}
		found := false
		for _, f := range ve.Fields {
			found = found || f.Field == field
		}
		if !found {
			t.Errorf("%s: not reported, got %+v", field, ve.Fields)
		}
	}
}

func TestETagFollowsTheContentAndFillsMissingStages(t *testing.T) {
	a := DefaultSettings()
	b := DefaultSettings()
	if ETag(a) != ETag(b) {
		t.Error("equal settings, different etag")
	}
	b.Thresholds.WarnFreeGiB = 12
	if ETag(a) == ETag(b) {
		t.Error("changed settings, same etag")
	}
	// A value stored before a stage existed behaves like the default for that stage.
	old := DefaultSettings()
	old.Cleanup.Stages = map[string]bool{StageLogs: false}
	n := old.normalized()
	if n.Cleanup.Stages[StageLogs] || !n.Cleanup.Stages[StageRetentionNow] || n.Cleanup.Stages[StageVacuum] {
		t.Errorf("%+v", n.Cleanup.Stages)
	}
}
