package vdcm

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// RestConfig.ApiMetricsMode (vDCM API documentation, model "RestConfig",
// resource /api/RestConfig, "Can be changed with PUT/PATCH", added in
// V22_02_00, default Disabled, kept after cold reboot). It switches the REST
// metric calls /metrics/system[/info] and /metrics/application[/info]:
// Disabled answers 409 on them, any other value serves them.
const (
	// ApiMetricsDisabled is the factory default: the REST metric calls answer 409.
	ApiMetricsDisabled = "Disabled"
	// ApiMetricsSingleRequest reads the data for each REST call (slower, fine for rare calls).
	ApiMetricsSingleRequest = "SingleRequest"
	// ApiMetricsDataPreload loads the data every 30 s in a separate thread.
	ApiMetricsDataPreload = "DataPreload"
	// ApiMetricsDataPreloadAndParse also parses it in that thread; the mode for
	// continuous polling and the one the reference device in the captures uses.
	ApiMetricsDataPreloadAndParse = "DataPreloadAndParse"
)

// ValidEnabledMetricsMode reports whether mode is one of the three values that
// switch REST metrics on. "Disabled" is deliberately not one of them: the
// monitor never switches a device's exposure off.
func ValidEnabledMetricsMode(mode string) bool {
	switch mode {
	case ApiMetricsSingleRequest, ApiMetricsDataPreload, ApiMetricsDataPreloadAndParse:
		return true
	}
	return false
}

// RestConfig is the part of GET /api/RestConfig the monitor reads.
type RestConfig struct {
	ComponentHandling string
	// APIMetricsMode is ApiMetricsMode as the device reports it, "" when the
	// field is absent (a release before V22_02_00).
	APIMetricsMode string
}

// MetricsExposed reports whether the REST metric calls answer: the field is
// present and is not Disabled.
func (r RestConfig) MetricsExposed() bool {
	return r.APIMetricsMode != "" && !strings.EqualFold(r.APIMetricsMode, ApiMetricsDisabled)
}

// RestConfig reads /api/RestConfig. It is a plain GET with the read credential.
func (c *Client) RestConfig(ctx context.Context) (RestConfig, error) {
	dto, err := fetch[restConfigDTO](ctx, c, pathRestConfig)
	if err != nil {
		return RestConfig{}, err
	}
	return RestConfig{ComponentHandling: dto.ComponentHandling.trimmed(), APIMetricsMode: dto.APIMetricsMode.trimmed()}, nil
}

// RestMetricsChange is the outcome of EnableRestMetrics.
type RestMetricsChange struct {
	// Before and After are ApiMetricsMode before the write and as read back.
	Before, After string
	Changed       bool
}

// EnableRestMetrics switches the REST metric calls on by setting
// RestConfig.ApiMetricsMode to mode (one of the three enabled values), with the
// same read-modify-verify as SetThumbnailEnabled:
//
//	PATCH /api/RestConfig {"ApiMetricsMode":"<mode>"}
//
// Only that one field is sent (the documentation: PUT behaves like PATCH, only
// given values are updated), so ComponentHandling, IGMP_Mode and the other
// members are never touched. A device that already exposes the metrics in any
// mode is left alone, whatever the mode: nothing is written. A device whose
// RestConfig has no ApiMetricsMode (before V22_02_00) is refused with
// ErrNotSupported before anything is sent. The device answers 202 Accepted, so
// the read-back is repeated (VerifyAttempts, VerifyDelay).
func (w *Writer) EnableRestMetrics(ctx context.Context, mode string) (ChangeResult, error) {
	var res ChangeResult
	if !ValidEnabledMetricsMode(mode) {
		return res, fmt.Errorf("%w: ApiMetricsMode %q is not one of SingleRequest, DataPreload, DataPreloadAndParse", ErrInvalidChange, mode)
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	read := func() (RestConfig, error) { return w.c.RestConfig(ctx) }
	before, err := read()
	if err != nil {
		return res, fmt.Errorf("vdcm: read %s before writing: %w", pathRestConfig, err)
	}
	res.RestMetrics = &RestMetricsChange{Before: before.APIMetricsMode, After: before.APIMetricsMode}
	switch {
	case before.APIMetricsMode == "":
		return res, fmt.Errorf("%w: %s has no ApiMetricsMode (the device release is older than V22_02_00)", ErrNotSupported, pathRestConfig)
	case before.MetricsExposed():
		res.Verified = true
		return res, nil
	}
	if err := w.c.write(ctx, http.MethodPatch, pathRestConfig, map[string]any{"ApiMetricsMode": mode}); err != nil {
		return res, fmt.Errorf("vdcm: PATCH %s: %w", pathRestConfig, err)
	}
	res.RestMetrics.Changed = true
	attempts, delay := w.verifyPacing()
	var last RestConfig
	var readErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			select {
			case <-ctx.Done():
				return res, fmt.Errorf("%w: the write was sent but could not be verified: %v", ErrVerifyFailed, ctx.Err())
			case <-time.After(delay):
			}
		}
		last, readErr = read()
		if readErr == nil {
			res.RestMetrics.After = last.APIMetricsMode
			if last.APIMetricsMode == mode {
				res.Verified = true
				return res, nil
			}
		}
	}
	if readErr != nil {
		return res, fmt.Errorf("%w: the write was sent but could not be verified: %v", ErrVerifyFailed, readErr)
	}
	return res, fmt.Errorf("%w: ApiMetricsMode is %q", ErrVerifyFailed, last.APIMetricsMode)
}
