package vdcmxlsx

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/textmatch"
)

const xlsxType = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"

// Handlers serves the Excel export, the template and the import.
type Handlers struct {
	// Reg validates and stores; it must have a store that can apply batches.
	Reg  *registry.Handlers
	Auth registry.Authorizer
	// Now is the clock (tests); nil means time.Now.
	Now func() time.Time

	mu sync.Mutex // one import at a time
}

func (h *Handlers) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

// Register mounts the routes. More specific than /vdcms/{id}, so the mux
// picks these for their literal paths.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/vdcms/export.xlsx", h.Auth.Require(auth.RoleViewer, h.export))
	mux.Handle("GET /api/v1/vdcms/import-template.xlsx", h.Auth.Require(auth.RoleViewer, h.template))
	mux.Handle("POST /api/v1/vdcms/import", h.Auth.Require(auth.RoleAdmin, h.importFile))
}

func (h *Handlers) sendXLSX(w http.ResponseWriter, name string, data []byte) {
	w.Header().Set("Content-Type", xlsxType)
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(data)
}

func (h *Handlers) export(w http.ResponseWriter, r *http.Request) {
	bs, ok := h.Reg.Store.(registry.BatchStore)
	if !ok {
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, "export is not available with this store")
		return
	}
	q := r.URL.Query()
	f, err := h.Reg.FilterFromQuery(r.Context(), q)
	var pe *registry.ProductError
	switch {
	case errors.As(err, &pe):
		httpx.WriteProblem(w, r, http.StatusBadRequest, pe.Error())
		return
	case err != nil:
		httpx.WriteProblem(w, r, http.StatusBadRequest, err.Error())
		return
	}
	vs, err := bs.List(r.Context(), f)
	if textmatch.IsPatternError(err) {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "q is not a regular expression the database accepts: simplify it")
		return
	}
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not list devices")
		return
	}
	groups, err := bs.HAGroups(r.Context())
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not list HA groups")
		return
	}
	data, err := Export(vs, groups)
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not build the workbook")
		return
	}
	h.sendXLSX(w, "vdcms-"+h.now().UTC().Format("20060102-150405")+".xlsx", data)
}

func (h *Handlers) template(w http.ResponseWriter, r *http.Request) {
	data, err := Template()
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not build the workbook")
		return
	}
	h.sendXLSX(w, "vdcm-import-template.xlsx", data)
}

// ---- import -----------------------------------------------------------------

type fileInfo struct {
	Name   string `json:"name"`
	Format string `json:"format"`
	Size   int    `json:"sizeBytes"`
	SHA256 string `json:"sha256"`
}

type totals struct {
	Rows      int `json:"rows"`
	Create    int `json:"create"`
	Update    int `json:"update"`
	Unchanged int `json:"unchanged"`
	Error     int `json:"error"`
}

type columnsInfo struct {
	Recognized []string `json:"recognized"`
	Ignored    []string `json:"ignored"`
	Unknown    []string `json:"unknown"`
}

// importResponse is the plan of an import and, after an apply, its result.
type importResponse struct {
	DryRun   bool               `json:"dryRun"`
	Applied  bool               `json:"applied"`
	PlanID   string             `json:"planId"`
	CanApply bool               `json:"canApply"`
	File     fileInfo           `json:"file"`
	Totals   totals             `json:"totals"`
	Rows     []registry.RowPlan `json:"rows"`
	Warnings []string           `json:"warnings"`
	Notice   string             `json:"notice"`
	Columns  columnsInfo        `json:"columns"`
	// Set when the request failed (it is then also a problem document).
	Title  string `json:"title,omitempty"`
	Status int    `json:"status,omitempty"`
	Detail string `json:"detail,omitempty"`
}

const notice = "An import never deletes or disables a device: devices that are not in the file are left as they are."

// readUpload returns the first file part of a multipart body, kept in memory.
func readUpload(w http.ResponseWriter, r *http.Request) (name string, data []byte, err error) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxFileBytes+(256<<10))
	mr, err := r.MultipartReader()
	if err != nil {
		return "", nil, &FileError{Msg: "send the file as multipart/form-data in the field \"file\""}
	}
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			return "", nil, &FileError{Msg: "no file was sent in the field \"file\""}
		}
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				return "", nil, &FileError{Msg: "the file is larger than 5 MB", TooLarge: true}
			}
			return "", nil, &FileError{Msg: "the upload could not be read"}
		}
		if part.FormName() != "file" {
			_, _ = io.Copy(io.Discard, io.LimitReader(part, 1<<16))
			continue
		}
		data, err = io.ReadAll(io.LimitReader(part, MaxFileBytes+1))
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				return "", nil, &FileError{Msg: "the file is larger than 5 MB", TooLarge: true}
			}
			return "", nil, &FileError{Msg: "the upload could not be read"}
		}
		return part.FileName(), data, nil
	}
}

