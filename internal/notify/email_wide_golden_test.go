package notify

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// wideOpts are the options of a channel with the wide layout; the From and the recipients only reach the test mail's table
// (as a count and the sender).
func wideOpts() emailOpts {
	return emailOpts{Layout: "wide", From: `"Monitor" <monitor@example.com>`, To: []string{"noc@example.com", "duty@example.com"}, Cc: []string{"lead@example.com"}}
}

// wideCase is one golden: a payload, the base URL and the options.
type wideCase struct {
	name string
	p    DeliveryPayload
	base string
	o    emailOpts
}

// digestPayload is a group of 25 alarms of a rule that collected them for ten minutes, minor and below plus one major.
func digestPayload() DeliveryPayload {
	p := DeliveryPayload{Rule: "Digest, minor and below", Event: EventOpen, Total: 25}
	for i := 0; i < 25; i++ {
		sev := "minor"
		switch {
		case i == 0:
			sev = "major"
		case i%3 == 0:
			sev = "warning"
		}
		a := goldenAlarm(300+i, []string{"Packet loss high", "Jitter high", "Input signal degraded"}[i%3], sev)
		a.EntityName = fmt.Sprintf("Input %d", i+1)
		a.OpenedAt = goldenNow.Add(-time.Duration(18-i*10/24) * time.Minute) // 11:42 to 11:52
		p.Alarms = append(p.Alarms, a)
	}
	return p
}

// manyPayload is n alarms of mixed severity and name, all in the payload.
func manyPayload(ev Event, n int) DeliveryPayload {
	p := DeliveryPayload{Rule: "Everything", Event: ev, Total: n}
	sevs := []string{"critical", "major", "minor", "warning", "info"}
	names := []string{"Output bitrate zero", "SRT input link lost", "Packet loss high"}
	for i := 0; i < n; i++ {
		a := goldenAlarm(500+i, names[i%3], sevs[(i/3)%5])
		a.EntityName = fmt.Sprintf("Output TS %d", i+1)
		a.Services = []ServiceRef{{Name: fmt.Sprintf("Service %03d", i)}, {Name: "Shared"}}
		if ev == EventCleared {
			end := goldenNow.Add(-time.Duration(1+i%5) * time.Minute)
			a.ClearedAt, a.State = &end, "cleared"
		}
		p.Alarms = append(p.Alarms, a)
	}
	return p
}

func wideCases() []wideCase {
	ps := emailPayloads()
	base := "https://monitor.example.com"
	cases := []wideCase{
		{"opened", ps["opened"], base, wideOpts()},
		{"opened-backup", ps["backup"], base, wideOpts()},
		{"resolved", ps["resolved"], base, wideOpts()},
		{"repeat", ps["repeat"], base, wideOpts()},
		{"flapping", ps["flapping"], base, wideOpts()},
		{"test", ps["test"], base, wideOpts()},
		{"test-nolink", ps["test"], "", wideOpts()},
		{"grouped-same", ps["grouped"], base, wideOpts()},
		{"grouped-mixed", ps["grouped-mixed"], base, wideOpts()},
		{"digest25", digestPayload(), base, wideOpts()},
		{"nolink", ps["opened"], "", wideOpts()},
	}
	gr := ps["grouped"]
	gr.Event = EventCleared
	for i := range gr.Alarms {
		end := goldenNow.Add(-time.Duration(1+i%4) * time.Minute)
		gr.Alarms[i].ClearedAt = &end
	}
	cases = append(cases, wideCase{"grouped-resolved", gr, base, wideOpts()})
	for _, n := range []int{1, 2, 14, 300} {
		cases = append(cases, wideCase{fmt.Sprintf("n%d", n), manyPayload(EventOpen, n), base, wideOpts()})
	}
	// A time zone: the opened alarm in Europe/Berlin.
	loc, err := time.LoadLocation("Europe/Berlin")
	if err == nil {
		o := wideOpts()
		o.TimeZone = loc
		cases = append(cases, wideCase{"opened-berlin", ps["opened"], base, o}, wideCase{"grouped-berlin", ps["grouped"], base, o})
	}
	return cases
}

