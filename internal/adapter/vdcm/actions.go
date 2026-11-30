package vdcm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"
)

// Redundancy actions: the manual switch-overs of a vDCM, as documented in the
// vDCM REST API 26.1.1 (reference/vdcm_api_doc.html):
//
//	input redundancy (TS backup)   PATCH /api/v2/Sources/Backup
//	                               {"sourcesBackupSettings":[{"sourceId":..,"tsBackup":{"activeBackupTS":N}}]}
//	                               (0 = main TS, 1..7 = index into backupTSs plus one)
//	output service legs            PUT /api/v2/OutputServices/{id}/Activate
//	                               {"activeAlternateId":A,"activeBackupIndex":0} or {..,"activeBackupId":"<uuid>"}
//	processing service legs        PUT /api/v2/ProcessingServices/BulkActivate
//	                               {"serviceAlternates":[{"processingServiceId":..,"activeAlternateId":A,...}]}
//
// Every call is read, decide, send, read again: the target is looked up in the
// state the device reports now (never in a stale copy of the caller), nothing
// is sent when the target is already active, and the result carries the state
// before and after. The device answers 202 Accepted, so the read-back is
// repeated a few times before the result is called unverified.
//
// Not covered, because the API documentation says nothing beyond the field
// name: switching a whole device of a main/backup pair
// (AppSettings/Node/Configuration/Backup, backup.currentActivation).
//
// The bodies follow the documentation and are exercised against fakes only;
// they have not been sent to a real device.

const (
	pathSourcesBackupWrite     = "/api/v2/Sources/Backup"
	pathProcessingBulkActivate = "/api/v2/ProcessingServices/BulkActivate"
)

// outputActivatePath matches PUT /api/v2/OutputServices/{uuid}/Activate and
// nothing else (no query, no extra segments).
var outputActivatePath = regexp.MustCompile(`^/api/v2/OutputServices/` + uuidPattern + `/Activate$`)

const uuidPattern = `[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}`

var uuidRe = regexp.MustCompile(`^` + uuidPattern + `$`)

// ActionWritePatterns documents the resources the redundancy actions write.
var ActionWritePatterns = []string{
	"PATCH " + pathSourcesBackupWrite,
	"PUT /api/v2/OutputServices/{id}/Activate",
	"PUT " + pathProcessingBulkActivate,
}

// Errors of the redundancy actions. They are returned before anything is sent.
var (
	// ErrLegNotFound: the owner or the requested leg is not on the device (any more).
	ErrLegNotFound = errors.New("vdcm: the leg is not configured on the device")
	// ErrLegAmbiguous: the requested source is more than one leg of the owner.
	ErrLegAmbiguous = errors.New("vdcm: the source is more than one leg of the service")
)

// LiveLeg is one switchable leg of an output or processing service as the
// device reports it now.
type LiveLeg struct {
	Source string // sourceServiceId (role alternate) or backupServiceId (role backup)
	Role   string // LegAlternate or LegBackup
	// AltID is alternateSourceId, -1 when the device did not give one; AltIndex
	// is the position in alternateSources[].
	AltID, AltIndex int
	// BackupIndex is 0 for the alternate itself and the 1-based position in
	// backupServices[] for a backup.
	BackupIndex int
	Active      bool
	State       string
}

// LegSwitchRequest asks for one leg of an output or processing service to carry the service.
type LegSwitchRequest struct {
	// Owner is an output_service or a processing_service.
	Owner Ref
	// Target is the source ID of the leg: sourceServiceId or backupServiceId.
	Target string
	// DryRun reads and plans but sends nothing.
	DryRun bool
}

// LegSwitch is the outcome of SwitchServiceLeg.
type LegSwitch struct {
	Owner         Ref
	Before, After []LiveLeg
	// From is the leg that carried the service (zero when none was active), To the requested leg.
	From, To LiveLeg
	// AlreadyActive: the target was active already, so nothing was sent.
	AlreadyActive bool
	// Sent is true when the PUT was made; Payload is the JSON body (also set for a dry run).
	Sent    bool
	Payload string
	// Verified: the read-back shows the target active.
	Verified bool
}

