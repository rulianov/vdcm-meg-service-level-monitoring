package tlsserve

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"
)

// Content types of the CA downloads. application/x-x509-ca-cert is what makes Android and macOS offer to install
// the file as a certificate authority; application/x-apple-aspen-config is what makes iOS offer to install the profile.
const (
	typeCACert       = "application/x-x509-ca-cert"
	typeAppleProfile = "application/x-apple-aspen-config"
)

// The unauthenticated trust pages (the patterns in Mount are string literals so that the route-guard test of the
// binary, cmd/vdcm-monitor/routes_test.go, can list them as public). They are served on both the HTTPS and the plain-HTTP side of the
// port: a device that trusts nothing yet fetches the CA over plain HTTP and checks the fingerprint (shown on the
// page and in the startup log) before installing it.
const (
	trustCSP   = "default-src 'none'; style-src 'unsafe-inline'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"
	trustCache = "no-cache"
)

// Mount registers the trust pages on mux. Nothing is registered unless the manager runs in auto mode (the CA is
// the manager's own; with a supplied certificate there is nothing of ours to hand out).
func Mount(mux *http.ServeMux, m *Manager) {
	if m == nil || m.Mode() != ModeAuto {
		return
	}
	mux.HandleFunc("GET /tls", m.servePage)
	mux.HandleFunc("GET /tls/{$}", m.servePage)
	mux.HandleFunc("GET /tls/ca.crt", func(w http.ResponseWriter, r *http.Request) {
		pemBytes, _, _ := m.CA()
		download(w, typeCACert, "vdcm-monitor-ca.crt", pemBytes)
	})
	mux.HandleFunc("GET /tls/ca.cer", func(w http.ResponseWriter, r *http.Request) {
		_, der, _ := m.CA()
		download(w, typeCACert, "vdcm-monitor-ca.cer", der)
	})
	mux.HandleFunc("GET /tls/ca.mobileconfig", func(w http.ResponseWriter, r *http.Request) {
		_, der, _ := m.CA()
		s := m.cur.Load()
		w.Header().Set("Content-Type", typeAppleProfile)
		w.Header().Set("Cache-Control", trustCache)
		w.Header().Set("Content-Disposition", `attachment; filename="vdcm-monitor-ca.mobileconfig"`)
		_, _ = w.Write(MobileConfig(der, s.mat.CA.Subject.CommonName, r.Host))
	})
}

func download(w http.ResponseWriter, ctype, name string, body []byte) {
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Cache-Control", trustCache)
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	_, _ = w.Write(body)
}

