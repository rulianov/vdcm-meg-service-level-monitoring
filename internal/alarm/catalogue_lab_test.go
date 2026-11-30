package alarm

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"vdcm-monitor/internal/adapter/vdcm"
)

// The lab catalogue: the AlarmSettings of Node, Xgress and vMFP of the five lab vDCMs (reference/captures). It is
// the source of every (app, id) pair, its name and its severity.

const labCapturesDir = "../../reference/captures"

// labPair is one alarm kind of the lab catalogue, merged over the five devices.
type labPair struct {
	App, Name string
	ID        int
	// Severity is the most severe the devices report for the alarm (they differ for 945 and 946).
	Severity string
	// Devices counts the devices that list it, NB those that have it enabled and northbound.
	Devices, NB int
}

var labFiles = map[string]string{"Node": "Node", "Xgress": "XGRESS", "vMFP": "VMFP"}

var severityRank = map[string]int{"Critical": 5, "Major": 4, "Minor": 3, "Warning": 2, "Information": 1}

// labCatalogue reads the captures, or skips the test when they are absent.
func labCatalogue(t testing.TB) []labPair {
	t.Helper()
	dirs, _ := filepath.Glob(filepath.Join(labCapturesDir, "*"))
	merged := map[alarmKey]*labPair{}
	for _, d := range dirs {
		for file, app := range labFiles {
			body, err := os.ReadFile(filepath.Join(d, "api_v2_AlarmSettings_"+file+".json"))
			if err != nil {
				continue
			}
			var doc struct {
				Alarms []struct {
					ID               int    `json:"alarmID"`
					Name             string `json:"alarmName"`
					Enable           bool   `json:"enable"`
					EnableNorthbound bool   `json:"enableNorthbound"`
					Severity         string `json:"severity"`
				} `json:"alarms"`
			}
			if err := json.Unmarshal(body, &doc); err != nil {
				t.Fatalf("%s: %v", d, err)
			}
			for _, a := range doc.Alarms {
				k := alarmKey{app, a.ID}
				p := merged[k]
				if p == nil {
					p = &labPair{App: app, ID: a.ID, Name: a.Name, Severity: a.Severity}
					merged[k] = p
				}
				p.Devices++
				if a.Enable && a.EnableNorthbound {
					p.NB++
				}
				if severityRank[a.Severity] > severityRank[p.Severity] {
					p.Severity = a.Severity
				}
			}
		}
	}
	if len(merged) == 0 {
		t.Skip("lab captures not available")
	}
	out := make([]labPair, 0, len(merged))
	for _, p := range merged {
		out = append(out, *p)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].App != out[j].App {
			return out[i].App < out[j].App
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// raw builds the alarm of a lab pair as the device raises it.
func (p labPair) raw() vdcm.RawAlarm {
	return vdcm.RawAlarm{App: p.App, TypeID: p.ID, Text: p.Name, Severity: p.Severity}
}
