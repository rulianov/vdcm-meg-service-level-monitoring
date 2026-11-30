// Package vdcmxlsx exports the vDCM registry to an Excel workbook and imports
// a workbook (or CSV file) back: a dry run that shows what would change, then
// an apply that stores the whole file in one transaction. Validation and
// storage are the registry's (internal/registry), so a device is checked the
// same way whether it arrives here, through POST /vdcms or through PATCH.
package vdcmxlsx

import (
	"strings"

	"vdcm-monitor/internal/registry"
)

// Limits of an import file.
const (
	MaxFileBytes = 5 << 20
	MaxRows      = 2000
	maxCellLen   = 2000
	maxScanRows  = 20000 // blank styled rows count against this, not against MaxRows
	maxColumns   = 64
)

const sheetName = "Devices"
const readmeSheet = "Read me"

type colKind int

const (
	kText colKind = iota
	kInt
	kBool
	kList // tags
	kSecret
)

// column is one spreadsheet column.
type column struct {
	ID      string
	Header  string
	Aliases []string // extra header spellings, in normalised form
	Kind    colKind
	Width   float64
	// ReadOnly columns are informational: exported, ignored on import.
	ReadOnly bool
	// Enum limits the values to a list (drop-down in the template).
	Enum    []string
	Example string
	Help    string
}

var tlsModes = []string{registry.TLSVerify, registry.TLSPinned, registry.TLSInsecure}
var products = []string{registry.ProductVDCM, registry.ProductMEG}
var haRoles = []string{"standalone", "main", "backup", "member", "spare"}

