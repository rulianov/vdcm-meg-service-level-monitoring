package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// failingSessions is a store whose session lookup fails with err (a cancelled context, or the database down).
type failingSessions struct {
	*memStore
	err error
}

func (f failingSessions) SessionByID(context.Context, string) (*Session, *User, error) {
	return nil, nil, f.err
}

func requireWithLog(t *testing.T, ctx context.Context, err error) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var logs bytes.Buffer
	svc := NewService(failingSessions{newMemStore(), err}, clock.NewFake(time.Date(2026, 11, 23, 16, 0, 0, 0, time.UTC)), Config{},
		slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	h := svc.Require(RoleViewer, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	r := httptest.NewRequest("GET", "/api/v1/test/viewer", nil).WithContext(ctx)
	r.AddCookie(&http.Cookie{Name: "vm_session", Value: "some-session"})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec, logs.String()
}

// A request the browser cancelled while its session was read is not a failure: it logs at debug, never at error.
func TestCancelledRequestIsNotLoggedAsError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, logs := requireWithLog(t, ctx, ctx.Err())
	if strings.Contains(logs, "level=ERROR") {
		t.Fatalf("a cancelled request logged an error:\n%s", logs)
	}
	if !strings.Contains(logs, "level=DEBUG") || !strings.Contains(logs, "the client went away") {
		t.Fatalf("want a debug line for the cancelled request, got:\n%s", logs)
	}
}

// A real failure to read the session (the database down) still logs an error and answers 500.
func TestSessionReadFailureStillLogsError(t *testing.T) {
	rec, logs := requireWithLog(t, context.Background(), errors.New("connection refused"))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status %d, want 500", rec.Code)
	}
	if !strings.Contains(logs, "level=ERROR") || !strings.Contains(logs, "connection refused") {
		t.Fatalf("want an error line, got:\n%s", logs)
	}
}

// A context error that is not the caller leaving (a deadline: the database too slow) is a real failure.
func TestDeadlineStillLogsError(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	rec, logs := requireWithLog(t, ctx, ctx.Err())
	if rec.Code != http.StatusInternalServerError || !strings.Contains(logs, "level=ERROR") {
		t.Fatalf("status %d, logs:\n%s", rec.Code, logs)
	}
}
