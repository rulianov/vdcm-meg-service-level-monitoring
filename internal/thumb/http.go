package thumb

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/path"
)

// Guard is the part of auth.Service the handlers use.
type Guard interface {
	Require(min auth.Role, next http.HandlerFunc) http.Handler
}

// Source is the service the handlers call (*Service).
type Source interface {
	Positions(ctx context.Context, serviceID string) (Listing, error)
	Image(ctx context.Context, serviceID, positionID string, fresh bool) (Frame, error)
}

// Handlers serves GET /api/v1/services/{id}/thumbnails and
// GET /api/v1/services/{id}/thumbnails/{position}/image (docs/API_SPEC.md §3.3, §3.7).
// Both are for viewers: a picture shows what the service shows to its audience, and the
// load it puts on a device is bounded by the service, not by the caller's role.
type Handlers struct {
	Service Source
	Auth    Guard
	// Groups, if set, makes both routes answer for the whole merged service: any member id lists the positions of all
	// the members (each entity once) and serves a picture of a position of any member.
	Groups Grouper
}

// Register mounts the routes.
func (h *Handlers) Register(mux *http.ServeMux) {
	mux.Handle("GET /api/v1/services/{id}/thumbnails", h.Auth.Require(auth.RoleViewer, h.list))
	mux.Handle("GET /api/v1/services/{id}/thumbnails/{position}/image", h.Auth.Require(auth.RoleViewer, h.image))
}

func (h *Handlers) list(w http.ResponseWriter, r *http.Request) {
	l, err := h.positions(r.Context(), r.PathValue("id"))
	if err != nil {
		h.problem(w, r, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, l)
}

func (h *Handlers) image(w http.ResponseWriter, r *http.Request) {
	fresh := false
	switch r.URL.Query().Get("fresh") {
	case "", "0", "false":
	case "1", "true":
		fresh = true
	default:
		httpx.WriteProblem(w, r, http.StatusBadRequest, "fresh must be 1 or 0",
			httpx.FieldError{Field: "fresh", Code: "invalid", Message: "1 or 0"})
		return
	}
	f, err := h.imageOf(r.Context(), r.PathValue("id"), r.PathValue("position"), fresh)
	if err != nil {
		h.problem(w, r, err)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", f.ContentType)
	hd.Set("Content-Length", strconv.Itoa(len(f.Data)))
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("X-Captured-At", f.CapturedAt.UTC().Format(time.RFC3339))
	if f.Stale {
		hd.Set("X-Thumbnail-Stale", "1")
	}
	// private: the picture shows a customer's programme and must not sit in a shared proxy.
	hd.Set("Cache-Control", "private, max-age="+strconv.Itoa(int(f.MaxAge/time.Second)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(f.Data)
}

// problem maps an error to a status and a problem document. For a capture that failed the
// document carries the reason code in errors[0].code, which the page turns into its placeholder.
func (h *Handlers) problem(w http.ResponseWriter, r *http.Request, err error) {
	var te *Error
	switch {
	case r.Context().Err() != nil:
		// The viewer left; nobody reads an answer.
	case errors.Is(err, path.ErrNoService):
		httpx.WriteProblem(w, r, http.StatusNotFound, "no such service")
	case errors.Is(err, ErrNoPosition):
		httpx.WriteProblem(w, r, http.StatusNotFound, "the service has no such thumbnail position")
	case errors.As(err, &te):
		status := StatusOf(te.Code)
		if status == http.StatusTooManyRequests {
			w.Header().Set("Retry-After", "2")
		}
		httpx.WriteProblem(w, r, status, ReasonText(te.Code),
			httpx.FieldError{Field: "position", Code: te.Code, Message: ReasonText(te.Code)})
	default:
		httpx.WriteProblem(w, r, http.StatusInternalServerError, "could not read the thumbnails")
	}
}

// StatusOf is the HTTP status of a reason code. A position that cannot have a picture (unsupported,
// disabled, no address, nothing on the stream) is 404 as docs/API_SPEC.md says; a device that fails
// is a gateway problem.
func StatusOf(code string) int {
	switch code {
	case ReasonDisabled, ReasonDeviceDisabled, ReasonUnsupportedKind, ReasonNoAddress, ReasonNoVideo:
		return http.StatusNotFound
	case ReasonBusy:
		return http.StatusTooManyRequests
	case ReasonTimeout:
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}
