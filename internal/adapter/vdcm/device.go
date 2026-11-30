package vdcm

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// REST paths read by the device-level calls (docs/API_SPEC.md section 7.3).
const (
	pathRestConfig    = "/api/RestConfig"
	pathNodeConfig    = "/api/v2/AppSettings/Node/Configuration"
	pathXgressConfig  = "/api/v2/AppSettings/Xgress/Configuration"
	pathXgressAliases = "/api/v2/AppSettings/Xgress/Configuration/Aliases"
	pathXgressVLAN    = "/api/v2/AppSettings/Xgress/vlan"
	pathIPStreamMode  = "/api/v2/AppSettings/Xgress/Configuration/IpStreamCreationMode"
	pathNodeStatus    = "/api/v2/Node/Status"
	pathXgressStatus  = "/api/v2/Xgress/Status"
	pathVMFPStatus    = "/api/v2/vMFP/Status"
	pathProxiesStatus = "/api/v2/Proxies/Status"
	pathLicenceStatus = "/api/v2/license/status"
	pathTimeSync      = "/api/v2/AppSettings/Node/TimeSyncStatus"
	pathThumbnailCfg  = "/api/v2/AppSettings/Node/Configuration/Thumbnail"
	pathDecodeProbe   = "/api/v2/DecodeServices?ids_only=true"
)

// isSoftError reports whether err only concerns one endpoint: the device
// refused it (403), does not have it (404, 410), failed on it (5xx) or sent a
// payload that is not understood. Anything else (unreachable, TLS, auth, busy,
// cancelled) means the whole device cannot be read and is never softened.
func isSoftError(err error) bool {
	return errors.Is(err, ErrEndpointFailed) || errors.Is(err, ErrForbidden) ||
		errors.Is(err, ErrNotSupported) || errors.Is(err, ErrDecode)
}

// fetch performs an authenticated GET and decodes the JSON body into a T.
func fetch[T any](ctx context.Context, c *Client, path string) (T, error) {
	var v T
	resp, err := c.Get(ctx, path)
	if err != nil {
		return v, err
	}
	if err := decodeTolerant(resp.Body, &v); err != nil {
		return v, err
	}
	return v, nil
}

// optional runs one optional call: soft errors become a warning, hard errors
// are returned.
func optional[T any](ctx context.Context, c *Client, path string, warnings *[]string) (v T, ok bool, err error) {
	v, err = fetch[T](ctx, c, path)
	switch {
	case err == nil:
		return v, true, nil
	case isSoftError(err):
		*warnings = append(*warnings, fmt.Sprintf("%s: %v", path, err))
		return v, false, nil
	default:
		return v, false, fmt.Errorf("vdcm: GET %s: %w", path, err)
	}
}

// ---- DTOs of the device-level calls -------------------------------------

type restConfigDTO struct {
	ComponentHandling str `json:"ComponentHandling"`
	APIMetricsMode    str `json:"ApiMetricsMode"`
}

type versionsDTO struct {
	PackageVersion str `json:"packageVersion"`
	SourceVersion  str `json:"sourceVersion"`
	OSName         str `json:"OSName"`
	OSVersion      str `json:"OSVersion"`
}

type mgtPortDTO struct {
	InterfaceName str `json:"interfaceName"`
	IPAdress      str `json:"IP_Adress"` // the API's spelling
}

type heartbeatConnDTO struct {
	PeerIP     str  `json:"peerIP"`
	UDP        num  `json:"heartbeatUDP"`
	IsMainPeer flag `json:"isMainPeer"`
}

type heartbeatDTO struct {
	PeerIP str `json:"peerIP"`
	UDP    num `json:"heartbeatUDP"`
}