// InputSelectRequest asks for one TS of a source with TS backup to be the active one.
type InputSelectRequest struct {
	// Main is the source ID of the main TS (the key of Sources/Backup).
	Main string
	// Target is the source ID of the TS to activate: Main itself or one of its backup TSs.
	Target string
	DryRun bool
}

// InputSelect is the outcome of SelectInputTS.
type InputSelect struct {
	Before, After TSBackupState
	// Index is the activeBackupTS value of the target (0 = main).
	Index int
	// FromSource and ToSource are the source IDs that were and should be active.
	FromSource, ToSource string
	AlreadyActive        bool
	Sent                 bool
	Payload              string
	Verified             bool
	// Warnings are cautions about the device's own switching mode.
	Warnings []string
}

// ---- verification pacing ----------------------------------------------------

func (w *Writer) verifyPacing() (int, time.Duration) {
	n, d := w.VerifyAttempts, w.VerifyDelay
	if n <= 0 {
		n = 6
	}
	if d <= 0 {
		d = time.Second
	}
	return n, d
}

// ---- output and processing service legs ---------------------------------------

// readLiveLegs reads the alternates of one owner from the bulk list (the shape
// confirmed by the captures) and returns its switchable legs.
func (w *Writer) readLiveLegs(ctx context.Context, owner Ref) ([]LiveLeg, error) {
	var alts []alternateSourceDTO
	found := false
	switch owner.Kind {
	case KindOutputService:
		env, err := fetch[struct {
			Items []outputAlternatesDTO `json:"serviceAlternates"`
		}](ctx, w.c, pathOutputAlts)
		if err != nil {
			return nil, fmt.Errorf("vdcm: read %s: %w", pathOutputAlts, err)
		}
		for _, it := range env.Items {
			if strings.EqualFold(it.OutputServiceID.trimmed(), owner.NativeID) {
				alts, found = it.AlternateSources, true
				break
			}
		}
	case KindProcessingService:
		env, err := fetch[struct {
			Items []processingAlternatesDTO `json:"serviceAlternates"`
		}](ctx, w.c, pathProcessingAlts)
		if err != nil {
			return nil, fmt.Errorf("vdcm: read %s: %w", pathProcessingAlts, err)
		}
		for _, it := range env.Items {
			if strings.EqualFold(it.ProcessingServiceID.trimmed(), owner.NativeID) {
				alts, found = it.AlternateSources, true
				break
			}
		}
	default:
		return nil, fmt.Errorf("%w: %s has no legs to switch", ErrInvalidChange, owner.Kind)
	}
	if !found {
		return nil, fmt.Errorf("%w: %s is not in the alternates list of the device", ErrLegNotFound, owner)
	}
	return liveLegsOf(alts), nil
}

func liveLegsOf(alts []alternateSourceDTO) []LiveLeg {
	var legs []LiveLeg
	for i, a := range alts {
		id := -1
		if a.AlternateSourceID != nil {
			id = a.AlternateSourceID.int()
		}
		state := a.ActiveState.trimmed()
		legs = append(legs, LiveLeg{Source: a.SourceServiceID.trimmed(), Role: LegAlternate, AltID: id, AltIndex: i,
			Active: strings.EqualFold(state, "Active"), State: state})
		for j, bk := range a.BackupServices {
			st := bk.ActiveState.trimmed()
			legs = append(legs, LiveLeg{Source: bk.BackupServiceID.trimmed(), Role: LegBackup, AltID: id, AltIndex: i,
				BackupIndex: j + 1, Active: strings.EqualFold(st, "Active"), State: st})
		}
	}
	return legs
}

// pickLeg finds the leg of a source, refusing zero or several.
func pickLeg(legs []LiveLeg, target string) (LiveLeg, error) {
	var hit []LiveLeg
	for _, l := range legs {
		if strings.EqualFold(l.Source, target) {
			hit = append(hit, l)
		}
	}
	switch len(hit) {
	case 0:
		return LiveLeg{}, fmt.Errorf("%w: %s", ErrLegNotFound, target)
	case 1:
		return hit[0], nil
	}
	return LiveLeg{}, fmt.Errorf("%w: %s", ErrLegAmbiguous, target)
}

