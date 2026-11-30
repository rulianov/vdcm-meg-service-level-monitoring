//go:build load

package load

import (
	"fmt"
	"math"
	"math/rand"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/alarm"
)

// alarmType is one alarm the generator raises. kinds limits the entities it can sit on (nil: any).
type alarmType struct {
	id       int
	name     string
	weight   int
	kinds    []vdcm.Kind
	roles    []string // device roles
	vdcmWide bool     // a node alarm that belongs to the vDCM, not to an entity
}

var alarmTypes = []alarmType{
	{id: 3, name: "CC Error", weight: 25},
	{id: 9, name: "PID Error", weight: 12},
	{id: 34, name: "PAT Error", weight: 5},
	{id: 35, name: "PMT Error", weight: 5},
	{id: 2, name: "Sync Byte Error", weight: 3},
	{id: 929, name: "Transport Error", weight: 8},
	{id: 933, name: "PTS Error", weight: 4},
	{id: 32, name: "Unreferenced Pid Error", weight: 4},
	{id: 55, name: "TS Loss", weight: 8, kinds: []vdcm.Kind{vdcm.KindSource, vdcm.KindOutputTS}},
	{id: 28, name: "Service Loss", weight: 4, kinds: []vdcm.Kind{vdcm.KindInputService, vdcm.KindOutputService}},
	{id: 131, name: "Output Loss", weight: 3, kinds: []vdcm.Kind{vdcm.KindOutputTS, vdcm.KindOutputService}},
	{id: 558, name: "Audio Loss", weight: 4, kinds: []vdcm.Kind{vdcm.KindInputService, vdcm.KindOutputService, vdcm.KindProfile}},
	{id: 94, name: "Video Freeze", weight: 3, kinds: []vdcm.Kind{vdcm.KindInputService, vdcm.KindOutputService, vdcm.KindProfile}},
	{id: 74, name: "Input In Backup", weight: 3, kinds: []vdcm.Kind{vdcm.KindSource}},
	{id: 871, name: "Packager Segment Error", weight: 3, kinds: []vdcm.Kind{vdcm.KindOutputTS}, roles: []string{"packager"}},
	{id: 858, name: "No PCR Present", weight: 2, kinds: []vdcm.Kind{vdcm.KindSource, vdcm.KindInputService}},
	{id: 4, name: "Board Failure", weight: 1, vdcmWide: true},
	{id: 847, name: "Licence Expiring", weight: 1, vdcmWide: true},
}

var totalWeight = func() (n int) {
	for _, t := range alarmTypes {
		n += t.weight
	}
	return
}()

// Subject is an alarm-capable entity with its database id.
type Subject struct {
	Dev      *Device
	B        Bindable
	EntityID string
}

// Stream draws alarms from a seeded generator. Subjects are drawn with a heavy skew (a few noisy sources produce
// most alarms), durations are log-normal around 90 s, 4 % of the alarms are part of a flapping run.
type Stream struct {
	r        *rand.Rand
	subjects []Subject
	byDev    map[int][]Subject
}

// NewStream builds a stream over the given subjects. The subject order is shuffled once from the seed so that the
// noisy ones are not all on the first device.
func NewStream(seed int64, subjects []Subject) *Stream {
	s := &Stream{r: rand.New(rand.NewSource(seed)), byDev: map[int][]Subject{}}
	s.subjects = append([]Subject(nil), subjects...)
	s.r.Shuffle(len(s.subjects), func(i, j int) { s.subjects[i], s.subjects[j] = s.subjects[j], s.subjects[i] })
	for _, sj := range s.subjects {
		s.byDev[sj.Dev.Index] = append(s.byDev[sj.Dev.Index], sj)
	}
	return s
}

func (s *Stream) pickSubject() Subject {
	i := int(float64(len(s.subjects)) * math.Pow(s.r.Float64(), 2.5))
	return s.subjects[i]
}

func (s *Stream) pickType(sj Subject) alarmType {
	for {
		n := s.r.Intn(totalWeight)
		var t alarmType
		for _, c := range alarmTypes {
			if n < c.weight {
				t = c
				break
			}
			n -= c.weight
		}
		if t.kinds != nil {
			ok := false
			for _, k := range t.kinds {
				ok = ok || k == sj.B.Kind
			}
			if !ok {
				continue
			}
		}
		if t.roles != nil {
			ok := false
			for _, r := range t.roles {
				ok = ok || r == sj.Dev.Role
			}
			if !ok {
				continue
			}
		}
		return t
	}
}

// Occurrence is one alarm raise with its clear.
type Occurrence struct {
	Subject  Subject
	Raw      vdcm.RawAlarm // the raise; Clear() gives the matching clear
	Type     alarmType
	Open     time.Time
	Duration time.Duration
	// Storm marks the occurrences of an alarm storm; Group numbers them (0: none).
	Storm bool
	Group int
}

// Clear returns the vDCM message that closes the occurrence.
func (o Occurrence) Clear() vdcm.RawAlarm {
	c := o.Raw
	c.Severity, c.Status = "Cleared", "Closed"
	return c
}