type backupDTO struct {
	Role                str                `json:"role"`
	CurrentActivation   str                `json:"currentActivation"`
	PowerUpActivation   str                `json:"powerUpActivation"`
	RevertiveMode       str                `json:"revertiveMode"`
	Heartbeat           *heartbeatDTO      `json:"heartbeat"`
	HeartbeatConnection []heartbeatConnDTO `json:"heartbeatConnections"`
}

type settingsSyncDTO struct {
	SyncMode     str `json:"syncMode"`
	PeerIP       str `json:"peerIP"`
	SyncStatus   str `json:"syncStatus"`
	StatusDetail str `json:"statusDetail"`
}

type thumbnailDTO struct {
	Enable      flag `json:"enable"`
	GOPSize     num  `json:"gopSize"`
	PictureSize num  `json:"pictureSize"`
}

type nodeConfigDTO struct {
	AppName      str              `json:"appName"`
	NodeUUID     str              `json:"nodeUUID"`
	NodeType     str              `json:"nodeType"`
	Versions     *versionsDTO     `json:"versions"`
	MgtPorts     []mgtPortDTO     `json:"mgtPorts"`
	Backup       *backupDTO       `json:"backup"`
	SettingsSync *settingsSyncDTO `json:"settingsSync"`
	Thumbnail    *thumbnailDTO    `json:"thumbnail"`
}

type videoPortDTO struct {
	Interface     str     `json:"interface"`
	InterfaceName str     `json:"interfaceName"`
	IPAdress      str     `json:"IP_Adress"` // the API's spelling
	Aliases       strList `json:"aliases"`   // deprecated; used only when /Aliases fails
}

type xgressConfigDTO struct {
	VideoPorts        []videoPortDTO `json:"videoPorts"`
	ServiceBackupSync str            `json:"serviceBackupSync"`
}

type aliasDTO struct {
	Interface str `json:"interface"`
	VlanID    num `json:"vlanId"`
	IPAddress str `json:"ipAddress"`
}

type aliasesDTO struct {
	Aliases []aliasDTO `json:"Aliases"`
}

type vlanDTO struct {
	Interface     str `json:"interface"`
	InterfaceName str `json:"interfaceName"`
	VlanID        num `json:"vlanId"`
	IPAddress     str `json:"ipAddress"`
}

type vlansDTO struct {
	VLAN []vlanDTO `json:"vlan"`
}

type ipStreamModeDTO struct {
	IPStreamCreationMode str `json:"ipStreamCreationMode"`
}

type nodeStatusDTO struct {
	NodeActiveState                    str  `json:"nodeActiveState"`
	NodeOperationalFailure             flag `json:"nodeOperationalFailure"`
	NodeOperationalFailureCurrentState flag `json:"nodeOperationalFailureCurrentStatus"`
	ActiveStateTime                    num  `json:"activeStateTime"`
}

type portStateDTO struct {
	Interface      str  `json:"interface"`
	PortNumber     num  `json:"portNumber"`
	PortName       str  `json:"portName"`
	Streaming      str  `json:"streaming"`
	ActiveLinkLoss flag `json:"activeLinkLoss"`
}

type xgressStatusDTO struct {
	AppOperationalFailure flag           `json:"appOperationalFailure"`
	PortState             []portStateDTO `json:"portState"`
}

type vmfpStatusDTO struct {
	AppOperationalFailure flag `json:"appOperationalFailure"`
}

type proxyConnDTO struct {
	IPAddress str `json:"ipAddress"`
	Port      num `json:"port"`
	Status    str `json:"status"`
}

type proxyDTO struct {
	ID          str            `json:"id"`
	Name        str            `json:"name"`
	Type        str            `json:"type"`
	Port        *num           `json:"port"`
	Status      str            `json:"status"`
	Connections []proxyConnDTO `json:"connections"`
}

// proxiesDTO lists the proxy kinds the status model documents. Kinds added
// later are ignored, which is the tolerant default.
type proxiesDTO struct {
	CWG  []proxyDTO `json:"CWG"`
	ECMg []proxyDTO `json:"ECMg"`
	EMMg []proxyDTO `json:"EMMg"`
	EIS  []proxyDTO `json:"EIS"`
	PSIG []proxyDTO `json:"PSIG"`
}