// legBody is the activation of one leg, as documented for Activate and
// BulkActivate: the alternate by its ID (its list index when the device gave no
// ID) and the backup by index 0 (the alternate itself) or by the backup's UUID.
func legBody(l LiveLeg) map[string]any {
	b := map[string]any{}
	if l.AltID >= 0 {
		b["activeAlternateId"] = l.AltID
	} else {
		b["activeAlternateIndex"] = l.AltIndex
	}
	if l.Role == LegBackup {
		b["activeBackupId"] = l.Source
	} else {
		b["activeBackupIndex"] = 0
	}
	return b
}

func activeOf(legs []LiveLeg) LiveLeg {
	for _, l := range legs {
		if l.Active {
			return l
		}
	}
	return LiveLeg{}
}

// SwitchServiceLeg makes one leg of an output or processing service the active
// one. It is idempotent: when the leg is active already nothing is sent.
func (w *Writer) SwitchServiceLeg(ctx context.Context, req LegSwitchRequest) (LegSwitch, error) {
	res := LegSwitch{Owner: req.Owner}
	if req.Owner.Kind != KindOutputService && req.Owner.Kind != KindProcessingService {
		return res, fmt.Errorf("%w: owner kind %q", ErrInvalidChange, req.Owner.Kind)
	}
	if !uuidRe.MatchString(req.Owner.NativeID) || !uuidRe.MatchString(req.Target) {
		return res, fmt.Errorf("%w: the owner and the target must be vDCM resource IDs", ErrInvalidChange)
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	before, err := w.readLiveLegs(ctx, req.Owner)
	if err != nil {
		return res, err
	}
	res.Before, res.After = before, before
	target, err := pickLeg(before, req.Target)
	if err != nil {
		return res, err
	}
	res.To, res.From = target, activeOf(before)
	if target.Active {
		res.AlreadyActive, res.Verified = true, true
		return res, nil
	}

	var path string
	var body any
	switch req.Owner.Kind {
	case KindOutputService:
		path = "/api/v2/OutputServices/" + req.Owner.NativeID + "/Activate"
		body = legBody(target)
	default:
		path = pathProcessingBulkActivate
		e := legBody(target)
		e["processingServiceId"] = req.Owner.NativeID
		body = map[string]any{"serviceAlternates": []any{e}}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return res, err
	}
	res.Payload = string(raw)
	if req.DryRun {
		return res, nil
	}
	if err := w.c.write(ctx, http.MethodPut, path, body); err != nil {
		return res, fmt.Errorf("vdcm: PUT %s: %w", path, err)
	}
	res.Sent = true

	attempts, delay := w.verifyPacing()
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			w.c.sleep(ctx, delay)
			if ctx.Err() != nil {
				break
			}
		}
		after, err := w.readLiveLegs(ctx, req.Owner)
		if err != nil {
			lastErr = err
			continue
		}
		lastErr = nil
		res.After = after
		if now, perr := pickLeg(after, req.Target); perr == nil && now.Active {
			res.Verified = true
			return res, nil
		}
	}
	if lastErr != nil {
		return res, fmt.Errorf("%w: the switch was sent but could not be verified: %v", ErrVerifyFailed, lastErr)
	}
	return res, fmt.Errorf("%w: %s is not the active leg of %s", ErrVerifyFailed, req.Target, req.Owner)
}

// ---- input TS backup ------------------------------------------------------------

func (w *Writer) readTSBackup(ctx context.Context, main string) (TSBackupState, error) {
	env, err := fetch[struct {
		Items []sourcesBackupItemDTO `json:"sourcesBackupSettings"`
	}](ctx, w.c, pathSourcesBackup)
	if err != nil {
		return TSBackupState{}, fmt.Errorf("vdcm: read %s: %w", pathSourcesBackup, err)
	}
	for _, it := range env.Items {
		if !strings.EqualFold(it.SourceID.trimmed(), main) {
			continue
		}
		tb := it.TSBackup
		st := TSBackupState{MainSource: it.SourceID.trimmed(), Active: tb.activeIdx(),
			Mode: tb.Mode.trimmed(), Activation: tb.BackupActivationMode.trimmed()}
		for _, b := range tb.BackupTSs {
			st.Backups = append(st.Backups, b.ID.trimmed())
		}
		return st, nil
	}
	return TSBackupState{}, fmt.Errorf("%w: source %s has no TS backup settings on the device", ErrLegNotFound, main)
}

