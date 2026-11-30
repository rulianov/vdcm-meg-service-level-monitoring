package vdcm

import (
	"context"
	"strings"

	"vdcm-monitor/internal/redgroup"
)

// Roles of a leg in ServiceAlternates.
const (
	// LegAlternate is an entry of alternateSources[]; Index is its position.
	LegAlternate = "alternate"
	// LegBackup is an automatic backup of an alternate (Parent).
	LegBackup = "backup"
	// LegMerge is a service merged into an output service.
	LegMerge = "merge"
	// LegMergeBackup is a backup of a merged service (Parent).
	LegMergeBackup = "merge_backup"
)

// TSBackupState is the TS-backup state of one main source.
type TSBackupState struct {
	MainSource string   // source id
	Active     int      // 0 = the main TS, 1..7 = index into Backups plus one
	Mode       string   // NonRevertive, Revertive, Floating, Mixed
	Activation string   // Always, Auto
	Backups    []string // backup source ids, in order
}

// ServiceLeg is one selectable input of an owner service.
type ServiceLeg struct {
	Source string // id of the input service, profile or processing service behind the leg
	Role   string // LegAlternate, LegBackup, LegMerge, LegMergeBackup
	Parent string // for backups, the source they back up
	Index  int    // position in alternateSources[]
	Active bool
	State  string // activeState as reported (Active, Inactive, or a value added later)
}

// ServiceAlternates lists the legs of one output or processing service.
type ServiceAlternates struct {
	Owner Ref
	Legs  []ServiceLeg
}

// RedundancyState is what changes when a switch-over happens. It is read often
// (every 15 s), so it uses only the four small bulk calls of
// docs/ARCHITECTURE.md section 5.2.
type RedundancyState struct {
	TSBackup          []TSBackupState
	ServiceAlternates []ServiceAlternates
	Node              NodeStatus
	NodeKnown         bool // false when Node/Status failed
	// Groups are built from the three bulk calls (input_ts, svc_alternate, out_alternate only; Entity zero, RawID
	// set); GroupsComplete says all three were read in full (docs/REDUNDANCY_REBUILD.md A.1).
	Groups         []Group
	GroupsComplete bool
	Warnings       []string
}

// Redundancy reads Sources/Backup, OutputServices/BulkAlternates,
// ProcessingServices/BulkAlternates and Node/Status. Each call is independent;
// one that fails on its own becomes a warning.
func (c *Client) Redundancy(ctx context.Context) (RedundancyState, error) {
	var st RedundancyState
	var groups []Group
	bk, okBackup, err := optional[struct {
		Items []sourcesBackupItemDTO `json:"sourcesBackupSettings"`
	}](ctx, c, pathSourcesBackup, &st.Warnings)
	if err != nil {
		return RedundancyState{}, err
	}
	if okBackup {
		st.TSBackup = tsBackupStates(bk.Items)
		for _, it := range bk.Items {
			if g, ok := tsBackupGroup(it, nil); ok {
				groups = append(groups, g)
			}
		}
	}
	oa, okOut, err := optional[struct {
		Items []outputAlternatesDTO `json:"serviceAlternates"`
	}](ctx, c, pathOutputAlts, &st.Warnings)
	if err != nil {
		return RedundancyState{}, err
	}
	if okOut {
		for _, a := range oa.Items {
			st.ServiceAlternates = append(st.ServiceAlternates, ServiceAlternates{
				Owner: Ref{KindOutputService, a.OutputServiceID.trimmed()}, Legs: legsOf(a.AlternateSources)})
			// The fast loop has no inventory: the routed upstream is unknown, so the main is entry 0 and no leg has an Entity.
			if id := a.OutputServiceID.trimmed(); id != "" {
				if g, ok := alternatesGroup(Ref{KindOutputService, id}, redgroup.LevelOutAlternate, a.AlternateSources, -1, nil, redgroup.Policy{}); ok {
					groups = append(groups, g)
				}
			}
		}
	}
	pa, okProc, err := optional[struct {
		Items []processingAlternatesDTO `json:"serviceAlternates"`
	}](ctx, c, pathProcessingAlts, &st.Warnings)
	if err != nil {
		return RedundancyState{}, err
	}
	if okProc {
		for _, a := range pa.Items {
			st.ServiceAlternates = append(st.ServiceAlternates, ServiceAlternates{
				Owner: Ref{KindProcessingService, a.ProcessingServiceID.trimmed()}, Legs: legsOf(a.AlternateSources)})
			if id := a.ProcessingServiceID.trimmed(); id != "" {
				if g, ok := alternatesGroup(Ref{KindProcessingService, id}, redgroup.LevelSvcAlternate, a.AlternateSources, -1, nil, redgroup.Policy{}); ok {
					groups = append(groups, g)
				}
			}
		}
	}
	nd, ok, err := optional[nodeStatusDTO](ctx, c, pathNodeStatus, &st.Warnings)
	if err != nil {
		return RedundancyState{}, err
	}
	if ok {
		st.Node, st.NodeKnown = nodeStatus(nd), true
	}
	st.Groups = sortGroups(groups)
	st.GroupsComplete = okBackup && okOut && okProc
	return st, nil
}

// tsBackupStates keeps the sources that have at least one backup TS.
func tsBackupStates(items []sourcesBackupItemDTO) []TSBackupState {
	var out []TSBackupState
	for _, it := range items {
		tb := it.TSBackup
		if it.SourceID.trimmed() == "" || len(tb.BackupTSs) == 0 {
			continue
		}
		s := TSBackupState{MainSource: it.SourceID.trimmed(), Active: tb.activeIdx(),
			Mode: tb.Mode.trimmed(), Activation: tb.BackupActivationMode.trimmed()}
		for _, b := range tb.BackupTSs {
			s.Backups = append(s.Backups, b.ID.trimmed())
		}
		out = append(out, s)
	}
	return out
}

func legsOf(alts []alternateSourceDTO) []ServiceLeg {
	var legs []ServiceLeg
	leg := func(src, role, parent string, idx int, state string) ServiceLeg {
		return ServiceLeg{Source: src, Role: role, Parent: parent, Index: idx, State: state,
			Active: strings.EqualFold(state, "Active")}
	}
	for i, a := range alts {
		src := a.SourceServiceID.trimmed()
		legs = append(legs, leg(src, LegAlternate, "", i, a.ActiveState.trimmed()))
		for _, bk := range a.BackupServices {
			legs = append(legs, leg(bk.BackupServiceID.trimmed(), LegBackup, src, i, bk.ActiveState.trimmed()))
		}
		for _, m := range a.MergedServices {
			msrc := m.MergedServiceID.trimmed()
			legs = append(legs, leg(msrc, LegMerge, "", i, ""))
			for _, mb := range m.BackupServices {
				legs = append(legs, leg(mb.MergedBackupServiceID.trimmed(), LegMergeBackup, msrc, i, mb.ActiveState.trimmed()))
			}
		}
	}
	return legs
}