type licenceFunctionDTO struct {
	FunctionName              str `json:"functionName"`
	FunctionCount             num `json:"functionCount"`
	EntitlementTag            str `json:"entitlementTag"`
	EntitlementCount          num `json:"entitlementCount"`
	EntitlementCountAvailable num `json:"entitlementCountAvailable"`
}

type licenceStateDTO struct {
	State          str  `json:"state"`
	EvalPeriodLeft *num `json:"evalPeriodLeft"`
	OOCTimeLeft    *num `json:"oocTimeLeft"`
}

type licenceHostDTO struct {
	HostID     str `json:"hostId"`
	DeployMode str `json:"deployMode"`
}

type licenceDTO struct {
	Functions            []licenceFunctionDTO `json:"functions"`
	LicenseServerID      str                  `json:"licenseServerID"`
	LicenseServerVersion str                  `json:"licenseServerVersion"`
	Mode                 str                  `json:"mode"`
	State                *licenceStateDTO     `json:"state"`
	HostData             *licenceHostDTO      `json:"hostData"`
	LicenseType          str                  `json:"licenseType"`
	LicenseExpireTime    *num                 `json:"licenseExpireTime"`
}

type timeFieldDTO struct {
	Name  str `json:"name"`
	Value str `json:"value"`
}

type timeSyncDTO struct {
	Type       str              `json:"type"`
	Statistics [][]timeFieldDTO `json:"statistics"`
}

type thumbnailEnvelopeDTO struct {
	Thumbnail *thumbnailDTO `json:"thumbnail"`
}

// ---- DeviceInfo ----------------------------------------------------------

// DeviceInfo reads the device identity, interfaces and redundancy
// configuration. The node configuration is required; the other calls degrade
// to warnings.
func (c *Client) DeviceInfo(ctx context.Context) (DeviceInfo, error) {
	node, err := fetch[nodeConfigDTO](ctx, c, pathNodeConfig)
	if err != nil {
		return DeviceInfo{}, fmt.Errorf("vdcm: device info: GET %s: %w", pathNodeConfig, err)
	}
	var warn []string
	xg, xgOK, err := optional[xgressConfigDTO](ctx, c, pathXgressConfig, &warn)
	if err != nil {
		return DeviceInfo{}, err
	}
	aliases, aliasOK, err := optional[aliasesDTO](ctx, c, pathXgressAliases, &warn)
	if err != nil {
		return DeviceInfo{}, err
	}
	vlans, _, err := optional[vlansDTO](ctx, c, pathXgressVLAN, &warn)
	if err != nil {
		return DeviceInfo{}, err
	}
	mode, _, err := optional[ipStreamModeDTO](ctx, c, pathIPStreamMode, &warn)
	if err != nil {
		return DeviceInfo{}, err
	}
	rc, _, err := optional[restConfigDTO](ctx, c, pathRestConfig, &warn)
	if err != nil {
		return DeviceInfo{}, err
	}
	info := nodeInfo(node)
	info.Interfaces = append(mgmtInterfaces(node), dataInterfaces(xg, xgOK, aliases, aliasOK, vlans)...)
	info.HA.ServiceBackupSync = xg.ServiceBackupSync.trimmed()
	info.IPStreamMode = mode.IPStreamCreationMode.trimmed()
	info.ComponentHandling = rc.ComponentHandling.trimmed()
	info.Warnings = warn
	return info, nil
}

