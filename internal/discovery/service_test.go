package discovery

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// A discovery whose only change is an entity marked missing is no change of the topology and writes no event, so the log
// is where a flapping inventory shows: info level with the count. A quiet discovery stays at debug level.
func TestMarkedMissingIsLoggedAtInfoLevel(t *testing.T) {
	var buf bytes.Buffer
	s := &Service{Log: slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))}

	s.logFinished(context.Background(), "vdcm-1", Result{Unchanged: 5}, time.Second)
	if buf.Len() != 0 {
		t.Fatalf("a quiet discovery is logged at debug level only: %q", buf.String())
	}
	res := Result{MarkedMissing: 2, Unchanged: 5}
	if res.Changed() {
		t.Fatal("marking an entity missing is no change of the topology")
	}
	s.logFinished(context.Background(), "vdcm-1", res, time.Second)
	out := buf.String()
	if strings.Count(out, "\n") != 1 || !strings.Contains(out, "level=INFO") || !strings.Contains(out, "vdcm=vdcm-1") || !strings.Contains(out, "marked_missing=2") {
		t.Fatalf("one info line with the vDCM and the count: %q", out)
	}
	buf.Reset()
	s.logFinished(context.Background(), "vdcm-1", Result{Removed: 1, EdgesRemoved: 2}, time.Second)
	if out := buf.String(); strings.Count(out, "\n") != 1 || !strings.Contains(out, "marked_missing=0") || !strings.Contains(out, "edges_removed=2") {
		t.Fatalf("a change is one info line: %q", out)
	}
}
