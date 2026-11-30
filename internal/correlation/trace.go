package correlation

import "sort"

// InputTrace records, for ONE input, how ComputeLinks reached its decision: the keys it looked at, every output that
// shares one, and what became of each (docs/ARCHITECTURE.md §7.3a, GET /correlation/explain). It is only filled when
// LinkInput.TraceInput names the input; the computation is the same, the trace is a by-product, never an input.
type InputTrace struct {
	// Keys are the effective keys of the input that take part in matching.
	Keys []TraceKey `json:"keys"`
	// Candidates are the outputs that share a key with the input, in entity ID order.
	Candidates []TraceCandidate `json:"candidates"`
	// Named are the sender addresses the input names (udp), after normalisation.
	Named []string `json:"named,omitempty"`
	// Resolution is "none" (no candidate: an origin or an external source), "loopback", "single", "legs", "ambiguous"
	// or "pinned"; "dropped" when candidates existed and none survived.
	Resolution string `json:"resolution"`
}

// TraceKey is one key of the input.
type TraceKey struct {
	Type       string  `json:"type"`
	Value      string  `json:"value"`
	Confidence float64 `json:"confidence"`
	// Skipped is "non_identifying" for a key held by too many entities (the rule's maxEndpoints).
	Skipped string `json:"skipped,omitempty"`
	Holders int    `json:"holders,omitempty"`
	// Forms say how the host of the key was turned into other addresses it is also matched under ("registered vdcm-x.example").
	Forms []string `json:"forms,omitempty"`
}

// TraceCandidate is an output that shares a key with the input and what became of it.
type TraceCandidate struct {
	Output  string   `json:"output"`
	VDCMID  string   `json:"vdcmId"`
	Matched []string `json:"matched"`
	// Fate: "kept" (a link was made), or why not: "same_device", "not_complementary" (SRT/RIST modes or stream IDs
	// do not pair), "rejected" (an operator decision), "label_only" (only a channel ID matches while another
	// candidate is backed by a protocol key), "sender_other" (the input names a sender and this candidate is not it),
	// "below_min_confidence", "other_group" (an operator pinned a candidate of another group).
	Fate       string      `json:"fate"`
	Confidence float64     `json:"confidence,omitempty"`
	Status     string      `json:"status,omitempty"`
	Sender     *SenderInfo `json:"sender,omitempty"`
}

type tracer struct {
	t     *InputTrace
	index map[string]int
}

func newTracer() *tracer {
	return &tracer{t: &InputTrace{Keys: []TraceKey{}, Candidates: []TraceCandidate{}}, index: map[string]int{}}
}

// cand returns the entry of an output, creating it.
func (tr *tracer) cand(out *Entity) *TraceCandidate {
	if tr == nil {
		return nil
	}
	i, ok := tr.index[out.ID]
	if !ok {
		i = len(tr.t.Candidates)
		tr.index[out.ID] = i
		tr.t.Candidates = append(tr.t.Candidates, TraceCandidate{Output: out.ID, VDCMID: out.VDCMID, Matched: []string{}})
	}
	return &tr.t.Candidates[i]
}

func (tr *tracer) matched(out *Entity, key string) {
	if c := tr.cand(out); c != nil && !contains(c.Matched, key) {
		c.Matched = append(c.Matched, key)
	}
}

func (tr *tracer) fate(out *Entity, fate string) {
	if c := tr.cand(out); c != nil {
		c.Fate = fate
	}
}

// fateOf sets the fate of a candidate by entity ID (the candidates the pipeline drops are known by pointer only
// later on).
func (tr *tracer) fateOf(id, fate string) {
	if tr == nil {
		return
	}
	if i, ok := tr.index[id]; ok {
		tr.t.Candidates[i].Fate = fate
	}
}

func (tr *tracer) finish(links []Link, res string) {
	if tr == nil {
		return
	}
	tr.t.Resolution = res
	for _, l := range links {
		if i, ok := tr.index[l.From]; ok {
			c := &tr.t.Candidates[i]
			c.Fate, c.Confidence, c.Status = "kept", l.Confidence, l.Status
			c.Sender = l.Explanation.Sender
		}
	}
	for i := range tr.t.Candidates {
		sort.Strings(tr.t.Candidates[i].Matched)
	}
	sort.Slice(tr.t.Candidates, func(a, b int) bool { return tr.t.Candidates[a].Output < tr.t.Candidates[b].Output })
}
