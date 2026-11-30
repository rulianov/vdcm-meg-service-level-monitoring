package vdcm

import (
	"net/netip"
	"strings"
)

// InterfaceKind says where an Interface comes from.
type InterfaceKind string

const (
	// InterfaceData is a data ("video") port: Xgress videoPorts.
	InterfaceData InterfaceKind = "data"
	// InterfaceMgmt is a management port: Node mgtPorts.
	InterfaceMgmt InterfaceKind = "mgmt"
	// InterfaceVLAN is a VLAN address set on a data port (controlled video).
	InterfaceVLAN InterfaceKind = "vlan"
)

// Interface is one network interface of the device with every IP address it
// answers on. Addrs[0] is the primary address.
type Interface struct {
	Name   string // "Data1" for data ports, the OS name for management ports
	OSName string // "bond0", "enp1s0f0"
	Addrs  []string
	VLAN   int // 0 for the untagged interface
	Kind   InterfaceKind
}

// SettingsSync is the settings-synchronisation state towards a peer device.
type SettingsSync struct {
	Mode   string // On, Off, Auto
	Peer   string
	Status string // SyncDisabled, SyncInactive, SyncFailed, SyncSuccess, SyncBusy
	Detail string
}

// HeartbeatPeer is one heartbeat connection of a redundant pair or pool.
type HeartbeatPeer struct {
	Addr       string
	UDP        int
	IsMainPeer bool // on an N:1 backup, the main device it has taken over
}

// HA is the device-level redundancy configuration and state.
type HA struct {
	Role              string // StandAlone, Main, Backup, Single, LiveLive, Main_N_Over_1, Backup_N_Over_1 (may be extended)
	CurrentActivation string // Active, Inactive
	PowerUpActivation string
	RevertiveMode     string // NonRevertive, Revertive, Floating
	PeerAddrs         []string
	Peers             []HeartbeatPeer
	SettingsSync      SettingsSync
	ServiceBackupSync string // Xgress serviceBackupSync: Disabled, Enabled
}

// DeviceInfo identifies a vDCM and lists its network interfaces and
// redundancy configuration (docs/API_SPEC.md section 7.2).
type DeviceInfo struct {
	Name          string // appName; equals the host_id label in metrics
	NodeUUID      string
	NodeType      string
	Version       string // packageVersion, for example "V26.01.02"
	SourceVersion string
	OS            string // "Rocky Linux 9.8"
	OSName        string
	OSVersion     string
	MgmtAddrs     []string
	Interfaces    []Interface
	HA            HA
	// IPStreamMode is ipStreamCreationMode: IP_UDP or SourceIP_IP_UDP.
	IPStreamMode string
	// ComponentHandling is RestConfig.ComponentHandling: Manual or Managed.
	ComponentHandling string
	// Warnings lists optional calls that failed; the other fields are still valid.
	Warnings []string
}

// NodeStatus is the device activation state.
type NodeStatus struct {
	Active                bool
	ActiveState           string // Active, Inactive (may be extended)
	ActiveForSeconds      int64
	OperationalFailure    bool
	OperationalFailureNow bool // without the debounce time
}

// PortStatus is the runtime state of one data port.
type PortStatus struct {
	Interface string
	Number    int
	Name      string
	Streaming string // Active, Inactive
	LinkLoss  bool
}

// XgressStatus is the I/O application status.
type XgressStatus struct {
	OperationalFailure bool
	Ports              []PortStatus
}

// VMFPStatus is the processing application status.
type VMFPStatus struct {
	OperationalFailure bool
}

// ProxyConnection is one connection of a scrambling proxy.
type ProxyConnection struct {
	Addr  string // "ip:port" or ":port" when only the listening port is known
	State string
}

// ProxyStatus is one conditional-access proxy (CWG, ECMg, EMMg, EIS, PSIG).
type ProxyStatus struct {
	Kind        string
	ID          string
	Name        string
	Type        string
	Connections []ProxyConnection
	// State is the proxy-level status of kinds that have one (EMMg, EIS, PSIG).
	State string
}

// AppStatus groups the three application status calls. A nil pointer means
// that call failed (see Warnings) or is not supported.
type AppStatus struct {
	Xgress   *XgressStatus
	VMFP     *VMFPStatus
	Proxies  []ProxyStatus
	Warnings []string
}

// Licence is the licence status.
type Licence struct {
	Mode            string // nodeLocked, managed, unmanaged
	State           string // authorized, evaluation, outOfCompliance ...
	Type            string // perpetual, timeLimited
	EvalSecondsLeft *int64
	OOCSecondsLeft  *int64 // nil when not in out-of-compliance mode
	// ExpiresInSeconds is negative after expiry; nil when not applicable.
	ExpiresInSeconds *int64
	ServerID         string
	ServerVersion    string
	HostID           string
	DeployMode       string
	Functions        []LicenceFunction
}

// LicenceFunction is one licensed function and its use.
type LicenceFunction struct {
	Name              string
	Tag               string
	InUse             int64
	Entitled          int64
	EntitledAvailable int64
}

// TimeServer is one time source as reported by chrony or the PTP stack. The
// column names are free-form, so every pair is kept in Fields.
type TimeServer struct {
	Server   string
	Selected bool // chrony marks the selected source with "^*"
	Stratum  string
	Reach    string
	Offset   string
	// OffsetSeconds is Offset parsed to seconds; nil when it could not be parsed.
	OffsetSeconds *float64
	Fields        map[string]string
}

