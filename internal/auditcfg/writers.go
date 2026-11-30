package auditcfg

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

// PrivilegedWriters returns the WriterSource that opens a write session with
// the vDCM's privileged credential, decrypted only for the lifetime of the
// session. It never falls back to the read credential: a vDCM without a
// privileged credential cannot be remediated.
func PrivilegedWriters(st CredentialStore, keys *crypto.Keyring) WriterSource {
	return func(ctx context.Context, v *registry.VDCM) (SettingsWriter, error) {
		if keys == nil {
			return nil, fmt.Errorf("%w: no master key is configured", ErrNoPrivilegedCredential)
		}
		cred, err := st.Credential(ctx, v.ID, "privileged")
		if err != nil || cred == nil || cred.Username == "" || cred.SecretEnc == "" {
			return nil, ErrNoPrivilegedCredential
		}
		pw, err := keys.Decrypt(cred.SecretEnc)
		if err != nil || pw.Reveal() == "" {
			return nil, fmt.Errorf("%w: it cannot be decrypted (was the master key changed?)", ErrNoPrivilegedCredential)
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
