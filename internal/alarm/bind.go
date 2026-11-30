package alarm

import (
	"context"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/adapter/vdcm"
)

// EntityRef is what binding needs to know about an entity.
type EntityRef struct {
	ID       string
	Kind     vdcm.Kind
	SwRef    string
	MetricTS string // the Prometheus TS label of the entity, if it has one
	// ServiceID is the service number inside its TS (attrs serviceId of an
	// input service, sid of an output service); empty for other kinds.
	ServiceID string
}

// Querier is what LoadEntityIndex needs; pgx.Tx and *pgxpool.Pool satisfy it.
type Querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// LoadEntityIndex reads the live entities of a vDCM.
func LoadEntityIndex(ctx context.Context, q Querier, vdcmID string) (*EntityIndex, error) {
	rows, err := q.Query(ctx, `SELECT id::text, kind, sw_ref, coalesce(attrs->>'metricTS',''),
		coalesce(attrs->>'serviceId', attrs->>'sid', '') FROM entity WHERE vdcm_id = $1::uuid AND removed_at IS NULL`, vdcmID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var es []EntityRef
	for rows.Next() {
		var e EntityRef
		var kind string
		if err := rows.Scan(&e.ID, &kind, &e.SwRef, &e.MetricTS, &e.ServiceID); err != nil {
			return nil, err
		}
		e.Kind = vdcm.Kind(kind)
		es = append(es, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return NewEntityIndex(es), nil
}

// EntityIndex finds the entities of one vDCM by sw_ref and by metric TS label.
type EntityIndex struct {
	bySwRef    map[string][]EntityRef
	byMetricTS map[string][]EntityRef
}

// NewEntityIndex indexes entities.
func NewEntityIndex(es []EntityRef) *EntityIndex {
	ix := &EntityIndex{bySwRef: map[string][]EntityRef{}, byMetricTS: map[string][]EntityRef{}}
	for _, e := range es {
		if e.SwRef != "" {
			ix.bySwRef[e.SwRef] = append(ix.bySwRef[e.SwRef], e)
		}
		if e.MetricTS != "" {
			ix.byMetricTS[e.MetricTS] = append(ix.byMetricTS[e.MetricTS], e)
		}
	}
	return ix
}

// How an alarm was bound.
const (
	BoundSwRef   = "sw_ref"
	BoundTS      = "ts"
	BoundVDCM    = "vdcm"
	BoundUnbound = "unbound"
)

// outputSide reports whether the alarm concerns the output of the device.
func outputSide(a vdcm.RawAlarm) bool {
	switch a.TypeID {
	case 131, 73, 844:
		return true
	}
	n := strings.ToLower(a.Text)
	return strings.Contains(n, "output") || strings.Contains(n, " out ") || strings.HasSuffix(n, " out loss")
}

func isOutputKind(k vdcm.Kind) bool {
	switch k {
	case vdcm.KindOutputTS, vdcm.KindOutputService, vdcm.KindOutputLTTS, vdcm.KindDecodeOutput, vdcm.KindPackager, vdcm.KindPackagerFormat:
		return true
	}
	return false
}

// pick chooses among candidates that share an sw_ref or a TS label, preferring
// the side of the device the alarm is about, then the more specific kind.
func pick(cands []EntityRef, a vdcm.RawAlarm) EntityRef {
	wantOut := outputSide(a)
	sort.SliceStable(cands, func(i, j int) bool {
		si, sj := isOutputKind(cands[i].Kind) == wantOut, isOutputKind(cands[j].Kind) == wantOut
		if si != sj {
			return si
		}
		return kindRank(cands[i].Kind) < kindRank(cands[j].Kind)
	})
	return cands[0]
}

func kindRank(k vdcm.Kind) int {
	switch k {
	case vdcm.KindInputService, vdcm.KindOutputService, vdcm.KindProfile:
		return 0 // service-level alarms (subID1 set) name a service
	case vdcm.KindProcessingService:
		return 1
	default:
		return 2
	}
}

// NormalizeTS turns the TS text of an alarm into the Prometheus TS label form:
// local streams ("0.0.0.0:25004", "127.0.0.1:26006") become ":25004".
func NormalizeTS(ts string) string {
	ts = strings.TrimSpace(ts)
	for _, p := range []string{"0.0.0.0", "127.0.0.1"} {
		if strings.HasPrefix(ts, p+":") {
			return ts[len(p):]
		}
	}
	return ts
}

// Bind finds the entity an alarm concerns. The sw_ref derived from the alarm's
// identification is exact (docs/OPEN_QUESTIONS.md V-7); the TS label is the
// fallback for alarms that carry none. ok is false when the alarm belongs to
// the vDCM as a whole (node alarms) or cannot be placed.
func (ix *EntityIndex) Bind(a vdcm.RawAlarm) (e EntityRef, how string) {
	if a.Board == 0 && a.TSRef == naTSRef {
		return EntityRef{}, BoundVDCM
	}
	if cands := ix.bySwRef[a.SwRef()]; len(cands) > 0 {
		return pick(append([]EntityRef(nil), cands...), a), BoundSwRef
	}
	ts := a.First("TS")
	if ts != "" {
		if cands := ix.byMetricTS[NormalizeTS(ts)]; len(cands) > 0 {
			return pick(append([]EntityRef(nil), cands...), a), BoundTS
		}
	}
	if a.TSRef == naTSRef && a.Sub1 == naSub {
		return EntityRef{}, BoundVDCM // port- or application-level alarm
	}
	return EntityRef{}, BoundUnbound
}

// BindGauge finds the entity a status gauge concerns: the TS label of
// vdcm_ts_status_gauge, plus the service ID of vdcm_service_status_gauge
// (empty for a TS-level gauge), on the input or the output side. A TS-level
// gauge binds to a source, an output TS or a loop-through TS, a service-level
// one to the input or output service of that number. ok is false when nothing
// matches, and the alarm then belongs to the vDCM.
func (ix *EntityIndex) BindGauge(ts, serviceID string, out bool) (e EntityRef, ok bool) {
	for _, c := range ix.byMetricTS[ts] {
		if !gaugeKind(c.Kind, serviceID != "", out) || (serviceID != "" && c.ServiceID != serviceID) {
			continue
		}
		if !ok || c.ID < e.ID { // several matches: the choice must not depend on load order
			e, ok = c, true
		}
	}
	return e, ok
}

func gaugeKind(k vdcm.Kind, service, out bool) bool {
	switch {
	case service && out:
		return k == vdcm.KindOutputService
	case service:
		return k == vdcm.KindInputService
	case out:
		return k == vdcm.KindOutputTS || k == vdcm.KindOutputLTTS
	default:
		return k == vdcm.KindSource
	}
}

const (
	naTSRef = 4294967295
	naSub   = 65535
)
