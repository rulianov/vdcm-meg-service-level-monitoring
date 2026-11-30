package vdcm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
)

// Inventory endpoints (docs/API_SPEC.md section 7.3). Where ComponentHandling
// decides the version, the first path is tried first and the second one after
// a 403 or 404.
const (
	pathSources         = "/api/v2/Sources"
	pathSourcesBackup   = "/api/v2/Sources/Backup?includeBackupTSs=true"
	pathSRTSources      = "/api/v2/Sources/srtSource"
	pathInputServices   = "/api/v2/InputServices"
	pathOutputTSs       = "/api/v2/OutputTSs"
	pathOutputTSRouting = "/api/v2/OutputTSRoutings"
	pathLinearTranscode = "/api/v2/LinearTranscodeServices"
	pathLinearEncode    = "/api/v2/LinearEncodeServices"
	pathDecodeServices  = "/api/v2/DecodeServices"
	pathDescrambling    = "/api/v2/DescramblingRoutings"
	pathPackagers       = "/api/v2/Packagers"
	pathProcessingAlts  = "/api/v2/ProcessingServices/BulkAlternates"
	pathOutputAlts      = "/api/v2/OutputServices/BulkAlternates"
	pathOutputServices  = "/api/v2/OutputServices"

	pathRoutingsV3 = "/api/v3/OutputServiceRoutings"
	pathRoutingsV2 = "/api/v2/OutputServiceRoutings"
	pathABRV3      = "/api/v3/ABRServices"
	pathABRV2      = "/api/v2/ABRServices"
	pathABREncV3   = "/api/v3/ABREncodeServices"
	pathABREncV2   = "/api/v2/ABREncodeServices"
)

// item is one decoded list element with the JSON it came from.
type item[T any] struct {
	v   T
	raw json.RawMessage
}

// listing is the outcome of one list request.
type listing[T any] struct {
	path    string
	items   []item[T]
	skipped int // elements that could not be decoded
	fail    *EndpointFailure
}

func (l *listing[T]) failed() bool { return l.fail != nil || l.skipped > 0 }

// ok reports whether the list was read completely.
func (l *listing[T]) ok() bool { return !l.failed() }

// splitList extracts the array of a list response. The array is looked up
// under key (case-insensitively); failing that, the only array-valued member
// is taken, which tolerates a renamed wrapper. A bare array is accepted too.
func splitList(body []byte, key string) ([]json.RawMessage, error) {
	var arr []json.RawMessage
	if json.Unmarshal(body, &arr) == nil {
		return arr, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecode, err)
	}
	for k, v := range obj {
		if strings.EqualFold(k, key) {
			if err := json.Unmarshal(v, &arr); err != nil {
				return nil, fmt.Errorf("%w: %s is not a list", ErrDecode, key)
			}
			return arr, nil
		}
	}
	var found []json.RawMessage
	n := 0
	for _, v := range obj {
		var a []json.RawMessage
		if json.Unmarshal(v, &a) == nil {
			found, n = a, n+1
		}
	}
	if n == 1 {
		return found, nil
	}
	if len(obj) == 0 || onlyCount(obj) {
		return nil, nil
	}
	return nil, fmt.Errorf("%w: list %q not found", ErrDecode, key)
}

// onlyCount reports whether the object has nothing but a "count" member, which
// is how an empty collection can look.
func onlyCount(obj map[string]json.RawMessage) bool {
	for k := range obj {
		if !strings.EqualFold(k, "count") {
			return false
		}
	}
	return true
}

// decodeItems decodes every element tolerantly. Elements that are not JSON
// objects are counted in skipped.
func decodeItems[T any](elems []json.RawMessage) (items []item[T], skipped int) {
	items = make([]item[T], 0, len(elems))
	for _, e := range elems {
		var v T
		if t := bytes.TrimSpace(e); len(t) == 0 || t[0] != '{' || decodeTolerant(e, &v) != nil {
			skipped++
			continue
		}
		items = append(items, item[T]{v: v, raw: e})
	}
	return items, skipped
}

// listTask builds the request for one list. paths holds the primary path and
// optionally the path of the other API generation.
func listTask[T any](c *Client, dst *listing[T], key string, paths ...string) func(context.Context) error {
	return func(ctx context.Context) error {
		for i, p := range paths {
			dst.path = p
			resp, err := c.Get(ctx, p)
			if err == nil {
				elems, derr := splitList(resp.Body, key)
				if derr == nil {
					dst.items, dst.skipped = decodeItems[T](elems)
					dst.fail = nil
					return nil
				}
				err = derr
			}
			if !isSoftError(err) {
				return fmt.Errorf("vdcm: inventory: GET %s: %w", p, err)
			}
			dst.fail = &EndpointFailure{Path: p, Err: err}
			if i+1 < len(paths) && (errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotSupported)) {
				continue
			}
			break
		}
		return nil
	}
}