// TimeSync is the clock synchronisation state.
type TimeSync struct {
	Type    string // "via chronyd"
	Servers []TimeServer
}

// ThumbnailConfig is the device thumbnail configuration.
type ThumbnailConfig struct {
	Enabled     bool
	GOPSize     int
	PictureSize int
}

// SlowFacts are the values read once an hour: licence, time sync, thumbnails.
// A nil pointer means that call failed; see Warnings.
type SlowFacts struct {
	Licence   *Licence
	TimeSync  *TimeSync
	Thumbnail *ThumbnailConfig
	Warnings  []string
}

// RestMetricsMode is how REST-served metrics are available.
type RestMetricsMode string

const (
	// RestMetricsDisabled: ApiMetricsMode is Disabled; the REST metric calls answer 409.
	RestMetricsDisabled RestMetricsMode = "disabled"
	// RestMetricsAvailable: any other ApiMetricsMode.
	RestMetricsAvailable RestMetricsMode = "available"
)

// AccountRole is the kind of REST account in use.
type AccountRole string

const (
	// RoleUser can read everything including decode services.
	RoleUser AccountRole = "rest_user"
	// RoleGuest answers 403 on the decode endpoints.
	RoleGuest AccountRole = "rest_guest"
	// RoleUnknown: the probe was inconclusive.
	RoleUnknown AccountRole = ""
)

// Capabilities tell callers what the device supports, so that callers never
// branch on version numbers (docs/API_SPEC.md section 7.5). They are derived
// from RestConfig, the node configuration and one probe, and are meant to be
// cached by the caller (1 hour, and after a version change).
type Capabilities struct {
	APIVersion        string // packageVersion, informational only
	ComponentHandling string // Manual or Managed
	// HasV3Routings: the v3 ABR, ABREncode and OutputServiceRoutings endpoints
	// answer (ComponentHandling is not Managed).
	HasV3Routings            bool
	HasBulkAlternates        bool // OutputServices/BulkAlternates and ProcessingServices/BulkAlternates
	HasSourcesBackup         bool // Sources/Backup
	HasPidsBulk              bool // */Pids/Bulk
	HasStatusIncludeServices bool // Sources/{id}/Status?includeServices
	RestMetrics              RestMetricsMode
	ThumbnailsEnabled        bool
	Role                     AccountRole
	// Warnings lists optional probes that failed.
	Warnings []string
}

// parseVersion extracts major, minor and patch from "V26.01.02" or "26.1.2".
// ok is false when the string has no leading number.
func parseVersion(s string) (v [3]int, ok bool) {
	s = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(s), "vV"))
	for i := 0; i < 3 && s != ""; i++ {
		end := 0
		for end < len(s) && s[end] >= '0' && s[end] <= '9' {
			end++
		}
		if end == 0 {
			break
		}
		n := 0
		for _, ch := range s[:end] {
			n = n*10 + int(ch-'0')
		}
		v[i] = n
		ok = true
		s = strings.TrimPrefix(s[end:], ".")
	}
	return v, ok
}

// versionAtLeast reports whether v >= floor component-wise. An unparsable
// version counts as new enough: the adapter targets 26.x.
func versionAtLeast(version string, floor [3]int) bool {
	v, ok := parseVersion(version)
	if !ok {
		return true
	}
	for i := range v {
		if v[i] != floor[i] {
			return v[i] > floor[i]
		}
	}
	return true
}

// InterfaceTable answers the questions correlation keys ask: which IP
// addresses does a data interface answer on?
type InterfaceTable []Interface

// IPs returns every address of the named interface and VLAN. Name "" or "Any"
// returns the addresses of all data interfaces. Link-local IPv6 addresses are
// left out because they cannot be a stream endpoint.
func (t InterfaceTable) IPs(name string, vlan int) []string {
	if name == "" || strings.EqualFold(name, "any") {
		return t.allIPs(InterfaceData, InterfaceVLAN)
	}
	if strings.HasPrefix(strings.ToLower(name), "mgmt") {
		return t.allIPs(InterfaceMgmt)
	}
	var out []string
	for _, ifc := range t {
		if ifc.Name == name && ifc.VLAN == vlan {
			out = appendUnique(out, usableAddrs(ifc.Addrs)...)
		}
	}
	return out
}

// Primary returns the primary address of the named interface and VLAN.
func (t InterfaceTable) Primary(name string, vlan int) string {
	for _, ifc := range t {
		if ifc.Name == name && ifc.VLAN == vlan && len(ifc.Addrs) > 0 {
			return ifc.Addrs[0]
		}
	}
	return ""
}

func (t InterfaceTable) allIPs(kinds ...InterfaceKind) []string {
	var out []string
	for _, ifc := range t {
		for _, k := range kinds {
			if ifc.Kind == k {
				out = appendUnique(out, usableAddrs(ifc.Addrs)...)
			}
		}
	}
	return out
}

// usableAddrs drops link-local and unparsable addresses.
func usableAddrs(addrs []string) []string {
	var out []string
	for _, a := range addrs {
		ip, err := netip.ParseAddr(a)
		if err != nil || ip.IsLinkLocalUnicast() {
			continue
		}
		out = append(out, ip.String())
	}
	return out
}

func appendUnique(dst []string, add ...string) []string {
	for _, a := range add {
		found := false
		for _, d := range dst {
			if d == a {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, a)
		}
	}
	return dst
}
