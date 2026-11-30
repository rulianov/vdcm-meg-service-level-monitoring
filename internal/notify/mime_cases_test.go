package notify

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// mimeCase is one message plus the channel configuration it is sent with. The cases are shared by the baseline comparison
// (testdata/mime_baseline, recorded from the code before buildMIME existed) and the golden of the current output
// (testdata/mime).
type mimeCase struct {
	name string
	msg  Message
	cfg  ChannelConfig
	host string // Factory.Hostname
}

// mimeCaseID is a valid delivery UUID derived from the case number, so every case exercises the UUID-only headers.
func mimeCaseID(i int) string { return fmt.Sprintf("11111111-2222-4333-8444-%012d", i) }

func mimeCases() []mimeCase {
	ps := emailPayloads()
	var out []mimeCase
	i := 0
	add := func(name string, p DeliveryPayload, cfg ChannelConfig, host string) {
		i++
		out = append(out, mimeCase{name: name, msg: BuildMessage(mimeCaseID(i), p, "https://monitor.example.com", goldenNow), cfg: cfg, host: host})
	}
	for _, n := range []string{"opened", "resolved", "repeat", "flapping", "grouped", "grouped-mixed", "backup", "test"} {
		add(n, ps[n], ChannelConfig{Security: "none"}, "")
	}
	crit := func(ev Event) DeliveryPayload {
		a := goldenAlarm(7, "Output bitrate zero", "critical")
		if ev == EventCleared {
			end := goldenNow.Add(-time.Minute)
			a.ClearedAt, a.State = &end, "cleared"
		}
		return DeliveryPayload{Rule: "Critical to NOC", Event: ev, Alarms: []AlarmFacts{a}, Total: 1}
	}
	add("critical-open", crit(EventOpen), ChannelConfig{Security: "none"}, "")
	add("critical-repeat", crit(EventRepeat), ChannelConfig{Security: "none"}, "")
	add("critical-flapping", crit(EventFlapping), ChannelConfig{Security: "none"}, "")
	add("critical-cleared", crit(EventCleared), ChannelConfig{Security: "none"}, "")
	add("opened-prefix", ps["opened"], ChannelConfig{Security: "none", SubjectPrefix: "[vDCM]"}, "mon.lab.example")
	add("opened-unicode-prefix", ps["opened"], ChannelConfig{Security: "none", SubjectPrefix: "[Überwachung ✓]"}, "")
	inj := ps["opened"]
	inj.Alarms = []AlarmFacts{goldenAlarm(1, "x\r\nBcc: attacker@example.com Cc: y@example.com", "major")}
	add("injection", inj, ChannelConfig{Security: "none", SubjectPrefix: "p\r\nBcc: z@example.com"}, "")
	return out
}

// sendOverSMTP sends the case through the fake SMTP server and returns what arrived on the wire.
func sendOverSMTP(t *testing.T, c mimeCase) smtpMail {
	t.Helper()
	srv := startSMTP(t, &smtpServer{})
	s := emailSenderFor(srv, c.cfg, "")
	if c.host != "" {
		s.(*emailSender).host = c.host
	}
	if _, err := s.Send(context.Background(), c.msg); err != nil {
		t.Fatalf("%s: %v", c.name, err)
	}
	ms := srv.mails()
	if len(ms) != 1 {
		t.Fatalf("%s: %d mails", c.name, len(ms))
	}
	return ms[0]
}
