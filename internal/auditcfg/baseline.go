package auditcfg

// BaselineName is the seeded profile (migration 00005).
const BaselineName = "ETR 290 baseline"

// Baseline returns the seeded "ETR 290 baseline" profile as the migration
// defines it: exactly the ten alarms behind the P1/P2/P3 list of the brief
// (docs/ARCHITECTURE.md §5.12), each required to be enabled and sent
// northbound. SRT connection loss is deliberately not part of it
// (docs/OPEN_QUESTIONS.md C-7). A test keeps this in step with the migration.
func Baseline() Profile {
	req := func(id int, name string) Item {
		return Item{AlarmID: id, Name: name, Scope: ScopeXgress, Enable: true, Northbound: true}
	}
	return Profile{
		Name:      BaselineName,
		IsDefault: true,
		Items: []Item{
			req(2, "Sync Byte Error"), req(55, "TS Loss"), req(3, "CC Error"), req(34, "PAT Error"), req(35, "PMT Error"),
			req(9, "PID Error"), req(929, "Transport Error"), req(933, "PTS Error"), req(934, "CAT Error"),
			req(32, "Unreferenced Pid Error"),
		},
	}
}