func nodeInfo(n nodeConfigDTO) DeviceInfo {
	info := DeviceInfo{
		Name:     n.AppName.trimmed(),
		NodeUUID: n.NodeUUID.trimmed(),
		NodeType: n.NodeType.trimmed(),
	}
	if v := n.Versions; v != nil {
		info.Version = v.PackageVersion.trimmed()
		info.SourceVersion = v.SourceVersion.trimmed()
		info.OSName = v.OSName.trimmed()
		info.OSVersion = v.OSVersion.trimmed()
		info.OS = strings.TrimSpace(info.OSName + " " + info.OSVersion)
	}
	for _, m := range n.MgtPorts {
		if a := m.IPAdress.trimmed(); a != "" {
			info.MgmtAddrs = appendUnique(info.MgmtAddrs, a)
		}
	}
	info.HA = haInfo(n)
	return info
}

func haInfo(n nodeConfigDTO) HA {
	var ha HA
	if b := n.Backup; b != nil {
		ha.Role = b.Role.trimmed()
		ha.CurrentActivation = b.CurrentActivation.trimmed()
		ha.PowerUpActivation = b.PowerUpActivation.trimmed()
		ha.RevertiveMode = b.RevertiveMode.trimmed()
		if hb := b.Heartbeat; hb != nil && hb.PeerIP.trimmed() != "" {
			ha.PeerAddrs = appendUnique(ha.PeerAddrs, hb.PeerIP.trimmed())
		}
		for _, p := range b.HeartbeatConnection {
			addr := p.PeerIP.trimmed()
			if addr == "" {
				continue
			}
			ha.PeerAddrs = appendUnique(ha.PeerAddrs, addr)
			ha.Peers = append(ha.Peers, HeartbeatPeer{Addr: addr, UDP: p.UDP.int(), IsMainPeer: bool(p.IsMainPeer)})
		}
	}
	if s := n.SettingsSync; s != nil {
		ha.SettingsSync = SettingsSync{Mode: s.SyncMode.trimmed(), Peer: s.PeerIP.trimmed(),
			Status: s.SyncStatus.trimmed(), Detail: s.StatusDetail.trimmed()}
	}
	return ha
}

func mgmtInterfaces(n nodeConfigDTO) []Interface {
	var out []Interface
	for _, m := range n.MgtPorts {
		ifc := Interface{Name: m.InterfaceName.trimmed(), OSName: m.InterfaceName.trimmed(), Kind: InterfaceMgmt}
		if a := m.IPAdress.trimmed(); a != "" {
			ifc.Addrs = []string{a}
		}
		out = append(out, ifc)
	}
	return out
}

// dataInterfaces merges videoPorts, the alias list and the VLAN list into
// interfaces. The deprecated videoPorts[].aliases is used only when the alias
// endpoint failed.
func dataInterfaces(xg xgressConfigDTO, xgOK bool, al aliasesDTO, aliasOK bool, vl vlansDTO) []Interface {
	if !xgOK {
		return nil
	}
	var out []Interface
	index := map[string]int{} // "Data1/0" -> position in out
	key := func(name string, vlan int) string { return name + "/" + strconv.Itoa(vlan) }
	for _, p := range xg.VideoPorts {
		name := p.Interface.trimmed()
		if name == "" {
			continue
		}
		ifc := Interface{Name: name, OSName: p.InterfaceName.trimmed(), Kind: InterfaceData}
		if a := p.IPAdress.trimmed(); a != "" {
			ifc.Addrs = []string{a}
		}
		if !aliasOK {
			for _, a := range p.Aliases {
				ifc.Addrs = appendUnique(ifc.Addrs, stripPrefixLen(a))
			}
		}
		index[key(name, 0)] = len(out)
		out = append(out, ifc)
	}
	add := func(name, osName string, vlan int, addr string) {
		if name == "" || addr == "" {
			return
		}
		k := key(name, vlan)
		i, ok := index[k]
		if !ok {
			kind := InterfaceData
			if vlan != 0 {
				kind = InterfaceVLAN
			}
			out = append(out, Interface{Name: name, OSName: osName, VLAN: vlan, Kind: kind})
			i = len(out) - 1
			index[k] = i
		}
		out[i].Addrs = appendUnique(out[i].Addrs, addr)
	}
	for _, a := range al.Aliases {
		add(a.Interface.trimmed(), "", a.VlanID.int(), a.IPAddress.trimmed())
	}
	for _, v := range vl.VLAN {
		add(v.Interface.trimmed(), v.InterfaceName.trimmed(), v.VlanID.int(), v.IPAddress.trimmed())
	}
	return out
}

