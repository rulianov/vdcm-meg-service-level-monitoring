package upgrade

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
)

// Authorizer is the part of auth.Service the handlers use.
type Authorizer interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Handlers serves the upgrade API (docs/API_SPEC.md §3.10b).
//
// Roles: an engineer sees packages, jobs, plans, logs and the list of backups. Everything that
// writes to a device, contacts it with the privileged credential, uploads or deletes a package, or
// hands out a settings backup (which holds the device's configuration) needs an administrator.
type Handlers struct {
	Service *Service
	Auth    Authorizer
}

// Minimum roles.
const (
	MinRoleRead  = auth.RoleEngineer
	MinRoleWrite = auth.RoleAdmin
)

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	r, w := MinRoleRead, MinRoleWrite
	mux.Handle("GET /api/v1/upgrade/storage", h.Auth.Require(r, h.storage))
	mux.Handle("GET /api/v1/upgrade/packages", h.Auth.Require(r, h.packages))
	mux.Handle("POST /api/v1/upgrade/packages", h.Auth.Require(w, h.createPackage))
	mux.Handle("GET /api/v1/upgrade/packages/{id}", h.Auth.Require(r, h.getPackage))
	mux.Handle("PUT /api/v1/upgrade/packages/{id}/content", h.Auth.Require(w, h.chunk))
	mux.Handle("DELETE /api/v1/upgrade/packages/{id}", h.Auth.Require(w, h.deletePackage))
	mux.Handle("POST /api/v1/upgrade/plan", h.Auth.Require(r, h.plan))
	mux.Handle("GET /api/v1/upgrade/jobs", h.Auth.Require(r, h.jobs))
	mux.Handle("POST /api/v1/upgrade/jobs", h.Auth.Require(w, h.createJob))
	mux.Handle("GET /api/v1/upgrade/jobs/{id}", h.Auth.Require(r, h.job))
	mux.Handle("GET /api/v1/upgrade/jobs/{id}/events", h.Auth.Require(r, h.events))
	mux.Handle("POST /api/v1/upgrade/jobs/{id}/preflight", h.Auth.Require(w, h.preflight))
	mux.Handle("POST /api/v1/upgrade/jobs/{id}/start", h.Auth.Require(w, h.start))
	mux.Handle("POST /api/v1/upgrade/jobs/{id}/continue", h.Auth.Require(w, h.cont))
	mux.Handle("POST /api/v1/upgrade/jobs/{id}/cancel", h.Auth.Require(w, h.cancel))
	mux.Handle("GET /api/v1/vdcms/{id}/backups", h.Auth.Require(r, h.backups))
	mux.Handle("POST /api/v1/vdcms/{id}/backups", h.Auth.Require(w, h.backupNow))
	mux.Handle("GET /api/v1/upgrade/backups/{id}/download", h.Auth.Require(w, h.download))
}

func principal(r *http.Request) *auth.Principal { return auth.PrincipalFrom(r.Context()) }

func pathID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id := r.PathValue("id")
	if !httpx.IsUUID(id) {
		httpx.WriteProblem(w, r, http.StatusNotFound, "not found")
		return "", false
	}
	return id, true
}

// problem maps a service error to a response.
func problem(w http.ResponseWriter, r *http.Request, err error) {
	var inv *InvalidError
	switch {
	case errors.As(err, &inv):
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, inv.Message, httpx.FieldError{Field: inv.Field, Code: "invalid", Message: inv.Message})
	case errors.Is(err, ErrNotFound):
		httpx.WriteProblem(w, r, http.StatusNotFound, "not found")
	case errors.Is(err, ErrConflict), errors.Is(err, ErrOffset), errors.Is(err, ErrBusyUpload):
		httpx.WriteProblem(w, r, http.StatusConflict, err.Error())
	case errors.Is(err, ErrNoSpace):
		httpx.WriteProblem(w, r, http.StatusInsufficientStorage, err.Error())
	case errors.Is(err, ErrTooLarge):
		httpx.WriteProblem(w, r, http.StatusRequestEntityTooLarge, err.Error())
	case errors.Is(err, ErrChecksum), errors.Is(err, ErrChunkChecksum), errors.Is(err, ErrInvalid):
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, err.Error())
	case errors.Is(err, ErrNotConfigured):
		httpx.WriteProblem(w, r, http.StatusServiceUnavailable, err.Error())
	default:
		httpx.WriteProblem(w, r, http.StatusBadGateway, err.Error())
	}
}

// StorageInfo is the answer of GET /upgrade/storage.
type StorageInfo struct {
	Space
	// UsedBytes is what the stored packages take.
	UsedBytes int64 `json:"usedBytes"`
	// Warning says when the disk is nearly full.
	Warning string `json:"warning,omitempty"`
}

