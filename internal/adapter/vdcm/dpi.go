// Owner: WP12 (docs/REDUNDANCY_DELTAS.md section 3). The splice reads of the splice monitor: the DPI and LSS
// configuration of an output service and its DpiStatus. WP1 must not touch this file.
//
// Both reads are plain GETs with the read credential:
//
//	GET /api/v2/OutputServices/{id}/Processing            dpi.mode, dpi.paused, dpi.outputSpliceName, lss.mode
//	GET /api/v2/OutputServices/{id}/Processing/DpiStatus  source (Primary, Insertion, Alternate), nextSpliceInterval,
//	                                                      error, adServers
//
// A device or account that does not offer one of them (403, 404, 410, and for the status also 409: the API doc lists
// it, and it answers when the service has no splicer) is not an error: the methods return offered == false and a nil
// error. Every other failure is returned as the adapter's typed error, so the caller can tell an unreachable device
// from a missing resource. Every scalar goes through a tolerant decoder: a null, a value of an unexpected type or an
// unknown enum never fails the read.
package vdcm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

// Splice sources as the monitor reports them (DpiStatus.source, lower case).
const (
	SpliceSourcePrimary   = "primary"
	SpliceSourceInsertion = "insertion"
	SpliceSourceAlternate = "alternate"
)

// SpliceConfig is the splice part of OutputServices/{id}/Processing.
type SpliceConfig struct {
	DPIMode    string // dpi.mode as the device says it, "" when absent (e.g. AdInsertion, LPI, SeamlessAlternates)
	LSSMode    string // lss.mode as the device says it, "" when absent
	Paused     bool   // dpi.paused
	SpliceName string // dpi.outputSpliceName
}

// DPIEnabled reports whether a DPI mode other than Disabled is configured.
func (c SpliceConfig) DPIEnabled() bool { return modeOn(c.DPIMode) }

// LSSEnabled reports whether LSS is configured and not Disabled.
func (c SpliceConfig) LSSEnabled() bool { return modeOn(c.LSSMode) }

// Enabled reports whether the service is a splice channel (DPI or LSS on).
func (c SpliceConfig) Enabled() bool { return c.DPIEnabled() || c.LSSEnabled() }

// modeOn is true for a mode that is set and is not Disabled (or None, which the NGI sub-mode uses).
func modeOn(m string) bool {
	m = strings.TrimSpace(m)
	return m != "" && !strings.EqualFold(m, "Disabled") && !strings.EqualFold(m, "None")
}

// DpiStatus is OutputServices/{id}/Processing/DpiStatus.
type DpiStatus struct {
	// Source is SpliceSourcePrimary, SpliceSourceInsertion or SpliceSourceAlternate; "" when the device sent a value
	// the monitor does not know (kept in SourceRaw).
	Source             string
	SourceRaw          string
	NextSpliceInterval int64    // seconds; 0 when absent
	Error              int      // the last code sent back to the ad server; 0 when absent
	AdServers          []string // connected ad servers
}

// NormalizeSpliceSource maps the device's enum to the monitor's lower-case state, "" when unknown.
func NormalizeSpliceSource(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case SpliceSourcePrimary:
		return SpliceSourcePrimary
	case SpliceSourceInsertion:
		return SpliceSourceInsertion
	case SpliceSourceAlternate:
		return SpliceSourceAlternate
	}
	return ""
}

// ParseSpliceConfig reads the splice part of a Processing answer. An empty body is an empty configuration.
func ParseSpliceConfig(body []byte) (SpliceConfig, error) {
	var dto struct {
		DPI json.RawMessage `json:"dpi"`
		LSS json.RawMessage `json:"lss"`
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return SpliceConfig{}, nil
	}
	if err := json.Unmarshal(body, &dto); err != nil {
		return SpliceConfig{}, errors.Join(ErrDecode, err)
	}
	var out SpliceConfig
	if m := looseObject(dto.DPI); m != nil {
		out.DPIMode = looseString(m["mode"])
		out.Paused = looseBool(m["paused"])
		out.SpliceName = looseString(m["outputSpliceName"])
	}
	if m := looseObject(dto.LSS); m != nil {
		out.LSSMode = looseString(m["mode"])
	}
	return out, nil
}

