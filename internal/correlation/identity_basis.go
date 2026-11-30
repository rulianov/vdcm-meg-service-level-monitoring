package correlation

import (
	"fmt"
	"sort"
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/service"
)

// The identity basis of a service (docs/DESIGN_PROGRAMME_LEVEL.md section 6): what makes the monitor believe that this is one programme and
// not another, and how far to trust it. It is computed from the computed services and the entities, read only: nothing is stored, no join
// depends on it. The list of services whose identity is not reliable is for the owner to act on (assign a name or a channel ID, pin a link).

// Identity bases, strongest first.
const (
	BasisSyncID    = "sync_id"      // the operator's sync id joins the legs
	BasisChannelID = "channel_id"   // a channel ID on the programme (not on a whole MPTS)
	BasisName      = "name"         // a real name, unique among the services
	BasisGeneric   = "generic_name" // a name that says nothing ("Program 3847"): the service id and the endpoint are all there is
	BasisAnchor    = "anchor"       // no name at all: the identity is the device's entity id
)

// ReliableConfidence is the confidence from which an identity counts as reliable.
const ReliableConfidence = service.ReliableIdentity

// ServiceIdentity is the identity basis and confidence of one computed service.
type ServiceIdentity struct {
	// ServiceID is the stored service the computed one is (empty for a service the next run creates).
	ServiceID string `json:"serviceId,omitempty"`
	Anchor    string `json:"anchor"`
	Name      string `json:"name"`
	Basis     string `json:"basis"`
	// Confidence is 0 to 1; Reliable is Confidence >= ReliableConfidence.
	Confidence float64 `json:"confidence"`
	Reliable   bool    `json:"reliable"`
	// Generated is true when the name is a fallback name ("<name> @ <source>") the monitor composed.
	Generated bool     `json:"generated"`
	Reasons   []string `json:"reasons"`
	VDCMs     []string `json:"vdcms"`
}

// ServiceIdentities computes the identity of every service of an output, sorted: the least reliable first, then by name.
func ServiceIdentities(snap Snapshot, out Output) []ServiceIdentity {
	byID := map[string]*Entity{}
	for i := range snap.Entities {
		byID[snap.Entities[i].ID] = &snap.Entities[i]
	}
	devName := map[string]string{}
	for _, d := range snap.Devices {
		devName[d.ID] = d.Name
	}
	idOf := map[string]string{}
	for _, u := range out.Plan.Keep {
		idOf[u.Want.Anchor] = u.Existing.ID
	}
	nameCount := map[string]int{}
	chanCount := map[string]int{}
	for _, x := range out.Services.Services {
		nameCount[service.FoldName(x.Name)]++
		if x.ChannelID != "" {
			chanCount[strings.ToLower(strings.TrimSpace(x.ChannelID))]++
		}
	}
	// A service holds a channel ID that belongs to a whole transport stream that carries other services too: the key is the stream's.
	sharedStream := func(x XService) bool {
		for id, role := range x.Members {
			e := byID[id]
			if e == nil || role != service.RoleSource || e.attr("channelId") == "" {
				continue
			}
			progs := 0
			for _, other := range out.Services.Services {
				if _, ok := other.Members[id]; ok {
					progs++
				}
			}
			if progs > 1 {
				return true
			}
		}
		return false
	}
	var res []ServiceIdentity
	for _, x := range out.Services.Services {
		si := ServiceIdentity{ServiceID: idOf[x.Anchor], Anchor: x.Anchor, Name: x.Name, Reasons: []string{}}
		for _, v := range x.VDCMs {
			si.VDCMs = append(si.VDCMs, devName[v])
		}
		sort.Strings(si.VDCMs)
		syncID := false
		for id := range x.Members {
			for _, k := range out.Eff[id] {
				if k.Type == string(vdcm.KeySyncID) {
					syncID = true
				}
			}
		}
		_, generated := service.GeneratedBase(x.Name)
		si.Generated = generated
		fold := service.FoldName(x.Name)
		ch := strings.ToLower(strings.TrimSpace(x.ChannelID))
		switch {
		case syncID:
			si.Basis, si.Confidence = BasisSyncID, 0.95
			si.Reasons = append(si.Reasons, "the legs of the service carry a sync ID")
		case ch != "" && sharedStream(x):
			si.Basis, si.Confidence = BasisChannelID, 0.55
			si.Reasons = append(si.Reasons, "the channel ID "+x.ChannelID+" is set on a whole transport stream that carries several services: it names the stream, not the programme")
		case ch != "" && chanCount[ch] > 1:
			si.Basis, si.Confidence = BasisChannelID, 0.80
			si.Reasons = append(si.Reasons, fmt.Sprintf("the channel ID %s is shared by %d services: instances of one channel (the channel groups of the Services page)", x.ChannelID, chanCount[ch]))
		case ch != "":
			si.Basis, si.Confidence = BasisChannelID, 0.95
			si.Reasons = append(si.Reasons, "a channel ID names the programme")
		case x.Name == x.Anchor || strings.TrimSpace(x.Name) == "":
			si.Basis, si.Confidence = BasisAnchor, 0.20
			si.Reasons = append(si.Reasons, "the service has no name: it is known by the id of its entity on the device")
		case generated:
			si.Basis, si.Confidence = BasisGeneric, 0.40
			si.Reasons = append(si.Reasons, "the device names the service with a word and a number only: the name was composed from it and the source")
		case nameCount[fold] > 1:
			si.Basis, si.Confidence = BasisName, 0.55
			si.Reasons = append(si.Reasons, fmt.Sprintf("the name is the name of %d services", nameCount[fold]))
		default:
			si.Basis, si.Confidence = BasisName, 0.80
			si.Reasons = append(si.Reasons, "a name that no other service has")
		}
		if si.Basis != BasisSyncID && si.Basis != BasisChannelID && ch == "" {
			si.Reasons = append(si.Reasons, "no channel ID is assigned")
		}
		si.Reliable = si.Confidence >= ReliableConfidence
		res = append(res, si)
	}
	sort.Slice(res, func(i, j int) bool {
		if res[i].Confidence != res[j].Confidence {
			return res[i].Confidence < res[j].Confidence
		}
		if res[i].Name != res[j].Name {
			return res[i].Name < res[j].Name
		}
		return res[i].Anchor < res[j].Anchor
	})
	return res
}
