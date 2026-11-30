package vdcm

import (
	"reflect"
	"strings"
	"testing"

	"vdcm-monitor/internal/redgroup"
)

func TestDisplayURL(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"blank", "   ", ""},
		{"no query", "http://cdn.example.com/live/x.ts", "http://cdn.example.com/live/x.ts"},
		{"userinfo", "http://user:pass@cdn.example.com/x.ts", "http://cdn.example.com/x.ts"},
		{"user only", "https://token@cdn.example.com:443/x.ts", "https://cdn.example.com/x.ts"},
		{"tokens", "https://cdn.example.com/x.ts?token=abc123&sig=XyZ%3D", "https://cdn.example.com/x.ts?token=***&sig=***"},
		{"keys and order kept", "http://h/x?b=2&a=1&b=3", "http://h/x?b=***&a=***&b=***"},
		{"empty value", "http://h/x?a=&b=2", "http://h/x?a=***&b=***"},
		{"bare value", "http://h/x?abcdef&k=v", "http://h/x?***&k=***"},
		{"only separators", "http://h/x?&&", "http://h/x"},
		{"fragment", "http://h/x.ts?t=1#secret", "http://h/x.ts?t=***"},
		{"fragment only", "http://h/x.ts#secret", "http://h/x.ts"},
		{"normalised as for keys", "HTTP://Cdn.Example.COM:80/a/b/?K=v", "http://cdn.example.com/a/b?K=***"},
		{"ipv6", "http://[2001:db8::1]:8080/p?k=v", "http://[2001:db8::1]:8080/p?k=***"},
		{"everything", "https://u:p@Host:8443/a//b?x=1&y=2#f", "https://host:8443/a/b?x=***&y=***"},
		// Not an absolute URL: never returned as it came.
		{"no scheme", "cdn.example.com/x.ts?token=abc#f", "cdn.example.com/x.ts?token=***"},
		{"no scheme userinfo", "user:pw@cdn.example.com/x.ts?token=abc", "cdn.example.com/x.ts?token=***"},
		{"unparsable", "http://[::1/x?sig=abc", "http://[::1/x?sig=***"},
		{"scheme only userinfo", "foo://a:b@c?x=y", "foo://c?x=***"},
		{"garbage", "?token=abc", "?token=***"},
		{"no secret", "not a url", "not a url"},
	}
	for _, c := range cases {
		if got := displayURL(c.in); got != c.want {
			t.Errorf("%s: displayURL(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
		for _, secret := range []string{"abc123", "XyZ", "pass", "secret", "abcdef", "user", "pw", "abc"} {
			if strings.Contains(c.in, secret) && strings.Contains(displayURL(c.in), secret) && c.name != "no query" {
				t.Errorf("%s: %q leaks %q", c.name, displayURL(c.in), secret)
			}
		}
	}
}

func TestHostLabelMasksTheQuery(t *testing.T) {
	if got := hostLabel("https://u:p@Cdn.Example.com/live/x.m3u8?token=abc&exp=1"); got != "cdn.example.com/live/x.m3u8?token=***&exp=***" {
		t.Errorf("%q", got)
	}
	if got := hostLabel("cdn/x?sig=abc"); got != "cdn/x?sig=***" {
		t.Errorf("%q", got)
	}
}

func TestURLLegsOf(t *testing.T) {
	slots := func(a, b, c, d string) [len(urlSlots)]string { return [len(urlSlots)]string{a, b, c, d} }
	subs := func(ls []urlLeg) (out []string) {
		for _, l := range ls {
			out = append(out, l.sub)
		}
		return out
	}
	all := urlLegsOf(slots("http://a/x?t=1", "http://b/x?t=2", "http://c/x", "http://d/x"))
	if !reflect.DeepEqual(subs(all), []string{"url:main", "url:backup", "url:secondary_main", "url:secondary_backup"}) || all[0].name != "http://a/x?t=***" || all[2].name != "http://c/x" {
		t.Errorf("%+v", all)
	}
	// Empty slots are not legs; the first URL that is set is the main of the group, with its own sub.
	if got := urlLegsOf(slots("http://a/x", "", "", "http://d/x")); !reflect.DeepEqual(subs(got), []string{"url:main", "url:secondary_backup"}) {
		t.Errorf("%+v", got)
	}
	if got := urlLegsOf(slots("", "http://b/x", "http://c/x", "")); !reflect.DeepEqual(subs(got), []string{"url:backup", "url:secondary_main"}) {
		t.Errorf("%+v", got)
	}
	// A URL that is the same as an earlier one (normalised: case, default port, userinfo, trailing slash, query included) is
	// not a leg: the legs are the distinct URLs.
	if got := urlLegsOf(slots("http://a/x?t=1", "HTTP://u:p@A:80/x/?t=1", "http://a/x?t=2", "http://a/x?t=1")); !reflect.DeepEqual(subs(got), []string{"url:main", "url:secondary_main"}) {
		t.Errorf("%+v", got)
	}
	// Fewer than two distinct URLs: no group.
	for _, in := range [][len(urlSlots)]string{slots("", "", "", ""), slots("http://a/x", "", "", ""), slots("http://a/x", "http://a/x", "HTTP://A/x/", "http://a:80/x"), slots("", "", "", "http://a/x")} {
		if got := urlLegsOf(in); got != nil {
			t.Errorf("%v: %+v", in, got)
		}
	}
	// Not URLs (no scheme): compared as written.
	if got := urlLegsOf(slots("a/x", "a/x", "b/x", "")); !reflect.DeepEqual(subs(got), []string{"url:main", "url:secondary_main"}) {
		t.Errorf("%+v", got)
	}
}

func TestURLGroupLegs(t *testing.T) {
	owner := ref(KindSource, "s")
	if _, ok := urlGroup(owner, nil); ok {
		t.Error("no URL, no group")
	}
	if _, ok := urlGroup(owner, []urlLeg{{"url:main", "http://a/x"}}); ok {
		t.Error("one URL is no group")
	}
	g, ok := urlGroup(owner, []urlLeg{{"url:backup", "http://b/x?t=***"}, {"url:secondary_main", "http://c/x"}})
	if !ok || g.Level != redgroup.LevelInputURL || len(g.Legs) != 2 {
		t.Fatalf("%+v", g)
	}
	l0, l1 := g.Legs[0], g.Legs[1]
	if l0.Role != redgroup.RoleMain || l0.Parent != -1 || l0.Index != 0 || l0.Sub != "url:backup" || l0.Name != "http://b/x?t=***" ||
		l1.Role != redgroup.RoleBackup || l1.Parent != 0 || l1.Index != 1 || l1.Name != "http://c/x" || l0.Active != nil || l1.Active != nil {
		t.Errorf("%+v", g.Legs)
	}
}

// The legs of an input_url group carry the masked URLs (no token, no userinfo), the attribute url is masked, the generated name
// of the source is, and duplicate or empty URLs are no legs. The real URLs are in no field of the entity but Raw.
func TestURLGroupFromTheDevice(t *testing.T) {
	s := synthDevice(t)
	s.route("/api/v2/Sources", 200, `{"Sources":[
	 {"id":"signed","inputType":"ABR2TS","abr2tsSettings":{"protocol":"TS_OVER_HTTP","ABR_Url":"https://u:pw@cdn-a.example.com/live/x.ts?token=AAAA&exp=1",
	   "backupUrl":"https://cdn-b.example.com/live/x.ts?token=BBBB","secondaryMainUrl":"https://cdn-c.example.com/live/x.ts?sig=CCCC#frag","secondaryBackupUrl":"https://cdn-d.example.com/live/x.ts","targetUdp":25020}},
	 {"id":"dups","inputType":"ABR2TS","abr2tsSettings":{"protocol":"TS_OVER_HTTP","ABR_Url":"http://a/x.ts","backupUrl":"HTTP://A:80/x.ts/","secondaryMainUrl":"http://b/x.ts","secondaryBackupUrl":"http://a/x.ts","targetUdp":25021}},
	 {"id":"samesame","inputType":"ABR2TS","abr2tsSettings":{"protocol":"TS_OVER_HTTP","ABR_Url":"http://a/x.ts","backupUrl":"http://a/x.ts","targetUdp":25022}},
	 {"id":"gap","inputType":"ABR2TS","abr2tsSettings":{"protocol":"ABR","ABR_Url":"http://a/x.m3u8","secondaryMainUrl":"http://c/x.m3u8","targetUdp":25023}},
	 {"id":"one","inputType":"ABR2TS","abr2tsSettings":{"protocol":"TS_OVER_HTTP","ABR_Url":"http://a/y.ts?token=ONLY","targetUdp":25024}}
	],"count":5}`)
	s.route("/api/v2/Sources/Backup", 200, `{"sourcesBackupSettings":[]}`)
	s.route("/api/v2/InputServices", 200, `{"InputServices":[]}`)
	s.route("/api/v3/OutputServiceRoutings", 200, `{"OutputServiceRoutings":[]}`)
	s.route("/api/v2/ProcessingServices/BulkAlternates", 200, `{"serviceAlternates":[]}`)
	s.route("/api/v2/OutputServices/BulkAlternates", 200, `{"serviceAlternates":[]}`)
	s.route("/api/v2/LinearTranscodeServices", 200, `{"LinearTranscodeServices":[]}`)
	inv := synthInventory(t, s)

	var owners []string
	for _, g := range inv.Groups {
		if g.Level == redgroup.LevelInputURL {
			owners = append(owners, g.Owner.NativeID)
		}
	}
	if !reflect.DeepEqual(owners, []string{"dups", "gap", "signed"}) {
		t.Errorf("input_url owners %v (one distinct URL is no group)", owners)
	}
	legs := func(id string) (subs, names []string) {
		g := groupByLevel(t, inv.Groups, redgroup.LevelInputURL, ref(KindSource, id))
		for _, l := range g.Legs {
			subs, names = append(subs, l.Sub), append(names, l.Name)
			if l.Active != nil || l.Entity != ref(KindSource, id) {
				t.Errorf("%s: leg %+v", id, l)
			}
		}
		return subs, names
	}
	subs, names := legs("signed")
	if !reflect.DeepEqual(subs, []string{"url:main", "url:backup", "url:secondary_main", "url:secondary_backup"}) ||
		!reflect.DeepEqual(names, []string{"https://cdn-a.example.com/live/x.ts?token=***&exp=***", "https://cdn-b.example.com/live/x.ts?token=***",
			"https://cdn-c.example.com/live/x.ts?sig=***", "https://cdn-d.example.com/live/x.ts"}) {
		t.Errorf("signed: %v %v", subs, names)
	}
	subs, names = legs("dups")
	if !reflect.DeepEqual(subs, []string{"url:main", "url:secondary_main"}) || !reflect.DeepEqual(names, []string{"http://a/x.ts", "http://b/x.ts"}) {
		t.Errorf("dups: %v %v", subs, names)
	}
	subs, _ = legs("gap")
	if !reflect.DeepEqual(subs, []string{"url:main", "url:secondary_main"}) {
		t.Errorf("gap: %v", subs)
	}
	g := groupByLevel(t, inv.Groups, redgroup.LevelInputURL, ref(KindSource, "dups"))
	if g.Legs[1].Role != redgroup.RoleBackup || g.Legs[1].Index != 1 || g.Legs[1].Parent != 0 {
		t.Errorf("indexes follow the legs that exist:\n%s", dumpGroups([]Group{g}))
	}

	for _, e := range inv.Entities {
		if e.Kind != KindSource {
			continue
		}
		for _, secret := range []string{"AAAA", "BBBB", "CCCC", "ONLY", "pw", "frag"} {
			for _, field := range []string{e.Name, urlAttr(e)} {
				if strings.Contains(field, secret) {
					t.Errorf("source %s leaks %q: name %q url %q", e.NativeID, secret, e.Name, e.Attrs["url"])
				}
			}
		}
		switch e.NativeID {
		case "signed":
			if e.Attrs["url"] != "https://cdn-a.example.com/live/x.ts?token=***&exp=***" {
				t.Errorf("url attribute %v", e.Attrs["url"])
			}
		case "one":
			if e.Attrs["url"] != "http://a/y.ts?token=***" {
				t.Errorf("url attribute %v", e.Attrs["url"])
			}
		}
	}
}

func urlAttr(e Entity) string {
	s, _ := e.Attrs["url"].(string)
	return s
}