// ParseDpiStatus reads a DpiStatus answer. An empty body is an empty status (source unknown).
func ParseDpiStatus(body []byte) (DpiStatus, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return DpiStatus{}, nil
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return DpiStatus{}, errors.Join(ErrDecode, err)
	}
	var out DpiStatus
	out.SourceRaw = looseString(m["source"])
	out.Source = NormalizeSpliceSource(out.SourceRaw)
	out.NextSpliceInterval = looseInt(m["nextSpliceInterval"])
	if e := looseInt(m["error"]); e > -(1<<31) && e < 1<<31 {
		out.Error = int(e)
	}
	var list []json.RawMessage
	if raw := bytes.TrimSpace(m["adServers"]); len(raw) > 0 && raw[0] == '[' && json.Unmarshal(raw, &list) == nil {
		for _, r := range list {
			if s := looseString(r); s != "" {
				out.AdServers = append(out.AdServers, s)
			}
		}
	}
	return out, nil
}

// SpliceConfig reads the DPI and LSS configuration of an output service (native id). offered is false, with a nil
// error, when the device or account does not serve the resource (403, 404, 410, 409).
func (c *Client) SpliceConfig(ctx context.Context, outputServiceID string) (cfg SpliceConfig, offered bool, err error) {
	resp, err := c.Get(ctx, "/api/v2/OutputServices/"+url.PathEscape(outputServiceID)+"/Processing")
	if err != nil {
		if SpliceNotOffered(err) {
			return SpliceConfig{}, false, nil
		}
		return SpliceConfig{}, false, err
	}
	cfg, err = ParseSpliceConfig(resp.Body)
	if err != nil {
		return SpliceConfig{}, false, err
	}
	return cfg, true, nil
}

// DpiStatus reads the splice status of an output service (native id). offered is false, with a nil error, when the
// device or account does not serve the resource (403, 404, 410, 409).
func (c *Client) DpiStatus(ctx context.Context, outputServiceID string) (st DpiStatus, offered bool, err error) {
	resp, err := c.Get(ctx, "/api/v2/OutputServices/"+url.PathEscape(outputServiceID)+"/Processing/DpiStatus")
	if err != nil {
		if SpliceNotOffered(err) {
			return DpiStatus{}, false, nil
		}
		return DpiStatus{}, false, err
	}
	st, err = ParseDpiStatus(resp.Body)
	if err != nil {
		return DpiStatus{}, false, err
	}
	return st, true, nil
}

// SpliceNotOffered reports whether err is the device saying that it does not offer the resource to this account:
// HTTP 403, 404, 410 or 409 (a typed ErrForbidden or ErrNotSupported, or a StatusError with status 409).
func SpliceNotOffered(err error) bool {
	if err == nil {
		return false
	}
	var se *StatusError
	if errors.As(err, &se) && se.Status == http.StatusConflict {
		return true
	}
	return errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotSupported)
}

// looseObject decodes a JSON object; anything else (null, a scalar, a list) is nil.
func looseObject(raw json.RawMessage) map[string]json.RawMessage {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

// looseString: a string is trimmed, a number or boolean keeps its JSON text, anything else is "".
func looseString(raw json.RawMessage) string {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return ""
	}
	switch raw[0] {
	case '"':
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return ""
		}
		return strings.TrimSpace(s)
	case '{', '[':
		return ""
	}
	if string(raw) == "null" {
		return ""
	}
	return string(raw)
}

// looseInt: a number, or a numeric string; anything else is 0.
func looseInt(raw json.RawMessage) int64 {
	s := looseString(raw)
	if s == "" {
		return 0
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return n
	}
	if f, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64); err == nil {
		return int64(f)
	}
	return 0
}

// looseBool: a boolean, or the strings true/false/on/off/enabled/disabled; anything else is false.
func looseBool(raw json.RawMessage) bool {
	switch strings.ToLower(looseString(raw)) {
	case "true", "on", "enabled", "yes", "1":
		return true
	}
	return false
}
