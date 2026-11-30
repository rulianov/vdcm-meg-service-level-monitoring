package vdcm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"
)

// The write path (docs/ARCHITECTURE.md §5.1, §5.12; docs/API_SPEC.md §7.1, §7.3).
//
// The monitor is read-only except for three documented PATCH calls: the alarm
// settings (enable and enableNorthbound of single alarms), the thumbnail
// switch and RestConfig.ApiMetricsMode (restconfig.go), plus the redundancy actions of actions.go (manual selection of the
// active input, output-service leg and processing-service leg). They live here, in a type of their own, so that no read path can
// reach them: Client has no mutating method, and Writer can send exactly the
// requests in writePermitted. A Writer is built from the privileged
// credential; the caller (internal/auditcfg) records the audit entries.

var (
	// ErrNoPrivilegedCredential is returned by NewWriter when the credential
	// is empty. The caller turns it into a refusal before any request is made.
	ErrNoPrivilegedCredential = errors.New("vdcm: no privileged credential")
	// ErrVerifyFailed means the device accepted a PATCH but the settings read
	// back afterwards are not what was written.
	ErrVerifyFailed = errors.New("vdcm: the device did not keep the written settings")
	// ErrInvalidChange rejects a change request before any request is sent.
	ErrInvalidChange = errors.New("vdcm: invalid settings change")
)

// WritePathPatterns documents the write allow-list for humans and tests: the
// three PATCH resources of API_SPEC §7.3.
var WritePathPatterns = []string{
	"/api/v2/AlarmSettings/{Node|Xgress|vMFP}",
	pathThumbnailCfg,
	pathRestConfig,
}

// writePermitted is the allow-list of everything a Writer may send besides the
// login POST and GETs: PATCH on exactly these resources, without a query.
func writePermitted(method, path string) bool {
	switch method {
	case http.MethodPatch:
		switch path {
		case pathAlarmSettingsNode, pathAlarmSettingsXgress, pathAlarmSettingsVMFP, pathThumbnailCfg, pathRestConfig, pathSourcesBackupWrite:
			return true
		}
	case http.MethodPut:
		// The redundancy actions (actions.go).
		return path == pathProcessingBulkActivate || outputActivatePath.MatchString(path)
	}
	return false
}

// AlarmSettingChange asks for new values of one alarm. A nil field is left alone.
type AlarmSettingChange struct {
	ID         int
	Enabled    *bool
	Northbound *bool
}

// AlarmChange is one alarm that was written, with the values before and the
// values read back afterwards.
type AlarmChange struct {
	ID     int
	Name   string
	Before AlarmSetting
	After  AlarmSetting
}

// ThumbnailChange is the outcome of SetThumbnailEnabled.
type ThumbnailChange struct {
	Before  ThumbnailConfig
	After   ThumbnailConfig
	Changed bool
}

// ChangeResult is the outcome of a write: what was sent and what the device
// holds afterwards (read-modify-verify).
type ChangeResult struct {
	Scope AlarmScope
	// Changed lists the alarms that were sent; After is the value read back.
	Changed []AlarmChange
	// Unchanged lists requested alarms that already had the values, so nothing was sent for them.
	Unchanged []int
	// NotFound lists requested alarm IDs the family does not contain.
	NotFound  []int
	Thumbnail *ThumbnailChange
	// RestMetrics is set by EnableRestMetrics.
	RestMetrics *RestMetricsChange
	// Verified is true when every written value was read back as written (also
	// when nothing needed writing).
	Verified bool
}

// Writer is the privileged, write-capable session with one vDCM.
type Writer struct {
	c  *Client
	mu sync.Mutex // one read-modify-verify at a time per device
	// VerifyAttempts and VerifyDelay pace the read-back after a redundancy
	// action (the device answers 202 Accepted); defaults 6 and 1 s.
	VerifyAttempts int
	VerifyDelay    time.Duration
}

// NewWriter builds a Writer. cfg carries the privileged credential; the
// caller must not reuse the read credential here. It performs no network I/O.
func NewWriter(cfg Config) (*Writer, error) {
	if cfg.Login == "" || cfg.Password.Reveal() == "" {
		return nil, ErrNoPrivilegedCredential
	}
	// A write is never repeated blindly after a transport failure: the caller
	// decides, after reading the device again.
	cfg.MaxRetries = -1
	c, err := NewClient(cfg)
	if err != nil {
		return nil, err
	}
	return &Writer{c: c}, nil
}

// Close releases idle connections.
func (w *Writer) Close() { w.c.Close() }

