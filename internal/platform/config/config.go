// Package config loads the monitor's configuration from an optional YAML file
// and environment variables (environment wins). Secrets are never part of the
// file format: key material is referenced by path.
package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"vdcm-monitor/internal/tlsserve"
)

// Role is one of the four things the binary can do.
type Role string

const (
	RoleAPI       Role = "api"
	RoleCollector Role = "collector"
	RoleEngine    Role = "engine"
	RoleNotifier  Role = "notifier"
)

var allRoles = []Role{RoleAPI, RoleCollector, RoleEngine, RoleNotifier}

// Config is the full runtime configuration.
type Config struct {
	Roles       []Role `yaml:"-"` // set from "roles" (a comma-separated string) in the file
	ListenAddr  string `yaml:"listen_addr"`
	LogLevel    string `yaml:"log_level"`
	DatabaseURL string `yaml:"database_url"`
	TSDBURL     string `yaml:"tsdb_url"`
	// TSDBExtraURLs are further VictoriaMetrics instances that receive every
	// write (high availability: two independent instances). Reads use TSDBURL.
	TSDBExtraURLs []string `yaml:"tsdb_extra_urls"`
	// TSDBBufferMB bounds the unsent series held in memory per instance, and
	// TSDBBufferAge how old unsent data may get before it is dropped
	// (0 takes the default: 256 MB and 10 minutes).
	TSDBBufferMB  int           `yaml:"tsdb_buffer_mb"`
	TSDBBufferAge time.Duration `yaml:"tsdb_buffer_age"`
	MasterKeyFile string        `yaml:"master_key_file"`
	BlobDir       string        `yaml:"blob_dir"`
	AutoMigrate   bool          `yaml:"auto_migrate"` // apply pending migrations at start-up (lab default)

	// BootstrapAdminUser and BootstrapAdminPassword create the first
	// administrator when the database has no users. Prefer the environment
	// (or *_FILE) over the YAML file for the password.
	BootstrapAdminUser     string `yaml:"bootstrap_admin_user"`
	BootstrapAdminPassword string `yaml:"bootstrap_admin_password"`
	// CookieSecure is "auto" (default), "always" or "never".
	CookieSecure string `yaml:"cookie_secure"`
	// TLSMode is how the monitor serves HTTPS itself: "off" (default: plain HTTP,
	// for an SSH tunnel or a TLS-terminating proxy), "auto" (a private CA and a
	// server certificate generated from the host's addresses, kept in TLSDir and
	// renewed) or "file" (the certificate and key below, reloaded when replaced).
	// Empty means "file" when TLSCertFile is set and "off" otherwise, which is
	// what the two file settings meant before the mode existed.
	TLSMode string `yaml:"tls"`
	// TLSCertFile and TLSKeyFile are the PEM certificate (with its chain) and key
	// of mode "file", referenced by path like the master key; both or neither.
	TLSCertFile string `yaml:"tls_cert_file"`
	TLSKeyFile  string `yaml:"tls_key_file"`
	// TLSDir is where mode "auto" keeps the CA and the server certificate (private
	// keys 0600). It must survive restarts: with it, the CA a browser trusted stays
	// the same; without it, every start would make a new CA to trust again.
	TLSDir string `yaml:"tls_dir"`
	// TLSHosts are the IP addresses and DNS names mode "auto" puts in the
	// certificate, besides localhost, 127.0.0.1 and ::1: every address people
	// reach the host by. In a container the host's own addresses are invisible,
	// so they must be listed here.
	TLSHosts []string `yaml:"tls_hosts"`
	// TLSDetect adds the machine's host name and IPv4 addresses to the certificate
	// in mode "auto": "auto" (default: yes outside a container, no inside one),
	// "true" or "false".
	TLSDetect string `yaml:"tls_detect"`
	// TLSHSTS controls Strict-Transport-Security: "auto" (default: sent over TLS,
	// except with a generated certificate, where a browser pinned to an
	// untrusted certificate would lock its user out), "on" or "off".
	TLSHSTS string `yaml:"tls_hsts"`
	// TLSReloadInterval is how often mode "file" looks for a replaced certificate
	// (a SIGHUP checks at once).
	TLSReloadInterval time.Duration `yaml:"tls_reload_interval"`
	// AllowLoopbackTargets lets vDCMs be registered on 127.0.0.0/8 (simulator, development).
	AllowLoopbackTargets bool          `yaml:"allow_loopback_targets"`
	ShutdownGrace        time.Duration `yaml:"shutdown_grace"`

	// PublicBaseURL is the address users reach the UI at, for the links in
	// notifications ("https://monitor.example.com"). Without it messages carry no link.
	PublicBaseURL string `yaml:"public_base_url"`
	// NotifyAllowLoopback lets notification channels reach 127.0.0.0/8 (a local
	// mail catcher, development); AllowLoopbackTargets does the same.
	NotifyAllowLoopback bool `yaml:"notify_allow_loopback"`
	// NotifyBlockPrivate also blocks private ranges (RFC 1918, ULA, CGNAT) for
	// notification channels. Loopback, link-local and metadata addresses are
	// always blocked; private ranges are allowed by default because mail relays
	// and chat gateways normally live on them.
	NotifyBlockPrivate bool `yaml:"notify_block_private"`
	// NotifyAllowHosts, if set, restricts notification channels to these host
	// names ("smtp.example.com", "*.example.com") and IP addresses.
	NotifyAllowHosts []string `yaml:"notify_allow_hosts"`
}