func stripPrefixLen(addr string) string {
	if i := strings.IndexByte(addr, '/'); i >= 0 {
		return addr[:i]
	}
	return addr
}

// ---- NodeStatus, AppStatus -----------------------------------------------

// NodeStatus reads GET /api/v2/Node/Status.
func (c *Client) NodeStatus(ctx context.Context) (NodeStatus, error) {
	d, err := statusFetch[nodeStatusDTO](ctx, c, statusNode, pathNodeStatus) // status_alarms.go: plain fetch unless StatusAlarms is on
	if err != nil {
		return NodeStatus{}, fmt.Errorf("vdcm: node status: GET %s: %w", pathNodeStatus, err)
	}
	return nodeStatus(d), nil
}

func nodeStatus(d nodeStatusDTO) NodeStatus {
	state := d.NodeActiveState.trimmed()
	return NodeStatus{
		Active:                strings.EqualFold(state, "Active"),
		ActiveState:           state,
		ActiveForSeconds:      d.ActiveStateTime.int64(),
		OperationalFailure:    bool(d.NodeOperationalFailure),
		OperationalFailureNow: bool(d.NodeOperationalFailureCurrentState),
	}
}

// AppStatus reads the Xgress, vMFP and proxy status. A call that fails on
// its own (for example 404 on Proxies/Status of an older release) becomes a
// warning and leaves its part nil.
func (c *Client) AppStatus(ctx context.Context) (AppStatus, error) {
	var st AppStatus
	xg, ok, err := statusOptional[xgressStatusDTO](ctx, c, statusXgress, pathXgressStatus, &st.Warnings)
	if err != nil {
		return AppStatus{}, err
	}
	if ok {
		st.Xgress = xgressStatus(xg)
	}
	vm, ok, err := statusOptional[vmfpStatusDTO](ctx, c, statusVMFP, pathVMFPStatus, &st.Warnings)
	if err != nil {
		return AppStatus{}, err
	}
	if ok {
		st.VMFP = &VMFPStatus{OperationalFailure: bool(vm.AppOperationalFailure)}
	}
	px, ok, err := optional[proxiesDTO](ctx, c, pathProxiesStatus, &st.Warnings)
	if err != nil {
		return AppStatus{}, err
	}
	if ok {
		st.Proxies = proxyStatuses(px)
	}
	return st, nil
}

func xgressStatus(d xgressStatusDTO) *XgressStatus {
	out := &XgressStatus{OperationalFailure: bool(d.AppOperationalFailure)}
	for _, p := range d.PortState {
		out.Ports = append(out.Ports, PortStatus{
			Interface: p.Interface.trimmed(), Number: p.PortNumber.int(), Name: p.PortName.trimmed(),
			Streaming: p.Streaming.trimmed(), LinkLoss: bool(p.ActiveLinkLoss),
		})
	}
	return out
}

func proxyStatuses(d proxiesDTO) []ProxyStatus {
	var out []ProxyStatus
	for _, g := range []struct {
		kind  string
		items []proxyDTO
	}{{"CWG", d.CWG}, {"ECMg", d.ECMg}, {"EMMg", d.EMMg}, {"EIS", d.EIS}, {"PSIG", d.PSIG}} {
		for _, p := range g.items {
			ps := ProxyStatus{Kind: g.kind, ID: p.ID.trimmed(), Name: p.Name.trimmed(), Type: p.Type.trimmed(),
				State: p.Status.trimmed()}
			for _, cn := range p.Connections {
				ps.Connections = append(ps.Connections, ProxyConnection{
					Addr: joinAddr(cn.IPAddress.trimmed(), cn.Port.int()), State: cn.Status.trimmed()})
			}
			if len(ps.Connections) == 0 && p.Port != nil {
				ps.Connections = []ProxyConnection{{Addr: joinAddr("", p.Port.int()), State: p.Status.trimmed()}}
			}
			out = append(out, ps)
		}
	}
	return out
}

