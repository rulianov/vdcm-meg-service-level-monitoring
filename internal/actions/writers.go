package actions

import (
	"context"
	"fmt"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
)

// CredentialStore is the part of registry.Store the writer source uses.
type CredentialStore interface {
	Credential(ctx context.Context, id, kind string) (*registry.StoredCred, error)
}

// PrivilegedWriters opens a write session with the vDCM's privileged
// credential, decrypted only for the life of the session. It never falls back
// to the read credential: the guest account is read-only on the device.
func PrivilegedWriters(st CredentialStore, keys *crypto.Keyring) WriterSource {
	return func(ctx context.Context, v *registry.VDCM) (DeviceWriter, error) {
		if keys == nil {
			return nil, fmt.Errorf("%w: no master key is configured", vdcm.ErrNoPrivilegedCredential)
		}
		cred, err := st.Credential(ctx, v.ID, "privileged")
		if err != nil || cred == nil || cred.Username == "" || cred.SecretEnc == "" {
			return nil, vdcm.ErrNoPrivilegedCredential
		}
		pw, err := keys.Decrypt(cred.SecretEnc)
		if err != nil || pw.Reveal() == "" {
			return nil, fmt.Errorf("%w: it cannot be decrypted (was the master key changed?)", vdcm.ErrNoPrivilegedCredential)
		}
		w, err := vdcm.NewWriter(vdcm.Config{
			Host: v.MgmtHost, Port: v.RESTPort, Login: cred.Username, Password: pw,
			TLS: vdcm.TLSMode(v.TLSMode), Fingerprint: v.TLSFingerprint,
		})
		if err != nil {
			return nil, err
		}
		return w, nil
	}
}
