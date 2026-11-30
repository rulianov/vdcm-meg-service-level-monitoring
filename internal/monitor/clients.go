// Package monitor wires the registry, the adapter, the collector and discovery
// together for the collector role.
package monitor

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
)

// ClientPool hands out one adapter client per vDCM, so that the token and the
// rate limit are shared by every loop that talks to the same device. A client
// is rebuilt when the vDCM's definition changes (its UpdatedAt moves).
type ClientPool struct {
	Store registry.Store
	Keys  *crypto.Keyring

	mu      sync.Mutex
	clients map[string]pooled
}

type pooled struct {
	client  *vdcm.Client
	version time.Time
}

// ErrNoCredential is returned when a vDCM has no usable read credential.
var ErrNoCredential = errors.New("monitor: vDCM has no usable credential")

// Client returns the shared client for a vDCM.
func (p *ClientPool) Client(ctx context.Context, id string) (*vdcm.Client, error) {
	v, err := p.Store.Get(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("load vDCM %s: %w", id, err)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if cur, ok := p.clients[id]; ok && cur.version.Equal(v.UpdatedAt) {
		return cur.client, nil
	}
	cred, err := p.Store.Credential(ctx, id, "read")
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNoCredential, err)
	}
	pw, err := p.Keys.Decrypt(cred.SecretEnc)
	if err != nil {
		return nil, fmt.Errorf("%w: cannot decrypt (was the master key changed?)", ErrNoCredential)
	}
	c, err := vdcm.NewClient(vdcm.Config{
		Host: v.MgmtHost, Port: v.RESTPort, Login: cred.Username, Password: pw,
		TLS: vdcm.TLSMode(v.TLSMode), Fingerprint: v.TLSFingerprint,
	})
	if err != nil {
		return nil, err
	}
	if old, ok := p.clients[id]; ok {
		old.client.Close()
	}
	if p.clients == nil {
		p.clients = map[string]pooled{}
	}
	p.clients[id] = pooled{client: c, version: v.UpdatedAt}
	return c, nil
}

// Forget closes and drops the client of a vDCM that no longer exists.
func (p *ClientPool) Forget(id string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if old, ok := p.clients[id]; ok {
		old.client.Close()
		delete(p.clients, id)
	}
}