// Default returns the configuration used when nothing is set.
func Default() Config {
	return Config{
		Roles:         append([]Role(nil), allRoles...),
		ListenAddr:    ":8080",
		LogLevel:      "info",
		ShutdownGrace: 15 * time.Second,

		TLSDir:            "/var/lib/vdcm-monitor/tls",
		TLSDetect:         "auto",
		TLSHSTS:           "auto",
		TLSReloadInterval: time.Minute,
	}
}

// ParseRoles parses a comma-separated role list ("api,collector"). "all" or an
// empty string means every role.
func ParseRoles(s string) ([]Role, error) {
	s = strings.TrimSpace(s)
	if s == "" || s == "all" {
		return append([]Role(nil), allRoles...), nil
	}
	seen := map[Role]bool{}
	var out []Role
	for _, part := range strings.Split(s, ",") {
		r := Role(strings.ToLower(strings.TrimSpace(part)))
		ok := false
		for _, a := range allRoles {
			if r == a {
				ok = true
			}
		}
		if !ok {
			return nil, fmt.Errorf("unknown role %q (valid: api, collector, engine, notifier)", r)
		}
		if !seen[r] {
			seen[r] = true
			out = append(out, r)
		}
	}
	return out, nil
}

// EffectiveTLSMode is "off", "auto" or "file": the explicit mode, else "file" when a certificate file is set (the
// behaviour before the mode existed), else "off".
func (c Config) EffectiveTLSMode() string {
	if c.TLSMode != "" {
		return c.TLSMode
	}
	if c.TLSCertFile != "" {
		return "file"
	}
	return "off"
}

// SendHSTS reports whether Strict-Transport-Security may be sent over TLS. Not with a generated certificate by
// default: a browser that has seen the header refuses to let its user click through a certificate error, so an
// install whose CA was never trusted (or was removed, or replaced) would lock the user out for a year.
func (c Config) SendHSTS() bool {
	switch c.TLSHSTS {
	case "on":
		return true
	case "off":
		return false
	}
	return c.EffectiveTLSMode() != "auto"
}

// DetectTLSNames reports whether the certificate of mode "auto" also lists the machine's own host name and
// addresses. inContainer is whether the process runs in a container (tlsserve.InContainer).
func (c Config) DetectTLSNames(inContainer bool) bool {
	switch c.TLSDetect {
	case "true":
		return true
	case "false":
		return false
	}
	return !inContainer
}

// Has reports whether the role is enabled.
func (c Config) Has(r Role) bool {
	for _, x := range c.Roles {
		if x == r {
			return true
		}
	}
	return false
}