func deviceTime(t time.Time, tzOffset int) string {
	return t.Add(time.Duration(tzOffset) * time.Second).UTC().Format("2006/01/02 15:04:05")
}

// TZ returns the offset the generator gave the device.
func TZ(d *Device) int {
	return []int{0, 3600, -18000, 7200, 19800}[d.Index%5]
}

func (s *Stream) raw(sj Subject, t alarmType, at time.Time) vdcm.RawAlarm {
	a := vdcm.RawAlarm{App: "XGRESS", Text: t.name, TypeID: t.id, Status: "Open", Severity: "Major", Port: 65535, TSRef: 4294967295, Sub1: 65535, Sub2: 65535,
		DeviceTime: deviceTime(at, TZ(sj.Dev))}
	if t.vdcmWide {
		a.App = "Node"
		a.Board, a.Severity = 0, "Minor"
		a.Subject = "Node " + sj.Dev.Name
		a.Raw = []byte(fmt.Sprintf(`{"text":%q,"number":0}`, t.name))
		return a
	}
	a.Board, a.Port, a.TSRef, a.Sub1 = sj.B.Board, sj.B.Port, sj.B.TSRef, sj.B.Sub1
	if t.id == 3 || t.id == 9 || t.id == 929 || t.id == 933 || t.id == 32 { // PID-level alarms carry the PID
		a.Sub2 = 32 + s.r.Intn(4000)
		a.Detail = map[string][]string{"TS": {"0.0.0.0" + sj.B.MetricTS}, "PID": {fmt.Sprint(a.Sub2)}}
	} else {
		a.Detail = map[string][]string{"TS": {"0.0.0.0" + sj.B.MetricTS}}
	}
	a.Subject = fmt.Sprintf("Board %d, Port %d, TS 0.0.0.0%s", a.Board, a.Port, sj.B.MetricTS)
	a.Raw = []byte(fmt.Sprintf(`{"text":%q,"subject":%q,"severity":"Major","identification":{"typeID":%d,"boardNr":%d,"portNr":%d,"tsRef":%d,"subID1":%d,"subID2":%d},"measureDetail":"TS=0.0.0.0%s=;"}`,
		t.name, a.Subject, a.TypeID, a.Board, a.Port, a.TSRef, a.Sub1, a.Sub2, sj.B.MetricTS))
	return a
}

// duration draws a log-normal alarm duration: median 90 s, a long tail to hours.
func (s *Stream) duration() time.Duration {
	d := time.Duration(90*math.Exp(s.r.NormFloat64()*1.4)) * time.Second
	if d < 2*time.Second {
		d = 2 * time.Second
	}
	if d > 12*time.Hour {
		d = 12 * time.Hour
	}
	return d
}

// Day draws the n occurrences of one day starting at `from`: background alarms spread over the day plus
// three alarm storms (300 alarms in two minutes on one vDCM, the scale of TEST_PLAN profile 2), flapping runs
// among the background ones. The total is exactly n.
func (s *Stream) Day(from time.Time, n int) []Occurrence {
	const stormSize = 300
	var out []Occurrence
	group := 0
	storms := 3
	if n < storms*stormSize*3 {
		storms = 0
	}
	for k := 0; k < storms; k++ {
		group++
		at := from.Add(time.Duration(s.r.Intn(86000-300)) * time.Second)
		dev := s.r.Intn(len(s.byDev))
		var pool []Subject
		for i := 0; len(pool) == 0; i++ {
			pool = s.byDev[(dev+i)%len(s.byDev)]
		}
		for i := 0; i < stormSize; i++ {
			sj := pool[s.r.Intn(len(pool))]
			t := s.pickType(sj)
			open := at.Add(time.Duration(s.r.Intn(120)) * time.Second)
			out = append(out, Occurrence{Subject: sj, Raw: s.raw(sj, t, open), Type: t, Open: open, Duration: 5*time.Minute + time.Duration(s.r.Intn(600))*time.Second, Storm: true, Group: group})
		}
	}
	for len(out) < n {
		sj := s.pickSubject()
		t := s.pickType(sj)
		open := from.Add(time.Duration(s.r.Int63n(int64(86400 * time.Second))))
		runs := 1
		if s.r.Intn(100) < 4 { // flapping run: 6-20 short occurrences within ten minutes
			runs = 6 + s.r.Intn(15)
		}
		for i := 0; i < runs && len(out) < n; i++ {
			dur := s.duration()
			if runs > 1 {
				dur = time.Duration(5+s.r.Intn(40)) * time.Second
			}
			out = append(out, Occurrence{Subject: sj, Raw: s.raw(sj, t, open), Type: t, Open: open, Duration: dur})
			open = open.Add(dur + time.Duration(10+s.r.Intn(30))*time.Second)
		}
	}
	return out
}

// Classify gives the category and severity the monitor assigns to the occurrence.
func (o Occurrence) Classify() alarm.Classification { return alarm.Classify(o.Raw) }