func (c wideCase) message() Message {
	return BuildMessage("d-"+c.name, c.p, c.base, goldenNow)
}

func TestGoldenWideEmail(t *testing.T) {
	for _, c := range wideCases() {
		m := c.message()
		golden(t, "wide-"+c.name+".html", m.wideHTML(c.o))
		golden(t, "wide-"+c.name+".txt", m.emailText(c.o))
	}
}

// The wide layout is reached through renderEmailText and renderEmailHTML only when the channel says so; every other layout
// value is the compact one, byte for byte.
func TestWideLayoutSelection(t *testing.T) {
	m := goldenMessage("opened", emailPayloads()["opened"])
	for _, layout := range []string{"", "compact", "bogus"} {
		o := wideOpts()
		o.Layout = layout
		if renderEmailText(m, o) != m.Text() || renderEmailHTML(m, o) != m.HTML() {
			t.Errorf("layout %q is not the compact layout", layout)
		}
	}
	o := wideOpts()
	if renderEmailText(m, o) != m.emailText(o) || renderEmailHTML(m, o) != m.wideHTML(o) {
		t.Error("layout wide is not the wide layout")
	}
	if strings.Contains(renderEmailHTML(m, o), `width="600"`) || !strings.Contains(renderEmailHTML(m, o), `width="760"`) {
		t.Error("the wide card is 760 px")
	}
}

// BuildMessageN and the lines beyond MaxListed: Alarms, Total, Title and Text() are what they were, Extra carries the rest.
func TestBuildMessageListLimits(t *testing.T) {
	for _, n := range []int{1, 10, 11, 14, 25, 26, 300} {
		p := manyPayload(EventOpen, n)
		m := BuildMessage("d", p, "https://m.example", goldenNow)
		wantA, wantX := min(n, MaxListed), max(0, min(n, WideMaxListed)-MaxListed)
		if len(m.Alarms) != wantA || len(m.Extra) != wantX || m.Total != n {
			t.Errorf("n=%d: alarms %d extra %d total %d, want %d %d", n, len(m.Alarms), len(m.Extra), m.Total, wantA, wantX)
		}
		if len(m.wideLines()) != wantA+wantX {
			t.Errorf("n=%d: wideLines = %d", n, len(m.wideLines()))
		}
		if got := strings.Count(m.Text(), "\n- "); got != wantA {
			t.Errorf("n=%d: Text() lists %d alarms", n, got)
		}
		// BuildMessageN keeps the same lines, with its own limit and no Extra.
		for _, lim := range []int{3, 25, 100} {
			k := BuildMessageN("d", p, "https://m.example", goldenNow, lim)
			if len(k.Alarms) != min(n, lim) || len(k.Extra) != 0 || k.Total != n || k.Title != m.Title || k.Subject != m.Subject {
				t.Errorf("n=%d lim=%d: alarms %d extra %d", n, lim, len(k.Alarms), len(k.Extra))
			}
			for i, l := range k.Alarms {
				if i < len(m.Alarms) && l.ID != m.Alarms[i].ID {
					t.Errorf("n=%d lim=%d: line %d differs", n, lim, i)
				}
			}
		}
	}
	// The wide layout of a message built with a limit of 25 lists the same rows as one built by BuildMessage.
	p := manyPayload(EventOpen, 40)
	a := BuildMessage("d", p, "https://m.example", goldenNow).wideHTML(wideOpts())
	b := BuildMessageN("d", p, "https://m.example", goldenNow, WideMaxListed).wideHTML(wideOpts())
	if a != b {
		t.Error("BuildMessage and BuildMessageN(25) give different wide mails")
	}
	if !strings.Contains(a, "+ 15 more") || countRows(a) != 25 {
		t.Errorf("40 alarms: want 25 rows and +15 more")
	}
}