// write sends one request from the write allow-list (PATCH on the resources of
// writePermitted) and nothing else. It logs in again once on a 401 (a rejected
// request changed nothing) and never retries otherwise. It is unexported and
// only the Writer calls it: the read-only Client API cannot reach it.
func (c *Client) write(ctx context.Context, method, path string, body any) error {
	if !writePermitted(method, path) {
		return fmt.Errorf("%w: %s %s", ErrMethodNotAllowed, method, path)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	reloggedIn := false
	for {
		if err := c.limiter.Wait(ctx); err != nil {
			return err
		}
		h, err := c.authHeader(ctx)
		if err != nil {
			return err
		}
		resp, err := c.once(ctx, method, path, raw, h)
		if err != nil {
			return classifyTransport(err)
		}
		serr := classifyStatus(path, resp.Status, resp.Body)
		if serr == nil {
			return nil
		}
		if errors.Is(serr, ErrAuth) && !reloggedIn {
			reloggedIn = true
			c.invalidate(h)
			continue
		}
		return serr
	}
}

// readFamily reads the current alarms of a scope with the privileged session.
func (w *Writer) readFamily(ctx context.Context, sc AlarmScope) ([]AlarmSetting, error) {
	list, _, err := readAlarmFamily(ctx, w.c, sc)
	if err != nil {
		return nil, fmt.Errorf("vdcm: read %s before writing: %w", sc.Path(), err)
	}
	return list, nil
}

func indexByID(list []AlarmSetting) map[int]AlarmSetting {
	m := make(map[int]AlarmSetting, len(list))
	for _, a := range list {
		if _, dup := m[a.ID]; !dup {
			m[a.ID] = a
		}
	}
	return m
}

// PatchAlarmSettings changes single alarms of one family. It reads the family,
// sends only the entries that differ, reads the family again and compares.
// The result is returned together with ErrVerifyFailed when the device did not
// keep the values, so that the caller can record what the device holds.
func (w *Writer) PatchAlarmSettings(ctx context.Context, scope AlarmScope, changes []AlarmSettingChange) (ChangeResult, error) {
	res := ChangeResult{Scope: scope}
	if scope.Path() == "" {
		return res, fmt.Errorf("%w: unknown scope %q", ErrInvalidChange, scope)
	}
	if len(changes) == 0 {
		return res, fmt.Errorf("%w: no changes", ErrInvalidChange)
	}
	seen := map[int]bool{}
	for _, ch := range changes {
		if ch.Enabled == nil && ch.Northbound == nil {
			return res, fmt.Errorf("%w: alarm %d changes nothing", ErrInvalidChange, ch.ID)
		}
		if seen[ch.ID] {
			return res, fmt.Errorf("%w: alarm %d listed twice", ErrInvalidChange, ch.ID)
		}
		seen[ch.ID] = true
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	before, err := w.readFamily(ctx, scope)
	if err != nil {
		return res, err
	}
	byID := indexByID(before)
	type sent struct {
		change AlarmSettingChange
		before AlarmSetting
	}
	var entries []map[string]any
	var todo []sent
	for _, ch := range changes {
		cur, ok := byID[ch.ID]
		switch {
		case !ok:
			res.NotFound = append(res.NotFound, ch.ID)
			continue
		case (ch.Enabled == nil || *ch.Enabled == cur.Enabled) && (ch.Northbound == nil || *ch.Northbound == cur.Northbound):
			res.Unchanged = append(res.Unchanged, ch.ID)
			continue
		}
		e := map[string]any{"alarmID": ch.ID}
		if ch.Enabled != nil {
			e["enable"] = *ch.Enabled
		}
		if ch.Northbound != nil {
			e["enableNorthbound"] = *ch.Northbound
		}
		entries = append(entries, e)
		todo = append(todo, sent{ch, cur})
	}
	sort.Ints(res.NotFound)
	sort.Ints(res.Unchanged)
	if len(entries) == 0 {
		res.Verified = true
		return res, nil
	}
	if err := w.c.write(ctx, http.MethodPatch, scope.Path(), map[string]any{"alarms": entries}); err != nil {
		return res, fmt.Errorf("vdcm: PATCH %s: %w", scope.Path(), err)
	}
	after, err := w.readFamily(ctx, scope)
	if err != nil {
		return res, fmt.Errorf("%w: the write was sent but could not be verified: %v", ErrVerifyFailed, err)
	}
	afterByID := indexByID(after)
	res.Verified = true
	var bad []int
	for _, s := range todo {
		got := afterByID[s.change.ID]
		res.Changed = append(res.Changed, AlarmChange{ID: s.change.ID, Name: s.before.Name, Before: s.before, After: got})
		if (s.change.Enabled != nil && got.Enabled != *s.change.Enabled) ||
			(s.change.Northbound != nil && got.Northbound != *s.change.Northbound) {
			bad = append(bad, s.change.ID)
		}
	}
	if len(bad) > 0 {
		res.Verified = false
		return res, fmt.Errorf("%w: %s alarms %v", ErrVerifyFailed, scope, bad)
	}
	return res, nil
}

// SetThumbnailEnabled switches the thumbnail service of the device on or off,
// with the same read-modify-verify as PatchAlarmSettings.
func (w *Writer) SetThumbnailEnabled(ctx context.Context, enabled bool) (ChangeResult, error) {
	var res ChangeResult
	w.mu.Lock()
	defer w.mu.Unlock()

	read := func() (ThumbnailConfig, error) {
		env, err := fetch[thumbnailEnvelopeDTO](ctx, w.c, pathThumbnailCfg)
		if err != nil {
			return ThumbnailConfig{}, err
		}
		if env.Thumbnail == nil {
			return ThumbnailConfig{}, fmt.Errorf("%w: %s has no thumbnail member", ErrDecode, pathThumbnailCfg)
		}
		return *thumbnailConfig(*env.Thumbnail), nil
	}
	before, err := read()
	if err != nil {
		return res, fmt.Errorf("vdcm: read %s before writing: %w", pathThumbnailCfg, err)
	}
	res.Thumbnail = &ThumbnailChange{Before: before, After: before}
	if before.Enabled == enabled {
		res.Verified = true
		return res, nil
	}
	body := map[string]any{"thumbnail": map[string]any{"enable": enabled}}
	if err := w.c.write(ctx, http.MethodPatch, pathThumbnailCfg, body); err != nil {
		return res, fmt.Errorf("vdcm: PATCH %s: %w", pathThumbnailCfg, err)
	}
	after, err := read()
	if err != nil {
		return res, fmt.Errorf("%w: the write was sent but could not be verified: %v", ErrVerifyFailed, err)
	}
	res.Thumbnail.After, res.Thumbnail.Changed = after, true
	if after.Enabled != enabled {
		return res, fmt.Errorf("%w: thumbnail.enable is %v", ErrVerifyFailed, after.Enabled)
	}
	res.Verified = true
	return res, nil
}
