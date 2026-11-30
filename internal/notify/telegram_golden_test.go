package notify

import (
	"fmt"
	"testing"
	"time"
)

// telegramGoldenPayloads are the golden payloads of every channel plus the ones that only the Telegram layout tells apart.
func telegramGoldenPayloads() map[string]DeliveryPayload {
	ps := goldenPayloads()

	// 14 alarms of one name on different outputs.
	g := ps["grouped"]
	g.Alarms = nil
	for i := 0; i < 14; i++ {
		a := goldenAlarm(100+i, "Output bitrate zero", "critical")
		a.EntityName = fmt.Sprintf("Output TS %d", i+1)
		g.Alarms = append(g.Alarms, a)
	}
	ps["grouped14"] = g

	// 14 alarms of different names and severities.
	mixed := DeliveryPayload{Rule: "Critical to NOC", Event: EventOpen, Total: 14}
	names := []string{"Input signal lost", "Output bitrate zero", "SRT input link lost", "Service Loss", "Audio silence", "Encoder temperature high"}
	sevs := []string{"critical", "critical", "critical", "major", "major", "major", "major", "major", "minor", "minor", "minor", "warning", "warning", "warning"}
	for i, sev := range sevs {
		a := goldenAlarm(200+i, names[i%len(names)], sev)
		a.EntityName = fmt.Sprintf("Output TS %d", i+1)
		if i%2 == 1 {
			a.VDCMName = "vdcm-lab-2"
		}
		mixed.Alarms = append(mixed.Alarms, a)
	}
	ps["grouped-mixed"] = mixed

	// A backup alarm with the long subject of the redundancy engine.
	lost := goldenAlarm(300, "redundancy_lost", "warning")
	lost.Category, lost.EntityName = "redundancy", "SRT caller :55012"
	lost.Services = []ServiceRef{{Name: "The Gold Plaza"}}
	lost.Subject = `Service The Gold Plaza: Backup lost: IN SRT caller :55012 on xCoder 01 (programme "Nova Tournament") is not healthy, ` +
		`a failure of the active leg would take it off air (feed chain: Transcode Nova Tournament on Source alarm Service Loss (critical))`
	ps["backup-lost"] = DeliveryPayload{Rule: "Critical to NOC", Event: EventOpen, Alarms: []AlarmFacts{lost}, Total: 1}

	// A place that does not fit a phone line.
	long := goldenAlarm(301, "Output bitrate zero", "critical")
	long.VDCMName, long.EntityName, long.EntityNet = "vdcm-production-site-2", "Output TS Eurosprint 3 HD", ":34004"
	ps["long-place"] = DeliveryPayload{Rule: "Critical to NOC", Event: EventOpen, Alarms: []AlarmFacts{long}, Total: 1}

	// A group that was resolved.
	res := g
	res.Event = EventCleared
	res.Alarms = nil
	end := goldenNow.Add(-2 * time.Minute)
	for _, a := range g.Alarms {
		a.ClearedAt, a.State = &end, "cleared"
		res.Alarms = append(res.Alarms, a)
	}
	ps["grouped14-resolved"] = res
	return ps
}

func TestGoldenTelegram(t *testing.T) {
	for name, p := range telegramGoldenPayloads() {
		if name == "grouped" { // grouped14 is the Telegram one
			continue
		}
		text, _ := telegramMessage(goldenMessage(name, p))
		golden(t, name+".telegram.html", text+"\n")
		if name == "opened" {
			_, markup := telegramMessage(goldenMessage(name, p))
			text, _ := telegramMessage(goldenMessage(name, p))
			golden(t, name+".telegram.json", pretty(map[string]any{"text": text, "reply_markup": markup}))
		}
	}
}
