package registry

import (
	"context"
	"net/http"
	"strings"

	"vdcm-monitor/internal/api/httpx"
	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/devicetag"
	"vdcm-monitor/internal/platform/crypto"
)

// problem is a failed validation or preparation step with the HTTP status it
// maps to. The create and update handlers and the bulk import share the
// functions below, so a device is validated the same way however it arrives.
type problem struct {
	Status int
	Detail string
	Errs   []httpx.FieldError
}

func (p *problem) write(w http.ResponseWriter, r *http.Request) {
	httpx.WriteProblem(w, r, p.Status, p.Detail, p.Errs...)
}

// tagsProblem is the 400 for tags that break the limits (devicetag.Normalize): it says which limit.
func tagsProblem(err error) *problem {
	return &problem{Status: http.StatusBadRequest, Detail: err.Error(),
		Errs: []httpx.FieldError{{Field: "tags", Code: "invalid", Message: err.Error()}}}
}

func invalid(errs ...httpx.FieldError) *problem {
	return &problem{Status: http.StatusUnprocessableEntity, Detail: "invalid device", Errs: errs}
}

// preparedCreate is a validated create request, ready for Store.Create except
// for the certificate pin, which needs a network round trip (NeedFingerprint).
type preparedCreate struct {
	V               *VDCM
	Read            CredInput
	Priv            *CredInput
	NeedFingerprint bool
	// Warnings are things the request is allowed to do but should not (an HA role without a group).
	Warnings []string
}

// prepareCreate applies the defaults, validates the request, checks the target
// and the HA group and encrypts the credentials. It does not touch the device.
func (h *Handlers) prepareCreate(ctx context.Context, req *createReq) (*preparedCreate, *problem) {
	req.defaults()
	errs := validateFields(req.Name, req.MgmtHost, req.RESTPort, req.MetricsSvcPort, req.MetricsHostPort, req.TLS.Mode, req.TLS.Fingerprint, req.HA.Role)
	errs = append(errs, credErrors("credentials.read", req.Credentials.Read, true)...)
	errs = append(errs, credErrors("credentials.privileged", req.Credentials.Privileged, false)...)
	errs = append(errs, validateProduct(req.Product)...)
	tags, tagErr := devicetag.Normalize(req.Tags)
	if tagErr != nil {
		return nil, tagsProblem(tagErr)
	}
	req.Tags = tags
	if len(errs) > 0 {
		return nil, invalid(errs...)
	}
	if err := CheckTarget(ctx, req.MgmtHost, h.AllowLoopback); err != nil {
		return nil, invalid(httpx.FieldError{Field: "mgmtHost", Code: "not_allowed", Message: err.Error()})
	}
	pc := &preparedCreate{}
	group, role := "", req.HA.Role
	if req.HA.GroupID != nil {
		group = *req.HA.GroupID
		if group == "" {
			return nil, invalid(httpx.FieldError{Field: "ha.groupId", Code: "unknown", Message: "no such HA group"})
		}
	}
	var haGroup *string
	if !req.skipHA {
		// One membership writer, one validation: the group as it will be, with the roles of its other members; a missing
		// role is the free slot of a pair (or member in a pool); standalone with a group is refused.
		self := correlation.HAMemberRef{ID: newDeviceKey, Name: req.Name, Role: "standalone"}
		after, warns, errs, err := h.resolveHA(ctx, self, correlation.MembershipChange{Group: group, Role: role})
		if err != nil {
			return nil, &problem{Status: http.StatusInternalServerError, Detail: "could not read the HA groups"}
		}
		if len(errs) > 0 {
			return nil, invalid(errs...)
		}
		group, role, pc.Warnings = after.Group, after.Role, warns
	}
	if group != "" {
		haGroup = &group
	}
	var err error
	if pc.Read, err = h.encrypt(req.Credentials.Read); err != nil {
		return nil, &problem{Status: http.StatusInternalServerError, Detail: "could not protect the credential"}
	}
	if req.Credentials.Privileged != nil {
		p, err := h.encrypt(req.Credentials.Privileged)
		if err != nil {
			return nil, &problem{Status: http.StatusInternalServerError, Detail: "could not protect the credential"}
		}
		pc.Priv = &p
	}
	fp := NormalizeFingerprint(req.TLS.Fingerprint)
	// Trust on first use: a pinned device without a fingerprint gets the
	// certificate it presents when it is stored.
	pc.NeedFingerprint = req.TLS.Mode == TLSPinned && fp == ""
	enabled := req.Enabled == nil || *req.Enabled
	pc.V = &VDCM{Name: req.Name, MgmtHost: req.MgmtHost, RESTPort: req.RESTPort, MetricsSvcPort: req.MetricsSvcPort,
		MetricsHostPort: req.MetricsHostPort, TLSMode: req.TLS.Mode, TLSFingerprint: fp, HAGroupID: haGroup,
		HARole: role, Tags: req.Tags, Enabled: enabled, Product: req.Product}
	return pc, nil
}

