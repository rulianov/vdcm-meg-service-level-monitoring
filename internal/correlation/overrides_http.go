package correlation

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/service"
)

// The operator's overrides of services (GET/POST /correlation/overrides, PATCH and DELETE /correlation/overrides/{id}, docs/API_SPEC.md §3.6). The two
// programme kinds (different_programme, one_programme) are decided by the single-device builder; same_service and never_merge join and keep
// apart services across vDCMs. All four are listed, created and removed here.

// registerOverrides mounts the routes.
func (h *Handlers) registerOverrides(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/correlation/overrides", h.Auth.Require(auth.RoleViewer, h.listOverrides))
	mux.Handle("POST /api/v1/correlation/overrides", h.Auth.Require(auth.RoleEngineer, h.createOverride))
	mux.Handle("PATCH /api/v1/correlation/overrides/{id}", h.Auth.Require(auth.RoleEngineer, h.patchOverride))
	mux.Handle("DELETE /api/v1/correlation/overrides/{id}", h.Auth.Require(auth.RoleEngineer, h.deleteOverride))
}

const (
	maxOverrideEntities = 20
	maxOverrides        = 500
)

// OverrideEntity is an entity named in an override.
type OverrideEntity struct {
	EntityID string `json:"entityId"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	VDCMID   string `json:"vdcmId"`
	VDCMName string `json:"vdcmName"`
	// Removed is true when the entity no longer exists on its device (the override then has nothing to act on for it).
	Removed bool `json:"removed,omitempty"`
}

// OverrideItem is one override in the list.
type OverrideItem struct {
	ID        string           `json:"id"`
	Type      string           `json:"type"`
	Entities  []OverrideEntity `json:"entities"`
	CreatedBy string           `json:"createdBy"`
	CreatedAt string           `json:"createdAt"`
	// Result is what the engine made of a programme override: applied, already, overridden, not_possible or no_entities. Absent for
	// same_service and never_merge, and when the engine is not in this process.
	Result string `json:"result,omitempty"`
	Reason string `json:"reason,omitempty"`
	// By is the override that wins over this one (result overridden).
	By       string `json:"by,omitempty"`
	Sentence string `json:"sentence,omitempty"`
	// ServiceName is the name the operator gave to the service of a one-programme override (absent: the automatic name). Named says that
	// the service that holds the entities has it on the stored state, NameNote why it has not (only with a result, like the others).
	ServiceName string `json:"serviceName,omitempty"`
	Named       bool   `json:"named,omitempty"`
	NameNote    string `json:"nameNote,omitempty"`
}

func validOverrideType(t string) bool {
	switch t {
	case "same_service", "never_merge", OverrideTypeDifferent, OverrideTypeOne:
		return true
	}
	return false
}

// overrideKinds are the kinds of entity an override may name.
func overrideKind(k vdcm.Kind) bool {
	switch k {
	case vdcm.KindInputService, vdcm.KindProcessingService, vdcm.KindProfile, vdcm.KindOutputService, vdcm.KindDecodeOutput, vdcm.KindPackager,
		vdcm.KindOutputTS, vdcm.KindSource:
		return true
	}
	return false
}

type rawOverride struct {
	id, typ, by, at, name string
	entityIDs             []string
}

func (h *Handlers) loadOverrides(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) ([]rawOverride, error) {
	rows, err := q.Query(ctx, `SELECT id::text, type, entity_ids::text[], created_by, to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), coalesce(service_name, '') FROM correlation_override WHERE type NOT IN ('`+service.OverrideDifferentReleased+`','`+service.OverrideOneReleased+`') ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []rawOverride
	for rows.Next() {
		var o rawOverride
		if err := rows.Scan(&o.id, &o.typ, &o.entityIDs, &o.by, &o.at, &o.name); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// overrideEntities names the entities (removed ones too), by ID.
func (h *Handlers) overrideEntities(ctx context.Context, ids []string) (map[string]OverrideEntity, error) {
	out := map[string]OverrideEntity{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := h.Pool.Query(ctx, `SELECT e.id::text, e.kind, e.name, e.vdcm_id::text, v.name, e.removed_at IS NOT NULL
		FROM entity e JOIN vdcm v ON v.id = e.vdcm_id WHERE e.id::text = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var e OverrideEntity
		if err := rows.Scan(&e.EntityID, &e.Kind, &e.Name, &e.VDCMID, &e.VDCMName, &e.Removed); err != nil {
			return nil, err
		}
		// Everything that leaves the package is redacted, like Explain: an entity can be named after a URL with a token or a stream key.
		e.Name, e.VDCMName = RedactText(e.Name), RedactText(e.VDCMName)
		out[e.EntityID] = e
	}
	return out, rows.Err()
}

func (h *Handlers) overrideItems(ctx context.Context, raws []rawOverride, withResults bool) ([]OverrideItem, error) {
	var ids []string
	seen := map[string]bool{}
	for _, o := range raws {
		for _, id := range o.entityIDs {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	ents, err := h.overrideEntities(ctx, ids)
	if err != nil {
		return nil, err
	}
	var results map[string]OverrideResult
	if withResults && h.Engine != nil {
		results, err = h.Engine.OverrideResults(ctx)
		if err != nil {
			return nil, err
		}
	}
	items := make([]OverrideItem, 0, len(raws))
	for _, o := range raws {
		it := OverrideItem{ID: o.id, Type: o.typ, Entities: []OverrideEntity{}, CreatedBy: o.by, CreatedAt: o.at, ServiceName: o.name}
		var names []string
		for _, id := range o.entityIDs {
			e, ok := ents[id]
			if !ok {
				e = OverrideEntity{EntityID: id, Removed: true}
			}
			it.Entities = append(it.Entities, e)
			names = append(names, e.Name)
		}
		if service.IsProgrammeOverride(o.typ) && results != nil {
			r, ok := results[o.id]
			if !ok {
				r = OverrideResult{Result: service.VerdictNoEntities, Reason: "its entities do not exist in the stored inventory"}
			}
			it.Result, it.Reason, it.By = r.Result, r.Reason, r.By
			it.Named, it.NameNote = r.Named, r.NameNote
			it.Sentence = RedactText(OverrideSentence(o.typ, names, r))
		}
		items = append(items, it)
	}
	return items, nil
}

// listOverrides answers the overrides, oldest first, with what the engine makes of the programme ones. Computed on the stored state.
func (h *Handlers) listOverrides(w http.ResponseWriter, r *http.Request) {
	raws, err := h.loadOverrides(r.Context(), h.Pool)
	if err != nil {
		h.fail(w, r, "read the overrides", err)
		return
	}
	items, err := h.overrideItems(r.Context(), raws, true)
	if err != nil {
		h.fail(w, r, "read the overrides", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

type createOverrideReq struct {
	Type      string   `json:"type"`
	EntityIDs []string `json:"entityIds"`
	// ServiceName names the service of a one-programme override (1 to 120 characters after trimming, no control character). null or
	// left out: no name; a blank name counts as none. Any other kind: 422 when it is not null.
	ServiceName *string `json:"serviceName"`
}

// cleanName validates the name of a request. It answers the name to store ("" for none) and a message for the field when it is refused.
func cleanName(typ string, raw *string) (string, string) {
	if raw == nil {
		return "", ""
	}
	if typ != OverrideTypeOne {
		return "", "only a one_programme override can name its service"
	}
	if strings.TrimSpace(*raw) == "" {
		return "", ""
	}
	n, err := service.CleanServiceName(*raw)
	if err != nil {
		return "", err.Error() + ": a service name is 1 to 120 characters without control characters"
	}
	return n, ""
}

// createOverride stores an override as the calling engineer. The programme kinds must name 2 to 20 distinct, live entities of one vDCM; the
// older kinds 2 to 20 distinct, live entities of any vDCM. An identical override (same type, same set) is returned as it is, not stored twice.
// The answer says what the override does now and which older overrides it contradicts (they lose: the newer wins).
func (h *Handlers) createOverride(w http.ResponseWriter, r *http.Request) {
	var req createOverrideReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	bad := func(field, msg string) {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid override", httpx.FieldError{Field: field, Code: "invalid", Message: msg})
	}
	if !validOverrideType(req.Type) {
		bad("type", "must be one of same_service, never_merge, different_programme, one_programme")
		return
	}
	name, msg := cleanName(req.Type, req.ServiceName)
	if msg != "" {
		bad("serviceName", msg)
		return
	}
	seen := map[string]bool{}
	var ids []string
	for _, id := range req.EntityIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) < 2 || len(ids) > maxOverrideEntities {
		bad("entityIds", "name between 2 and 20 different entities")
		return
	}
	sort.Strings(ids)
	ctx := r.Context()
	rows, err := h.Pool.Query(ctx, `SELECT e.id::text, e.kind, e.vdcm_id::text FROM entity e WHERE e.id::text = ANY($1) AND e.removed_at IS NULL`, ids)
	if err != nil {
		h.fail(w, r, "check the entities", err)
		return
	}
	found := map[string]bool{}
	devices := map[string]bool{}
	badKind := ""
	for rows.Next() {
		var id, kind, dev string
		if err := rows.Scan(&id, &kind, &dev); err != nil {
			rows.Close()
			h.fail(w, r, "check the entities", err)
			return
		}
		found[id] = true
		devices[dev] = true
		if !overrideKind(vdcm.Kind(kind)) {
			badKind = kind
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		h.fail(w, r, "check the entities", err)
		return
	}
	for _, id := range ids {
		if !found[id] {
			bad("entityIds", "no such entity (or it was removed): "+id)
			return
		}
	}
	if badKind != "" {
		bad("entityIds", "an entity of kind "+badKind+" cannot be named: use input services, processing services, profiles, output services, decode outputs, packagers, output TSs or sources")
		return
	}
	if service.IsProgrammeOverride(req.Type) && len(devices) != 1 {
		bad("entityIds", "the programme overrides are about one vDCM: name entities of the same device (use same_service or never_merge across vDCMs)")
		return
	}

	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		h.fail(w, r, "store the override", err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `LOCK TABLE correlation_override IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		h.fail(w, r, "store the override", err)
		return
	}
	cur, err := h.loadOverrides(ctx, tx)
	if err != nil {
		h.fail(w, r, "store the override", err)
		return
	}
	if len(cur) >= maxOverrides {
		httpx.WriteProblem(w, r, http.StatusConflict, "there are too many overrides: remove the ones that are no longer needed")
		return
	}
	for _, o := range cur {
		if o.typ == req.Type && sameSet(o.entityIDs, ids) {
			// The same override again is not stored twice. A name that differs from the stored one is the one change it can carry: it
			// is set on the stored override (an operator who adds the name to an override that exists already means that).
			if name != "" && name != o.name {
				if _, err := tx.Exec(ctx, `UPDATE correlation_override SET service_name = $2 WHERE id::text = $1`, o.id, name); err != nil {
					h.fail(w, r, "store the override", err)
					return
				}
				if err := tx.Commit(ctx); err != nil {
					h.fail(w, r, "store the override", err)
					return
				}
				h.Auth.Audit(ctx, auth.PrincipalFrom(ctx), "correlation.override.update", o.id, map[string]any{"serviceName": o.name}, map[string]any{"serviceName": name})
				h.changed()
				o.name = name
			} else {
				_ = tx.Rollback(ctx)
			}
			items, err := h.overrideItems(ctx, []rawOverride{o}, true)
			if err != nil {
				h.fail(w, r, "read the override", err)
				return
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{"override": items[0], "existing": true, "supersedes": []string{}})
			return
		}
	}
	actor := "system"
	if p := auth.PrincipalFrom(ctx); p != nil {
		actor = p.Username
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO correlation_override (type, entity_ids, created_by, created_at, service_name) VALUES ($1, $2::uuid[], $3, $4, nullif($5, '')) RETURNING id::text`,
		req.Type, ids, actor, h.now(), name).Scan(&id); err != nil {
		h.fail(w, r, "store the override", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		h.fail(w, r, "store the override", err)
		return
	}
	created := map[string]any{"type": req.Type, "entityIds": ids}
	if name != "" {
		created["serviceName"] = name
	}
	h.Auth.Audit(ctx, auth.PrincipalFrom(ctx), "correlation.override.create", id, nil, created)
	h.changed()

	raws, err := h.loadOverrides(ctx, h.Pool)
	if err != nil {
		h.fail(w, r, "read the override", err)
		return
	}
	items, err := h.overrideItems(ctx, raws, true)
	if err != nil {
		h.fail(w, r, "read the override", err)
		return
	}
	supersedes := []string{}
	var mine OverrideItem
	for _, it := range items {
		if it.ID == id {
			mine = it
		}
		if it.By == id {
			supersedes = append(supersedes, it.ID)
		}
	}
	httpx.WriteJSON(w, http.StatusCreated, map[string]any{"override": mine, "existing": false, "supersedes": supersedes})
}

type patchOverrideReq struct {
	// ServiceName is required: a string sets the name, null (or a blank string) gives the automatic name back.
	ServiceName json.RawMessage `json:"serviceName"`
}

// patchOverride changes the one thing of an override that can change, the name of its service (one_programme only). null or a blank name
// clears it: the next engine run, which this asks for, gives the automatic name back. Putting the name it has already changes nothing, writes
// nothing and is not audited (`changed: false`).
func (h *Handlers) patchOverride(w http.ResponseWriter, r *http.Request) {
	var req patchOverrideReq
	if !httpx.Decode(w, r, &req) {
		return
	}
	bad := func(msg string) {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "invalid override", httpx.FieldError{Field: "serviceName", Code: "invalid", Message: msg})
	}
	if len(bytes.TrimSpace(req.ServiceName)) == 0 {
		bad("required: a name, or null to give the automatic name back")
		return
	}
	var raw *string
	if err := json.Unmarshal(req.ServiceName, &raw); err != nil {
		bad("must be a string or null")
		return
	}
	id := r.PathValue("id")
	ctx := r.Context()
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		h.fail(w, r, "change the override", err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var o rawOverride
	err = tx.QueryRow(ctx, `SELECT id::text, type, entity_ids::text[], created_by, to_char(created_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), coalesce(service_name, '')
		FROM correlation_override WHERE id::text = $1 AND type NOT IN ('`+service.OverrideDifferentReleased+`','`+service.OverrideOneReleased+`') FOR UPDATE`, id).
		Scan(&o.id, &o.typ, &o.entityIDs, &o.by, &o.at, &o.name)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such override")
		return
	} else if err != nil {
		h.fail(w, r, "change the override", err)
		return
	}
	if o.typ != OverrideTypeOne {
		bad("only a one_programme override can name its service")
		return
	}
	name, msg := cleanName(o.typ, raw)
	if msg != "" {
		bad(msg)
		return
	}
	changed := name != o.name
	if changed {
		if _, err := tx.Exec(ctx, `UPDATE correlation_override SET service_name = nullif($2, '') WHERE id::text = $1`, id, name); err != nil {
			h.fail(w, r, "change the override", err)
			return
		}
		if err := tx.Commit(ctx); err != nil {
			h.fail(w, r, "change the override", err)
			return
		}
		h.Auth.Audit(ctx, auth.PrincipalFrom(ctx), "correlation.override.update", id, map[string]any{"serviceName": o.name}, map[string]any{"serviceName": name})
		h.changed()
		o.name = name
	}
	items, err := h.overrideItems(ctx, []rawOverride{o}, true)
	if err != nil {
		h.fail(w, r, "read the override", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"override": items[0], "changed": changed})
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x := append([]string(nil), a...)
	y := append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// deleteOverride removes an override. The next engine run gives the automatic result back (or the result of the older override it hid).
func (h *Handlers) deleteOverride(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	ctx := r.Context()
	var typ string
	var ids []string
	// A programme override is not deleted at once: it becomes its "released" kind for one engine run, which reads it as "an operator decision
	// a moment ago" so that the services that merge back or split are forwarded (docs/DESIGN_PROGRAMME_LEVEL.md 8.2). The other kinds go.
	tx, err := h.Pool.Begin(ctx)
	if err != nil {
		h.fail(w, r, "remove the override", err)
		return
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	err = tx.QueryRow(ctx, `SELECT type, entity_ids::text[] FROM correlation_override WHERE id::text = $1 AND type NOT IN ('`+service.OverrideDifferentReleased+`','`+service.OverrideOneReleased+`') FOR UPDATE`, id).Scan(&typ, &ids)
	if errors.Is(err, pgx.ErrNoRows) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such override")
		return
	} else if err != nil {
		h.fail(w, r, "remove the override", err)
		return
	}
	if rel := service.ReleasedOf(typ); rel != "" {
		_, err = tx.Exec(ctx, `UPDATE correlation_override SET type = $2 WHERE id::text = $1`, id, rel)
	} else {
		_, err = tx.Exec(ctx, `DELETE FROM correlation_override WHERE id::text = $1`, id)
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		h.fail(w, r, "remove the override", err)
		return
	}
	h.Auth.Audit(ctx, auth.PrincipalFrom(ctx), "correlation.override.delete", id, map[string]any{"type": typ, "entityIds": ids}, nil)
	h.changed()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": id, "removed": true})
}
