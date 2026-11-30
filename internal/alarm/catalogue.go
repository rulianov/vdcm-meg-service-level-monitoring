// Owner: WP10 (docs/REDUNDANCY_DELTAS.md 2.10 and 4.1). The catalogue v2 of alarm classes, keyed by (app, id). The table
// itself is in catalogue_table.go. Everything here is behind UseCatalogueV2: with it false, Classify is the v1
// classification of policy.go, byte for byte.
package alarm

import (
	"strings"
	"sync/atomic"

	"vdcm-monitor/internal/adapter/vdcm"
)

// UseCatalogueV2 is the switch of the catalogue v2. The wiring sets it from appsettings.RedundancyModel.CatalogueV2
// every 5 s; false (the default) keeps the v1 classification.
var UseCatalogueV2 atomic.Bool

// NormaliseApp maps the spelling of RawAlarm.App to XGRESS, VMFP or Node (any case); "" for an app the catalogue does
// not know (and for an alarm that carries none, as the monitor's own callers sometimes build).
func NormaliseApp(app string) string {
	switch strings.ToLower(strings.TrimSpace(app)) {
	case "xgress":
		return appXgress
	case "vmfp":
		return appVMFP
	case "node":
		return appNode
	}
	return ""
}

// alarmKey is the key of the catalogue: ids are not unique across apps (994).
type alarmKey struct {
	app string
	id  int
}

// v2Entry is one resolved row of the table for one alarm kind.
type v2Entry struct {
	cat           Category
	svc           bool
	merge, splice bool
	// pin is true for every row of category other: no blanket rule promotes it.
	pin    bool
	reason string
}

var (
	byKey = map[alarmKey]v2Entry{}
	// byID answers a lookup without an app: only for ids whose entries agree in every app that lists them.
	byID = map[int]v2Entry{}
)

func init() {
	perID := map[int][]v2Entry{}
	for _, r := range catalogueTable {
		e := v2Entry{cat: r.cat, svc: r.svc, merge: r.merge, splice: r.splice, pin: r.cat == CatOther, reason: r.why}
		for _, a := range r.apps {
			for _, id := range r.ids {
				k := alarmKey{a, id}
				if _, dup := byKey[k]; dup {
					panic("alarm: catalogue v2 table lists " + a + " twice")
				}
				byKey[k] = e
				perID[id] = append(perID[id], e)
			}
		}
	}
	for id, es := range perID {
		agree := !ambiguousIDs[id]
		for _, e := range es[1:] {
			if e.cat != es[0].cat || e.svc != es[0].svc || e.merge != es[0].merge || e.splice != es[0].splice {
				agree = false
			}
		}
		if agree {
			byID[id] = es[0]
		}
	}
}

// lookupV2 finds the entry of an alarm kind: by (app, id) when the app is known, else by id alone when every app
// agrees on it.
func lookupV2(app string, id int) (v2Entry, bool) {
	if a := NormaliseApp(app); a != "" {
		e, ok := byKey[alarmKey{a, id}]
		return e, ok
	}
	e, ok := byID[id]
	return e, ok
}

// CatalogueV2Entry returns the catalogue v2 classification of the alarm kind (app, id) (docs/REDUNDANCY_DELTAS.md 2.10
// and 4.1; named V2 because overrides.go already declares type CatalogueEntry for the built-in alarm kinds). Only the
// table of catalogue_table.go is asked: an id of the v1 table, the packager name rule and the fallbacks are not
// entries (ClassifyV2 applies them). The severity of the result is empty: every entry takes the severity the device
// reports for the alarm. An unknown app (or none) matches only an id on which every app agrees, never 994.
func CatalogueV2Entry(app string, id int) (Classification, bool) {
	e, ok := lookupV2(app, id)
	if !ok {
		return Classification{}, false
	}
	return Classification{Category: e.cat, ServiceAffecting: e.svc}, true
}

// IsMergeLoss says that the alarm (app, id) is a hitless-merge loss alarm: at least one stream of the merge is not
// received (Xgress and vMFP 795, Xgress 1026 and 1028). It does not depend on UseCatalogueV2: it only names an alarm.
func IsMergeLoss(app string, id int) bool {
	e, ok := lookupV2(app, id)
	return ok && e.merge
}

