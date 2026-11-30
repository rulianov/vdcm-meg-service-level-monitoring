package registry

import (
	"strings"

	"vdcm-monitor/internal/api/httpx"
)

// Retargeting. The stored credentials of a device are sent to whatever its definition points at: the management
// host, the REST port, the metrics ports and the way the certificate is checked. A change of any of them points the
// credentials at a different endpoint, so the stored password must never follow it (docs/AUDIT_2026-11-13.md S-1:
// an engineer could otherwise PATCH mgmtHost to a machine they control and collect the password). An update that
// retargets a device has to carry fresh credentials, which then replace the stored ones.

// retargetedFields names what an update changes about where the credentials go, in words for a message; it is empty
// when the update does not retarget the device. Values are compared in their normalised form (host without regard to
// case, a trailing dot or the spelling of an IP literal; fingerprint without colons and case), so writing the stored
// value again is not a change. The fingerprint counts only while the mode is pinned.
func retargetedFields(cur, merged *VDCM) []string {
	var out []string
	if HostKey(cur.MgmtHost) != HostKey(merged.MgmtHost) {
		out = append(out, "management host")
	}
	if cur.RESTPort != merged.RESTPort {
		out = append(out, "REST port")
	}
	if cur.MetricsSvcPort != merged.MetricsSvcPort {
		out = append(out, "service metrics port")
	}
	if cur.MetricsHostPort != merged.MetricsHostPort {
		out = append(out, "host metrics port")
	}
	if cur.TLSMode != merged.TLSMode {
		out = append(out, "TLS mode")
	}
	if merged.TLSMode == TLSPinned && NormalizeFingerprint(cur.TLSFingerprint) != NormalizeFingerprint(merged.TLSFingerprint) {
		out = append(out, "TLS fingerprint")
	}
	return out
}

// hasPrivilegedCredential reports whether a privileged credential is stored for the device.
func hasPrivilegedCredential(v *VDCM) bool { return v.HasPrivPass || v.PrivUser != "" }

// fullCred reports whether an update carries both parts of a credential.
func fullCred(c *credPatchIn) bool { return c != nil && c.Username != nil && c.Password != nil }

// retargetCredentialError is the 422 field error of an update that retargets the device without the credentials
// to go with it, or nil when the credentials are there (or no retarget happens). The syntax of what is supplied
// (non-empty, length) is checked with the other credential fields.
func retargetCredentialError(cur *VDCM, req *updateReq, fields []string) *httpx.FieldError {
	if len(fields) == 0 {
		return nil
	}
	var read, priv *credPatchIn
	if req.Credentials != nil {
		read, priv = req.Credentials.Read, req.Credentials.Privileged
	}
	needPriv := hasPrivilegedCredential(cur) && !req.RemovePrivileged
	if fullCred(read) && (!needPriv || fullCred(priv)) {
		return nil
	}
	msg := "This change (" + strings.Join(fields, ", ") + ") points the stored credentials at a different endpoint, so the stored " +
		"password is not reused: send credentials.read with a username and password"
	if hasPrivilegedCredential(cur) {
		msg += ", and credentials.privileged with a username and password (or removePrivileged)"
	}
	msg += ". They replace the stored ones."
	return &httpx.FieldError{Field: "credentials", Code: "credentials_required", Message: msg}
}
