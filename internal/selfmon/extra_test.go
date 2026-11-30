package selfmon

import (
	"context"
	"testing"
	"time"
)

// Issues that other packages contribute (the disk space) count towards the status, and are read without the database.
func TestExtraIssuesCountTowardsTheStatus(t *testing.T) {
	r := newRig()
	r.healthy()
	r.clk.Advance(5 * time.Second)
	r.dbErr = nil
	var extra []Issue
	r.svc.Extra = func(context.Context) []Issue { return extra }

	extra = []Issue{{Code: "disk_space_low", Severity: SeverityWarning, Message: "Disk space is running low."}}
	if rep := r.svc.Report(context.Background()); rep.Status != StatusDegraded || len(rep.Issues) != 1 || rep.Issues[0].Code != "disk_space_low" {
		t.Fatalf("a warning: %s %+v", rep.Status, rep.Issues)
	}
	extra = []Issue{{Code: "disk_space_critical", Severity: SeverityCritical, Message: "The disk is almost full."}}
	if rep := r.svc.Report(context.Background()); rep.Status != StatusCritical {
		t.Fatalf("critical: %s %+v", rep.Status, rep.Issues)
	}
	// And the banner's summary carries it.
	if sum := r.svc.Summary(context.Background()); sum.Status != StatusCritical || len(sum.Issues) != 1 {
		t.Fatalf("%+v", sum)
	}
	// The database being down does not stop the disk issue from being reported.
	r.dbErr = context.DeadlineExceeded
	rep := r.svc.Report(context.Background())
	codes := map[string]bool{}
	for _, i := range rep.Issues {
		codes[i.Code] = true
	}
	if !codes["database_down"] || !codes["disk_space_critical"] {
		t.Fatalf("%+v", rep.Issues)
	}
}