func joinAddr(host string, port int) string {
	return host + ":" + strconv.Itoa(port)
}

// ---- SlowFacts -----------------------------------------------------------

// SlowFacts reads the licence status, time synchronisation and thumbnail
// configuration. Each part is independent.
func (c *Client) SlowFacts(ctx context.Context) (SlowFacts, error) {
	var sf SlowFacts
	lic, ok, err := optional[licenceDTO](ctx, c, pathLicenceStatus, &sf.Warnings)
	if err != nil {
		return SlowFacts{}, err
	}
	if ok {
		sf.Licence = licence(lic)
	}
	ts, ok, err := optional[timeSyncDTO](ctx, c, pathTimeSync, &sf.Warnings)
	if err != nil {
		return SlowFacts{}, err
	}
	if ok {
		sf.TimeSync = timeSync(ts)
	}
	th, ok, err := optional[thumbnailEnvelopeDTO](ctx, c, pathThumbnailCfg, &sf.Warnings)
	if err != nil {
		return SlowFacts{}, err
	}
	if ok && th.Thumbnail != nil {
		sf.Thumbnail = thumbnailConfig(*th.Thumbnail)
	}
	return sf, nil
}

func thumbnailConfig(t thumbnailDTO) *ThumbnailConfig {
	return &ThumbnailConfig{Enabled: bool(t.Enable), GOPSize: t.GOPSize.int(), PictureSize: t.PictureSize.int()}
}

// secondsPtr converts a "seconds, or the 0x7FFF... sentinel" field.
func secondsPtr(n *num) *int64 {
	if n == nil || n.isSentinel() {
		return nil
	}
	v := n.int64()
	return &v
}

func licence(d licenceDTO) *Licence {
	l := &Licence{
		Mode: d.Mode.trimmed(), Type: d.LicenseType.trimmed(),
		ServerID: d.LicenseServerID.trimmed(), ServerVersion: d.LicenseServerVersion.trimmed(),
		ExpiresInSeconds: secondsPtr(d.LicenseExpireTime),
	}
	if d.State != nil {
		l.State = d.State.State.trimmed()
		l.EvalSecondsLeft = secondsPtr(d.State.EvalPeriodLeft)
		l.OOCSecondsLeft = secondsPtr(d.State.OOCTimeLeft)
	}
	if d.HostData != nil {
		l.HostID = d.HostData.HostID.trimmed()
		l.DeployMode = d.HostData.DeployMode.trimmed()
	}
	for _, f := range d.Functions {
		l.Functions = append(l.Functions, LicenceFunction{
			Name: f.FunctionName.trimmed(), Tag: f.EntitlementTag.trimmed(),
			InUse: f.FunctionCount.int64(), Entitled: f.EntitlementCount.int64(),
			EntitledAvailable: f.EntitlementCountAvailable.int64(),
		})
	}
	return l
}

func timeSync(d timeSyncDTO) *TimeSync {
	ts := &TimeSync{Type: d.Type.trimmed()}
	for _, row := range d.Statistics {
		srv := TimeServer{Fields: map[string]string{}}
		for _, f := range row {
			name := f.Name.trimmed()
			if name == "" {
				continue
			}
			srv.Fields[name] = f.Value.trimmed()
		}
		srv.Server = srv.Fields["Server"]
		srv.Stratum = srv.Fields["Stratum"]
		srv.Reach = srv.Fields["Reach"]
		srv.Offset = srv.Fields["Offset"]
		srv.Selected = strings.Contains(srv.Fields["MS"], "*")
		srv.OffsetSeconds = parseChronyOffset(srv.Offset)
		ts.Servers = append(ts.Servers, srv)
	}
	return ts
}

