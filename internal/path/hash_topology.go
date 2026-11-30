package path

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
)

// TopologyHashPrefix marks a content hash written by TopologyHash. A legacy hash (Hash) is bare hex, so the prefix says
// which rule wrote a stored hash; the migration of the stored hash (store.go) relies on it.
const TopologyHashPrefix = "t2:"

// TopologyHash is the hash of the topology of g: the canonical graph with the live state left out. The state is in the
// stored JSON but not in the hash: Hop.Health and VDCM.Reachable, the health, alarm count, root cause, affected-by and
// bit rate of every node, block and edge, the live splice state of a node and the live state of a group. What stays is
// who is connected to whom and who carries: stages and their redundancy, the HA group of a stage, hops with their device
// and leg and activity, lanes, blocks, the inputs and outputs with their role and activity, origins, edges with their
// activity and link, unresolved markers, the receivers omitted, the schema and the groups with their legs and the
// carrying leg. The hash therefore changes when the active leg changes and not when a health changes.
//
// The result is "t2:" followed by the hex SHA-256 of the canonical JSON of the projection.
func TopologyHash(g Graph) (string, error) {
	c, err := topologyProjection(g)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return TopologyHashPrefix + hex.EncodeToString(sum[:]), nil
}

// IsTopologyHash reports whether a stored content hash was written by TopologyHash.
func IsTopologyHash(h string) bool { return strings.HasPrefix(h, TopologyHashPrefix) }

// topologyProjection is a deep copy of g with the live state zeroed. The caller's graph is not touched.
func topologyProjection(g Graph) (Graph, error) {
	raw, err := json.Marshal(g)
	if err != nil {
		return Graph{}, err
	}
	var c Graph
	if err := json.Unmarshal(raw, &c); err != nil {
		return Graph{}, err
	}
	for si := range c.Stages {
		for hi := range c.Stages[si].Hops {
			h := &c.Stages[si].Hops[hi]
			h.Health = ""
			h.VDCM.Reachable = false
			for _, ns := range [][]Node{h.Inputs, h.Outputs} {
				for i := range ns {
					n := &ns[i]
					n.Health, n.AlarmCount, n.RootCause, n.AffectedBy, n.Bitrate, n.Splice = "", 0, false, "", nil, nil
				}
			}
			for i := range h.Blocks {
				b := &h.Blocks[i]
				b.Health, b.AlarmCount, b.RootCause, b.AffectedBy = "", 0, false, ""
			}
			for i := range h.Groups {
				h.Groups[i].State = nil
			}
		}
	}
	for i := range c.Edges {
		c.Edges[i].Health, c.Edges[i].Bitrate = "", nil
	}
	return c, nil
}

// hashRule is the rule that makes the content hash of a stored version.
type hashRule int

const (
	ruleLegacy   hashRule = iota // Hash: the whole graph
	ruleTopology                 // TopologyHash: topology and active legs
)

// ruleOfHash says which rule wrote a stored content hash.
func ruleOfHash(h string) hashRule {
	if IsTopologyHash(h) {
		return ruleTopology
	}
	return ruleLegacy
}

// hashBy is the content hash of g under the rule.
func hashBy(r hashRule, g Graph) (string, error) {
	if r == ruleTopology {
		return TopologyHash(g)
	}
	return Hash(g)
}
