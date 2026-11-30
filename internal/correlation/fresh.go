package correlation

// FreshRun is Run as a fresh installation would compute it from the same stored inventory: the rules that remember the stored
// services (the sticky pairing of a linked stream, the sticky same-programme rule of the leg join) do not see them, so the
// services formed are those the device data, the rules, the switches and the operator's overrides and link decisions give,
// whatever was formed before. The result is then reconciled with the stored services as Run's is, so a service whose members
// overlap keeps its ID and its history (docs/DESIGN_REBUILD_DISCOVERY.md). Like Run it is a pure function of the snapshot.
func FreshRun(snap Snapshot) Output {
	fresh := snap
	fresh.Services = nil
	out := Run(fresh)
	out.Plan = ReconcileModelWith(snap.Model, out.Services.Services, snap.Services, operatorJoins(snap.Overrides))
	return out
}