// IsSpliceAlarm says that the alarm (app, id) is a splice or SCTE alarm (Xgress 137, 256, 547, 910, 838, 57; vMFP
// 940, 978, 979; Node 806). It does not depend on UseCatalogueV2.
func IsSpliceAlarm(app string, id int) bool {
	e, ok := lookupV2(app, id)
	return ok && e.splice
}

// v2Source says which rule of ClassifyV2 decided; the golden test and the coverage test read it.
type v2Source string

const (
	srcKey      v2Source = "table"    // an (app, id) row of catalogue_table.go
	srcV1ID     v2Source = "v1 id"    // the v1 table by id (unchanged)
	srcPackager v2Source = "packager" // the packager name prefix rule
	srcName     v2Source = "name"     // the other name rules of v1 (no pcr present, loss and ts)
	srcDevice   v2Source = "device"   // the device's own severity, category other
)

// ClassifyV2 is the classification of the catalogue v2, whatever UseCatalogueV2 says. Lookup order (docs/
// REDUNDANCY_DELTAS.md 4.1): (app, id); the v1 table by id for ids that are not ambiguous; the name rules; the
// device severity.
func ClassifyV2(a vdcm.RawAlarm) Classification {
	cl, _ := classifyV2(a)
	return cl
}

func classifyV2(a vdcm.RawAlarm) (Classification, v2Source) {
	if e, ok := lookupV2(a.App, a.TypeID); ok {
		cl := Classification{Category: e.cat, Severity: deviceSeverity(a, e), ServiceAffecting: e.svc}
		return promoteOther(cl, e.pin, OtherMajorIsServiceAffecting), srcKey
	}
	if !ambiguousIDs[a.TypeID] {
		if e, ok := byTypeID[a.TypeID]; ok {
			return Classification{Category: e.cat, Severity: severityByCategory[e.cat], ServiceAffecting: e.svc}, srcV1ID
		}
	}
	name := strings.ToLower(a.Text)
	switch {
	case strings.HasPrefix(name, "packager "):
		return packagerV2(a), srcPackager
	case name == "no pcr present":
		return Classification{CatTiming, severityByCategory[CatTiming], true}, srcName
	case strings.Contains(name, "loss") && strings.Contains(name, "ts"):
		return Classification{CatLoss, SevCritical, true}, srcName
	}
	cl := Classification{Category: CatOther, Severity: FromVDCMSeverity(a.Severity)}
	return promoteOther(cl, false, OtherMajorIsServiceAffecting), srcDevice
}

// packagerV2 is the packager name prefix rule of v2: the severity is the device's own, and the alarm is
// service-affecting only when the device says Major or Critical (a Warning, Minor or Information packager alarm,
// like 970 Key Server Did Not Provide IV, is neither). A device that gives no usable severity keeps the v1 result
// (major, service-affecting).
func packagerV2(a vdcm.RawAlarm) Classification {
	if !hasDeviceSeverity(a) {
		return Classification{CatPackager, severityByCategory[CatPackager], true}
	}
	sev := FromVDCMSeverity(a.Severity)
	return Classification{CatPackager, sev, sev == SevMajor || sev == SevCritical}
}

// promoteOther applies the blanket rule of the owner's switch OtherMajorIsServiceAffecting to a classification of
// category other that is not pinned. It is a function of the flag so that the rule is tested while the constant is
// false.
func promoteOther(cl Classification, pinned, blanket bool) Classification {
	if blanket && !pinned && cl.Category == CatOther && (cl.Severity == SevMajor || cl.Severity == SevCritical) {
		cl.ServiceAffecting = true
	}
	return cl
}

// hasDeviceSeverity says that the alarm carries a severity the monitor can use: a clear message ("Cleared") or an
// alarm built without one has none.
func hasDeviceSeverity(a vdcm.RawAlarm) bool {
	s := strings.ToLower(strings.TrimSpace(a.Severity))
	return s != "" && s != "cleared"
}

// deviceSeverity is the severity of an entry: the device's own; when the device gives none, a service-affecting
// entry is major and any other keeps the category default (info for other, as the v1 fallback does).
func deviceSeverity(a vdcm.RawAlarm, e v2Entry) Severity {
	if hasDeviceSeverity(a) {
		return FromVDCMSeverity(a.Severity)
	}
	if e.svc {
		return SevMajor
	}
	if s, ok := severityByCategory[e.cat]; ok {
		return s
	}
	return SevInfo
}
