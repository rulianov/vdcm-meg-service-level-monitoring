package service

import (
	"strings"
	"testing"
)

func TestAlarmHealth(t *testing.T) {
	for _, tc := range []struct{ cat, sev, want string }{
		{"loss", "critical", HealthAlarm},
		{"etr290_p1", "major", HealthAlarm},
		{"loss", "minor", HealthWarning},
		{"etr290_p2", "major", HealthWarning}, // quality only warns
		{"redundancy", "critical", HealthWarning},
		{"other", "info", HealthOK},
		{"loss", "info", HealthOK},
	} {
		if got := AlarmHealth(tc.cat, tc.sev); got != tc.want {
			t.Errorf("AlarmHealth(%s,%s) = %s, want %s", tc.cat, tc.sev, got, tc.want)
		}
	}
}

// The Go rule and the SQL rule of HealthUpdater must name the same categories.
func TestAffectingCategoriesMatchSQL(t *testing.T) {
	all := []string{"loss", "etr290_p1", "etr290_p2", "etr290_p3", "av", "redundancy", "equipment", "ca", "packager", "timing", "licence", "other"}
	for _, c := range all {
		inSQL := strings.Contains(serviceAffectingCategories, "'"+c+"'")
		if inSQL != IsServiceAffecting(c) {
			t.Errorf("category %s: SQL %v, Go %v", c, inSQL, IsServiceAffecting(c))
		}
	}
}
