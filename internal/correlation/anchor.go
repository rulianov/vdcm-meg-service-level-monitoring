// Owner: WP8. The anchor of a service that spans several segments.
package correlation

// anchorModelGroups is the value of the setting redundancy_model (appsettings.ModelGroups) for which the new
// anchor rule applies. It is repeated here as a plain string so that this package does not import appsettings.
const anchorModelGroups = "groups"

// legacyAnchorOf is the anchor every model but groups gives a service across segments: "xd:" and the key of the
// first segment in order (stage, then key). The key moves with the membership of the first stage, which is what
// made the identity of a service churn (docs/REDUNDANCY_DESIGN.md D6).
func legacyAnchorOf(segs []*segment, order []int) string {
	return "xd:" + segs[order[0]].key
}

// groupsAnchorOf is the anchor of the groups model: "xd:" and the key of the first segment, by key, of the LAST
// stage, which is the stage that delivers. order is sorted by stage and then by key, so it is the first segment of
// order that is in the last stage. The delivery side of a service is what its identity is, and it does not move
// when an input, a backup or a downstream device joins.
func groupsAnchorOf(segs []*segment, order []int, stage map[int]int) string {
	last := stage[order[len(order)-1]]
	for _, i := range order {
		if stage[i] == last {
			return "xd:" + segs[i].key
		}
	}
	return legacyAnchorOf(segs, order)
}

// anchorOfModel is the anchor of a cross-segment service under the redundancy model. Only "groups" selects the new
// rule; "" (no model), "legacy", "shadow" and anything unknown give the legacy formula, so a caller that has no
// model keeps today's behaviour.
func anchorOfModel(segs []*segment, order []int, stage map[int]int, model string) string {
	if model == anchorModelGroups {
		return groupsAnchorOf(segs, order, stage)
	}
	return legacyAnchorOf(segs, order)
}

// anchorOf is the anchor of a cross-segment service without a model, which is the legacy formula. It keeps the
// signature the wave-0 stub has; a caller that knows the model uses anchorOfModel.
func anchorOf(segs []*segment, order []int, stage map[int]int) string {
	return anchorOfModel(segs, order, stage, "")
}