// Load reads the YAML file at path (if path is not empty), then applies
// environment variables from env (a lookup function, normally os.Getenv).
func Load(path string, env func(string) string) (Config, error) {
	cfg := Default()
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return cfg, fmt.Errorf("read config: %w", err)
		}
		// Start from the defaults so that keys missing in the file keep them.
		fileCfg := struct {
			Config `yaml:",inline"`
			Roles  string `yaml:"roles"`
		}{Config: cfg}
		if err := yaml.Unmarshal(b, &fileCfg); err != nil {
			return cfg, fmt.Errorf("parse config %s: %w", path, err)
		}
		cfg = fileCfg.Config
		if fileCfg.Roles != "" {
			roles, err := ParseRoles(fileCfg.Roles)
			if err != nil {
				return cfg, err
			}
			cfg.Roles = roles
		}
	}
	if env == nil {
		env = os.Getenv
	}
	str := func(key string, dst *string) {
		if v := env(key); v != "" {
			*dst = v
		}
	}
	str("VDCM_MON_LISTEN_ADDR", &cfg.ListenAddr)
	str("VDCM_MON_LOG_LEVEL", &cfg.LogLevel)
	str("VDCM_MON_DATABASE_URL", &cfg.DatabaseURL)
	str("VDCM_MON_TSDB_URL", &cfg.TSDBURL)
	if v := env("VDCM_MON_TSDB_EXTRA_URLS"); v != "" {
		cfg.TSDBExtraURLs = nil
		for _, u := range strings.Split(v, ",") {
			if u = strings.TrimSpace(u); u != "" {
				cfg.TSDBExtraURLs = append(cfg.TSDBExtraURLs, u)
			}
		}
	}
	if v := env("VDCM_MON_TSDB_BUFFER_MB"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			return cfg, fmt.Errorf("VDCM_MON_TSDB_BUFFER_MB: want a non-negative integer")
		}
		cfg.TSDBBufferMB = n
	}
	if v := env("VDCM_MON_TSDB_BUFFER_AGE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return cfg, fmt.Errorf("VDCM_MON_TSDB_BUFFER_AGE: %w", err)
		}
		cfg.TSDBBufferAge = d
	}
	str("VDCM_MON_MASTER_KEY_FILE", &cfg.MasterKeyFile)
	str("VDCM_MON_BLOB_DIR", &cfg.BlobDir)
	str("VDCM_MON_BOOTSTRAP_ADMIN_USER", &cfg.BootstrapAdminUser)
	str("VDCM_MON_BOOTSTRAP_ADMIN_PASSWORD", &cfg.BootstrapAdminPassword)
	if f := env("VDCM_MON_BOOTSTRAP_ADMIN_PASSWORD_FILE"); f != "" {
		b, err := os.ReadFile(f)
		if err != nil {
			return cfg, fmt.Errorf("VDCM_MON_BOOTSTRAP_ADMIN_PASSWORD_FILE: %w", err)
		}
		cfg.BootstrapAdminPassword = strings.TrimSpace(string(b))
	}
	str("VDCM_MON_COOKIE_SECURE", &cfg.CookieSecure)
	str("VDCM_MON_TLS_CERT_FILE", &cfg.TLSCertFile)
	str("VDCM_MON_TLS_KEY_FILE", &cfg.TLSKeyFile)
	if v := env("VDCM_MON_TLS"); v != "" {
		cfg.TLSMode = strings.ToLower(strings.TrimSpace(v))
	}
	str("VDCM_MON_TLS_DIR", &cfg.TLSDir)
	if v := env("VDCM_MON_TLS_HOSTS"); v != "" {
		cfg.TLSHosts = tlsserve.SplitList(v)
	}
	if v := env("VDCM_MON_TLS_DETECT"); v != "" {
		cfg.TLSDetect = strings.ToLower(strings.TrimSpace(v))
	}
	if v := env("VDCM_MON_TLS_HSTS"); v != "" {
		cfg.TLSHSTS = strings.ToLower(strings.TrimSpace(v))
	}
	if v := env("VDCM_MON_TLS_RELOAD_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return cfg, fmt.Errorf("VDCM_MON_TLS_RELOAD_INTERVAL: %w", err)
		}
		cfg.TLSReloadInterval = d
	}
	if v := env("VDCM_MON_ALLOW_LOOPBACK_TARGETS"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("VDCM_MON_ALLOW_LOOPBACK_TARGETS: %w", err)
		}
		cfg.AllowLoopbackTargets = b
	}
	str("VDCM_MON_PUBLIC_BASE_URL", &cfg.PublicBaseURL)
	for key, dst := range map[string]*bool{"VDCM_MON_NOTIFY_ALLOW_LOOPBACK": &cfg.NotifyAllowLoopback, "VDCM_MON_NOTIFY_BLOCK_PRIVATE": &cfg.NotifyBlockPrivate} {
		if v := env(key); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return cfg, fmt.Errorf("%s: %w", key, err)
			}
			*dst = b
		}
	}
	if v := env("VDCM_MON_NOTIFY_ALLOW_HOSTS"); v != "" {
		cfg.NotifyAllowHosts = nil
		for _, h := range strings.Split(v, ",") {
			if h = strings.TrimSpace(h); h != "" {
				cfg.NotifyAllowHosts = append(cfg.NotifyAllowHosts, h)
			}
		}
	}
	if v := env("VDCM_MON_AUTO_MIGRATE"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("VDCM_MON_AUTO_MIGRATE: %w", err)
		}
		cfg.AutoMigrate = b
	}
	if v := env("VDCM_MON_ROLES"); v != "" {
		roles, err := ParseRoles(v)
		if err != nil {
			return cfg, err
		}
		cfg.Roles = roles
	}
	if v := env("VDCM_MON_SHUTDOWN_GRACE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			if secs, e2 := strconv.Atoi(v); e2 == nil {
				d = time.Duration(secs) * time.Second
			} else {
				return cfg, fmt.Errorf("VDCM_MON_SHUTDOWN_GRACE: %w", err)
			}
		}
		cfg.ShutdownGrace = d
	}
	return cfg, cfg.Validate()
}

