package config

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"
)

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestDefaultsEnableEveryRole(t *testing.T) {
	cfg, err := Load("", env(nil))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Roles) != 4 || cfg.ListenAddr != ":8080" || cfg.LogLevel != "info" {
		t.Fatalf("%+v", cfg)
	}
}

func TestParseRoles(t *testing.T) {
	got, err := ParseRoles(" api , Collector,api ")
	if err != nil || !reflect.DeepEqual(got, []Role{RoleAPI, RoleCollector}) {
		t.Fatalf("%v, %v", got, err)
	}
	if _, err := ParseRoles("api,bogus"); err == nil {
		t.Fatal("unknown role must be rejected")
	}
	if all, _ := ParseRoles("all"); len(all) != 4 {
		t.Fatal("all means every role")
	}
}

func TestEnvironmentOverridesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(path, []byte("roles: api,engine\nlisten_addr: \":9000\"\nlog_level: debug\ndatabase_url: postgres://file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path, env(map[string]string{"VDCM_MON_LISTEN_ADDR": ":7000", "VDCM_MON_DATABASE_URL": "postgres://env"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ListenAddr != ":7000" || cfg.DatabaseURL != "postgres://env" || cfg.LogLevel != "debug" {
		t.Fatalf("%+v", cfg)
	}
	if !cfg.Has(RoleAPI) || !cfg.Has(RoleEngine) || cfg.Has(RoleNotifier) {
		t.Fatalf("roles from file: %v", cfg.Roles)
	}
}

func TestShutdownGraceAcceptsDurationOrSeconds(t *testing.T) {
	for in, want := range map[string]time.Duration{"30s": 30 * time.Second, "45": 45 * time.Second} {
		cfg, err := Load("", env(map[string]string{"VDCM_MON_SHUTDOWN_GRACE": in}))
		if err != nil || cfg.ShutdownGrace != want {
			t.Errorf("%q: %v %v", in, cfg.ShutdownGrace, err)
		}
	}
	if _, err := Load("", env(map[string]string{"VDCM_MON_SHUTDOWN_GRACE": "soon"})); err == nil {
		t.Fatal("invalid duration must be rejected")
	}
}

func TestBadFileIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.yaml")
	_ = os.WriteFile(path, []byte("roles: [unterminated"), 0o600)
	if _, err := Load(path, env(nil)); err == nil {
		t.Fatal("malformed YAML must fail")
	}
	if _, err := Load(filepath.Join(t.TempDir(), "missing.yaml"), env(nil)); err == nil {
		t.Fatal("missing file must fail")
	}
}