// tsIndexOf returns the activeBackupTS value of a source of a TS backup group.
func tsIndexOf(st TSBackupState, target string) (int, error) {
	if strings.EqualFold(st.MainSource, target) {
		return 0, nil
	}
	idx := -1
	for i, b := range st.Backups {
		if strings.EqualFold(b, target) {
			if idx >= 0 {
				return 0, fmt.Errorf("%w: %s", ErrLegAmbiguous, target)
			}
			idx = i + 1
		}
	}
	if idx < 0 {
		return 0, fmt.Errorf("%w: %s is neither the main TS nor a backup TS of %s", ErrLegNotFound, target, st.MainSource)
	}
	return idx, nil
}

func tsSourceAt(st TSBackupState, idx int) string {
	if idx == 0 {
		return st.MainSource
	}
	if idx-1 < len(st.Backups) {
		return st.Backups[idx-1]
	}
	return ""
}

// SelectInputTS makes one TS of a source with TS backup the active one (main
// or one of the backup TSs). Idempotent: nothing is sent when it is active.
func (w *Writer) SelectInputTS(ctx context.Context, req InputSelectRequest) (InputSelect, error) {
	var res InputSelect
	if !uuidRe.MatchString(req.Main) || !uuidRe.MatchString(req.Target) {
		return res, fmt.Errorf("%w: the main source and the target must be vDCM resource IDs", ErrInvalidChange)
	}
	w.mu.Lock()
	defer w.mu.Unlock()

	before, err := w.readTSBackup(ctx, req.Main)
	if err != nil {
		return res, err
	}
	res.Before, res.After = before, before
	idx, err := tsIndexOf(before, req.Target)
	if err != nil {
		return res, err
	}
	res.Index, res.ToSource, res.FromSource = idx, req.Target, tsSourceAt(before, before.Active)
	if before.Mode != "" && !strings.EqualFold(before.Mode, "NonRevertive") {
		res.Warnings = append(res.Warnings, fmt.Sprintf(
			"The TS backup mode is %s: the device may switch back by itself after its configured delay.", before.Mode))
	}
	if before.Active == idx {
		res.AlreadyActive, res.Verified = true, true
		return res, nil
	}
	body := map[string]any{"sourcesBackupSettings": []any{map[string]any{
		"sourceId": req.Main,
		"tsBackup": map[string]any{"activeBackupTS": idx},
	}}}
	raw, err := json.Marshal(body)
	if err != nil {
		return res, err
	}
	res.Payload = string(raw)
	if req.DryRun {
		return res, nil
	}
	if err := w.c.write(ctx, http.MethodPatch, pathSourcesBackupWrite, body); err != nil {
		return res, fmt.Errorf("vdcm: PATCH %s: %w", pathSourcesBackupWrite, err)
	}
	res.Sent = true

	attempts, delay := w.verifyPacing()
	var lastErr error
	for i := 0; i < attempts; i++ {
		if i > 0 {
			w.c.sleep(ctx, delay)
			if ctx.Err() != nil {
				break
			}
		}
		after, err := w.readTSBackup(ctx, req.Main)
		if err != nil {
			lastErr = err
			continue
		}
		lastErr = nil
		res.After = after
		if after.Active == idx {
			res.Verified = true
			return res, nil
		}
	}
	if lastErr != nil {
		return res, fmt.Errorf("%w: the selection was sent but could not be verified: %v", ErrVerifyFailed, lastErr)
	}
	return res, fmt.Errorf("%w: activeBackupTS is %d, not %d", ErrVerifyFailed, res.After.Active, idx)
}
