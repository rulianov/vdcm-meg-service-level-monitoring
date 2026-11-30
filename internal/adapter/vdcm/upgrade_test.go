package vdcm

import (
	"context"
	"errors"
	"net/http"
	"testing"
)

func TestUpgradeAllowList(t *testing.T) {
	for _, c := range []struct {
		method, path string
		want         bool
	}{
		{http.MethodPost, "/api/v2/Upload/Installers", true},
		{http.MethodPut, "/api/v2/AppSettings/Installers/inst-1", true},
		{http.MethodDelete, "/api/v2/AppSettings/Installers/3f1c-uuid", true},
		{http.MethodDelete, "/api/v2/AppSettings/Installers", false}, // "empty ids deletes ALL": never
		{http.MethodPut, "/api/v2/Restart", false},
		{http.MethodPut, "/api/v2/AppSettings/SettingsBackup", false}, // a restore
		{http.MethodPut, "/api/v2/AppSettings/Node/Configuration/Backup", false},
		{http.MethodPost, "/api/v2/AppSettings/Installers", false}, // the portal pull
		{http.MethodPut, "/api/v2/AppSettings/Installers/../Restart", false},
		{http.MethodPatch, "/api/v2/AppSettings/Installers/x", false},
	} {
		if got := upgradePermitted(c.method, c.path); got != c.want {
			t.Errorf("%s %s = %v, want %v", c.method, c.path, got, c.want)
		}
	}
}

func newTestUpgrader(t *testing.T) *Upgrader {
	t.Helper()
	u, err := NewUpgrader(Config{Host: "10.0.0.5", Login: "rest", Password: "x", TLS: TLSInsecure})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestFollowURLStaysOnTheDevice(t *testing.T) {
	u := newTestUpgrader(t)
	ok := map[string]string{
		"https://ip:8444/api/v1/status_update?index=2":       "https://10.0.0.5:8444/api/v1/status_update?index=2",
		"https://10.0.0.5:8444/api/v1/status_update?index=0": "https://10.0.0.5:8444/api/v1/status_update?index=0",
		"/api/v1/status_update?index=3":                      "https://10.0.0.5:8444/api/v1/status_update?index=3",
	}
	for in, want := range ok {
		got, err := u.FollowURLFor(in)
		if err != nil || got != want {
			t.Errorf("FollowURLFor(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{
		"https://attacker.example:8444/api/v1/status_update",
		"http://10.0.0.5:8444/api/v1/status_update",
		"https://10.0.0.5:8444/api/v2/AppSettings/SettingsBackup",
		"https://user:pw@10.0.0.5:8444/api/v1/status_update",
	} {
		if got, err := u.FollowURLFor(bad); err == nil && got != "" {
			if _, ferr := u.FollowStatus(context.Background(), bad); !errors.Is(ferr, ErrFollowURL) {
				t.Errorf("%q accepted (%q)", bad, got)
			}
		}
		if _, err := u.FollowStatus(context.Background(), bad); !errors.Is(err, ErrFollowURL) {
			t.Errorf("FollowStatus(%q) = %v, want ErrFollowURL", bad, err)
		}
	}
}

func TestUpgraderNeedsPrivilegedCredentialAndZipName(t *testing.T) {
	if _, err := NewUpgrader(Config{Host: "h"}); !errors.Is(err, ErrNoPrivilegedCredential) {
		t.Fatalf("no credential: %v", err)
	}
	u := newTestUpgrader(t)
	for _, name := range []string{"x.tar", "../x.zip", "a b.zip", ".zip", "x.zip?y=1"} {
		if _, err := u.UploadInstaller(context.Background(), name, nil, 0); !errors.Is(err, ErrInstallerName) {
			t.Errorf("%q: %v", name, err)
		}
	}
	if !ValidInstallerName("vdcm-installer-online-26.1.3-100.el9.zip") {
		t.Error("a real installer name is refused")
	}
}
