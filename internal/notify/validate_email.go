package notify

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// Email transports (ChannelConfig.Transport).
const (
	EmailTransportSMTP  = "smtp"
	EmailTransportGraph = "graph"
)

// maxEmailRecipients is the limit on to, cc and bcc together, after de-duplication.
const maxEmailRecipients = 50

// maxCAPemBytes is the limit on ChannelConfig.TLSCAPem.
const maxCAPemBytes = 32 * 1024

// graphCloud names the two hosts a Microsoft national cloud uses. The set is fixed on purpose: the client secret is posted to
// the login host, so it is never a free-form URL (design 4.2, 8.5).
type graphCloud struct{ Login, Graph string }

var graphClouds = map[string]graphCloud{
	"global": {Login: "login.microsoftonline.com", Graph: "graph.microsoft.com"},
	"usgov":  {Login: "login.microsoftonline.us", Graph: "graph.microsoft.us"},
	"china":  {Login: "login.chinacloudapi.cn", Graph: "microsoftgraph.chinacloudapi.cn"},
}

// GraphHosts returns the login and Graph host names of a cloud ("" is global); ok is false for an unknown cloud.
func GraphHosts(cloud string) (login, graph string, ok bool) {
	if cloud == "" {
		cloud = "global"
	}
	c, ok := graphClouds[cloud]
	return c.Login, c.Graph, ok
}

var tzNameRE = regexp.MustCompile(`^[A-Za-z0-9_+\-/]{1,64}$`)

// EffectiveTransport is the transport of an email channel: an empty value means SMTP, as for every channel stored before the
// field existed.
func EffectiveTransport(c ChannelConfig) string {
	if c.Transport == "" {
		return EmailTransportSMTP
	}
	return c.Transport
}

// cleanAddr parses one address; it refuses control characters (header injection) and NUL.
func cleanAddr(raw string) (*mail.Address, bool) {
	if strings.ContainsAny(raw, "\r\n\x00") {
		return nil, false
	}
	a, err := mail.ParseAddress(raw)
	if err != nil {
		return nil, false
	}
	return a, true
}

// validAddrList checks every entry of a recipient list and returns the lower-cased addresses, so callers can count the
// distinct ones. bad is the first entry that is not an address.
func validAddrList(list []string) (addrs []string, bad string, ok bool) {
	for _, raw := range list {
		a, good := cleanAddr(raw)
		if !good {
			return nil, raw, false
		}
		addrs = append(addrs, strings.ToLower(a.Address))
	}
	return addrs, "", true
}

// validCAPem reports whether p is PEM with at least one parseable certificate and nothing else but certificates.
func validCAPem(p string) error {
	if len(p) > maxCAPemBytes {
		return fmt.Errorf("at most %d KB", maxCAPemBytes/1024)
	}
	rest, n := []byte(p), 0
	for {
		var blk *pem.Block
		blk, rest = pem.Decode(rest)
		if blk == nil {
			break
		}
		if blk.Type != "CERTIFICATE" {
			return errors.New("only CERTIFICATE blocks are allowed (a private key must never be pasted here)")
		}
		if _, err := x509.ParseCertificate(blk.Bytes); err != nil {
			return errors.New("a certificate in the PEM text cannot be parsed")
		}
		n++
	}
	if n == 0 {
		return errors.New("no certificate found: paste PEM text starting with -----BEGIN CERTIFICATE-----")
	}
	return nil
}

// validMailboxForPath checks the Graph sender: one address whose parts could not change the request path
// (/users/{from}/sendMail).
func validMailboxForPath(raw string) error {
	a, ok := cleanAddr(raw)
	if !ok {
		return errors.New("must be an e-mail address")
	}
	if strings.ContainsAny(a.Address, `/?#%\`) {
		return errors.New(`the mailbox must not contain / ? # % or \`)
	}
	for _, r := range a.Address {
		if unicode.IsSpace(r) || unicode.IsControl(r) {
			return errors.New("the mailbox must not contain spaces or control characters")
		}
	}
	return nil
}

// validateEmail is the email branch of ValidateChannel (design 7.3). For a channel stored before the new fields existed
// (transport empty, no new field set) it reports exactly what it always did.
func validateEmail(g Guard, c ChannelConfig, s ChannelSecrets) []FieldIssue {
	var out []FieldIssue
	add := func(f, m string) { out = append(out, FieldIssue{f, m}) }
	graph := false
	switch c.Transport {
	case "", EmailTransportSMTP:
	case EmailTransportGraph:
		graph = true
	default:
		add("config.transport", "must be smtp or graph")
	}

	if graph {
		validateGraph(g, c, s, add)
	} else {
		validateSMTP(g, c, s, add)
	}

	// Recipients: common to both transports.
	if len(c.To) == 0 {
		add("config.to", "at least one recipient")
	}
	all := map[string]bool{}
	for _, f := range []struct {
		field string
		list  []string
	}{{"config.to", c.To}, {"config.cc", c.Cc}, {"config.bcc", c.Bcc}} {
		addrs, bad, ok := validAddrList(f.list)
		if !ok {
			add(f.field, fmt.Sprintf("%q is not an e-mail address", bad))
			continue
		}
		for _, a := range addrs {
			all[a] = true
		}
	}
	if len(c.To) > maxEmailRecipients || len(all) > maxEmailRecipients {
		add("config.to", "at most 50 recipients in total (to, cc and bcc, each address counted once)")
	}
	if c.ReplyTo != "" {
		if _, ok := cleanAddr(c.ReplyTo); !ok {
			add("config.replyTo", "must be one e-mail address")
		}
	}
	if strings.ContainsAny(c.SubjectPrefix, "\r\n") || len(c.SubjectPrefix) > 100 {
		add("config.subjectPrefix", "at most 100 characters, one line")
	}
	switch c.Layout {
	case "", "compact", "wide":
	default:
		add("config.layout", "must be compact or wide")
	}
	switch c.SubjectStyle {
	case "", "status", "thread":
	default:
		add("config.subjectStyle", "must be status or thread")
	}
	switch c.Importance {
	case "", "auto", "normal":
	default:
		add("config.importance", "must be auto or normal")
	}
	if c.TimeZone != "" {
		if !tzNameRE.MatchString(c.TimeZone) || strings.EqualFold(c.TimeZone, "local") {
			add("config.timeZone", "must be an IANA time zone name such as Europe/Berlin or UTC")
		} else if _, err := time.LoadLocation(c.TimeZone); err != nil {
			add("config.timeZone", "unknown time zone: use an IANA name such as Europe/Berlin or UTC")
		}
	}
	if c.SecretExpiresAt != "" {
		t, err := time.Parse("2006-01-02", c.SecretExpiresAt)
		switch {
		case err != nil:
			add("config.secretExpiresAt", "must be a date, YYYY-MM-DD")
		case t.After(time.Now().AddDate(5, 0, 1)):
			add("config.secretExpiresAt", "must not be more than 5 years ahead")
		case !graph && s.Password == "":
			add("config.secretExpiresAt", "only applies to a channel with a password or client secret")
		}
	}
	return out
}

