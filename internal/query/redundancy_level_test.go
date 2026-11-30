package query

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"vdcm-monitor/internal/path"
)

type failingProtections struct{ err error }

func (f failingProtections) Protections(context.Context, []string) (map[string]*path.ProtectionView, error) {
	return nil, f.err
}

func protectionLogs(t *testing.T, ctx context.Context, err error) string {
	t.Helper()
	var logs bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(prev)
	(&Handlers{Paths: failingProtections{err}}).withProtection(ctx, []serviceSummary{{ID: "s1"}})
	return logs.String()
}

// The protection read of a request the browser cancelled logs at debug; a real failure stays a warning.
func TestProtectionReadLevel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if logs := protectionLogs(t, ctx, ctx.Err()); !strings.Contains(logs, "level=DEBUG") || strings.Contains(logs, "level=WARN") {
		t.Errorf("cancelled request:\n%s", logs)
	}
	if logs := protectionLogs(t, context.Background(), errors.New("connection refused")); !strings.Contains(logs, "level=WARN") {
		t.Errorf("real failure:\n%s", logs)
	}
}
