package query

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"vdcm-monitor/internal/api/httpx"
)

// POST /api/v1/alarms/delete (docs/API_SPEC.md §3.4, "Deleting several alarms"): an engineer deletes up to MaxBulkAck
// alarms in one request. Each id goes through exactly the single delete (deleteOneAlarm in alarmdelete.go), in a
// transaction of its own, so an id that cannot be deleted or fails is reported and never undoes or blocks the others.
// The audit log gets the same alarm.delete record per deleted alarm as the single call, and one alarm.delete_bulk
// summary. Like a single delete, it leaves the incident recompute and the service health refresh to the alarm
// engine's next pass (three seconds): nothing is triggered by hand, there is nothing to trigger once for the batch.

// Statuses of one id in a bulk delete.
const (
	delDone     = "deleted"
	delNotFound = "notFound" // unknown, malformed, or deleted by someone else meanwhile
	delError    = "error"
)

type bulkDeleteRequest struct {
	IDs     []string `json:"ids"`
	Reraise string   `json:"reraise,omitempty"`
}

type bulkDeleteItem struct {
	ID       string `json:"id"`
	Status   string `json:"status"`
	WasState string `json:"wasState,omitempty"`
	Held     *bool  `json:"held,omitempty"` // present on deleted items
	Message  string `json:"message,omitempty"`
}

type bulkDeleteCounts struct {
	Requested int `json:"requested"`
	Deleted   int `json:"deleted"`
	NotFound  int `json:"notFound"`
	Errors    int `json:"errors"`
	Held      int `json:"held"`
}

type bulkDeleteResponse struct {
	Results []bulkDeleteItem `json:"results"`
	Counts  bulkDeleteCounts `json:"counts"`
}

// foldIDs trims the ids and removes repeats, keeping the first spelling of each (a UUID differing only in case is the
// same id).
func foldIDs(ids []string) []string {
	seen := make(map[string]bool, len(ids))
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		k := strings.ToLower(id)
		if !seen[k] {
			seen[k] = true
			out = append(out, id)
		}
	}
	return out
}

func (h *Handlers) deleteAlarms(w http.ResponseWriter, r *http.Request) {
	var req bulkDeleteRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	// Like the bulk acknowledge, the limit counts the ids as sent; a repeat is folded afterwards.
	if len(req.IDs) == 0 || len(req.IDs) > MaxBulkAck {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, fmt.Sprintf("ids must hold between 1 and %d alarms", MaxBulkAck),
			httpx.FieldError{Field: "ids", Code: "invalid", Message: fmt.Sprintf("1 to %d IDs", MaxBulkAck)})
		return
	}
	reraise, ok := parseReraise(req.Reraise)
	if !ok {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "reraise must be hold or allow",
			httpx.FieldError{Field: "reraise", Code: "invalid", Message: "hold or allow"})
		return
	}
	ids := foldIDs(req.IDs)
	ctx, now, actor := r.Context(), h.Clock.Now(), actorOf(r)

	resp := bulkDeleteResponse{Results: make([]bulkDeleteItem, 0, len(ids))}
	resp.Counts.Requested = len(ids)
	var deleted []string
	for _, id := range ids {
		d, err := h.deleteOneAlarm(ctx, id, reraise, actor, now)
		switch {
		case errors.Is(err, errNoSuchAlarm):
			resp.Results = append(resp.Results, bulkDeleteItem{ID: id, Status: delNotFound, Message: "no such alarm"})
			resp.Counts.NotFound++
		case err != nil:
			// The detail stays in the server (as in fail): the answer only says that this one was left as it was.
			resp.Results = append(resp.Results, bulkDeleteItem{ID: id, Status: delError, Message: "could not delete the alarm"})
			resp.Counts.Errors++
		default:
			held := d.Held
			resp.Results = append(resp.Results, bulkDeleteItem{ID: id, Status: delDone, WasState: d.State, Held: &held})
			resp.Counts.Deleted++
			if held {
				resp.Counts.Held++
			}
			deleted = append(deleted, id)
			h.auditAlarmDelete(r, d, reraise)
		}
	}
	if deleted == nil {
		deleted = []string{}
	}
	h.audit(r, "alarm.delete_bulk", "batch", nil, map[string]any{
		"counts": resp.Counts, "ids": ids, "deleted": deleted, "reraise": reraise, "actor": actor,
	})
	httpx.WriteJSON(w, http.StatusOK, resp)
}