func (h *Handlers) importFile(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	dryRun := q.Get("dryRun") != "false" // a dry run unless asked otherwise
	if q.Get("dryRun") != "" && q.Get("dryRun") != "true" && q.Get("dryRun") != "false" {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "dryRun must be true or false")
		return
	}
	if !dryRun && q.Get("confirm") != "true" {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "applying an import needs confirm=true")
		return
	}
	if !h.mu.TryLock() {
		httpx.WriteProblem(w, r, http.StatusConflict, "another import is running")
		return
	}
	defer h.mu.Unlock()

	name, data, err := readUpload(w, r)
	var perr *FileError
	var parsed *Parsed
	if err == nil {
		parsed, err = Parse(name, data)
	}
	if errors.As(err, &perr) {
		code := http.StatusUnprocessableEntity
		if perr.TooLarge {
			code = http.StatusRequestEntityTooLarge
		}
		httpx.WriteProblem(w, r, code, perr.Msg)
		return
	}
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusBadRequest, "the upload could not be read")
		return
	}

	ctx := r.Context()
	plan, err := h.Reg.PlanImport(ctx, parsed.Records)
	if errors.Is(err, registry.ErrBulkUnavailable) {
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, err.Error())
		return
	}
	if err != nil {
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not check the file against the registry")
		return
	}
	sum := sha256.Sum256(data)
	resp := h.response(plan, parsed, fileInfo{Name: safeName(name), Format: parsed.Format, Size: len(data), SHA256: hex.EncodeToString(sum[:])})
	resp.DryRun = dryRun
	if dryRun {
		httpx.WriteJSON(w, http.StatusOK, resp)
		return
	}

	if expect := q.Get("planId"); expect != "" && expect != resp.PlanID {
		resp.fail(http.StatusConflict, "the registry changed since the preview: review the new plan and apply again")
		httpx.WriteJSON(w, http.StatusConflict, resp)
		return
	}
	if plan.HasErrors() {
		resp.fail(http.StatusUnprocessableEntity, "the file has errors; nothing was stored")
		httpx.WriteJSON(w, http.StatusUnprocessableEntity, resp)
		return
	}
	failedRow, err := h.Reg.ApplyImport(ctx, plan)
	if err != nil {
		resp = h.response(plan, parsed, resp.File)
		resp.DryRun = false
		status := http.StatusInternalServerError
		detail := "the import failed; nothing was stored"
		if failedRow != 0 {
			status = http.StatusConflict
			detail = "the import failed at one row; nothing was stored"
		}
		resp.fail(status, detail)
		httpx.WriteJSON(w, status, resp)
		return
	}
	resp = h.response(plan, parsed, resp.File)
	resp.DryRun, resp.Applied, resp.CanApply = false, true, false
	// Counts and a file digest only: no names, hosts, credentials or file name.
	h.Auth.Audit(context.WithoutCancel(ctx), auth.PrincipalFrom(ctx), "vdcm.import", "vdcms", nil, map[string]any{
		"format": parsed.Format, "fileSha256": resp.File.SHA256[:16], "rows": resp.Totals.Rows,
		"created": resp.Totals.Create, "updated": resp.Totals.Update, "unchanged": resp.Totals.Unchanged,
		"retargeted": plan.Retargeted(),
	})
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (resp *importResponse) fail(status int, detail string) {
	resp.Title, resp.Status, resp.Detail = http.StatusText(status), status, detail
	resp.CanApply = false
}

func safeName(n string) string {
	n = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, n)
	if i := strings.LastIndexAny(n, `/\`); i >= 0 {
		n = n[i+1:]
	}
	if len(n) > 120 {
		n = n[:120]
	}
	return n
}

func (h *Handlers) response(plan *registry.ImportPlan, p *Parsed, fi fileInfo) *importResponse {
	c := plan.Counts()
	resp := &importResponse{
		File: fi, Rows: plan.Rows, Warnings: append([]string{}, p.Warnings...), Notice: notice,
		Totals: totals{Rows: len(plan.Rows), Create: c[registry.ActionCreate], Update: c[registry.ActionUpdate],
			Unchanged: c[registry.ActionUnchanged], Error: c[registry.ActionError]},
		Columns: columnsInfo{Recognized: orEmpty(p.Recognized), Ignored: orEmpty(p.Ignored), Unknown: orEmpty(p.Unknown)},
	}
	resp.CanApply = !plan.HasErrors() && c[registry.ActionCreate]+c[registry.ActionUpdate] > 0
	resp.PlanID = planID(fi.SHA256, plan.Rows)
	return resp
}

func orEmpty(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

// planID identifies a file together with what applying it would do now, so that
// an apply can insist on exactly the plan the user looked at.
func planID(fileSHA string, rows []registry.RowPlan) string {
	type brief struct {
		Row     int                    `json:"r"`
		Action  string                 `json:"a"`
		ID      string                 `json:"i"`
		Changes []registry.FieldChange `json:"c"`
	}
	b := make([]brief, len(rows))
	for i, r := range rows {
		b[i] = brief{r.Row, r.Action, r.ID, r.Changes}
	}
	enc, _ := json.Marshal(b)
	sum := sha256.Sum256(append([]byte(fileSHA+":"), enc...))
	return hex.EncodeToString(sum[:16])
}