// Validate checks the configuration is internally consistent.
func (c Config) Validate() error {
	if len(c.Roles) == 0 {
		return fmt.Errorf("no roles enabled")
	}
	switch c.CookieSecure {
	case "", "auto", "always", "never":
	default:
		return fmt.Errorf("cookie_secure must be auto, always or never")
	}
	if (c.TLSCertFile == "") != (c.TLSKeyFile == "") {
		return fmt.Errorf("tls_cert_file and tls_key_file must be set together")
	}
	switch c.TLSMode {
	case "", "off", "auto", "file":
	default:
		return fmt.Errorf("VDCM_MON_TLS (tls) must be off, auto or file")
	}
	switch c.EffectiveTLSMode() {
	case "file":
		if c.TLSCertFile == "" {
			return fmt.Errorf("VDCM_MON_TLS=file needs VDCM_MON_TLS_CERT_FILE and VDCM_MON_TLS_KEY_FILE")
		}
	case "auto":
		if c.TLSCertFile != "" {
			return fmt.Errorf("VDCM_MON_TLS=auto generates its own certificate; unset VDCM_MON_TLS_CERT_FILE and VDCM_MON_TLS_KEY_FILE, or use VDCM_MON_TLS=file")
		}
		if c.TLSDir == "" {
			return fmt.Errorf("VDCM_MON_TLS=auto needs VDCM_MON_TLS_DIR")
		}
	default:
		if c.TLSCertFile != "" {
			return fmt.Errorf("VDCM_MON_TLS=off, but a certificate file is set: unset it or use VDCM_MON_TLS=file")
		}
	}
	if _, err := tlsserve.ParseHosts(c.TLSHosts); err != nil {
		return fmt.Errorf("VDCM_MON_TLS_HOSTS: %w", err)
	}
	switch c.TLSDetect {
	case "", "auto", "true", "false":
	default:
		return fmt.Errorf("VDCM_MON_TLS_DETECT must be auto, true or false")
	}
	switch c.TLSHSTS {
	case "", "auto", "on", "off":
	default:
		return fmt.Errorf("VDCM_MON_TLS_HSTS must be auto, on or off")
	}
	if c.PublicBaseURL != "" {
		if u, err := url.Parse(c.PublicBaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("public_base_url must be an http:// or https:// address")
		}
	}
	if c.ListenAddr == "" && c.Has(RoleAPI) {
		return fmt.Errorf("the api role needs listen_addr")
	}
	return nil
}