// prepareUpdate validates the definition that results from applying req to cur
// and builds the store patch. merged is that resulting definition. An update that retargets the device (retarget.go)
// is refused with 422 unless it carries fresh credentials; they replace the stored ones, which never follow the device
// to a new endpoint.
//
// A request that names an HA group or role is judged as a membership change (correlation.ResolveMembership) against the
// stored groups: the group as it will be must satisfy the rules of its type, role standalone leaves the group, and a
// role without a group is accepted as a declaration and answered with a warning (warns).
func (h *Handlers) prepareUpdate(ctx context.Context, cur *VDCM, req *updateReq) (p Patch, merged VDCM, warns []string, prob *problem) {
	// Validate the resulting definition, not just the changed fields.
	merged = *cur
	p = Patch{Name: req.Name, MgmtHost: req.MgmtHost, RESTPort: req.RESTPort, MetricsSvcPort: req.MetricsSvcPort,
		MetricsHostPort: req.MetricsHostPort, Tags: req.Tags, Enabled: req.Enabled, RemovePriv: req.RemovePrivileged}
	if req.Name != nil {
		merged.Name = strings.TrimSpace(*req.Name)
		p.Name = &merged.Name
	}
	if req.MgmtHost != nil {
		merged.MgmtHost = strings.TrimSpace(*req.MgmtHost)
		p.MgmtHost = &merged.MgmtHost
	}
	if req.RESTPort != nil {
		merged.RESTPort = *req.RESTPort
	}
	if req.MetricsSvcPort != nil {
		merged.MetricsSvcPort = *req.MetricsSvcPort
	}
	if req.MetricsHostPort != nil {
		merged.MetricsHostPort = *req.MetricsHostPort
	}
	if req.TLS != nil {
		if req.TLS.Mode != nil {
			merged.TLSMode, p.TLSMode = *req.TLS.Mode, req.TLS.Mode
		}
		if req.TLS.Fingerprint != nil {
			n := NormalizeFingerprint(*req.TLS.Fingerprint)
			merged.TLSFingerprint, p.TLSFingerprint = n, &n
		}
	}
	if req.HA != nil {
		if req.HA.Role != nil {
			merged.HARole, p.HARole = *req.HA.Role, req.HA.Role
		}
		switch {
		case req.HA.ClearGroup && req.HA.GroupID != nil:
			return p, merged, nil, invalid(httpx.FieldError{Field: "ha.clearGroup", Code: "invalid", Message: "cannot be combined with ha.groupId"})
		case req.HA.ClearGroup:
			var none *string
			p.HAGroupID = &none
		case req.HA.GroupID != nil:
			g := req.HA.GroupID
			p.HAGroupID = &g
		}
	}
	errs := validateFields(merged.Name, merged.MgmtHost, merged.RESTPort, merged.MetricsSvcPort, merged.MetricsHostPort,
		merged.TLSMode, merged.TLSFingerprint, merged.HARole)
	if merged.TLSMode == TLSPinned && merged.TLSFingerprint == "" {
		errs = append(errs, httpx.FieldError{Field: "tls.fingerprint", Code: "required", Message: "pinned mode needs a fingerprint"})
	}
	if req.Credentials != nil {
		for name, c := range map[string]*credPatchIn{"read": req.Credentials.Read, "privileged": req.Credentials.Privileged} {
			if c == nil {
				continue
			}
			if (c.Username != nil && (strings.TrimSpace(*c.Username) == "" || len(*c.Username) > 256)) ||
				(c.Password != nil && (*c.Password == "" || len(*c.Password) > 256)) {
				errs = append(errs, httpx.FieldError{Field: "credentials." + name, Code: "invalid", Message: "user name and password must be non-empty and at most 256 characters"})
			}
		}
	}
	// A change that points the stored credentials at another endpoint must bring new credentials (retarget.go).
	if e := retargetCredentialError(cur, req, retargetedFields(cur, &merged)); e != nil {
		errs = append(errs, *e)
	}
	if req.Product != nil {
		pr := strings.ToLower(strings.TrimSpace(*req.Product))
		errs = append(errs, validateProduct(pr)...)
		merged.Product, p.Product = pr, &pr
	}
	if req.Tags != nil {
		tags, err := devicetag.Normalize(*req.Tags)
		if err != nil {
			return p, merged, nil, tagsProblem(err)
		}
		merged.Tags, p.Tags = tags, &tags
	}
	if ch, ok := p.membership(cur.ID); ok && !req.skipHA && len(errs) == 0 {
		group := ""
		if cur.HAGroupID != nil {
			group = *cur.HAGroupID
		}
		self := correlation.HAMemberRef{ID: cur.ID, Name: cur.Name, Group: group, Role: cur.HARole}
		after, w, haErrs, err := h.resolveHA(ctx, self, ch)
		switch {
		case err != nil:
			return p, merged, nil, &problem{Status: http.StatusInternalServerError, Detail: "could not read the HA groups"}
		case len(haErrs) > 0:
			errs = append(errs, haErrs...)
		default:
			warns = w
			merged.HARole = after.Role
			merged.HAGroupID = nil
			if after.Group != "" {
				g := after.Group
				merged.HAGroupID = &g
			}
		}
	}
	if len(errs) > 0 {
		return p, merged, nil, invalid(errs...)
	}
	if req.MgmtHost != nil {
		if err := CheckTarget(ctx, merged.MgmtHost, h.AllowLoopback); err != nil {
			return p, merged, nil, invalid(httpx.FieldError{Field: "mgmtHost", Code: "not_allowed", Message: err.Error()})
		}
	}
	if req.Credentials != nil {
		conv := func(c *credPatchIn) (*CredPatch, error) {
			if c == nil {
				return nil, nil
			}
			cp := &CredPatch{}
			if c.Username != nil {
				u := strings.TrimSpace(*c.Username)
				cp.Username = &u
			}
			if c.Password != nil {
				enc, err := h.Keys.Encrypt(crypto.Secret(*c.Password))
				if err != nil {
					return nil, err
				}
				cp.SecretEnc = &enc
			}
			return cp, nil
		}
		var err error
		if p.Read, err = conv(req.Credentials.Read); err == nil {
			p.Priv, err = conv(req.Credentials.Privileged)
		}
		if err != nil {
			return p, merged, nil, &problem{Status: http.StatusInternalServerError, Detail: "could not protect the credential"}
		}
	}
	return p, merged, warns, nil
}
