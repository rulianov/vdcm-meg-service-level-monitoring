package splice

import (
	"context"
	"errors"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Reader is the part of the adapter client the splice loops use. *vdcm.Client satisfies it. Both methods are plain
// GETs; offered is false, with a nil error, when the device or account does not serve the resource.
type Reader interface {
	SpliceConfig(ctx context.Context, outputServiceID string) (vdcm.SpliceConfig, bool, error)
	DpiStatus(ctx context.Context, outputServiceID string) (vdcm.DpiStatus, bool, error)
}

// ReaderSource returns the reader of a registered vDCM.
type ReaderSource func(ctx context.Context, vdcmID string) (Reader, error)

// fatal reports whether an error from the device means that the round cannot go on (as opposed to one resource that
// this device or account does not serve): the device is unreachable, refuses the login or the certificate, or is busy.
func fatal(err error) bool {
	return errors.Is(err, vdcm.ErrUnreachable) || errors.Is(err, vdcm.ErrAuth) || errors.Is(err, vdcm.ErrTLS) ||
		errors.Is(err, vdcm.ErrBusy)
}
