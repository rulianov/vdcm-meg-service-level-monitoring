package notify

import (
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestFmtDurAndAgo(t *testing.T) {
	m := time.Minute
	for _, c := range []struct {
		d        time.Duration
		dur, ago string
	}{
		{-5 * time.Second, "<1 min", "just now"},
		{0, "<1 min", "just now"},
		{59 * time.Second, "<1 min", "just now"},
		{m, "1 min", "1 min ago"},
		{7*m + 40*time.Second, "7 min", "7 min ago"},
		{59 * m, "59 min", "59 min ago"},
		{60 * m, "1 h", "1 h ago"},
		{80 * m, "1 h 20 min", "1 h 20 min ago"},
		{2 * time.Hour, "2 h", "2 h ago"},
		{23*time.Hour + 59*m, "23 h 59 min", "23 h 59 min ago"},
		{24 * time.Hour, "1 d", "1 d ago"},
		{27 * time.Hour, "1 d 3 h", "1 d 3 h ago"},
		{27*time.Hour + 30*m, "1 d 3 h", "1 d 3 h ago"},
		{50 * time.Hour, "2 d 2 h", "2 d 2 h ago"},
		{72 * time.Hour, "3 d", "3 d ago"},
	} {
		if got := fmtDur(c.d); got != c.dur {
			t.Errorf("fmtDur(%v) = %q, want %q", c.d, got, c.dur)
		}
		if got := fmtAgo(c.d); got != c.ago {
			t.Errorf("fmtAgo(%v) = %q, want %q", c.d, got, c.ago)
		}
	}
}

func TestShortTS(t *testing.T) {
	ref := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	if got := shortTS(ref.Add(-7*time.Minute), ref); got != "11:53 UTC" {
		t.Errorf("same day = %q", got)
	}
	if got := shortTS(ref.Add(-13*time.Hour), ref); got != "2026-11-05 23:00 UTC" {
		t.Errorf("other day = %q", got)
	}
	// A time in another zone is shown in UTC.
	if got := shortTS(time.Date(2026, 11, 6, 13, 53, 0, 0, time.FixedZone("x", 2*3600)), ref); got != "11:53 UTC" {
		t.Errorf("zone = %q", got)
	}
	if shortTS(time.Time{}, ref) != "-" {
		t.Error("zero time")
	}
}

func TestShortenDetail(t *testing.T) {
	lostSubject := `Service The Gold Plaza: Backup lost: IN SRT caller :55012 on xCoder 01 (programme "Nova Tournament") is not healthy, ` +
		`a failure of the active leg would take it off air (feed chain: Transcode Nova Tournament on Source alarm Service Loss (critical))`
	degradedSubject := `Service The Gold Plaza: Backup degraded: IN SRT caller :55012 on xCoder 01 (programme "Nova Tournament") has a degraded feed chain, ` +
		`it may not deliver when it is needed (feed chain: OUT SRT :26010 on Source state WARNING)`
	for _, c := range []struct{ in, want string }{
		{"", ""},
		{"  \n ", ""},
		{"Service News HD: Output bitrate zero", "Output bitrate zero"},
		{"Service without a colon", "Service without a colon"},
		{"plain subject", "plain subject"},
		{"two\nlines\tand   spaces", "two lines and spaces"},
		{lostSubject, `Transcode Nova Tournament on Source alarm Service Loss (critical) · programme "Nova Tournament"`},
		{degradedSubject, `OUT SRT :26010 on Source state WARNING · programme "Nova Tournament"`},
		{"Backup lost: x (feed chain: unclosed cause", "unclosed cause"},
		{"x (feed chain: )", "x (feed chain: )"},
		{"(feed chain: ", "(feed chain:"},
	} {
		if got := shortenDetail(c.in, 140); got != c.want {
			t.Errorf("shortenDetail(%q) = %q, want %q", c.in, got, c.want)
		}
	}

	// A long text without structure is cut at a word and ends with the ellipsis; a 5000-character one too.
	long := strings.Repeat("word ", 1000)
	if got := shortenDetail(long, 140); utf8.RuneCountInString(got) > 140 || !strings.HasSuffix(got, "…") || strings.HasSuffix(got, " …") {
		t.Errorf("long = %q (%d runes)", got, utf8.RuneCountInString(got))
	}
	if got := shortenDetail(strings.Repeat("x", 5000), 140); utf8.RuneCountInString(got) != 140 || !strings.HasSuffix(got, "…") {
		t.Errorf("one 5000-character word = %d runes", utf8.RuneCountInString(got))
	}
	// Multibyte text is cut between runes, never inside one.
	multi := strings.Repeat("日本語のテキスト 🔴 ", 100)
	got := shortenDetail(multi, 140)
	if !utf8.ValidString(got) || utf8.RuneCountInString(got) > 140 || !strings.HasSuffix(got, "…") {
		t.Errorf("multibyte = %q", got)
	}
	// Odd input never panics and always gives valid UTF-8 within the bound.
	for _, in := range []string{"\xff\xfe\xfd", "Service ", "Service :", "(feed chain: (((((", `(programme "`, `x (programme "y") (feed chain: z)`, ")", "…", strings.Repeat("(", 3000)} {
		for _, max := range []int{-1, 0, 1, 2, 3, 140} {
			out := shortenDetail(in, max)
			if !utf8.ValidString(out) || utf8.RuneCountInString(out) > max && !(max <= 0 && out == "") {
				t.Errorf("shortenDetail(%q, %d) = %q", in, max, out)
			}
		}
	}
}

// DetailShort of a real backup alarm, through BuildMessage.
func TestBackupAlarmDetailShort(t *testing.T) {
	lost := goldenAlarm(1, "redundancy_lost", "warning")
	lost.Category, lost.EntityName = "redundancy", "SRT caller :55012"
	lost.Subject = `Service The Gold Plaza: Backup lost: IN SRT caller :55012 on xCoder 01 (programme "Nova Tournament") is not healthy, ` +
		`a failure of the active leg would take it off air (feed chain: Transcode Nova Tournament on Source alarm Service Loss (critical))`
	m := BuildMessage("d", DeliveryPayload{Rule: "NOC", Event: EventOpen, Alarms: []AlarmFacts{lost}, Total: 1}, "", goldenNow)
	l := m.Alarms[0]
	if l.Detail != lost.Subject || l.Place != "vdcm-lab-1 › SRT caller :55012" || l.Entity != "SRT caller :55012" {
		t.Errorf("detail %q place %q entity %q", l.Detail, l.Place, l.Entity)
	}
	if want := `Transcode Nova Tournament on Source alarm Service Loss (critical) · programme "Nova Tournament"`; l.DetailShort != want {
		t.Errorf("DetailShort = %q", l.DetailShort)
	}
	if m.Subject != "WARNING · Backup lost · SRT caller :55012" || m.Headline != "Warning · Backup lost" || m.Icon != "🟡" {
		t.Errorf("subject %q headline %q icon %q", m.Subject, m.Headline, m.Icon)
	}
	// Where (the webhook's "where") is unchanged; the text names the detail once, on its own line.
	if l.Where != "vdcm-lab-1 › SRT caller :55012 › "+lost.Subject {
		t.Errorf("Where = %q", l.Where)
	}
	text := m.Text()
	if !strings.Contains(text, "  Where: vdcm-lab-1 › SRT caller :55012\n") || !strings.Contains(text, "  Detail: "+lost.Subject+"\n") || strings.Count(text, lost.Subject) != 1 {
		t.Errorf("text:\n%s", text)
	}
}

func TestPresentationOfTheGoldenMessages(t *testing.T) {
	ps := goldenPayloads()
	for _, c := range []struct {
		name, subject, headline, icon, word, timeText, ageText string
	}{
		{"opened", "MAJOR · SRT input link lost", "Major · SRT input link lost", "🟠", "Alarm opened", "11:53 UTC · 7 min ago", "7 min ago"},
		{"resolved", "RESOLVED · SRT input link lost (6 min)", "Resolved · SRT input link lost", "✅", "Resolved", "11:53–11:59 UTC · lasted 6 min", "7 min ago"},
		{"repeat", "STILL OPEN · MAJOR · SRT input link lost", "Still open · SRT input link lost", "🔁", "Still open", "11:53 UTC · 7 min ago", "7 min ago"},
		{"flapping", "FLAPPING · SRT input link lost", "Flapping · SRT input link lost", "🌊", "Flapping", "11:53 UTC · 7 min ago", "7 min ago"},
		{"grouped", "CRITICAL · 14 alarms opened", "Critical · 14 × Output bitrate zero", "🔴", "Alarm opened", "11:53 UTC · 7 min ago", "7 min ago"},
		{"test", "TEST · Service Health Monitor", "Test notification", "🧪", "Test notification", "11:58 UTC · 2 min ago", "2 min ago"},
	} {
		m := goldenMessage(c.name, ps[c.name])
		l := m.Alarms[0]
		if m.Subject != c.subject || m.Headline != c.headline || m.Icon != c.icon || m.EventWord != c.word || l.TimeText != c.timeText || l.AgeText != c.ageText {
			t.Errorf("%s: subject %q headline %q icon %q word %q time %q age %q", c.name, m.Subject, m.Headline, m.Icon, m.EventWord, l.TimeText, l.AgeText)
		}
		if l.Place != l.Where || l.Entity != "Output TS 3" && c.name != "test" || l.Detail != "" || l.DetailShort != "" {
			t.Errorf("%s: place %q entity %q detail %q", c.name, l.Place, l.Entity, l.Detail)
		}
		if m.Title != title(m) {
			t.Errorf("%s: title", c.name)
		}
	}
	// The line of a cleared alarm: open for 6 minutes, 7 minutes since it opened.
	l := goldenMessage("resolved", ps["resolved"]).Alarms[0]
	if l.Duration != 6*time.Minute || l.DurationText != "6 min" || l.Age != 7*time.Minute {
		t.Errorf("cleared line: duration %v %q age %v", l.Duration, l.DurationText, l.Age)
	}
	// An open alarm's Duration is its age.
	if l := goldenMessage("opened", ps["opened"]).Alarms[0]; l.Duration != l.Age || l.DurationText != "7 min" || l.Icon != "🟠" {
		t.Errorf("open line: %+v", l)
	}
}

func TestPresentationIsDeterministic(t *testing.T) {
	p := goldenPayloads()["opened"]
	a := BuildMessage("d", p, "https://m.example", goldenNow)
	b := BuildMessage("d", p, "https://m.example", goldenNow)
	if !reflect.DeepEqual(a, b) {
		t.Error("two builds differ")
	}
	later := BuildMessage("d", p, "https://m.example", goldenNow.Add(25*time.Hour))
	if got := later.Alarms[0].TimeText; got != "2026-11-06 11:53 UTC · 1 d 1 h ago" {
		t.Errorf("a day later: %q", got)
	}
	if got := later.Alarms[0].AgeText; got != "1 d 1 h ago" {
		t.Errorf("age = %q", got)
	}
	// An alarm that opens "in the future" (clock skew) is just now; a zero SentAt or OpenedAt gives no age.
	skew := p
	skew.Alarms = []AlarmFacts{goldenAlarm(1, "x", "major")}
	skew.Alarms[0].OpenedAt = goldenNow.Add(time.Minute)
	if l := BuildMessage("d", skew, "", goldenNow).Alarms[0]; l.Age != 0 || l.AgeText != "just now" {
		t.Errorf("skew: %+v", l)
	}
	if l := BuildMessage("d", p, "", time.Time{}).Alarms[0]; l.AgeText != "" || l.Age != 0 {
		t.Errorf("no clock: %+v", l)
	}
	zero := p
	zero.Alarms = []AlarmFacts{goldenAlarm(1, "x", "major")}
	zero.Alarms[0].OpenedAt = time.Time{}
	if l := BuildMessage("d", zero, "", goldenNow).Alarms[0]; l.AgeText != "" || l.TimeText != "" {
		t.Errorf("no opening time: %+v", l)
	}
}

func TestCountsIconsAndGroupHeadlines(t *testing.T) {
	p := DeliveryPayload{Rule: "r", Event: EventOpen, Total: 14}
	sevs := map[string]int{"info": 1, "warning": 2, "minor": 3, "major": 5, "critical": 3}
	i := 0
	for _, s := range []string{"info", "warning", "minor", "major", "critical"} {
		for k := 0; k < sevs[s]; k++ {
			i++
			p.Alarms = append(p.Alarms, goldenAlarm(i, "Name "+s, s))
		}
	}
	m := BuildMessage("d", p, "", goldenNow)
	var got []string
	for _, c := range m.Counts {
		got = append(got, c.Icon+" "+c.Word+" "+string(rune('0'+c.N)))
	}
	if want := "🔴 Critical 3,🟠 Major 5,🟡 Minor 3,🟡 Warning 2," + iconInfo + " Info 1"; strings.Join(got, ",") != want {
		t.Errorf("counts = %q", strings.Join(got, ","))
	}
	if m.Severity != "critical" || m.Icon != "🔴" || m.Headline != "Critical · 14 alarms" || m.Subject != "CRITICAL · 14 alarms opened" {
		t.Errorf("group: %q %q %q %q", m.Severity, m.Icon, m.Headline, m.Subject)
	}
	// Counts cover every alarm of the payload, not only the ten the message lists.
	if len(m.Alarms) != MaxListed {
		t.Errorf("listed = %d", len(m.Alarms))
	}
	total := 0
	for _, c := range m.Counts {
		total += c.N
	}
	if total != 14 {
		t.Errorf("counted %d", total)
	}

	for sev, icon := range map[string]string{"critical": "🔴", "CRITICAL": "🔴", "major": "🟠", "minor": "🟡", "warning": "🟡", "info": iconInfo, "": iconInfo, "bogus": iconInfo} {
		if severityIcon(sev) != icon {
			t.Errorf("severityIcon(%q) = %q", sev, severityIcon(sev))
		}
	}
	for sev, word := range map[string]string{"critical": "Critical", "MAJOR": "Major", "minor": "Minor", "warning": "Warning", "info": "Info", "": "Info", "bogus": "Bogus"} {
		if severityWord(sev) != word {
			t.Errorf("severityWord(%q) = %q", sev, severityWord(sev))
		}
	}
	for e, icon := range map[Event]string{EventCleared: "✅", EventRepeat: "🔁", EventFlapping: "🌊", EventTest: "🧪", EventOpen: "", "other": ""} {
		if eventIcon(e) != icon {
			t.Errorf("eventIcon(%q) = %q", e, eventIcon(e))
		}
	}
	if m := BuildMessage("d", DeliveryPayload{Event: EventOpen}, "", goldenNow); m.Headline != "Info" || m.Subject != "INFO" || m.Icon != iconInfo || len(m.Counts) != 0 {
		t.Errorf("empty: %q %q %q", m.Headline, m.Subject, m.Icon)
	}
}

func TestSubjectIsShortAndOneLine(t *testing.T) {
	a := goldenAlarm(1, strings.Repeat("long name ", 100), "major")
	m := BuildMessage("d", DeliveryPayload{Event: EventOpen, Alarms: []AlarmFacts{a}, Total: 1}, "", goldenNow)
	if n := utf8.RuneCountInString(m.Subject); n > 100 || !strings.HasPrefix(m.Subject, "MAJOR · long name") {
		t.Errorf("subject = %q (%d runes)", m.Subject, n)
	}
}

// oldWhere is Where as it was before whereParts.
func oldWhere(f AlarmFacts) string {
	parts := []string{}
	if f.VDCMName != "" {
		parts = append(parts, f.VDCMName)
	}
	switch {
	case f.EntityName != "":
		name := f.EntityName
		if f.EntityNet != "" {
			name += " (net " + f.EntityNet + ")"
		}
		parts = append(parts, name)
		if f.Category == "redundancy" && f.Subject != "" {
			parts = append(parts, f.Subject)
		}
	case f.Subject != "":
		parts = append(parts, f.Subject)
	}
	return strings.Join(parts, " › ")
}

func TestWherePartsMatchTheOldWhere(t *testing.T) {
	var cases []AlarmFacts
	for _, p := range goldenPayloads() {
		cases = append(cases, p.Alarms...)
	}
	for _, vdcm := range []string{"", "vdcm-lab-1"} {
		for _, ent := range []string{"", "Output TS 3"} {
			for _, net := range []string{"", ":34004"} {
				for _, sub := range []string{"", "Service X: subject"} {
					for _, cat := range []string{"loss", "redundancy"} {
						cases = append(cases, AlarmFacts{VDCMName: vdcm, EntityName: ent, EntityNet: net, Subject: sub, Category: cat})
					}
				}
			}
		}
	}
	for i, f := range cases {
		if got, want := f.Where(), oldWhere(f); got != want {
			t.Errorf("case %d: Where() = %q, was %q", i, got, want)
		}
		v, e, d := f.whereParts()
		if v != f.VDCMName {
			t.Errorf("case %d: vdcm %q", i, v)
		}
		if e != "" && f.EntityNet != "" && !strings.HasSuffix(e, " (net "+f.EntityNet+")") {
			t.Errorf("case %d: entity %q", i, e)
		}
		if d != "" && d != f.Subject {
			t.Errorf("case %d: detail %q", i, d)
		}
	}
	f := AlarmFacts{VDCMName: "v", EntityName: "Output TS 3", EntityNet: ":34004", Subject: "s", Category: "redundancy"}
	if v, e, d := f.whereParts(); v != "v" || e != "Output TS 3 (net :34004)" || d != "s" {
		t.Errorf("parts = %q %q %q", v, e, d)
	}
}

// An SRT or RIST stream ID is never shown (docs/DESIGN_NOTIFICATIONS.md): no field that could carry one is added to the
// facts or to the lines a message is built from.
func TestNoStreamIDFields(t *testing.T) {
	for _, v := range []any{AlarmFacts{}, AlarmLine{}, ServiceRef{}} {
		typ := reflect.TypeOf(v)
		for i := 0; i < typ.NumField(); i++ {
			if strings.Contains(strings.ToLower(typ.Field(i).Name), "stream") {
				t.Errorf("%s.%s: a stream ID must never reach a notification", typ.Name(), typ.Field(i).Name)
			}
		}
	}
}

func TestEscapers(t *testing.T) {
	in := `a & <b> "c" 'd'`
	if got := escHTML(in); got != `a &amp; &lt;b&gt; "c" 'd'` {
		t.Errorf("escHTML = %q", got)
	}
	if got := escSlack(in); got != `a &amp; &lt;b&gt; "c" 'd'` {
		t.Errorf("escSlack = %q", got)
	}
}
