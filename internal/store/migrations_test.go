package store

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// These checks need no database: they guard the structure of the migrations.

func TestMigrationsHaveUpAndDown(t *testing.T) {
	files, err := fs.Glob(migrationsFS, "migrations/*.sql")
	if err != nil || len(files) == 0 {
		t.Fatalf("no migrations: %v", err)
	}
	for _, f := range files {
		b, _ := fs.ReadFile(migrationsFS, f)
		s := string(b)
		if !strings.Contains(s, "-- +goose Up") || !strings.Contains(s, "-- +goose Down") {
			t.Errorf("%s must have both Up and Down sections", f)
		}
	}
}

func TestEveryTableIsDroppedByDown(t *testing.T) {
	b, _ := fs.ReadFile(migrationsFS, "migrations/00001_baseline.sql")
	s := string(b)
	up, down, ok := strings.Cut(s, "-- +goose Down")
	if !ok {
		t.Fatal("no Down section")
	}
	created := regexp.MustCompile(`(?m)^CREATE TABLE (\w+)`).FindAllStringSubmatch(up, -1)
	if len(created) < 30 {
		t.Fatalf("expected the full baseline, found %d tables", len(created))
	}
	for _, m := range created {
		if strings.HasPrefix(m[1], "alarm_event_y") { // partitions are dropped with their parent
			continue
		}
		if !regexp.MustCompile(`\b` + m[1] + `\b`).MatchString(down) {
			t.Errorf("table %s is created but not dropped by Down", m[1])
		}
	}
}

func TestPartitionedTablesHaveTheirKeyInThePrimaryKey(t *testing.T) {
	b, _ := fs.ReadFile(migrationsFS, "migrations/00001_baseline.sql")
	// A partitioned table's primary key must include the partition column.
	for _, tc := range []struct{ table, col string }{
		{"audit_log", "at"}, {"alarm_event", "at"}, {"event", "at"},
		{"state_interval", "from_at"}, {"notification_delivery", "created_at"},
	} {
		re := regexp.MustCompile(`(?s)CREATE TABLE ` + tc.table + ` \(.*?PRIMARY KEY \(([^)]*)\)`)
		m := re.FindStringSubmatch(string(b))
		if m == nil || !strings.Contains(m[1], tc.col) {
			t.Errorf("%s: primary key %v must contain %s", tc.table, m, tc.col)
		}
	}
}