func (h *Handlers) storage(w http.ResponseWriter, r *http.Request) {
	sp := h.Service.Files.Space()
	info := StorageInfo{Space: sp}
	if pkgs, err := h.Service.Store.Packages(r.Context()); err == nil {
		for _, p := range pkgs {
			if p.State != PackageFailed {
				info.UsedBytes += p.Received
			}
		}
	}
	if sp.Error == "" && sp.TotalBytes > 0 && sp.FreeBytes-sp.MinFreeBytes < 3_000_000_000 {
		info.Warning = fmt.Sprintf("Only %s free on the package disk (%s must stay free): a 3 GB package does not fit. Delete old packages.", gb(sp.FreeBytes), gb(sp.MinFreeBytes))
	}
	httpx.WriteJSON(w, http.StatusOK, info)
}

func (h *Handlers) packages(w http.ResponseWriter, r *http.Request) {
	ps, err := h.Service.Store.Packages(r.Context())
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": ps})
}

func (h *Handlers) createPackage(w http.ResponseWriter, r *http.Request) {
	var req PackageRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	p, err := h.Service.CreatePackage(r.Context(), principal(r), req)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, p)
}

func (h *Handlers) getPackage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	p, err := h.Service.PackageStatus(r.Context(), id)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

// chunk appends one chunk: PUT /upgrade/packages/{id}/content?offset=N, raw bytes, optional header
// X-Chunk-SHA256. A chunk that does not start at the received offset is refused with 409 and the
// offset, so the browser resumes from there.
func (h *Handlers) chunk(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	offset, err := strconv.ParseInt(r.URL.Query().Get("offset"), 10, 64)
	if err != nil || offset < 0 {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "offset: a non-negative integer is required",
			httpx.FieldError{Field: "offset", Code: "invalid", Message: "a non-negative integer is required"})
		return
	}
	if r.ContentLength > MaxChunk {
		httpx.WriteProblem(w, r, http.StatusRequestEntityTooLarge, fmt.Sprintf("a chunk is at most %d bytes", MaxChunk))
		return
	}
	// A slow link may need more than the server's 2-minute read deadline for one chunk.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(10 * time.Minute))
	p, err := h.Service.AppendChunk(r.Context(), principal(r), id, offset, r.Body, r.Header.Get("X-Chunk-SHA256"))
	if err != nil {
		if errors.Is(err, ErrOffset) {
			httpx.WriteProblem(w, r, http.StatusConflict, err.Error(),
				httpx.FieldError{Field: "offset", Code: "offset", Message: strconv.FormatInt(p.Received, 10)})
			return
		}
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

func (h *Handlers) deletePackage(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := h.Service.DeletePackage(r.Context(), principal(r), id); err != nil {
		problem(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handlers) plan(w http.ResponseWriter, r *http.Request) {
	var req JobRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	p, err := h.Service.Plan(r.Context(), req)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, p)
}

func (h *Handlers) jobs(w http.ResponseWriter, r *http.Request) {
	vdcmID := r.URL.Query().Get("vdcmId")
	if vdcmID != "" && !httpx.IsUUID(vdcmID) {
		httpx.WriteProblem(w, r, http.StatusUnprocessableEntity, "vdcmId: not a device id")
		return
	}
	js, err := h.Service.Store.Jobs(r.Context(), vdcmID, 50)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": js})
}

func (h *Handlers) createJob(w http.ResponseWriter, r *http.Request) {
	var req JobRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	j, err := h.Service.CreateJob(r.Context(), principal(r), req)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, j)
}

func (h *Handlers) job(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	j, err := h.Service.Job(r.Context(), id)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, j)
}

func (h *Handlers) events(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	ev, err := h.Service.Store.Events(r.Context(), id, 500)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": ev})
}

func (h *Handlers) preflight(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	j, err := h.Service.RunPreflight(r.Context(), principal(r), id)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, j)
}

func (h *Handlers) start(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req StartRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	j, err := h.Service.Start(r.Context(), principal(r), id, req)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, j)
}

func (h *Handlers) cont(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req ContinueRequest
	if !httpx.Decode(w, r, &req) {
		return
	}
	j, err := h.Service.Continue(r.Context(), principal(r), id, req)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusAccepted, j)
}

func (h *Handlers) cancel(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	j, err := h.Service.Cancel(r.Context(), principal(r), id)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, j)
}

func (h *Handlers) backups(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	bs, err := h.Service.Store.Backups(r.Context(), id, 50)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": bs})
}

func (h *Handlers) backupNow(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	b, err := h.Service.BackupNow(r.Context(), principal(r), id)
	if err != nil {
		problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusCreated, b)
}

func (h *Handlers) download(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	b, content, err := h.Service.Store.Backup(r.Context(), id)
	if err != nil {
		problem(w, r, err)
		return
	}
	h.Service.record(r.Context(), principal(r), AuditBackupGet, b.FileName, nil, map[string]any{"backupId": b.ID, "vdcmId": b.VDCMID})
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+b.FileName+`"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(content)))
	w.Header().Set("X-Content-SHA256", b.SHA256)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}
