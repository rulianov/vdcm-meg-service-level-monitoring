// Owner: WP9 (wave-0b contract, docs/REDUNDANCY_DELTAS.md 2.9). FINAL: change only through the coordinator.
package redgroup

import "time"

// SpliceState is the live state of one splice channel (an output service with DPI or LSS configured). It is not a redundancy group.
type SpliceState struct {
	ServiceEntityID string    `json:"serviceEntityId"` // the output service
	Name            string    `json:"name"`            // outputSpliceName, else the output service name
	Mode            string    `json:"mode"`            // dpi.mode as the device says it (e.g. AdInsertion); "" when only LSS is configured
	LSSMode         string    `json:"lssMode,omitempty"`
	State           string    `json:"state"`           // "primary" | "insertion" | "alternate" | "" (unknown)
	Since           time.Time `json:"since,omitempty"` // when the state last changed, as seen by the monitor
	LastError       int       `json:"lastError,omitempty"`
	NextSpliceS     int64     `json:"nextSpliceS,omitempty"`
	Paused          bool      `json:"paused,omitempty"`
	ObservedAt      time.Time `json:"observedAt"`
}