func validateSMTP(g Guard, c ChannelConfig, s ChannelSecrets, add func(f, m string)) {
	if !hostRE.MatchString(c.Host) && !validIPLiteral(c.Host) {
		add("config.host", "must be a host name or IP address")
	} else if err := g.CheckHost(c.Host); err != nil {
		add("config.host", err.Error())
	}
	if c.Port < 1 || c.Port > 65535 {
		add("config.port", "must be between 1 and 65535")
	}
	switch c.Security {
	case "none", "starttls", "tls":
	default:
		add("config.security", "must be none, starttls or tls")
	}
	if _, ok := cleanAddr(c.From); !ok {
		add("config.from", "must be an e-mail address")
	}
	if (c.Username != "") != (s.Password != "") {
		add("secrets.password", "user name and password go together")
	}
	if c.Username != "" && c.Security == "none" {
		add("config.security", "authentication needs starttls or tls: the password would cross the network in clear")
	}
	switch c.AuthMechanism {
	case "", "auto", "plain", "login":
	case "xoauth2":
		add("config.authMechanism", "xoauth2 is not supported yet")
	default:
		add("config.authMechanism", "must be auto, plain or login")
	}
	if c.HeloName != "" && !hostRE.MatchString(c.HeloName) {
		add("config.heloName", "must be a host name")
	}
	if c.TLSCAPem != "" {
		if err := validCAPem(c.TLSCAPem); err != nil {
			add("config.tlsCaPem", err.Error())
		}
	}
	if c.ReturnPath != "" {
		if _, ok := cleanAddr(c.ReturnPath); !ok {
			add("config.returnPath", "must be one e-mail address")
		}
	}
	for _, f := range []struct{ name, val string }{{"config.tenantId", c.TenantID}, {"config.clientId", c.ClientID}, {"config.cloud", c.Cloud}} {
		if f.val != "" {
			add(f.name, "not used by the SMTP transport")
		}
	}
	if s.ClientSecret != "" {
		add("secrets.clientSecret", "not used by the SMTP transport")
	}
}

func validateGraph(g Guard, c ChannelConfig, s ChannelSecrets, add func(f, m string)) {
	if c.TenantID == "" {
		add("config.tenantId", "required")
	} else if !uuidRE.MatchString(c.TenantID) && !hostRE.MatchString(c.TenantID) {
		add("config.tenantId", "must be the tenant's directory ID (a GUID) or its domain name")
	}
	if c.ClientID == "" {
		add("config.clientId", "required")
	} else if !uuidRE.MatchString(c.ClientID) {
		add("config.clientId", "must be the application (client) ID, a GUID")
	}
	if s.ClientSecret == "" {
		add("secrets.clientSecret", "required")
	}
	if c.From == "" {
		add("config.from", "required: the mailbox that sends")
	} else if err := validMailboxForPath(c.From); err != nil {
		add("config.from", err.Error())
	}
	login, graph, ok := GraphHosts(c.Cloud)
	if !ok {
		add("config.cloud", "must be global, usgov or china")
	} else {
		for _, h := range []string{login, graph} {
			if err := g.CheckHost(h); err != nil {
				add("config.transport", fmt.Sprintf("%v: the Microsoft Graph transport needs %s and %s; add both to VDCM_MON_NOTIFY_ALLOW_HOSTS",
					err, login, graph))
				break
			}
		}
	}
	for _, f := range []struct{ name, val string }{{"config.host", c.Host}, {"config.security", c.Security}, {"config.username", c.Username},
		{"config.authMechanism", c.AuthMechanism}, {"config.heloName", c.HeloName}, {"config.tlsCaPem", c.TLSCAPem}, {"config.returnPath", c.ReturnPath}} {
		if f.val != "" {
			add(f.name, "not used by the Microsoft Graph transport")
		}
	}
	if c.Port != 0 {
		add("config.port", "not used by the Microsoft Graph transport")
	}
	if c.TLSSkipVerify {
		add("config.tlsSkipVerify", "not used by the Microsoft Graph transport")
	}
	if s.Password != "" {
		add("secrets.password", "not used by the Microsoft Graph transport")
	}
}
