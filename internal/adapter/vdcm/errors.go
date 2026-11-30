package vdcm

import (
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
)

// Typed errors let callers decide reachability without parsing strings
// (docs/API_SPEC.md §7.4).
var (
	ErrUnreachable  = errors.New("vdcm unreachable")
	ErrTLS          = errors.New("vdcm tls verification failed")
	ErrAuth         = errors.New("vdcm authentication failed")
	ErrForbidden    = errors.New("vdcm forbids this request")
	ErrBusy         = errors.New("vdcm busy")
	ErrNotSupported = errors.New("vdcm does not support this request")
	ErrDecode       = errors.New("vdcm response not understood")
	// ErrMethodNotAllowed is raised by the adapter itself when asked to send a
	// request that the read-only client must never send.
	ErrMethodNotAllowed = errors.New("request not permitted by the read-only adapter")
)

// StatusError carries the HTTP status behind a typed error.
type StatusError struct {
	Kind   error
	Status int
	Path   string
	Body   string
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("%v: %s returned HTTP %d", e.Kind, e.Path, e.Status)
}
func (e *StatusError) Unwrap() error { return e.Kind }

// classifyStatus maps an HTTP status to a typed error, or nil for success.
func classifyStatus(path string, status int, body []byte) error {
	var kind error
	switch {
	case status >= 200 && status < 300:
		return nil
	case status == http.StatusUnauthorized:
		kind = ErrAuth
	case status == http.StatusForbidden:
		kind = ErrForbidden
	case status == http.StatusNotFound, status == http.StatusGone, status == http.StatusMethodNotAllowed:
		kind = ErrNotSupported
	case status == http.StatusTooManyRequests, status == http.StatusServiceUnavailable:
		kind = ErrBusy
	default:
		kind = ErrDecode
		if status >= 500 {
			// A device-side failure on one endpoint: report it, but let callers
			// treat it as that endpoint failing rather than the vDCM being down.
			kind = errDeviceFailure
		}
	}
	b := body
	if len(b) > 200 {
		b = b[:200]
	}
	return &StatusError{Kind: kind, Status: status, Path: path, Body: string(b)}
}

// ErrDeviceFailure marks an HTTP 5xx other than 503 (for example the 500 that
// LinearTranscodeServices returned on a lab transcoder).
var errDeviceFailure = errors.New("vdcm endpoint failed")

// ErrEndpointFailed is the exported form of errDeviceFailure.
var ErrEndpointFailed = errDeviceFailure

// classifyTransport maps a transport-level error to a typed error.
func classifyTransport(err error) error {
	var (
		unknownAuth x509.UnknownAuthorityError
		hostErr     x509.HostnameError
		certInvalid x509.CertificateInvalidError
		netErr      net.Error
	)
	switch {
	case errors.Is(err, ErrTLS), errors.Is(err, ErrDecode):
		// Already typed: an oversized body is a bad answer, not an unreachable device.
		return err
	case errors.As(err, &unknownAuth), errors.As(err, &hostErr), errors.As(err, &certInvalid):
		return fmt.Errorf("%w: %v", ErrTLS, err)
	case errors.As(err, &netErr):
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	default:
		return fmt.Errorf("%w: %v", ErrUnreachable, err)
	}
}
