// Package alarm turns the raw alarms of vDCMs into the monitor's alarm state:
// identity, raise and clear, binding to entities and classification
// (docs/ARCHITECTURE.md §8).
package alarm

import (
	"strings"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Category groups alarms for policy and display.
type Category string

const (
	CatLoss       Category = "loss"
	CatETR290P1   Category = "etr290_p1"
	CatETR290P2   Category = "etr290_p2"
	CatETR290P3   Category = "etr290_p3"
	CatAV         Category = "av"
	CatRedundancy Category = "redundancy"
	CatEquipment  Category = "equipment"
	CatCA         Category = "ca"
	CatPackager   Category = "packager"
	CatTiming     Category = "timing"
	CatLicence    Category = "licence"
	CatOther      Category = "other"
)

// Severity is the monitor's severity scale (ITU-T X.733 like).
type Severity string

const (
	SevCritical Severity = "critical"
	SevMajor    Severity = "major"
	SevMinor    Severity = "minor"
	SevWarning  Severity = "warning"
	SevInfo     Severity = "info"
)

// Classification is the monitor's view of an alarm kind.
type Classification struct {
	Category Category
	Severity Severity
	// ServiceAffecting alarms put a service in ALARM; the others are quality or
	// risk signals (docs/ARCHITECTURE.md §8.2).
	ServiceAffecting bool
}

type entry struct {
	cat Category
	svc bool
}

// byTypeID maps vDCM alarm IDs (alarmID in AlarmSettings, typeID in alarm
// identification) to a category. The IDs are those of the lab devices.
var byTypeID = map[int]entry{
	// loss
	55: {CatLoss, true}, 7: {CatLoss, true}, 28: {CatLoss, true}, 899: {CatLoss, true}, 73: {CatLoss, true},
	131: {CatLoss, true}, 844: {CatLoss, true}, 945: {CatLoss, true}, 946: {CatLoss, true},
	// ETR 290
	2: {CatETR290P1, true}, 3: {CatETR290P1, true}, 34: {CatETR290P1, true}, 35: {CatETR290P1, true}, 9: {CatETR290P1, true},
	929: {CatETR290P2, false}, 933: {CatETR290P2, false}, 934: {CatETR290P2, false}, 800: {CatETR290P2, false}, 75: {CatETR290P2, false},
	32: {CatETR290P3, false},
	// audio and video
	558: {CatAV, true}, 924: {CatAV, true}, 561: {CatAV, true}, 110: {CatAV, true}, 94: {CatAV, true}, 37: {CatAV, true},
	// redundancy
	74: {CatRedundancy, false}, 77: {CatRedundancy, false}, 117: {CatRedundancy, false}, 135: {CatRedundancy, false},
	971: {CatRedundancy, false}, 972: {CatRedundancy, false}, 84: {CatRedundancy, false}, 993: {CatRedundancy, false},
	// equipment
	4: {CatEquipment, true}, 938: {CatEquipment, true}, 39: {CatEquipment, true}, 40: {CatEquipment, true}, 32777: {CatEquipment, false},
	// conditional access
	26: {CatCA, false}, 17: {CatCA, false}, 994: {CatCA, false}, 822: {CatCA, false},
	// packager and timing
	871: {CatPackager, true}, 866: {CatPackager, true}, 889: {CatPackager, true}, 864: {CatPackager, true},
	858: {CatTiming, true}, 859: {CatTiming, true}, 779: {CatTiming, true},
	// licence
	847: {CatLicence, false}, 846: {CatLicence, false},
}

var severityByCategory = map[Category]Severity{
	CatLoss: SevCritical, CatETR290P1: SevMajor, CatETR290P2: SevMinor, CatETR290P3: SevWarning,
	CatAV: SevMajor, CatRedundancy: SevWarning, CatEquipment: SevMajor, CatCA: SevMinor,
	CatPackager: SevMajor, CatTiming: SevMajor, CatLicence: SevWarning,
}

// FromVDCMSeverity maps a vDCM severity word to the monitor's.
func FromVDCMSeverity(s string) Severity {
	switch strings.ToLower(s) {
	case "critical":
		return SevCritical
	case "major":
		return SevMajor
	case "minor":
		return SevMinor
	case "warning", "indeterminate":
		return SevWarning
	default:
		return SevInfo
	}
}

// Classify returns the default classification of an alarm. IDs are matched
// first, then names (alarm IDs can change between releases). Unknown alarms
// keep the severity the vDCM reports and are not service-affecting.
//
// With UseCatalogueV2 on, the catalogue v2 decides (catalogue.go ClassifyV2:
// keyed by (app, id), the device's severity, the packager name rule capped at
// that severity). With it off, which is the default, this is classifyV1 and
// nothing has changed.
func Classify(a vdcm.RawAlarm) Classification {
	if UseCatalogueV2.Load() {
		return ClassifyV2(a)
	}
	return classifyV1(a)
}

// classifyV1 is the classification before the catalogue v2: by alarm ID, then
// by name.
func classifyV1(a vdcm.RawAlarm) Classification {
	if e, ok := byTypeID[a.TypeID]; ok {
		return Classification{Category: e.cat, Severity: severityByCategory[e.cat], ServiceAffecting: e.svc}
	}
	name := strings.ToLower(a.Text)
	switch {
	case strings.HasPrefix(name, "packager "):
		return Classification{CatPackager, severityByCategory[CatPackager], true}
	case name == "no pcr present":
		return Classification{CatTiming, severityByCategory[CatTiming], true}
	case strings.Contains(name, "loss") && strings.Contains(name, "ts"):
		return Classification{CatLoss, SevCritical, true}
	}
	return Classification{Category: CatOther, Severity: FromVDCMSeverity(a.Severity)}
}