// snapshot holds every list of one inventory read.
type snapshot struct {
	sources      listing[sourceDTO]
	backup       listing[sourcesBackupItemDTO]
	srt          listing[srtSourceItemDTO]
	inputs       listing[inputServiceDTO]
	routings     listing[routingDTO]
	outputTSs    listing[outputTSDTO]
	tsRoutings   listing[outputTSRoutingDTO]
	abr          listing[processingServiceDTO]
	abrEncode    listing[processingServiceDTO]
	linearTrans  listing[processingServiceDTO]
	linearEncode listing[processingServiceDTO]
	decode       listing[processingServiceDTO]
	descrambling listing[descramblingRoutingDTO]
	packagers    listing[packagerDTO]
	procAlts     listing[processingAlternatesDTO]
	outAlts      listing[outputAlternatesDTO]
	// outSvcs is OutputServices, read only when an output service has a backup, alternate or merged service (the only
	// groups that need serviceBackup); otherwise it stays empty and counts as read.
	outSvcs listing[outputServiceBackupDTO]
	// recovered says which failed lists were read some other way (recoverLinearTranscode); informational warnings only.
	recovered []string
}

// needsOutputServices says whether any output service of the BulkAlternates list can form an out_alternate group: more
// than one alternate entry or a backup or merged service on one. Only then is OutputServices read for its serviceBackup.
func needsOutputServices(l *listing[outputAlternatesDTO]) bool {
	for _, it := range l.items {
		alts := it.v.AlternateSources
		if len(alts) > 1 {
			return true
		}
		for _, a := range alts {
			if len(a.BackupServices) > 0 || len(a.MergedServices) > 0 {
				return true
			}
		}
	}
	return false
}

// fetchSnapshot reads every inventory list with bounded concurrency. A list
// that fails on its own is recorded in the snapshot; a failure that means the
// device cannot be read (unreachable, TLS, auth, busy, cancelled) aborts.
func (c *Client) fetchSnapshot(ctx context.Context, managed bool, concurrency int) (*snapshot, error) {
	s := &snapshot{}
	routing, abr, abrEnc := []string{pathRoutingsV3, pathRoutingsV2}, []string{pathABRV3, pathABRV2}, []string{pathABREncV3, pathABREncV2}
	if managed {
		routing, abr, abrEnc = []string{pathRoutingsV2, pathRoutingsV3}, []string{pathABRV2, pathABRV3}, []string{pathABREncV2, pathABREncV3}
	}
	tasks := []func(context.Context) error{
		listTask(c, &s.sources, "Sources", pathSources),
		listTask(c, &s.backup, "sourcesBackupSettings", pathSourcesBackup),
		listTask(c, &s.srt, "srt", pathSRTSources),
		listTask(c, &s.inputs, "InputServices", pathInputServices),
		listTask(c, &s.routings, "OutputServiceRoutings", routing...),
		listTask(c, &s.outputTSs, "OutputTSs", pathOutputTSs),
		listTask(c, &s.tsRoutings, "OutputTSRoutings", pathOutputTSRouting),
		listTask(c, &s.abr, "ABRServices", abr...),
		listTask(c, &s.abrEncode, "ABREncodeServices", abrEnc...),
		listTask(c, &s.linearTrans, "LinearTranscodeServices", pathLinearTranscode),
		listTask(c, &s.linearEncode, "LinearEncodeServices", pathLinearEncode),
		listTask(c, &s.decode, "DecodeServices", pathDecodeServices),
		listTask(c, &s.descrambling, "DescramblingRoutings", pathDescrambling),
		listTask(c, &s.packagers, "Packagers", pathPackagers),
		listTask(c, &s.procAlts, "serviceAlternates", pathProcessingAlts),
		listTask(c, &s.outAlts, "serviceAlternates", pathOutputAlts),
	}
	if err := runBounded(ctx, concurrency, tasks); err != nil {
		return nil, err
	}
	if err := c.recoverLinearTranscode(ctx, s); err != nil {
		return nil, err
	}
	// The failover mode and delays of an output service are on the output service itself (not in the routing list, not in
	// BulkAlternates). One more list, and only for a device whose output services have backups.
	if s.outAlts.ok() && needsOutputServices(&s.outAlts) {
		if err := runBounded(ctx, 1, []func(context.Context) error{
			listTask(c, &s.outSvcs, "OutputServices", pathOutputServices),
		}); err != nil {
			return nil, err
		}
	}
	return s, nil
}

// runBounded runs the tasks with at most n in flight and returns the first
// error, cancelling the rest.
func runBounded(ctx context.Context, n int, tasks []func(context.Context) error) error {
	if n <= 0 {
		n = 4
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		wg    sync.WaitGroup
		once  sync.Once
		first error
		sem   = make(chan struct{}, n)
	)
	for _, t := range tasks {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			if ctx.Err() != nil {
				return
			}
			if err := t(ctx); err != nil {
				once.Do(func() { first = err; cancel() })
			}
		}()
	}
	wg.Wait()
	if first != nil {
		return first
	}
	if err := ctx.Err(); err != nil {
		// The caller's context ended while tasks were skipped.
		return fmt.Errorf("vdcm: inventory: %w", err)
	}
	return nil
}
