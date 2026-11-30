package notify

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type webhookSender struct {
	hc  *http.Client
	sec ChannelSecrets
	cfg ChannelConfig
	now func() time.Time
}

// SignatureHeader and TimestampHeader carry the HMAC of a webhook call:
//
//	X-VDCM-Signature: sha256=<hex HMAC-SHA256 of "<timestamp>.<body>">
//	X-VDCM-Timestamp: <unix seconds>
//
// Receivers should reject calls with an old timestamp. X-VDCM-Delivery is the
// delivery ID, the same on every retry, so receivers can de-duplicate.
const (
	SignatureHeader = "X-VDCM-Signature"
	TimestampHeader = "X-VDCM-Timestamp"
)

// Sign returns the signature header value for a body.
func Sign(secret string, ts int64, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(strconv.FormatInt(ts, 10)))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func (w *webhookSender) Send(ctx context.Context, m Message) (SendInfo, error) {
	var payload any
	if w.cfg.Format == "alertmanager" {
		payload = alertmanagerPayload(m)
	} else {
		payload = webhookPayload(m)
	}
	body, _ := json.Marshal(payload)
	h := map[string]string{"X-VDCM-Delivery": m.DeliveryID, "X-VDCM-Event": string(m.Event)}
	for k, v := range w.sec.Headers {
		h[k] = v
	}
	if w.sec.HMACSecret != "" {
		now := time.Now
		if w.now != nil {
			now = w.now
		}
		ts := now().Unix()
		h[TimestampHeader] = strconv.FormatInt(ts, 10)
		h[SignatureHeader] = Sign(w.sec.HMACSecret, ts, body)
	}
	return post(ctx, w.hc, w.sec, w.cfg.URL, h, body)
}

// webhookPayload is the webhook v1 document. New keys are additive (docs/DESIGN_NOTIFICATIONS.md): headline and subject on
// top, entity, detail and ageSeconds per alarm; every earlier key and value is unchanged.
func webhookPayload(m Message) map[string]any {
	alarms := make([]any, 0, len(m.Alarms))
	for _, l := range m.Alarms {
		a := map[string]any{"id": l.ID, "name": l.Name, "severity": l.Severity, "category": l.Category,
			"vdcm": l.VDCM, "where": l.Where, "services": nonNil(l.Services), "since": l.Since.UTC().Format(time.RFC3339), "link": l.Link,
			"entity": l.Entity, "detail": l.Detail, "ageSeconds": int64(l.Age / time.Second)}
		if l.ClearedAt != nil {
			a["clearedAt"] = l.ClearedAt.UTC().Format(time.RFC3339)
		}
		alarms = append(alarms, a)
	}
	return map[string]any{"version": 1, "deliveryId": m.DeliveryID, "event": m.Event, "title": m.Title, "severity": m.Severity,
		"rule": m.Rule, "sentAt": m.SentAt.UTC().Format(time.RFC3339), "link": m.Link, "total": m.Total, "alarms": alarms,
		"headline": m.Headline, "subject": m.Subject}
}

// alertmanagerPayload is the Alertmanager webhook format (version 4), for
// receivers that already speak it. Each alarm is one alert.
func alertmanagerPayload(m Message) map[string]any {
	status := "firing"
	if m.Event == EventCleared {
		status = "resolved"
	}
	alerts := make([]any, 0, len(m.Alarms))
	for _, l := range m.Alarms {
		a := map[string]any{
			"status":      status,
			"labels":      map[string]string{"alertname": l.Name, "severity": l.Severity, "category": l.Category, "vdcm": l.VDCM, "alarm_id": l.ID},
			"annotations": map[string]string{"summary": m.Title, "description": strings.Join([]string{l.Where, l.servicesText()}, "; "), "detail": l.Detail},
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

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