// parseChronyOffset converts chrony's offset column ("-67ns", "12us", "1.5ms",
// "-3s") to seconds. It returns nil for anything else.
func parseChronyOffset(s string) *float64 {
	s = strings.TrimSpace(s)
	for _, u := range []struct {
		suffix string
		scale  float64
	}{{"ns", 1e-9}, {"us", 1e-6}, {"ms", 1e-3}, {"s", 1}} {
		if v, ok := strings.CutSuffix(s, u.suffix); ok {
			f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
			if err != nil {
				return nil
			}
			f *= u.scale
			return &f
		}
	}
	return nil
}

// ---- Capabilities --------------------------------------------------------

// Capabilities derives the capability set from RestConfig, the node
// configuration and one probe of the decode endpoint (a guest account answers
// 403 there). Callers cache the result and never read the version string.
func (c *Client) Capabilities(ctx context.Context) (Capabilities, error) {
	var caps Capabilities
	rc, _, err := optional[restConfigDTO](ctx, c, pathRestConfig, &caps.Warnings)
	if err != nil {
		return Capabilities{}, err
	}
	node, ok, err := optional[nodeConfigDTO](ctx, c, pathNodeConfig, &caps.Warnings)
	if err != nil {
		return Capabilities{}, err
	}
	if ok && node.Versions != nil {
		caps.APIVersion = node.Versions.PackageVersion.trimmed()
	}
	if ok && node.Thumbnail != nil {
		caps.ThumbnailsEnabled = bool(node.Thumbnail.Enable)
	}
	caps.ComponentHandling = rc.ComponentHandling.trimmed()
	caps.HasV3Routings = !strings.EqualFold(caps.ComponentHandling, "Managed")
	// Thresholds are the "Resource since" versions of the API documentation:
	// Sources/Backup V22.00.01, ProcessingServices/BulkAlternates V14.00.00,
	// OutputServices/BulkAlternates V23.03.00, Status?includeServices V24.01.00,
	// Pids/Bulk V25.01.00.
	caps.HasSourcesBackup = versionAtLeast(caps.APIVersion, [3]int{22, 0, 1})
	caps.HasBulkAlternates = versionAtLeast(caps.APIVersion, [3]int{23, 3, 0}) &&
		versionAtLeast(caps.APIVersion, [3]int{14, 0, 0})
	caps.HasStatusIncludeServices = versionAtLeast(caps.APIVersion, [3]int{24, 1, 0})
	caps.HasPidsBulk = versionAtLeast(caps.APIVersion, [3]int{25, 1, 0})
	caps.RestMetrics = restMetrics(rc.APIMetricsMode.trimmed())
	caps.Role, err = c.probeRole(ctx)
	if err != nil {
		return Capabilities{}, err
	}
	return caps, nil
}

func restMetrics(mode string) RestMetricsMode {
	if mode == "" || strings.EqualFold(mode, "Disabled") {
		return RestMetricsDisabled
	}
	return RestMetricsAvailable
}

// probeRole tells the account type from the decode endpoint: 200 means a
// "Rest user", 403 a "Rest guest". Other outcomes are inconclusive.
func (c *Client) probeRole(ctx context.Context) (AccountRole, error) {
	_, err := c.Get(ctx, pathDecodeProbe)
	switch {
	case err == nil:
		return RoleUser, nil
	case errors.Is(err, ErrForbidden):
		return RoleGuest, nil
	case isSoftError(err):
		return RoleUnknown, nil
	default:
		return RoleUnknown, fmt.Errorf("vdcm: GET %s: %w", pathDecodeProbe, err)
	}
}