// MobileConfig builds the iOS and macOS configuration profile that installs the CA certificate (payload
// com.apple.security.root). The profile is unsigned, so iOS shows "Not Signed" before the user installs it, and
// the user must still enable full trust under Settings > General > About > Certificate Trust Settings: that
// second step is Apple's, no server can skip it. The identifiers derive from the CA, so installing a profile for
// the same CA again replaces the earlier one.
func MobileConfig(caDER []byte, caName, host string) []byte {
	sum := sha256.Sum256(caDER)
	id := fmt.Sprintf("%x", sum[:8])
	b64 := base64.StdEncoding.EncodeToString(caDER)
	var wrapped strings.Builder
	for i := 0; i < len(b64); i += 64 {
		end := min(i+64, len(b64))
		wrapped.WriteString("\t\t\t\t" + b64[i:end] + "\n")
	}
	esc := func(s string) string {
		var buf bytes.Buffer
		_ = xml.EscapeText(&buf, []byte(s))
		return buf.String()
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>PayloadContent</key>
	<array>
		<dict>
			<key>PayloadCertificateFileName</key>
			<string>vdcm-monitor-ca.cer</string>
			<key>PayloadContent</key>
			<data>
` + wrapped.String() + `			</data>
			<key>PayloadDescription</key>
			<string>Adds the certificate authority of this vDCM Monitor.</string>
			<key>PayloadDisplayName</key>
			<string>` + esc(caName) + `</string>
			<key>PayloadIdentifier</key>
			<string>com.vdcm-monitor.ca.` + id + `.root</string>
			<key>PayloadType</key>
			<string>com.apple.security.root</string>
			<key>PayloadUUID</key>
			<string>` + uuidFrom("root"+id) + `</string>
			<key>PayloadVersion</key>
			<integer>1</integer>
		</dict>
	</array>
	<key>PayloadDescription</key>
	<string>Lets this device trust the HTTPS certificate of the vDCM Monitor at ` + esc(host) + `. After installing, turn the certificate on under Settings, General, About, Certificate Trust Settings.</string>
	<key>PayloadDisplayName</key>
	<string>` + esc(caName) + `</string>
	<key>PayloadIdentifier</key>
	<string>com.vdcm-monitor.ca.` + id + `</string>
	<key>PayloadOrganization</key>
	<string>vDCM Monitor</string>
	<key>PayloadRemovalDisallowed</key>
	<false/>
	<key>PayloadType</key>
	<string>Configuration</string>
	<key>PayloadUUID</key>
	<string>` + uuidFrom("profile"+id) + `</string>
	<key>PayloadVersion</key>
	<integer>1</integer>
</dict>
</plist>
`)
}

// uuidFrom makes a stable, UUID-shaped identifier (version 5 layout) from a seed.
func uuidFrom(seed string) string {
	sum := sha256.Sum256([]byte("vdcm-monitor/" + seed))
	b := sum[:16]
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	return strings.ToUpper(fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]))
}

type pageData struct {
	Host, Scheme string
	Info         Info
	Names        string
}

func (m *Manager) servePage(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if !safeHost(host) {
		host = "HOST"
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	info := m.Info()
	var buf bytes.Buffer
	if err := trustTemplate.Execute(&buf, pageData{Host: host, Scheme: scheme, Info: info, Names: strings.Join(info.Names, ", ")}); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", trustCSP)
	w.Header().Set("Cache-Control", trustCache)
	_, _ = w.Write(buf.Bytes())
}

var trustTemplate = template.Must(template.New("trust").Funcs(template.FuncMap{
	"date": func(t time.Time) string { return t.UTC().Format("2006-01-02") },
}).Parse(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Trust the monitor certificate</title>
<style>
:root{color-scheme:light dark;--fg:#1b1f24;--bg:#fff;--mut:#59636e;--line:#d0d7de;--acc:#0b57d0;--code:#f3f4f6}
@media (prefers-color-scheme:dark){:root{--fg:#e6e8eb;--bg:#16181d;--mut:#9aa4af;--line:#363b44;--acc:#8ab4f8;--code:#22262d}}
body{margin:0;background:var(--bg);color:var(--fg);font:16px/1.5 system-ui,-apple-system,"Segoe UI",Roboto,sans-serif}
main{max-width:46rem;margin:0 auto;padding:1.5rem 16px 3rem}
h1{font-size:1.5rem;margin:.2em 0 .4em}h2{font-size:1.1rem;margin:1.8em 0 .5em}
a{color:var(--acc)}p,li{max-width:70ch}.mut{color:var(--mut)}
code,pre{font:13px/1.45 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace;background:var(--code);border-radius:4px}
code{padding:.1em .3em}pre{padding:.7em .9em;overflow-x:auto;margin:.5em 0}
.fp{word-break:break-all;font:14px ui-monospace,Menlo,Consolas,monospace;padding:.6em .8em;background:var(--code);border-radius:6px}
.dl a{display:inline-block;margin:.2em .5em .2em 0;padding:.5em .9em;border:1px solid var(--line);border-radius:6px;text-decoration:none}
details{border:1px solid var(--line);border-radius:6px;margin:.5em 0;padding:.1em .9em}
summary{cursor:pointer;font-weight:600;padding:.5em 0}
table{border-collapse:collapse}td{padding:.15em 1em .15em 0;vertical-align:top}
</style>
</head>
<body>
<main>
<h1>Trust the monitor's certificate</h1>
<p>This monitor made its own certificate authority (CA) and signed its HTTPS certificate with it. No browser knows that CA yet, so every browser shows a
certificate warning for <code>https://{{.Host}}</code>. Install the CA <strong>once</strong> on each device that opens the monitor: the monitor renews its
certificate every year and re-issues it when its IP address changes, and none of that needs another visit here.</p>
<p>The warning is about trust, not about encryption: the connection is encrypted either way. Without installing the CA, you can still
click through the warning in every browser, but then nothing proves that you are talking to the monitor.</p>

<h2>1. Download</h2>
<p class="dl">
<a href="/tls/ca.crt">ca.crt (PEM)</a>
<a href="/tls/ca.cer">ca.cer (DER)</a>
<a href="/tls/ca.mobileconfig">iPhone / iPad profile</a>
</p>
<p class="mut">Windows, Android and macOS (double-click): <code>ca.cer</code>. Linux, curl and Firefox: <code>ca.crt</code>. iPhone and iPad: the profile.</p>

<h2>2. Check the fingerprint</h2>
<p>This page may have reached you over plain HTTP, where anyone on the network could swap the file. Before you install it, compare its SHA-256 fingerprint with
this one, and with the line <code>ca_sha256=</code> in the monitor's startup log (<code>docker compose logs monitor | grep ca_sha256</code>), which you read
through a channel you trust:</p>
<p class="fp">{{.Info.CAFingerprint}}</p>
<pre>openssl x509 -in ca.crt -noout -fingerprint -sha256</pre>
<p class="mut">The certificate authority is <em>{{.Info.CASubject}}</em>, valid until {{date .Info.CANotAfter}}.</p>

<h2>3. Install it on the device</h2>

<details><summary>macOS (Safari, Chrome, Edge)</summary>
<p>Keychain Access: drag <code>ca.cer</code> into the <em>System</em> keychain, open it, expand <em>Trust</em>, set <em>When using this certificate</em> to <em>Always Trust</em>. Or:</p>
<pre>sudo security add-trusted-cert -d -r trustRoot -k /Library/Keychains/System.keychain ca.crt</pre>
<p>Quit and reopen the browser. Firefox: see below.</p></details>

<details><summary>Windows (Edge, Chrome)</summary>
<p>In an administrator Command Prompt (all users), or without administrator rights for your own account only with the second line (it asks you to confirm):</p>
<pre>certutil -addstore -f Root ca.cer
certutil -user -addstore Root ca.cer</pre>
<p>Or run <code>certmgr.msc</code> (<code>certlm.msc</code> for all users), open <em>Trusted Root Certification Authorities</em> &gt; <em>Certificates</em>, then
<em>All Tasks</em> &gt; <em>Import</em> and pick <code>ca.cer</code>. Restart the browser. Firefox: see below.</p></details>

<details><summary>Linux (curl, wget, system tools) and Chrome or Chromium</summary>
<pre># Debian, Ubuntu
sudo cp ca.crt /usr/local/share/ca-certificates/vdcm-monitor-ca.crt
sudo update-ca-certificates
# RHEL, Rocky, Fedora
sudo cp ca.crt /etc/pki/ca-trust/source/anchors/vdcm-monitor-ca.crt
sudo update-ca-trust</pre>
<p>Chrome and Chromium on Linux read your personal certificate database, not the system one. Import there (needs <code>libnss3-tools</code> or <code>nss-tools</code>), then restart the browser:</p>
<pre>certutil -d sql:$HOME/.pki/nssdb -A -t "C,," -n "vDCM Monitor CA" -i ca.crt</pre>
<p>or open <code>chrome://settings/certificates</code> &gt; <em>Authorities</em> &gt; <em>Import</em>.</p></details>

<details><summary>Firefox (all systems)</summary>
<p>Firefox keeps its own list of authorities and ignores the system one by default. Settings &gt; Privacy &amp; Security &gt; <em>Certificates</em> &gt; <em>View Certificates</em> &gt;
<em>Authorities</em> &gt; <em>Import</em>, choose <code>ca.crt</code> and tick <em>Trust this CA to identify websites</em>.</p>
<p>Instead, to make Firefox follow the operating system's store on Windows, macOS and Linux: <code>about:config</code>, set
<code>security.enterprise_roots.enabled</code> to <code>true</code>. Firefox on iPhone and iPad uses the iOS setting (below). Firefox on Android has its own rules that
change between releases; if the CA you installed in Android is not honoured, accept the warning for this address instead.</p></details>

<details><summary>iPhone and iPad (Safari, and every other browser on iOS)</summary>
<ol>
<li>Open <code>http://{{.Host}}/tls</code> in Safari (HTTPS works too after you choose <em>Show Details &gt; visit this website</em>) and tap <em>iPhone / iPad profile</em>. Tap <em>Allow</em>.</li>
<li>Settings &gt; <em>Profile Downloaded</em> (on newer iOS: General &gt; VPN &amp; Device Management) &gt; the profile &gt; <em>Install</em>, then enter the passcode. iOS says <em>Not Signed</em>: that is expected, the profile is not signed.</li>
<li><strong>Do not skip this:</strong> Settings &gt; General &gt; About &gt; <em>Certificate Trust Settings</em> &gt; switch on <em>{{.Info.CASubject}}</em> under <em>Enable full trust for root certificates</em>.</li>
</ol>
<p>Chrome, Firefox and Edge on iOS use Apple's browser engine and this same system trust.</p></details>

<details><summary>Android (Chrome, Edge)</summary>
<p>Download <code>ca.cer</code>, then Settings &gt; Security (or Security &amp; privacy &gt; More security settings) &gt; <em>Encryption &amp; credentials</em> &gt;
<em>Install a certificate</em> &gt; <em>CA certificate</em> &gt; <em>Install anyway</em> &gt; pick the file. The menu names differ between vendors and Android versions.
Android 11 and later cannot install it by tapping the download; it must go through this settings screen. Android then shows a "network may be monitored" notice: it is about every user-installed CA.</p>
<p>Chrome and Edge for Android trust it. <strong>Apps</strong> (including other browsers and any app that opens this address inside) ignore user-installed authorities unless the app's developer opted in.
Firefox for Android: see the Firefox entry.</p></details>

<h2>This server's certificate</h2>
<table>
<tr><td class="mut">Covers</td><td>{{.Names}}</td></tr>
<tr><td class="mut">Valid</td><td>{{date .Info.LeafNotBefore}} to {{date .Info.LeafNotAfter}} (renewed automatically about 30 days earlier)</td></tr>
<tr><td class="mut">Fingerprint</td><td style="word-break:break-all">{{.Info.LeafFinger}}</td></tr>
</table>
<p class="mut">An address missing from that list gets a name-mismatch error even after the CA is trusted: add it to <code>VDCM_MON_TLS_HOSTS</code> and restart the monitor (the CA stays, so no device needs the steps above again).
The monitor sends no <code>Strict-Transport-Security</code> header with a generated certificate, so a browser never refuses to let you in because of a certificate problem.</p>
</main>
</body>
</html>
`))
