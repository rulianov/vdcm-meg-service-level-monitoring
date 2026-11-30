package health

import (
	"strings"
	"time"

	"vdcm-monitor/internal/adapter/vdcm"
)

// Licence thresholds. ExpiryWarning is how long before the end of a licence
// file it is marked as expiring soon; ExpiryCritical is the second level.
const (
	ExpiryWarning  = 30 * 24 * time.Hour
	ExpiryCritical = 7 * 24 * time.Hour
	// LeaseWarning is how little evalPeriodLeft may be before a warning. A
	// managed licence of the lab shows between 9 and 15 days there.
	LeaseWarning = 2 * 24 * time.Hour
)

// AppFromAdapter builds the application view from the three status calls. A
// nil node or app part (the call failed) leaves its part out; the failure is
// in the warnings the adapter returned.
func AppFromAdapter(at time.Time, node *vdcm.NodeStatus, app *vdcm.AppStatus) AppView {
	v := AppView{ObservedAt: at}
	if node != nil {
		v.Node = &NodeView{Active: node.Active, ActiveState: node.ActiveState, ActiveForSeconds: node.ActiveForSeconds,
			OperationalFailure: node.OperationalFailure, OperationalFailureNow: node.OperationalFailureNow}
	}
	if app == nil {
		return v
	}
	if app.Xgress != nil {
		v.Xgress = &AppPart{OperationalFailure: app.Xgress.OperationalFailure}
		for _, p := range app.Xgress.Ports {
			v.Ports = append(v.Ports, PortView{Interface: p.Interface, Number: p.Number, Name: p.Name, Streaming: p.Streaming, LinkLoss: p.LinkLoss})
		}
	}
	if app.VMFP != nil {
		v.VMFP = &AppPart{OperationalFailure: app.VMFP.OperationalFailure}
	}
	for _, p := range app.Proxies {
		pv := ProxyView{Kind: p.Kind, ID: p.ID, Name: p.Name, Type: p.Type, State: p.State, Connected: true}
		for _, c := range p.Connections {
			pv.Connections = append(pv.Connections, ProxyConnected{Addr: c.Addr, State: c.State})
			if !proxyStateConnected(c.State) {
				pv.Connected = false
			}
		}
		if len(p.Connections) == 0 {
			pv.Connected = proxyStateConnected(p.State)
		}
		v.Proxies = append(v.Proxies, pv)
	}
	v.Warnings = append(v.Warnings, app.Warnings...)
	return v
}

// proxyStateConnected says whether a proxy connection state means a working
// link. The lab shows connectionClosed (ECMg) and waitingSocketConnection
// (EMMg) for links that are down; the vocabulary of a connected state has not
// been seen, so everything that does not name a closed or waiting link counts
// as connected.
func proxyStateConnected(state string) bool {
	s := strings.ToLower(state)
	return !(strings.Contains(s, "closed") || strings.Contains(s, "waiting") || strings.Contains(s, "disconnect") ||
		strings.Contains(s, "lost") || strings.Contains(s, "fail") || strings.Contains(s, "error"))
}

// SlowFromAdapter builds the licence and time-sync view.
func SlowFromAdapter(at time.Time, sf vdcm.SlowFacts) SlowView {
	v := SlowView{ObservedAt: at, Warnings: append([]string(nil), sf.Warnings...)}
	if sf.Licence != nil {
		v.Licence = licenceView(at, sf.Licence)
	}
	if sf.TimeSync != nil {
		ts := &RestTimeSync{Type: sf.TimeSync.Type, Servers: []RestTimeServer{}}
		for _, s := range sf.TimeSync.Servers {
			ts.Servers = append(ts.Servers, RestTimeServer{Server: s.Server, Selected: s.Selected, Stratum: s.Stratum,
				Reach: s.Reach, Offset: s.Offset, OffsetSeconds: s.OffsetSeconds})
		}
		v.TimeSync = ts
	}
	return v
}

func licenceView(at time.Time, l *vdcm.Licence) *LicenceView {
	v := &LicenceView{ObservedAt: at, Mode: l.Mode, State: l.State, Type: l.Type, ServerID: l.ServerID,
		ServerVersion: l.ServerVersion, HostID: l.HostID, DeployMode: l.DeployMode,
		ExpiresInSeconds: l.ExpiresInSeconds, EvalSecondsLeft: l.EvalSecondsLeft, OOCSecondsLeft: l.OOCSecondsLeft,
		Functions: []LicenceFunction{}}
	// The expiry only applies to a time-limited licence.
	if l.ExpiresInSeconds != nil && !strings.EqualFold(l.Type, "perpetual") {
		end := at.Add(time.Duration(*l.ExpiresInSeconds) * time.Second)
		v.ExpiresAt = &end
		v.ExpiringSoon = time.Duration(*l.ExpiresInSeconds)*time.Second < ExpiryWarning
	} else {
		v.ExpiresInSeconds = nil
	}
	for _, f := range l.Functions {
		v.Functions = append(v.Functions, LicenceFunction{Name: f.Name, Tag: f.Tag, Count: f.InUse, Entitlement: f.Entitled, Available: f.EntitledAvailable})
	}
	return v
}
