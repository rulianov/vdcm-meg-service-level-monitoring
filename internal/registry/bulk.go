package registry

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"vdcm-monitor/internal/correlation"
	"vdcm-monitor/internal/devicetag"
)

// Bulk import: a list of desired device definitions is planned against the
// registry (no writes), and an accepted plan is applied in one transaction.
// Creating and updating go through prepareCreate and prepareUpdate, the code
// behind POST and PATCH /vdcms, so there is one validation path.

// HAGroup is the name, id and type (pair or pool) of an HA group.
type HAGroup struct{ ID, Name, Type string }

// BatchCreate is one device to insert.
type BatchCreate struct {
	V    *VDCM
	Read CredInput
	Priv *CredInput
}

// BatchUpdate is one device to change.
type BatchUpdate struct {
	ID    string
	Patch Patch
}

// BatchOp is one operation of ApplyBatch: exactly one field is set.
type BatchOp struct {
	Create *BatchCreate
	Update *BatchUpdate
}

// BatchError says which operation of a batch failed.
type BatchError struct {
	Index int
	Err   error
}

func (e *BatchError) Error() string { return fmt.Sprintf("operation %d: %v", e.Index, e.Err) }
func (e *BatchError) Unwrap() error { return e.Err }

// BatchStore is a Store that can apply many changes atomically. The PostgreSQL
// store is one; bulk import is unavailable on a store that is not.
type BatchStore interface {
	Store
	// ApplyBatch stores all operations or none; a failure is a *BatchError.
	ApplyBatch(ctx context.Context, ops []BatchOp) error
	HAGroups(ctx context.Context) ([]HAGroup, error)
}

// ErrBulkUnavailable is returned when the store cannot apply batches.
var ErrBulkUnavailable = errors.New("bulk import is not available with this store")

// Import actions.
const (
	ActionCreate    = "create"
	ActionUpdate    = "update"
	ActionUnchanged = "unchanged"
	ActionError     = "error"
)

// Column ids used in plans; the spreadsheet layer maps them to headers.
const (
	ColName       = "name"
	ColHost       = "mgmt_host"
	ColRESTPort   = "rest_port"
	ColSvcPort    = "metrics_service_port"
	ColHostPort   = "metrics_host_port"
	ColTLSMode    = "tls_mode"
	ColTLSFP      = "tls_fingerprint"
	ColHAGroup    = "ha_group"
	ColHARole     = "ha_role"
	ColTags       = "tags"
	ColEnabled    = "enabled"
	ColProduct    = "product"
	ColUser       = "username"
	ColPassword   = "password"
	ColPrivUser   = "privileged_username"
	ColPrivPass   = "privileged_password"
	maxImportName = 100
)

// ImportRecord is one row of an import file. A nil field was not given: it is
// the default on create and unchanged on update. Tags is the exception when
// the file has a tags column: it then replaces the stored list.
type ImportRecord struct {
	Row                    int
	Name                   *string
	Host                   string
	RESTPort               *int
	MetricsSvcPort         *int
	MetricsHostPort        *int
	TLSMode                *string
	TLSFingerprint         *string
	HAGroup                *string // name
	HARole                 *string
	Tags                   *[]string
	Enabled                *bool
	Product                *string
	ReadUser, ReadPassword *string
	PrivUser, PrivPassword *string
	DeclaredIssues         []RowIssue // problems found while reading the cell values
}

// RowIssue is a problem with one column of one row.
type RowIssue struct {
	Field   string `json:"field"`
	Message string `json:"message"`
}

// FieldChange is one field an update would change. Secret values are never
// stored here: for them From and To are empty and Secret is true.
type FieldChange struct {
	Field  string `json:"field"`
	From   string `json:"from"`
	To     string `json:"to"`
	Secret bool   `json:"secret,omitempty"`
}

// RowPlan is what an import would do with one row.
type RowPlan struct {
	Row       int           `json:"row"`
	Action    string        `json:"action"`
	MatchedBy string        `json:"matchedBy,omitempty"`
	ID        string        `json:"id,omitempty"`
	Name      string        `json:"name"`
	MgmtHost  string        `json:"mgmtHost"`
	RESTPort  int           `json:"restPort"`
	Changes   []FieldChange `json:"changes"`
	// Retargeted: the row points the device's credentials at a different endpoint (retarget.go); it carries new ones.
	Retargeted bool       `json:"retargeted,omitempty"`
	Errors     []RowIssue `json:"errors"`
	Warnings   []string   `json:"warnings"`
}