func TestBootstrapAndCookieOptions(t *testing.T) {
	dir := t.TempDir()
	pw := filepath.Join(dir, "pw")
	_ = os.WriteFile(pw, []byte("from-a-file-123\n"), 0o600)
	cfg, err := Load("", env(map[string]string{
		"VDCM_MON_BOOTSTRAP_ADMIN_USER": "admin", "VDCM_MON_BOOTSTRAP_ADMIN_PASSWORD_FILE": pw,
		"VDCM_MON_COOKIE_SECURE": "always", "VDCM_MON_ALLOW_LOOPBACK_TARGETS": "true",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.BootstrapAdminUser != "admin" || cfg.BootstrapAdminPassword != "from-a-file-123" || cfg.CookieSecure != "always" || !cfg.AllowLoopbackTargets {
		t.Fatalf("%+v", cfg)
	}
	if _, err := Load("", env(map[string]string{"VDCM_MON_COOKIE_SECURE": "sometimes"})); err == nil {
		t.Fatal("invalid cookie_secure must be rejected")
	}
	if _, err := Load("", env(map[string]string{"VDCM_MON_BOOTSTRAP_ADMIN_PASSWORD_FILE": filepath.Join(dir, "missing")})); err == nil {
		t.Fatal("a missing password file must be an error")
	}
}

func TestTSDBSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "c.yaml")
	if err := os.WriteFile(path, []byte("tsdb_url: http://vm1:8428\ntsdb_extra_urls: [http://vm2:8428]\ntsdb_buffer_mb: 64\ntsdb_buffer_age: 5m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path, env(nil))
	if err != nil || cfg.TSDBURL != "http://vm1:8428" || !reflect.DeepEqual(cfg.TSDBExtraURLs, []string{"http://vm2:8428"}) ||
		cfg.TSDBBufferMB != 64 || cfg.TSDBBufferAge != 5*time.Minute {
		t.Fatalf("%+v %v", cfg, err)
	}
	cfg, err = Load(path, env(map[string]string{"VDCM_MON_TSDB_EXTRA_URLS": " http://a:1, http://b:2 ,", "VDCM_MON_TSDB_BUFFER_MB": "8", "VDCM_MON_TSDB_BUFFER_AGE": "90s"}))
	if err != nil || !reflect.DeepEqual(cfg.TSDBExtraURLs, []string{"http://a:1", "http://b:2"}) || cfg.TSDBBufferMB != 8 || cfg.TSDBBufferAge != 90*time.Second {
		t.Fatalf("%+v %v", cfg, err)
	}
	for _, bad := range []map[string]string{{"VDCM_MON_TSDB_BUFFER_MB": "-1"}, {"VDCM_MON_TSDB_BUFFER_MB": "x"}, {"VDCM_MON_TSDB_BUFFER_AGE": "soon"}} {
		if _, err := Load("", env(bad)); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestNotificationSettings(t *testing.T) {
	cfg, err := Load("", env(map[string]string{
		"VDCM_MON_PUBLIC_BASE_URL": "https://monitor.example.com", "VDCM_MON_NOTIFY_ALLOW_LOOPBACK": "true",
		"VDCM_MON_NOTIFY_BLOCK_PRIVATE": "1", "VDCM_MON_NOTIFY_ALLOW_HOSTS": " smtp.example.com, *.chat.example.com ,",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PublicBaseURL != "https://monitor.example.com" || !cfg.NotifyAllowLoopback || !cfg.NotifyBlockPrivate ||
		len(cfg.NotifyAllowHosts) != 2 || cfg.NotifyAllowHosts[1] != "*.chat.example.com" {
		t.Fatalf("%+v", cfg)
	}
	// The defaults: no link, private ranges open, loopback closed.
	def, _ := Load("", env(nil))
	if def.PublicBaseURL != "" || def.NotifyAllowLoopback || def.NotifyBlockPrivate || len(def.NotifyAllowHosts) != 0 {
		t.Fatalf("%+v", def)
	}
	for _, bad := range []map[string]string{
		{"VDCM_MON_PUBLIC_BASE_URL": "monitor.example.com"},
		{"VDCM_MON_PUBLIC_BASE_URL": "ftp://monitor.example.com"},
		{"VDCM_MON_NOTIFY_ALLOW_LOOPBACK": "maybe"},
	} {
		if _, err := Load("", env(bad)); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}

func TestTLSServingOptions(t *testing.T) {
	cfg, err := Load("", env(map[string]string{"VDCM_MON_TLS_CERT_FILE": "/run/secrets/tls.crt", "VDCM_MON_TLS_KEY_FILE": "/run/secrets/tls.key"}))
	if err != nil || cfg.TLSCertFile != "/run/secrets/tls.crt" || cfg.TLSKeyFile != "/run/secrets/tls.key" {
		t.Fatalf("%+v %v", cfg, err)
	}
	if cfg, err := Load("", env(nil)); err != nil || cfg.TLSCertFile != "" {
		t.Fatalf("TLS is off by default: %+v %v", cfg, err)
	}
	if _, err := Load("", env(map[string]string{"VDCM_MON_TLS_CERT_FILE": "/c.pem"})); err == nil {
		t.Fatal("a certificate without a key must be refused")
	}
}

func TestTLSModes(t *testing.T) {
	off, err := Load("", env(nil))
	if err != nil || off.EffectiveTLSMode() != "off" || !off.SendHSTS() {
		t.Fatalf("off by default: %q %v", off.EffectiveTLSMode(), err)
	}
	legacy, err := Load("", env(map[string]string{"VDCM_MON_TLS_CERT_FILE": "/c.pem", "VDCM_MON_TLS_KEY_FILE": "/k.pem"}))
	if err != nil || legacy.EffectiveTLSMode() != "file" {
		t.Fatalf("a certificate file alone still means file mode: %q %v", legacy.EffectiveTLSMode(), err)
	}
	auto, err := Load("", env(map[string]string{"VDCM_MON_TLS": "AUTO", "VDCM_MON_TLS_HOSTS": "192.0.2.105, monitor.example.net", "VDCM_MON_TLS_DIR": "/data/tls"}))
	if err != nil || auto.EffectiveTLSMode() != "auto" || auto.TLSDir != "/data/tls" || len(auto.TLSHosts) != 2 || auto.TLSHosts[1] != "monitor.example.net" {
		t.Fatalf("%+v %v", auto, err)
	}
	if auto.SendHSTS() {
		t.Error("no HSTS for a generated certificate by default")
	}
	if !auto.DetectTLSNames(false) || auto.DetectTLSNames(true) {
		t.Error("interface detection is on outside a container and off inside one")
	}
	hsts, _ := Load("", env(map[string]string{"VDCM_MON_TLS": "auto", "VDCM_MON_TLS_HSTS": "on", "VDCM_MON_TLS_DETECT": "true"}))
	if !hsts.SendHSTS() || !hsts.DetectTLSNames(true) {
		t.Error("HSTS and detection can be forced on")
	}
	file, _ := Load("", env(map[string]string{"VDCM_MON_TLS": "file", "VDCM_MON_TLS_CERT_FILE": "/c", "VDCM_MON_TLS_KEY_FILE": "/k", "VDCM_MON_TLS_RELOAD_INTERVAL": "5s"}))
	if !file.SendHSTS() || file.TLSReloadInterval.String() != "5s" {
		t.Errorf("file mode keeps HSTS: %+v", file)
	}
	for name, bad := range map[string]map[string]string{
		"unknown mode":       {"VDCM_MON_TLS": "yes"},
		"file without files": {"VDCM_MON_TLS": "file"},
		"auto with files":    {"VDCM_MON_TLS": "auto", "VDCM_MON_TLS_CERT_FILE": "/c", "VDCM_MON_TLS_KEY_FILE": "/k"},
		"off with files":     {"VDCM_MON_TLS": "off", "VDCM_MON_TLS_CERT_FILE": "/c", "VDCM_MON_TLS_KEY_FILE": "/k"},
		"host with a port":   {"VDCM_MON_TLS": "auto", "VDCM_MON_TLS_HOSTS": "10.0.0.1:8080"},
		"host with a scheme": {"VDCM_MON_TLS": "auto", "VDCM_MON_TLS_HOSTS": "https://monitor.lab"},
		"bad detect":         {"VDCM_MON_TLS_DETECT": "maybe"},
		"bad hsts":           {"VDCM_MON_TLS_HSTS": "preload"},
		"bad reload":         {"VDCM_MON_TLS_RELOAD_INTERVAL": "soon"},
	} {
		if _, err := Load("", env(bad)); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}
