package query

import (
	"net/http"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// The soak and flap parameters per alarm category (docs/API_SPEC.md §3.12,
// docs/ARCHITECTURE.md §8.3). The engine reads them within 30 s of a change.

func (h *Handlers) registerAlarmPolicy(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/alarm-policy", h.Auth.Require(auth.RoleAdmin, h.getAlarmPolicy))
	mux.Handle("PUT /api/v1/alarm-policy", h.Auth.Require(auth.RoleAdmin, h.putAlarmPolicy))
}

type classPolicy struct {
	Category    string    `json:"category"`
	RaiseSoakS  int       `json:"raiseSoakS"`
	ClearSoakS  int       `json:"clearSoakS"`
	FlapCount   int       `json:"flapCount"`
	FlapWindowS int       `json:"flapWindowS"`
	FlapHoldS   int       `json:"flapHoldS"`
	UpdatedAt   time.Time `json:"updatedAt"`
	UpdatedBy   string    `json:"updatedBy"`
}

type policyOverride struct {
	ID          string  `json:"id"`
	TypeID      *int    `json:"typeId,omitempty"`
	Name        *string `json:"name,omitempty"`
	RaiseSoakS  *int    `json:"raiseSoakS,omitempty"`
	ClearSoakS  *int    `json:"clearSoakS,omitempty"`
	FlapCount   *int    `json:"flapCount,omitempty"`
	FlapWindowS *int    `json:"flapWindowS,omitempty"`
	FlapHoldS   *int    `json:"flapHoldS,omitempty"`
}

func (h *Handlers) policyBody(r *http.Request) (map[string]any, error) {
	classes := []classPolicy{}
	rows, err := h.Pool.Query(r.Context(), `SELECT category, raise_soak_s, clear_soak_s, flap_count, flap_window_s, flap_hold_s, updated_at, updated_by
		FROM alarm_class_policy ORDER BY (category = '*') DESC, category`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var c classPolicy
		if err := rows.Scan(&c.Category, &c.RaiseSoakS, &c.ClearSoakS, &c.FlapCount, &c.FlapWindowS, &c.FlapHoldS, &c.UpdatedAt, &c.UpdatedBy); err != nil {
			rows.Close()
			return nil, err
		}
		classes = append(classes, c)
	}
	rows.Close()
	overrides := []policyOverride{}
	orows, err := h.Pool.Query(r.Context(), `SELECT id::text, type_id, name, raise_soak_s, clear_soak_s, flap_count, flap_window_s, flap_hold_s
		FROM alarm_policy ORDER BY type_id NULLS LAST, name`)
	if err != nil {
		return nil, err
	}
	defer orows.Close()
	for orows.Next() {
		var o policyOverride
		if err := orows.Scan(&o.ID, &o.TypeID, &o.Name, &o.RaiseSoakS, &o.ClearSoakS, &o.FlapCount, &o.FlapWindowS, &o.FlapHoldS); err != nil {
			return nil, err
		}
		overrides = append(overrides, o)
	}
	return map[string]any{"classes": classes, "overrides": overrides}, nil
}

func (h *Handlers) getAlarmPolicy(w http.ResponseWriter, r *http.Request) {
	body, err := h.policyBody(r)
	if err != nil {
		h.fail(w, r, "read the alarm policy", err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, body)
}

type putPolicy struct {
	Classes []struct {
		Category    string `json:"category"`
		RaiseSoakS  int    `json:"raiseSoakS"`
		ClearSoakS  int    `json:"clearSoakS"`
		FlapCount   int    `json:"flapCount"`
		FlapWindowS int    `json:"flapWindowS"`
		FlapHoldS   int    `json:"flapHoldS"`
	} `json:"classes"`
}

var policyCategories = map[string]bool{"*": true, "loss": true, "etr290_p1": true, "etr290_p2": true, "etr290_p3": true, "av": true,
	"redundancy": true, "equipment": true, "ca": true, "packager": true, "timing": true, "licence": true, "other": true}

// putAlarmPolicy changes the listed categories; the others keep their values.
// The per-alarm overrides are read here but edited with the alarm policy table
// (M5-08), which also needs the category and severity columns.
func (h *Handlers) putAlarmPolicy(w http.ResponseWriter, r *http.Request) {
	var req putPolicy
	if !httpx.Decode(w, r, &req) {
		return
	}
	var errs []httpx.FieldError
	bad := func(field, msg string) {
		errs = append(errs, httpx.FieldError{Field: field, Code: "invalid", Message: msg})
	}
	if len(req.Classes) == 0 {
		bad("classes", "list at least one category")
	}
	for i, c := range req.Classes {
		f := func(n string) string { return "classes[" + itoa(i) + "]." + n }
		switch {
		case !policyCategories[c.Category]:
			bad(f("category"), "unknown category")
		case c.RaiseSoakS < 0 || c.RaiseSoakS > 3600:
			bad(f("raiseSoakS"), "0 to 3600 seconds")
		case c.ClearSoakS < 0 || c.ClearSoakS > 3600:
			bad(f("clearSoakS"), "0 to 3600 seconds")
		case c.FlapCount < 2 || c.FlapCount > 100:
			bad(f("flapCount"), "2 to 100 changes")
		case c.FlapWindowS < 10 || c.FlapWindowS > 86400:
			bad(f("flapWindowS"), "10 to 86400 seconds")
		case c.FlapHoldS < 10 || c.FlapHoldS > 86400:
			bad(f("flapHoldS"), "10 to 86400 seconds")
		}
	}
	if len(errs) > 0 {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "the alarm policy is invalid", errs...)
		return
	}
	before, err := h.policyBody(r)
	if err != nil {
		h.fail(w, r, "read the alarm policy", err)
		return
	}
	tx, err := h.Pool.Begin(r.Context())
	if err != nil {
		h.fail(w, r, "change the alarm policy", err)
		return
	}
	defer tx.Rollback(r.Context()) //nolint:errcheck
	now, by := h.Clock.Now(), actorOf(r)
	for _, c := range req.Classes {
		if _, err := tx.Exec(r.Context(), `INSERT INTO alarm_class_policy (category, raise_soak_s, clear_soak_s, flap_count, flap_window_s, flap_hold_s, updated_at, updated_by)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT (category) DO UPDATE SET raise_soak_s=$2, clear_soak_s=$3, flap_count=$4, flap_window_s=$5, flap_hold_s=$6, updated_at=$7, updated_by=$8`,
			c.Category, c.RaiseSoakS, c.ClearSoakS, c.FlapCount, c.FlapWindowS, c.FlapHoldS, now, by); err != nil {
			h.fail(w, r, "change the alarm policy", err)
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		h.fail(w, r, "change the alarm policy", err)
		return
	}
	after, err := h.policyBody(r)
	if err != nil {
		h.fail(w, r, "read the alarm policy", err)
		return
	}
	h.audit(r, "alarm_policy.update", "alarm_class_policy", before["classes"], after["classes"])
	httpx.WriteJSON(w, http.StatusOK, after)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}