// ImportPlan is the outcome of PlanImport.
type ImportPlan struct {
	Rows []RowPlan
	ops  []planOp // index-parallel to Rows
}

type planOp struct {
	create *preparedCreate
	update *BatchUpdate
	// needFP: the certificate has to be read from the device when applying.
	needFP bool
	host   string
	port   int
}

// Counts returns the number of rows per action.
func (p *ImportPlan) Counts() map[string]int {
	c := map[string]int{ActionCreate: 0, ActionUpdate: 0, ActionUnchanged: 0, ActionError: 0}
	for _, r := range p.Rows {
		c[r.Action]++
	}
	return c
}

// Retargeted returns the number of rows that point a device's credentials at a different endpoint.
func (p *ImportPlan) Retargeted() int {
	n := 0
	for _, r := range p.Rows {
		if r.Retargeted {
			n++
		}
	}
	return n
}

// HasErrors reports whether any row is invalid.
func (p *ImportPlan) HasErrors() bool {
	for _, r := range p.Rows {
		if r.Action == ActionError {
			return true
		}
	}
	return false
}

// HostKey is how hosts are compared: case-insensitively, IP literals in their
// canonical form.
func HostKey(h string) string {
	h = strings.TrimSpace(h)
	if ip := net.ParseIP(h); ip != nil {
		return ip.String()
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}

func endpointKey(host string, port int) string { return HostKey(host) + ":" + strconv.Itoa(port) }

// fieldColumns maps the API field names of the shared validation to columns.
var fieldColumns = map[string]string{
	"name": ColName, "mgmtHost": ColHost, "restPort": ColRESTPort, "metricsServicePort": ColSvcPort,
	"metricsHostPort": ColHostPort, "tls.mode": ColTLSMode, "tls.fingerprint": ColTLSFP,
	"ha.groupId": ColHAGroup, "ha.role": ColHARole, "tags": ColTags, "product": ColProduct,
	"credentials": ColUser, "credentials.read": ColUser, "credentials.read.username": ColUser, "credentials.read.password": ColPassword,
	"credentials.privileged": ColPrivUser, "credentials.privileged.username": ColPrivUser, "credentials.privileged.password": ColPrivPass,
}

func issuesOf(p *problem) []RowIssue {
	if len(p.Errs) == 0 {
		return []RowIssue{{Field: ColHost, Message: p.Detail}}
	}
	out := make([]RowIssue, 0, len(p.Errs))
	for _, e := range p.Errs {
		col := fieldColumns[e.Field]
		if col == "" {
			col = e.Field
		}
		msg := e.Message
		if e.Field == "credentials.read" && e.Code == "required" {
			col, msg = ColUser, "a user name and password are required to register a new device"
		}
		out = append(out, RowIssue{Field: col, Message: msg})
	}
	return out
}

func (h *Handlers) batchStore() (BatchStore, error) {
	b, ok := h.Store.(BatchStore)
	if !ok {
		return nil, ErrBulkUnavailable
	}
	return b, nil
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// given reports whether a text cell has content.
func given(p *string) bool { return p != nil && strings.TrimSpace(*p) != "" }

// NormalizeTags cleans the tags of a device and checks the limits (devicetag.Normalize): trimmed, inner white
// space collapsed, empty tags dropped, repeats removed without regard to case (the first spelling stays), at most
// devicetag.MaxTagsPerDevice tags of devicetag.MaxTagRunes characters.
func NormalizeTags(in []string) ([]string, error) { return devicetag.Normalize(in) }

func sameTags(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	x, y := append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(x)
	sort.Strings(y)
	for i := range x {
		if x[i] != y[i] {
			return false
		}
	}
	return true
}

// PlanImport validates the records and works out what applying them would do.
// It reads the registry but never writes, and never connects to a device.
func (h *Handlers) PlanImport(ctx context.Context, recs []ImportRecord) (*ImportPlan, error) {
	bs, err := h.batchStore()
	if err != nil {
		return nil, err
	}
	existing, err := bs.List(ctx, Filter{})
	if err != nil {
		return nil, err
	}
	gs, err := bs.HAGroups(ctx)
	if err != nil {
		return nil, err
	}
	groups := map[string]string{}
	for _, g := range gs {
		groups[strings.ToLower(g.Name)] = g.ID
	}
	groupName := map[string]string{}
	for _, g := range gs {
		groupName[g.ID] = g.Name
	}
	byKey := map[string][]VDCM{}
	for _, v := range existing {
		k := endpointKey(v.MgmtHost, v.RESTPort)
		byKey[k] = append(byKey[k], v)
	}

	plan := &ImportPlan{Rows: make([]RowPlan, len(recs)), ops: make([]planOp, len(recs))}
	firstRow := map[string]int{}
	dup := make([]int, len(recs)) // row number of the first occurrence, 0 = none
	for i, r := range recs {
		port := 8443
		if r.RESTPort != nil {
			port = *r.RESTPort
		}
		k := endpointKey(r.Host, port)
		if first, ok := firstRow[k]; ok && r.Host != "" {
			dup[i] = first
		} else {
			firstRow[k] = r.Row
		}
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, 16) // DNS checks of many rows must not run one after the other
	for i := range recs {
		wg.Add(1)
		sem <- struct{}{}
		go func(i int) {
			defer wg.Done()
			defer func() { <-sem }()
			rctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			if dup[i] != 0 {
				port := 8443
				if recs[i].RESTPort != nil {
					port = *recs[i].RESTPort
				}
				plan.Rows[i] = RowPlan{Row: recs[i].Row, Action: ActionError, Name: str(recs[i].Name), MgmtHost: HostKey(recs[i].Host), RESTPort: port,
					Changes: []FieldChange{}, Warnings: []string{},
					Errors: []RowIssue{{Field: ColHost, Message: fmt.Sprintf("the same management host and REST port are already in row %d", dup[i])}}}
				return
			}
			plan.Rows[i], plan.ops[i] = h.planRecord(rctx, recs[i], byKey, groups, groupName)
		}(i)
	}
	wg.Wait()
	if err := h.checkImportMembership(ctx, bs, plan, existing); err != nil {
		return nil, err
	}
	return plan, nil
}

// checkImportMembership judges the HA membership of every row together, the way it will be stored: the rows' groups
// and roles are merged with the stored members of each group and every group the file touches must satisfy the rules
// of its type afterwards (two mains in one pair is a row error naming the group, whichever rows say it). A group with
// no role fills the free slot; a role without a group is a warning (the pair is not confirmed). It fills in the
// plan's changes with the roles that were chosen for the rows.
func (h *Handlers) checkImportMembership(ctx context.Context, bs BatchStore, plan *ImportPlan, existing []VDCM) error {
	st, err := bs.HAState(ctx)
	if err != nil {
		return err
	}
	byID := map[string]*VDCM{}
	for i := range existing {
		byID[existing[i].ID] = &existing[i]
	}
	var changes []correlation.MembershipChange
	rowOf := map[string]int{} // membership key -> row index
	for i, op := range plan.ops {
		var key string
		var ch correlation.MembershipChange
		var ok bool
		switch {
		case op.update != nil:
			key = op.update.ID
			if ch, ok = op.update.Patch.membership(key); !ok {
				continue
			}
			if cur := byID[key]; cur != nil {
				group := ""
				if cur.HAGroupID != nil {
					group = *cur.HAGroupID
				}
				st.Devices[key] = correlation.HAMemberRef{ID: key, Name: cur.Name, Group: group, Role: cur.HARole}
			}
		case op.create != nil:
			key = fmt.Sprintf("row:%d", plan.Rows[i].Row)
			op.create.V.ID = key
			ch, ok = createMembership(op.create.V)
			op.create.V.ID = ""
			if !ok {
				continue
			}
			st.Devices[key] = correlation.HAMemberRef{ID: key, Name: op.create.V.Name, Role: "standalone"}
		default:
			continue
		}
		ch.VDCMID = key
		changes = append(changes, ch)
		rowOf[key] = i
	}
	if len(changes) == 0 {
		return nil
	}
	res, err := correlation.ResolveMembership(st, changes)
	var me *correlation.MembershipError
	if errors.As(err, &me) {
		seen := map[int]map[string]bool{}
		for _, is := range me.Issues {
			i, ok := rowOf[is.VDCMID]
			if !ok {
				continue
			}
			if seen[i] == nil {
				seen[i] = map[string]bool{}
			}
			if seen[i][is.Message] {
				continue
			}
			seen[i][is.Message] = true
			col := ColHARole
			if is.Field == "ha.groupId" {
				col = ColHAGroup
			}
			plan.Rows[i].Action = ActionError
			plan.Rows[i].Errors = append(plan.Rows[i].Errors, RowIssue{Field: col, Message: is.Message})
			plan.ops[i] = planOp{}
		}
		return nil
	}
	if err != nil {
		return err
	}
	for key, i := range rowOf {
		rp := &plan.Rows[i]
		a := res.After[key]
		rp.Warnings = append(rp.Warnings, res.Warnings[key]...)
		switch {
		case plan.ops[i].create != nil:
			v := plan.ops[i].create.V
			v.HARole, v.HAGroupID = a.Role, nil
			if a.Group != "" {
				g := a.Group
				v.HAGroupID = &g
			}
		case plan.ops[i].update != nil:
			cur := byID[key]
			have := map[string]bool{}
			for _, c := range rp.Changes {
				have[c.Field] = true
			}
			curGroup := ""
			if cur.HAGroupID != nil {
				curGroup = *cur.HAGroupID
			}
			if a.Role != cur.HARole && !have[ColHARole] {
				rp.Changes = append(rp.Changes, FieldChange{Field: ColHARole, From: cur.HARole, To: a.Role})
			}
			if a.Group != curGroup && !have[ColHAGroup] {
				rp.Changes = append(rp.Changes, FieldChange{Field: ColHAGroup, From: groupLabel(st, curGroup), To: groupLabel(st, a.Group)})
			}
		}
	}
	return nil
}

func groupLabel(st correlation.HAState, id string) string {
	return st.Groups[id].Name
}

func (h *Handlers) planRecord(ctx context.Context, rec ImportRecord, byKey map[string][]VDCM, groups map[string]string, groupName map[string]string) (RowPlan, planOp) {
	rp := RowPlan{Row: rec.Row, Name: str(rec.Name), MgmtHost: HostKey(rec.Host), RESTPort: 8443,
		Changes: []FieldChange{}, Errors: append([]RowIssue{}, rec.DeclaredIssues...), Warnings: []string{}}
	fail := func(is ...RowIssue) (RowPlan, planOp) {
		rp.Action = ActionError
		rp.Errors = append(rp.Errors, is...)
		return rp, planOp{}
	}
	if rec.RESTPort != nil {
		rp.RESTPort = *rec.RESTPort
	}
	var pre []RowIssue
	if !ValidHost(strings.TrimSpace(rec.Host)) {
		pre = append(pre, RowIssue{Field: ColHost, Message: "must be an IP address or host name, without scheme or path"})
	}
	if !portOK(rp.RESTPort) {
		pre = append(pre, RowIssue{Field: ColRESTPort, Message: "must be between 1 and 65535"})
	}
	var tags []string
	if rec.Tags != nil {
		var err error
		if tags, err = NormalizeTags(*rec.Tags); err != nil {
			pre = append(pre, RowIssue{Field: ColTags, Message: err.Error()})
		}
	}
	var groupID *string
	if given(rec.HAGroup) {
		id, ok := groups[strings.ToLower(str(rec.HAGroup))]
		if !ok {
			pre = append(pre, RowIssue{Field: ColHAGroup, Message: "no HA group with this name"})
		}
		groupID = &id
	}
	if given(rec.HAGroup) && given(rec.HARole) && strings.ToLower(str(rec.HARole)) == "standalone" {
		pre = append(pre, RowIssue{Field: ColHARole, Message: "role standalone cannot have an HA group: empty the HA group cell, or give the role the device has in the group"})
	}
	var product string
	if given(rec.Product) {
		if product = strings.ToLower(str(rec.Product)); !ValidProduct(product) {
			pre = append(pre, RowIssue{Field: ColProduct, Message: "must be vdcm or meg"})
		}
	}
	if len(pre) > 0 || len(rp.Errors) > 0 {
		return fail(pre...)
	}
	host := HostKey(rec.Host)
	matches := byKey[endpointKey(host, rp.RESTPort)]
	switch {
	case len(matches) > 1:
		return fail(RowIssue{Field: ColHost, Message: "matches several registered devices; resolve this in the device list first"})
	case len(matches) == 1:
		return h.planUpdate(ctx, rec, rp, &matches[0], tags, groupID, groupName, product)
	}
	return h.planCreate(ctx, rec, rp, host, tags, groupID, product)
}

func cred(user, pass *string) *credIn {
	if !given(user) && (pass == nil || *pass == "") {
		return nil
	}
	c := &credIn{}
	if user != nil {
		c.Username = *user
	}
	if pass != nil {
		c.Password = *pass
	}
	return c
}

func (h *Handlers) planCreate(ctx context.Context, rec ImportRecord, rp RowPlan, host string, tags []string, groupID *string, product string) (RowPlan, planOp) {
	var req createReq
	req.Name, req.MgmtHost = str(rec.Name), host
	if rec.RESTPort != nil {
		req.RESTPort = *rec.RESTPort
	}
	if rec.MetricsSvcPort != nil {
		req.MetricsSvcPort = *rec.MetricsSvcPort
	}
	if rec.MetricsHostPort != nil {
		req.MetricsHostPort = *rec.MetricsHostPort
	}
	if given(rec.TLSMode) {
		req.TLS.Mode = strings.ToLower(str(rec.TLSMode))
	}
	req.TLS.Fingerprint = str(rec.TLSFingerprint)
	req.HA.GroupID = groupID
	if given(rec.HARole) {
		req.HA.Role = strings.ToLower(str(rec.HARole))
	}
	req.skipHA = true // the membership of all rows is judged together, after every row is planned (checkImportMembership)
	req.Tags = tags
	req.Enabled = rec.Enabled
	req.Product = product
	req.Credentials.Read = cred(rec.ReadUser, rec.ReadPassword)
	req.Credentials.Privileged = cred(rec.PrivUser, rec.PrivPassword)
	if req.Credentials.Privileged != nil && req.Credentials.Read == nil {
		req.Credentials.Read = &credIn{} // reported as missing by the shared validation
	}
	pc, prob := h.prepareCreate(ctx, &req)
	if prob != nil {
		rp.Action = ActionError
		rp.Errors = append(rp.Errors, issuesOf(prob)...)
		return rp, planOp{}
	}
	rp.Action, rp.Name, rp.RESTPort = ActionCreate, pc.V.Name, pc.V.RESTPort
	if pc.NeedFingerprint {
		rp.Warnings = append(rp.Warnings, "the device certificate will be read and pinned when the import is applied")
	}
	return rp, planOp{create: &preparedCreate{V: pc.V, Read: pc.Read, Priv: pc.Priv}, needFP: pc.NeedFingerprint, host: host, port: pc.V.RESTPort}
}

func yesNo(b bool) string { return strconv.FormatBool(b) }

func (h *Handlers) planUpdate(ctx context.Context, rec ImportRecord, rp RowPlan, cur *VDCM, tags []string, groupID *string, groupName map[string]string, product string) (RowPlan, planOp) {
	rp.MatchedBy, rp.ID, rp.Name = "mgmtHost+restPort", cur.ID, cur.Name
	var req updateReq
	req.skipHA = true // judged for all rows together (checkImportMembership)
	var changes []FieldChange
	change := func(col, from, to string) { changes = append(changes, FieldChange{Field: col, From: from, To: to}) }
	secret := func(col string) { changes = append(changes, FieldChange{Field: col, Secret: true}) }

	if given(rec.Name) && str(rec.Name) != cur.Name {
		n := str(rec.Name)
		req.Name = &n
		change(ColName, cur.Name, n)
	}
	if rec.MetricsSvcPort != nil && *rec.MetricsSvcPort != cur.MetricsSvcPort {
		req.MetricsSvcPort = rec.MetricsSvcPort
		change(ColSvcPort, strconv.Itoa(cur.MetricsSvcPort), strconv.Itoa(*rec.MetricsSvcPort))
	}
	if rec.MetricsHostPort != nil && *rec.MetricsHostPort != cur.MetricsHostPort {
		req.MetricsHostPort = rec.MetricsHostPort
		change(ColHostPort, strconv.Itoa(cur.MetricsHostPort), strconv.Itoa(*rec.MetricsHostPort))
	}
	var needFP bool
	{
		var mode, fp *string
		newMode := cur.TLSMode
		if given(rec.TLSMode) {
			if m := strings.ToLower(str(rec.TLSMode)); m != cur.TLSMode {
				mode, newMode = &m, m
				change(ColTLSMode, cur.TLSMode, m)
			}
		}
		if given(rec.TLSFingerprint) {
			if f := NormalizeFingerprint(*rec.TLSFingerprint); f != cur.TLSFingerprint {
				fp = &f
				change(ColTLSFP, cur.TLSFingerprint, f)
			}
		}
		if mode != nil && newMode == TLSPinned && cur.TLSFingerprint == "" && fp == nil {
			// Trust on first use, as when registering: stand-in value to pass the
			// shared validation, replaced by the real certificate when applying.
			ph := strings.Repeat("0", 64)
			fp, needFP = &ph, true
			rp.Warnings = append(rp.Warnings, "the device certificate will be read and pinned when the import is applied")
		}
		if mode != nil || fp != nil {
			req.TLS = &struct {
				Mode        *string `json:"mode"`
				Fingerprint *string `json:"fingerprint"`
			}{mode, fp}
		}
	}
	// HA membership. A group cell moves the device into that group; a role cell sets the role (standalone takes the
	// device out of its group). Whether the result is valid is judged for all rows together (checkImportMembership).
	haReq := &struct {
		GroupID    *string `json:"groupId"`
		Role       *string `json:"role"`
		ClearGroup bool    `json:"clearGroup"`
	}{}
	newRole := ""
	if given(rec.HARole) {
		newRole = strings.ToLower(str(rec.HARole))
	}
	groupMoves := groupID != nil && (cur.HAGroupID == nil || *cur.HAGroupID != *groupID)
	if groupMoves {
		from := ""
		if cur.HAGroupID != nil {
			from = groupName[*cur.HAGroupID]
		}
		haReq.GroupID = groupID
		change(ColHAGroup, from, str(rec.HAGroup))
	}
	switch {
	case newRole == "":
	case newRole != cur.HARole || groupMoves || (newRole == "standalone" && cur.HAGroupID != nil):
		// With a group change the role is sent even when it is the one the device has: it was asked for by name.
		haReq.Role = &newRole
		if newRole != cur.HARole {
			change(ColHARole, cur.HARole, newRole)
		}
		if newRole == "standalone" && cur.HAGroupID != nil && groupID == nil {
			change(ColHAGroup, groupName[*cur.HAGroupID], "")
			rp.Warnings = append(rp.Warnings, "role standalone takes the device out of its HA group "+groupName[*cur.HAGroupID])
		}
	}
	if haReq.GroupID != nil || haReq.Role != nil {
		req.HA = haReq
	}
	if rec.Tags != nil && !sameTags(tags, cur.Tags) {
		req.Tags = &tags
		change(ColTags, strings.Join(cur.Tags, "; "), strings.Join(tags, "; "))
	}
	if rec.Enabled != nil && *rec.Enabled != cur.Enabled {
		req.Enabled = rec.Enabled
		change(ColEnabled, yesNo(cur.Enabled), yesNo(*rec.Enabled))
	}
	// A blank Product cell keeps the stored value (an import cannot clear it, as it cannot take a device out of
	// its HA group).
	if product != "" && product != cur.Product {
		req.Product = &product
		change(ColProduct, cur.Product, product)
	}

	var creds updateCreds
	var issues []RowIssue
	patchCred := func(kind, userCol, passCol string, user, pass *string, curUser string, curHas bool) *credPatchIn {
		var c credPatchIn
		var any bool
		if given(user) {
			// Sent even when it is the stored name: a row that retargets the device has to carry both parts.
			u := str(user)
			c.Username = &u
			if u != curUser {
				any = true
				change(userCol, curUser, u)
			}
		}
		if pass != nil && *pass != "" {
			p := *pass
			c.Password, any = &p, true
			secret(passCol)
		}
		if !any {
			return nil
		}
		if !curHas && (c.Username == nil || c.Password == nil) {
			issues = append(issues, RowIssue{Field: userCol, Message: "this device has no " + kind + " credential yet: give both user name and password"})
		}
		return &c
	}
	creds.Read = patchCred("read", ColUser, ColPassword, rec.ReadUser, rec.ReadPassword, cur.ReadUser, cur.HasReadPass)
	creds.Privileged = patchCred("privileged", ColPrivUser, ColPrivPass, rec.PrivUser, rec.PrivPassword, cur.PrivUser, cur.HasPrivPass)
	if creds.Read != nil || creds.Privileged != nil {
		req.Credentials = &creds
	}
	if len(issues) > 0 {
		rp.Action, rp.Errors = ActionError, append(rp.Errors, issues...)
		return rp, planOp{}
	}
	if len(changes) == 0 {
		rp.Action = ActionUnchanged
		return rp, planOp{}
	}
	patch, merged, _, prob := h.prepareUpdate(ctx, cur, &req)
	if prob != nil {
		for i := range prob.Errs {
			if prob.Errs[i].Code == "credentials_required" {
				who := "the user name and password columns"
				if hasPrivilegedCredential(cur) {
					who += " and the privileged user name and password columns"
				}
				// The host and REST port identify the row, so they cannot change here; the rest can.
				prob.Errs[i].Message = "this row changes " + strings.Join(retargetedFields(cur, &merged), ", ") +
					", which points the stored credentials at a different endpoint: fill in " + who +
					" in this row to replace the stored credentials, or change the device in the UI"
			}
		}
		rp.Action = ActionError
		rp.Errors = append(rp.Errors, issuesOf(prob)...)
		return rp, planOp{}
	}
	rp.Action, rp.Changes = ActionUpdate, changes
	rp.Retargeted = len(retargetedFields(cur, &merged)) > 0
	return rp, planOp{update: &BatchUpdate{ID: cur.ID, Patch: patch}, needFP: needFP, host: cur.MgmtHost, port: cur.RESTPort}
}

// ApplyImport stores a plan without errors in one transaction. When it fails,
// nothing was stored; failedRow names the row at fault (0 if none in particular)
// and err says why.
func (h *Handlers) ApplyImport(ctx context.Context, plan *ImportPlan) (failedRow int, err error) {
	bs, err := h.batchStore()
	if err != nil {
		return 0, err
	}
	if plan.HasErrors() {
		return 0, errors.New("the plan has errors")
	}
	// Pin certificates first: this is slow network I/O and must not hold a transaction.
	type pinFail struct {
		i   int
		err error
	}
	var mu sync.Mutex
	var fails []pinFail
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range plan.ops {
		op := &plan.ops[i]
		if !op.needFP {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, op *planOp) {
			defer wg.Done()
			defer func() { <-sem }()
			fp, ferr := h.fingerprint(ctx, op.host, op.port)
			mu.Lock()
			defer mu.Unlock()
			if ferr != nil {
				fails = append(fails, pinFail{i, ferr})
				return
			}
			switch {
			case op.create != nil:
				op.create.V.TLSFingerprint = fp
			case op.update != nil:
				op.update.Patch.TLSFingerprint = &fp
			}
		}(i, op)
	}
	wg.Wait()
	if len(fails) > 0 {
		sort.Slice(fails, func(a, b int) bool { return fails[a].i < fails[b].i })
		for _, f := range fails {
			plan.Rows[f.i].Action = ActionError
			plan.Rows[f.i].Errors = append(plan.Rows[f.i].Errors, RowIssue{Field: ColTLSFP, Message: "cannot read the device certificate to pin: " + f.err.Error()})
		}
		return plan.Rows[fails[0].i].Row, errors.New("a device certificate could not be read")
	}

	var ops []BatchOp
	var rowOf []int // operation index -> row index
	for i, op := range plan.ops {
		switch {
		case op.create != nil:
			ops = append(ops, BatchOp{Create: &BatchCreate{V: op.create.V, Read: op.create.Read, Priv: op.create.Priv}})
			rowOf = append(rowOf, i)
		case op.update != nil:
			ops = append(ops, BatchOp{Update: op.update})
			rowOf = append(rowOf, i)
		}
	}
	if len(ops) == 0 {
		return 0, nil
	}
	if err := bs.ApplyBatch(ctx, ops); err != nil {
		var be *BatchError
		if errors.As(err, &be) && be.Index < len(rowOf) {
			i := rowOf[be.Index]
			msg := "could not be stored"
			if errors.Is(be.Err, ErrConflict) {
				msg = "another device with this address and port was registered after the preview"
			} else if errors.Is(be.Err, ErrNotFound) {
				msg = "the device was removed after the preview"
			} else if correlation.IsMembershipError(be.Err) {
				msg = "the HA groups changed after the preview: " + be.Err.Error()
			}
			plan.Rows[i].Action = ActionError
			plan.Rows[i].Errors = append(plan.Rows[i].Errors, RowIssue{Field: ColHost, Message: msg})
			return plan.Rows[i].Row, be.Err
		}
		return 0, err
	}
	for i, op := range plan.ops {
		if op.create != nil {
			plan.Rows[i].ID = op.create.V.ID
		}
	}
	h.changed()
	return 0, nil
}
