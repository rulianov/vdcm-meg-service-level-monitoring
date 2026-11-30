package path

import (
	"context"
	"log/slog"
	"testing"
	"time"
)

// A failed live read is a warning, except when the caller went away (the browser left the page): then it is debug.
func TestLiveReadLevel(t *testing.T) {
	if got := levelOf(context.Background()); got != slog.LevelWarn {
		t.Errorf("live request: %v, want WARN", got)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if got := levelOf(cancelled); got != slog.LevelDebug {
		t.Errorf("cancelled request: %v, want DEBUG", got)
	}
	late, cancel2 := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel2()
	if got := levelOf(late); got != slog.LevelWarn {
		t.Errorf("deadline passed: %v, want WARN (the database was too slow, a real failure)", got)
	}
}
