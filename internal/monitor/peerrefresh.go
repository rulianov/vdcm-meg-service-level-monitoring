package monitor

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"vdcm-monitor/internal/platform/clock"
)

// Defaults of PeerRefresher.
const (
	// PeerRefreshDelay and PeerRefreshAgain are when the partners of a changed device are discovered again.
	// A backup gets the main's configuration through settings sync some seconds after the main changed, so
	// the second look catches what the first one was too early for.
	PeerRefreshDelay = 15 * time.Second
	PeerRefreshAgain = 75 * time.Second
	// PeerRefreshCooldown is the least time between two bursts for one partner. It also ends the ping-pong
	// of two partners that keep reporting changes to each other.
	PeerRefreshCooldown = 2 * time.Minute
)

// PeerRefresher shortens the time a redundant pair shows different inventories. Every device is discovered
// on its own 5 minute timer, so a stream added to a main appears on its backup up to 5 minutes later, and
// until then the service path shows the main alone. When a discovery changes something, the partners of
// the device (an HA group, or devices whose backup.role configuration names each other) are discovered
// soon after, twice. The regular timers stay: this only adds discoveries.
type PeerRefresher struct {
	// Peers returns the partners of a device (correlation.HAStore.Peers).
	Peers func(ctx context.Context, vdcmID string) ([]string, error)
	// Trigger starts a discovery of a device after the delay (discovery.Service.Trigger).
	Trigger func(vdcmID string, delay time.Duration)
	Clock   clock.Clock
	Log     *slog.Logger

	mu   sync.Mutex
	last map[string]time.Time
}

// Changed is called after a discovery of vdcmID that changed the inventory.
func (p *PeerRefresher) Changed(ctx context.Context, vdcmID string) {
	if p.Peers == nil || p.Trigger == nil {
		return
	}
	peers, err := p.Peers(ctx, vdcmID)
	if err != nil {
		if p.Log != nil {
			p.Log.Warn("finding the redundancy partners of a device", "vdcm", vdcmID, "error", err.Error())
		}
		return
	}
	now := p.Clock.Now()
	for _, id := range peers {
		if !p.claim(id, now) {
			continue
		}
		p.Trigger(id, PeerRefreshDelay)
		p.Trigger(id, PeerRefreshAgain)
	}
}

// claim reserves a burst for the partner unless one started within the cooldown.
func (p *PeerRefresher) claim(id string, now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.last == nil {
		p.last = map[string]time.Time{}
	}
	if t, ok := p.last[id]; ok && now.Sub(t) < PeerRefreshCooldown {
		return false
	}
	p.last[id] = now
	return true
}
