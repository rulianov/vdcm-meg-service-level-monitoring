// Package live is the push channel to browsers: the WebSocket hub behind
// GET /api/v1/ws (docs/API_SPEC.md §4) and the bridge that feeds it from
// PostgreSQL, so that it works when the engine and the api role run in
// different processes.
//
// Data flow: Feed (one api replica holds an advisory lock) watches the tables
// the engine and collectors write, and appends domain events to the outbox
// table with a NOTIFY. Bridge (every api replica) LISTENs, reads the outbox
// after its cursor and hands the events to its Hub. The outbox sequence is the
// global, increasing seq of the protocol, so a client may resume against any
// replica. See feed.go for why the feed derives events instead of the writers
// publishing them.
package live

import (
	"encoding/json"
	"strings"
	"time"

	"vdcm-monitor/internal/auth"
)

// Event types. The names follow docs/API_SPEC.md §4 where it has one;
// service.health_changed and vdcm.health_changed are what the monitor emits for
// the spec's service.updated / vdcm.updated (a health change is the only
// update the feed sees), and alarm.* is delivered on the "alarms" topic
// (additive to the spec).
const (
	TypeAlarmOpened          = "alarm.opened"
	TypeAlarmUpdated         = "alarm.updated"
	TypeAlarmCleared         = "alarm.cleared"
	TypeServiceHealthChanged = "service.health_changed"
	TypeServiceAdded         = "service.added"
	TypeServiceRetired       = "service.retired"
	TypePathUpdated          = "path.updated"
	TypeIncidentOpened       = "incident.opened"
	TypeIncidentUpdated      = "incident.updated"
	TypeIncidentResolved     = "incident.resolved"
	TypeVDCMHealthChanged    = "vdcm.health_changed"
	// TypeFeedResync is announced to every connection when a feed starts publishing: changes made while no
	// feed was running were not announced, so clients refetch what they show.
	TypeFeedResync = "feed.resync"
)

// Subscription topics.
const (
	TopicOverview  = "overview"
	TopicAlarms    = "alarms"
	TopicServices  = "services"
	TopicService   = "service"
	TopicIncidents = "incidents"
	TopicVDCMs     = "vdcms"
	TopicVDCM      = "vdcm"
)

// Event is one domain event. Seq is assigned by the outbox (or by the hub when
// it runs without a database). Data is what a client may see; the routing
// fields (ServiceIDs, VDCMID, MinRole) decide who receives it.
type Event struct {
	Seq        int64           `json:"-"`
	Type       string          `json:"type"`
	At         time.Time       `json:"at"`
	Data       json.RawMessage `json:"data,omitempty"`
	ServiceIDs []string        `json:"serviceIds,omitempty"` // services the event concerns
	VDCMID     string          `json:"vdcmId,omitempty"`
	// MinRole is the lowest role that may read the event; empty means viewer.
	MinRole auth.Role `json:"minRole,omitempty"`

	frame []byte // the server-to-client JSON, built once when the hub accepts the event
}

// Topic is the topic an event is announced on.
func (e *Event) Topic() string {
	switch {
	case strings.HasPrefix(e.Type, "feed."):
		return "feed"
	case strings.HasPrefix(e.Type, "alarm."):
		return TopicAlarms
	case strings.HasPrefix(e.Type, "incident."):
		return TopicIncidents
	case strings.HasPrefix(e.Type, "vdcm."):
		return TopicVDCMs
	case e.Type == TypeServiceAdded || e.Type == TypeServiceRetired:
		return TopicServices
	default: // service.health_changed, path.updated
		return TopicService
	}
}

func (e *Event) role() auth.Role {
	if e.MinRole == "" {
		return auth.RoleViewer
	}
	return e.MinRole
}

// Subscription is one topic a connection listens to, with the subject it is
// narrowed to for the "service" and "vdcm" topics.
type Subscription struct {
	Topic     string
	ServiceID string
	VDCMID    string
}

// matches reports whether the event belongs to the subscription.
//   - overview:  everything that moves the counters (alarms, services, incidents, vDCMs)
//   - alarms / incidents / vdcms: that family of events
//   - services:  every service event, including paths (a list covers all rows)
//   - service:   events concerning one service (its health, path, alarms, incidents)
//   - vdcm:      events concerning one vDCM (its health, its alarms)
func (s Subscription) matches(e *Event) bool {
	if strings.HasPrefix(e.Type, "feed.") {
		return true // control events reach every connection that listens to anything
	}
	switch s.Topic {
	case TopicOverview:
		return e.Type != TypePathUpdated
	case TopicAlarms:
		return strings.HasPrefix(e.Type, "alarm.")
	case TopicIncidents:
		return strings.HasPrefix(e.Type, "incident.")
	case TopicVDCMs:
		return strings.HasPrefix(e.Type, "vdcm.")
	case TopicServices:
		return strings.HasPrefix(e.Type, "service.") || e.Type == TypePathUpdated
	case TopicService:
		return contains(e.ServiceIDs, s.ServiceID)
	case TopicVDCM:
		return e.VDCMID != "" && e.VDCMID == s.VDCMID
	}
	return false
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

var validTopics = map[string]bool{
	TopicOverview: true, TopicAlarms: true, TopicServices: true, TopicService: true,
	TopicIncidents: true, TopicVDCMs: true, TopicVDCM: true,
}

// serverEvent is the frame sent to clients.
type serverEvent struct {
	Op    string          `json:"op"`
	Seq   int64           `json:"seq"`
	Topic string          `json:"topic"`
	Type  string          `json:"type"`
	At    time.Time       `json:"at"`
	Data  json.RawMessage `json:"data,omitempty"`
}

func buildFrame(e *Event) []byte {
	b, _ := json.Marshal(serverEvent{Op: "event", Seq: e.Seq, Topic: e.Topic(), Type: e.Type, At: e.At.UTC(), Data: e.Data})
	return b
}
