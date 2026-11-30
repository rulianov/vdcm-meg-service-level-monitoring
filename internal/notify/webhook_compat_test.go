package notify

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// oldWebhookPayload is the webhook v1 document before the presentation model: every key and value of it must stay.
func oldWebhookPayload(m Message) map[string]any {
	alarms := make([]any, 0, len(m.Alarms))
	for _, l := range m.Alarms {
		a := map[string]any{"id": l.ID, "name": l.Name, "severity": l.Severity, "category": l.Category,
			"vdcm": l.VDCM, "where": l.Where, "services": nonNil(l.Services), "since": l.Since.UTC().Format(time.RFC3339), "link": l.Link}
		if l.ClearedAt != nil {
			a["clearedAt"] = l.ClearedAt.UTC().Format(time.RFC3339)
		}
		alarms = append(alarms, a)
	}
	return map[string]any{"version": 1, "deliveryId": m.DeliveryID, "event": m.Event, "title": m.Title, "severity": m.Severity,
		"rule": m.Rule, "sentAt": m.SentAt.UTC().Format(time.RFC3339), "link": m.Link, "total": m.Total, "alarms": alarms}
}

// oldAlertmanagerPayload is the Alertmanager document before the presentation model.
func oldAlertmanagerPayload(m Message) map[string]any {
	status := "firing"
	if m.Event == EventCleared {
		status = "resolved"
	}
	alerts := make([]any, 0, len(m.Alarms))
	for _, l := range m.Alarms {
		a := map[string]any{
			"status":      status,
			"labels":      map[string]string{"alertname": l.Name, "severity": l.Severity, "category": l.Category, "vdcm": l.VDCM, "alarm_id": l.ID},
			"annotations": map[string]string{"summary": m.Title, "description": strings.Join([]string{l.Where, l.servicesText()}, "; ")},
			"startsAt":    l.Since.UTC().Format(time.RFC3339), "generatorURL": l.Link, "fingerprint": l.ID,
		}
		if l.ClearedAt != nil {
			a["endsAt"] = l.ClearedAt.UTC().Format(time.RFC3339)
		}
		alerts = append(alerts, a)
	}
	return map[string]any{"version": "4", "groupKey": m.DeliveryID, "status": status, "receiver": "vdcm-monitor",
		"groupLabels": map[string]string{}, "commonLabels": map[string]string{"severity": m.Severity},
		"commonAnnotations": map[string]string{"summary": m.Title}, "externalURL": m.Link, "alerts": alerts, "truncatedAlerts": m.more()}
}

// roundTrip is what a receiver parses.
func roundTrip(t *testing.T, v any) map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// onlyAdded checks that got has every key and value of old, and no key besides those of added.
func onlyAdded(t *testing.T, what string, got, old map[string]any, added ...string) {
	t.Helper()
	var extra []string
	for k := range got {
		if _, ok := old[k]; !ok {
			extra = append(extra, k)
		}
	}
	sort.Strings(extra)
	sort.Strings(added)
	if !reflect.DeepEqual(extra, added) && !(len(extra) == 0 && len(added) == 0) {
		t.Errorf("%s: new keys %v, want %v", what, extra, added)
	}
	for k, v := range old {
		if gv, ok := got[k]; !ok || !reflect.DeepEqual(gv, v) {
			t.Errorf("%s: key %q = %v, was %v", what, k, gv, v)
		}
	}
}

func TestWebhookV1KeepsEveryLegacyKey(t *testing.T) {
	for _, cs := range chatCases() {
		m := cs.m
		got, old := roundTrip(t, webhookPayload(m)), roundTrip(t, oldWebhookPayload(m))
		gotAlarms, oldAlarms := got["alarms"].([]any), old["alarms"].([]any)
		if len(gotAlarms) != len(oldAlarms) {
			t.Fatalf("%s: %d alarms, were %d", cs.name, len(gotAlarms), len(oldAlarms))
		}
		// The alarms are compared one by one; the top level without them.
		g2, o2 := map[string]any{}, map[string]any{}
		for k, v := range got {
			if k != "alarms" {
				g2[k] = v
			}
		}
		for k, v := range old {
			if k != "alarms" {
				o2[k] = v
			}
		}
		onlyAdded(t, cs.name, g2, o2, "headline", "subject")
		if got["headline"] != m.Headline || got["subject"] != m.Subject {
			t.Errorf("%s: headline %v subject %v", cs.name, got["headline"], got["subject"])
		}
		for i := range gotAlarms {
			ga, oa := gotAlarms[i].(map[string]any), oldAlarms[i].(map[string]any)
			onlyAdded(t, cs.name, ga, oa, "entity", "detail", "ageSeconds")
			l := m.Alarms[i]
			if ga["entity"] != l.Entity || ga["detail"] != l.Detail || ga["ageSeconds"] != float64(int64(l.Age/time.Second)) {
				t.Errorf("%s: alarm %d entity %v detail %v age %v", cs.name, i, ga["entity"], ga["detail"], ga["ageSeconds"])
			}
		}
	}
}

func TestAlertmanagerOnlyAddsTheDetailAnnotation(t *testing.T) {
	for _, cs := range chatCases() {
		m := cs.m
		got, old := roundTrip(t, alertmanagerPayload(m)), roundTrip(t, oldAlertmanagerPayload(m))
		gotAlerts, oldAlerts := got["alerts"].([]any), old["alerts"].([]any)
		if len(gotAlerts) != len(oldAlerts) {
			t.Fatalf("%s: %d alerts, were %d", cs.name, len(gotAlerts), len(oldAlerts))
		}
		delete(got, "alerts")
		delete(old, "alerts")
		onlyAdded(t, cs.name, got, old)
		for i := range gotAlerts {
			ga, oa := gotAlerts[i].(map[string]any), oldAlerts[i].(map[string]any)
			gann, oann := ga["annotations"].(map[string]any), oa["annotations"].(map[string]any)
			delete(ga, "annotations")
			delete(oa, "annotations")
			onlyAdded(t, cs.name, ga, oa) // labels, fingerprint, status, startsAt, ... unchanged
			onlyAdded(t, cs.name, gann, oann, "detail")
			if gann["detail"] != m.Alarms[i].Detail {
				t.Errorf("%s: detail %v", cs.name, gann["detail"])
			}
		}
	}
}

// The new values for a backup alarm: the entity with its endpoint, the full detail, the age.
func TestWebhookNewFieldsOfABackupAlarm(t *testing.T) {
	m := goldenMessage("backup", chatBackupPayload())
	a := roundTrip(t, webhookPayload(m))["alarms"].([]any)[0].(map[string]any)
	if a["entity"] != "SRT caller :55012" || a["ageSeconds"] != float64(420) || !strings.Contains(a["detail"].(string), "(feed chain: Transcode Nova Tournament") {
		t.Errorf("alarm = %v", a)
	}
	if a["detail"] != chatBackupPayload().Alarms[0].Subject {
		t.Errorf("detail is not the full subject: %v", a["detail"])
	}
	// An alarm without detail or entity still has the keys.
	m = goldenMessage("opened", goldenPayloads()["opened"])
	a = roundTrip(t, webhookPayload(m))["alarms"].([]any)[0].(map[string]any)
	if v, ok := a["detail"]; !ok || v != "" {
		t.Errorf("detail = %v %v", v, ok)
	}
}
