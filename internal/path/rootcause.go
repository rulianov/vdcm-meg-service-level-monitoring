package path

import "sort"

// markRootCauses marks the root cause and the affected nodes of a path.
//
// Where the alarm engine (internal/incident, task M5-03) has rolled alarms up,
// its roles decide: an item that carries the root alarm of an incident is the
// ROOT CAUSE, one that carries an alarm the root explains is AFFECTED BY that
// root's entity. For everything else (alarms the engine has not looked at yet,
// or no engine) the path uses the simplest rule that gives the diagram
// something honest to show:
//
//   - an item carries a loss when an open alarm of the loss family (loss, av,
//     equipment; not quality alarms, which are never roots of loss alarms)
//     is bound to it;
//   - an item is the ROOT CAUSE when it carries a loss and no item upstream of
//     it carries one. Upstream means along the edges of the path: the flow
//     inside a hop (without the standby inputs, whose signal is not used) and
//     the links between vDCMs, whatever their activity, because a lost input
//     on a standby leg is still the cause of that leg's failure;
//   - an item that is itself failing (WARNING or ALARM) and has a root cause
//     upstream is AFFECTED BY the root cause that sorts first by entity ID.
//
// Not covered: a vDCM that is unreachable is not a root candidate (its
// alarms are monitor-origin and not bound to entities), the timing window is
// ignored, and in a loop of devices where every loss has another upstream, no
// root is named.
func markRootCauses(items *itemSet, edges []Edge) {
	preds := map[string][]string{}
	for _, e := range edges {
		if e.LinkID == "" { // flow inside a hop
			if f := items.byID[e.FromEntity]; f != nil && f.input && !f.legActive {
				continue
			}
		}
		if items.byID[e.FromEntity] == nil || items.byID[e.ToEntity] == nil {
			continue
		}
		preds[e.ToEntity] = append(preds[e.ToEntity], e.FromEntity)
	}
	ancestors := func(id string) []string {
		seen := map[string]bool{id: true}
		queue := []string{id}
		var out []string
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, p := range preds[cur] {
				if !seen[p] {
					seen[p] = true
					out = append(out, p)
					queue = append(queue, p)
				}
			}
		}
		return out
	}
	ids := make([]string, 0, len(items.byID))
	for id := range items.byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	anc := map[string][]string{}
	for _, id := range ids {
		anc[id] = ancestors(id)
	}
	root := map[string]bool{}
	for _, id := range ids {
		if !items.byID[id].loss {
			continue
		}
		isRoot := true
		for _, a := range anc[id] {
			if items.byID[a].loss {
				isRoot = false
				break
			}
		}
		root[id] = isRoot
	}
	for _, id := range ids {
		it := items.byID[id]
		switch {
		case it.rolledRoot: // the alarm engine's roll-up says so
			setRoot(it, true, "")
		case it.rolledBy != "":
			setRoot(it, false, it.rolledBy)
		case root[id]:
			setRoot(it, true, "")
		case it.health() == HealthAlarm || it.health() == HealthWarning:
			var best string
			for _, a := range anc[id] {
				if root[a] && (best == "" || a < best) {
					best = a
				}
			}
			if best != "" {
				setRoot(it, false, best)
			}
		}
	}
}

func setRoot(it *item, root bool, affectedBy string) {
	if it.node != nil {
		it.node.RootCause, it.node.AffectedBy = root, affectedBy
	} else {
		it.block.RootCause, it.block.AffectedBy = root, affectedBy
	}
}
