// Owner: WP3a (wave-0 stub by WP9). docs/REDUNDANCY_REBUILD.md A.7.
package service

import "vdcm-monitor/internal/adapter/vdcm"

// RoleLeg is the service_member.role of an entity that is a leg of a redundancy group of the service (a standby
// input service, a backup TS source, an alternate profile or processing service). It is a normal member for the path
// hop and the Syncer, and it is not a receiver.
const RoleLeg = "leg"

// JoinRole is the role of an entity that two parts of one service give the roles cur and role (two segments the correlation engine
// joins, two components the Syncer keeps in one service). A carry role beats RoleLeg (a leg with a carry route of its own carries,
// see Options.CarryOnly); between two carry roles the smaller one wins. It is commutative and associative, so the result does not
// depend on the order in which the parts are joined. The correlation engine and the Syncer must both use it: two different rules
// make them rewrite each other's role every round (an internal note that is not part of this repository).
func JoinRole(cur, role string) string {
	switch {
	case cur == role:
		return cur
	case cur == RoleLeg:
		return role
	case role == RoleLeg:
		return cur
	case role < cur:
		return role
	}
	return cur
}

// ReliableIdentity is the confidence from which the identity of a service counts as reliable
// (docs/DESIGN_PROGRAMME_LEVEL.md section 6). The correlation engine computes the confidence and stores it on the service
// (service.identity_confidence); the service list reads it against this value.
const ReliableIdentity = 0.70

// Options changes how BuildWith forms services.
type Options struct {
	// CarryOnly forms services from the carry graph only (processes, routes, contains, packages): alternate, backup,
	// merge and ts_backup edges never union services; their legs become RoleLeg members of the owner's service, and
	// Component.Legs says through which edge kind. A leg with a carry route of its own also stays a member of its own
	// service, with its carry role.
	CarryOnly bool
	// SplitLoopThrough splits a loop-through MPTS (a ts_routes edge from a source with N>1 input services to an output
	// TS) into one service per programme (docs/REDUNDANCY_DELTAS.md section 5, WP13). BuildWith ignores it until
	// WP13 implements service/loopthrough.go.
	SplitLoopThrough bool
	// SplitProgrammes forms one component per programme where one input service fans out into several processing services that deliver
	// differently named output services (docs/DESIGN_PROGRAMME_LEVEL.md section 3). The input service and its source TS are members of
	// every one of them and join none of them to another. Zero value: the fan-out is one component, as it always was.
	SplitProgrammes bool
	// FallbackNames gives a service whose chosen name carries no information ("Program 3847", "Service 1", empty, the anchor) a name
	// that says where it comes from, "<name> @ <source>" (docs/DESIGN_PROGRAMME_LEVEL.md section 6). Zero value: the name as picked.
	FallbackNames bool
	// Overrides are the operator's programme overrides over the entities of this inventory, oldest first (programme overrides:
	// overrides.go). They are decided before the automatic split and only while SplitProgrammes is on: the kill switch of the programme
	// level switches them off too. Nil: none.
	Overrides []ProgrammeOverride
}

// BuildWith finds the services of one vDCM inventory. With the zero Options it is Build, the legacy model; with
// CarryOnly it is the groups model (docs/REDUNDANCY_DESIGN.md section 3, "Membership").
func BuildWith(entities []vdcm.Entity, edges []vdcm.Edge, opt Options) []Component {
	return buildComponents(entities, edges, opt)
}