var columns = []column{
	{ID: registry.ColName, Header: "Name", Kind: kText, Width: 26, Example: "Edge encoder 01",
		Help: "Display name, at most 100 characters. Blank on create: the device name or host is shown instead."},
	{ID: registry.ColHost, Header: "Management host", Kind: kText, Width: 24, Example: "192.0.2.10",
		Aliases: []string{"host", "hostname", "mgmthost", "ip", "ipaddress", "managementip", "address"},
		Help:    "Required. IP address or host name of the device, no scheme or path. With the REST port it identifies the device: that pair is how rows are matched to registered devices (host compared without regard to case)."},
	{ID: registry.ColRESTPort, Header: "REST port", Kind: kInt, Width: 11, Example: "8443", Aliases: []string{"port"},
		Help: "1 to 65535. Blank: 8443. Part of the key that matches a row to a device, so it cannot be changed here."},
	{ID: registry.ColEnabled, Header: "Enabled", Kind: kBool, Width: 10, Example: "TRUE", Enum: []string{"TRUE", "FALSE"},
		Help: "TRUE or FALSE (also yes/no, 1/0). Disabled devices are not polled. Blank: TRUE on create, unchanged on update."},
	{ID: registry.ColProduct, Header: "Product", Kind: kText, Width: 10, Example: "vdcm", Enum: products, Aliases: []string{"producttype", "devicetype", "type"},
		Help: "vdcm or meg: what kind of device it is (a label; both are polled the same way). Blank: vdcm on create, unchanged on update."},
	{ID: registry.ColTags, Header: "Tags", Kind: kList, Width: 24, Example: "lab; encoder",
		Help: "Free-form device tags separated by semicolons (or commas), for example a place, a role or a customer: at most 20 tags of at most 40 characters; case and extra spaces are ignored and repeats are dropped. The global tag filter and the Devices page filter by them. The only column where a blank cell matters on update: it clears all tags."},
	{ID: registry.ColTLSMode, Header: "TLS mode", Kind: kText, Width: 11, Example: "pinned", Enum: tlsModes, Aliases: []string{"tls"},
		Help: "verify (CA-signed certificate), pinned (the certificate fingerprint must match) or insecure. Blank: pinned on create, unchanged on update."},
	{ID: registry.ColTLSFP, Header: "TLS fingerprint", Kind: kText, Width: 30, Aliases: []string{"fingerprint", "certificatefingerprint"},
		Help: "SHA-256 fingerprint of the device certificate, 64 hex digits (colons allowed). Blank with TLS mode pinned: the certificate the device presents is read and pinned when the import is applied."},
	{ID: registry.ColSvcPort, Header: "Metrics service port", Kind: kInt, Width: 12, Aliases: []string{"metricsserviceport", "svcport", "servicemetricsport"},
		Help: "1 to 65535. Blank: 9123 on create, unchanged on update."},
	{ID: registry.ColHostPort, Header: "Metrics host port", Kind: kInt, Width: 12, Aliases: []string{"metricshostport", "hostmetricsport"},
		Help: "1 to 65535. Blank: 9103 on create, unchanged on update."},
	{ID: registry.ColHAGroup, Header: "HA group", Kind: kText, Width: 18, Aliases: []string{"hagroupname", "group"},
		Help: "Name of an existing HA group (groups are made in the HA groups dialog, not by an import). The devices of a group are checked together: a pair has one main and one backup, a pool has members and spares, and two rows that both say main are an error. With a group and no HA role the device takes the free slot (the role it declared, when that fits). A device that is in a group of its own and is not in the file's group cell keeps it: blank means unchanged. To take a device out of its group give it the HA role standalone with this cell blank."},
	{ID: registry.ColHARole, Header: "HA role", Kind: kText, Width: 12, Enum: haRoles, Aliases: []string{"role"},
		Help: "standalone, main, backup (pair) or member, spare (pool). standalone means no group: it takes the device out of its group, and standalone together with an HA group is an error. A role without an HA group is only a declaration (the pair is not confirmed): it is accepted, with a warning. Blank: standalone on create, unchanged on update."},
	{ID: registry.ColUser, Header: "Username", Kind: kText, Width: 16, Example: "guest", Aliases: []string{"user", "readusername", "readuser"},
		Help: "User name of the read-only account the monitor uses. Required with the password when a device is created."},
	{ID: registry.ColPassword, Header: "Password (write only)", Kind: kSecret, Width: 18, Example: "", Aliases: []string{"readpassword"},
		Help: "Password of that account. Write only: it is never exported, shown, logged or audited. On update a blank cell keeps the stored password; a value replaces it. Format the column as text if a password has leading zeros."},
	{ID: registry.ColPrivUser, Header: "Privileged username", Kind: kText, Width: 18, Aliases: []string{"privilegeduser", "adminusername"},
		Help: "Optional account with write rights, for features that change the device. Blank: unchanged. An import cannot remove it."},
	{ID: registry.ColPrivPass, Header: "Privileged password (write only)", Kind: kSecret, Width: 18, Aliases: []string{"adminpassword"},
		Help: "Password of the privileged account; same rules as Password."},
	{ID: "device_name", Header: "Device name (read-only)", Kind: kText, Width: 22, ReadOnly: true, Aliases: []string{"appname"},
		Help: "Reported by the device after discovery. Ignored on import."},
	{ID: "sw_version", Header: "Software version (read-only)", Kind: kText, Width: 18, ReadOnly: true, Aliases: []string{"version", "swversion"},
		Help: "Reported by the device. Ignored on import."},
	{ID: "health", Header: "Health (read-only)", Kind: kText, Width: 12, ReadOnly: true,
		Help: "Current health computed by the monitor. Ignored on import."},
	{ID: "reachability", Header: "REST reachability (read-only)", Kind: kText, Width: 16, ReadOnly: true, Aliases: []string{"reachable", "reststate"},
		Help: "Whether the device's REST API answers. Ignored on import."},
	{ID: "last_discovery", Header: "Last discovery (read-only)", Kind: kText, Width: 22, ReadOnly: true, Aliases: []string{"lastseen", "lastdiscoveryat"},
		Help: "When the monitor last read the device's inventory (UTC). Ignored on import."},
}

// norm turns a header into its comparison form: lower case, text in
// parentheses dropped, only letters and digits kept.
func norm(h string) string {
	var b strings.Builder
	depth := 0
	for _, r := range strings.ToLower(h) {
		switch {
		case r == '(':
			depth++
		case r == ')':
			if depth > 0 {
				depth--
			}
		case depth == 0 && (r >= 'a' && r <= 'z' || r >= '0' && r <= '9'):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// retiredColumns are headers of columns that older files have and that no longer exist, with what to do instead.
// They are ignored with a warning and do not fail the import.
var retiredColumns = map[string]string{
	"location":     "locations were replaced by device tags: put the place in the Tags column",
	"locationname": "locations were replaced by device tags: put the place in the Tags column",
}

var byNorm = func() map[string]*column {
	m := map[string]*column{}
	for i := range columns {
		c := &columns[i]
		m[norm(c.Header)] = c
		m[norm(c.ID)] = c
		for _, a := range c.Aliases {
			m[a] = c
		}
	}
	return m
}()
