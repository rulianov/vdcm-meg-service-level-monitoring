package registry

import (
	"context"

	"vdcm-monitor/internal/correlation"
)

// Store is the persistence the registry needs.
type Store interface {
	Create(ctx context.Context, v *VDCM, read CredInput, priv *CredInput) error
	Get(ctx context.Context, id string) (*VDCM, error)
	List(ctx context.Context, f Filter) ([]VDCM, error)
	Update(ctx context.Context, id string, p Patch) (*VDCM, error)
	// SoftDelete marks the vDCM removed; its history is kept.
	SoftDelete(ctx context.Context, id string) error
	// Credential returns the stored credential of the given kind ("read" or "privileged").
	Credential(ctx context.Context, id, kind string) (*StoredCred, error)
	HAGroupExists(ctx context.Context, id string) (bool, error)
	// HAState reads the HA groups and the devices that are in one or declare a role: what the membership rules
	// (correlation.ResolveMembership) judge a change against.
	HAState(ctx context.Context) (correlation.HAState, error)
}
