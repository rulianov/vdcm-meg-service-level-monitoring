// Package httpx has the small HTTP helpers shared by the API handlers: JSON
// bodies and RFC 9457 problem responses (docs/API_SPEC.md §1).
package httpx

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// MaxBody is the largest request body any handler accepts.
const MaxBody = 1 << 20

// FieldError describes one invalid field.
type FieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Problem is an application/problem+json document.
type Problem struct {
	Type     string       `json:"type,omitempty"`
	Title    string       `json:"title"`
	Status   int          `json:"status"`
	Detail   string       `json:"detail,omitempty"`
	Instance string       `json:"instance,omitempty"`
	Errors   []FieldError `json:"errors,omitempty"`
}

func (p Problem) Error() string { return p.Title + ": " + p.Detail }

// WriteJSON writes v with the given status.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteProblem writes a problem document.
func WriteProblem(w http.ResponseWriter, r *http.Request, status int, detail string, errs ...FieldError) {
	p := Problem{Title: http.StatusText(status), Status: status, Detail: detail, Instance: r.URL.Path, Errors: errs}
	w.Header().Set("Content-Type", "application/problem+json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(p)
}

// Decode reads a JSON body into v. Unknown fields are rejected so that typos
// in requests are visible; it writes the problem response itself and returns
// false on failure.
func Decode(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, MaxBody)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		switch {
		case errors.As(err, &tooBig):
			WriteProblem(w, r, http.StatusRequestEntityTooLarge, "request body too large")
		case errors.Is(err, io.EOF):
			WriteProblem(w, r, http.StatusBadRequest, "request body is empty")
		default:
			WriteProblem(w, r, http.StatusBadRequest, "invalid JSON: "+err.Error())
		}
		return false
	}
	if dec.More() {
		WriteProblem(w, r, http.StatusBadRequest, "request body has trailing data")
		return false
	}
	return true
}
