package vdcm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
)

// maxItemReads bounds the one-by-one reads after a failed list: a device that lists more linear services than this is left
// with the BulkAlternates reconstruction rather than flooded with requests.
const maxItemReads = 64

// itemReadConcurrency is deliberately small: the device has just answered an error.
const itemReadConcurrency = 2

// recoverLinearTranscode reads the linear transcode services one at a time when their list failed for a reason other than
// the account or release not offering it (a 500, an unreadable body). The ids come from ProcessingServices/BulkAlternates,
// in the device's own order, read in full in the same snapshot; without that census nothing is guessed. GET /api/v2/LinearTranscodeServices/{id} is the
// vendor's single-service read (linearTranscodeServicesGet).
//
// When every service answers, the list counts as read: the services carry their full detail (sw_ref, codec, profiles, backup
// policy) and the inventory is not degraded. When some fail, the ones that answered are kept, the list stays failed and the
// failure names the services that did not answer, so the inventory remains degraded exactly as before. When none answers,
// nothing changes but the failure text. A failure that means the device cannot be read at all aborts the snapshot, as for any
// other list.
func (c *Client) recoverLinearTranscode(ctx context.Context, s *snapshot) error {
	l := &s.linearTrans
	if l.fail == nil || capabilityOff(l.fail.Err) || !s.procAlts.ok() {
		return nil
	}
	var ids []string
	seen := map[string]bool{}
	for _, it := range s.procAlts.items {
		id := it.v.ProcessingServiceID.trimmed()
		if id != "" && !seen[id] && processingFamilyOf(it.v.ProcessingType.trimmed()) == famLinearTr {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > maxItemReads {
		return nil
	}
	type result struct {
		it  item[processingServiceDTO]
		err error
	}
	results := make([]result, len(ids))
	tasks := make([]func(context.Context) error, len(ids))
	for i, id := range ids {
		tasks[i] = func(ctx context.Context) error {
			resp, err := c.Get(ctx, pathLinearTranscode+"/"+url.PathEscape(id))
			if err == nil {
				var it item[processingServiceDTO]
				if it, err = decodeSingleService(resp.Body, id); err == nil {
					results[i].it = it
					return nil
				}
			}
			if !isSoftError(err) {
				return fmt.Errorf("vdcm: inventory: GET %s/%s: %w", pathLinearTranscode, id, err)
			}
			results[i].err = err
			return nil
		}
	}
	if err := runBounded(ctx, itemReadConcurrency, tasks); err != nil {
		return err
	}
	var items []item[processingServiceDTO]
	var failed []string
	for i, r := range results {
		if r.err != nil {
			failed = append(failed, fmt.Sprintf("%s (%v)", ids[i], r.err))
			continue
		}
		items = append(items, r.it)
	}
	if len(failed) == 0 {
		s.recovered = append(s.recovered, fmt.Sprintf("inventory list %s failed (%v); its %d service(s) were read one by one instead",
			l.fail.Path, l.fail.Err, len(items)))
		l.items, l.skipped, l.fail = items, 0, nil
		return nil
	}
	l.fail.Err = fmt.Errorf("%w; read one by one: %d of %d answered, not read: %s",
		l.fail.Err, len(items), len(ids), strings.Join(failed, ", "))
	if len(items) > 0 {
		l.items = items
	}
	return nil
}

// decodeSingleService decodes the answer of GET .../LinearTranscodeServices/{id}: the service object itself, or, tolerated,
// a list wrapper holding exactly that service. The id the device reports must be the one asked for.
func decodeSingleService(body []byte, id string) (item[processingServiceDTO], error) {
	var it item[processingServiceDTO]
	raw := json.RawMessage(bytes.TrimSpace(body))
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return it, fmt.Errorf("%w: %v", ErrDecode, err)
	}
	for k := range obj {
		if strings.EqualFold(k, "LinearTranscodeServices") {
			elems, err := splitList(raw, k)
			if err != nil || len(elems) != 1 {
				return it, fmt.Errorf("%w: expected one service, got a list", ErrDecode)
			}
			raw = elems[0]
			break
		}
	}
	var v processingServiceDTO
	if err := decodeTolerant(raw, &v); err != nil {
		return it, err
	}
	switch got := v.ID.trimmed(); {
	case got == "":
		v.ID = str(id)
	case got != id:
		return it, fmt.Errorf("%w: answered service %s instead of %s", ErrDecode, got, id)
	}
	return item[processingServiceDTO]{v: v, raw: raw}, nil
}
