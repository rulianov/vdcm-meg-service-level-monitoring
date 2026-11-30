package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strconv"

	"github.com/jackc/pgx/v5/pgxpool"

	"vdcm-monitor/internal/adapter/vdcm"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/maintenance"
	"vdcm-monitor/internal/platform/clock"
	"vdcm-monitor/internal/platform/crypto"
	"vdcm-monitor/internal/registry"
	"vdcm-monitor/internal/upgrade"
)

// upgradeFiles reads the package store settings: VDCM_MON_UPGRADE_DIR (empty: uploads are off),
// VDCM_MON_UPGRADE_MAX_BYTES and VDCM_MON_UPGRADE_MIN_FREE_BYTES (docs/OPERATIONS.md, "Upgrade packages").
func upgradeFiles(env func(string) string) (*upgrade.Files, error) {
	f := &upgrade.Files{Dir: env("VDCM_MON_UPGRADE_DIR")}
	for key, dst := range map[string]*int64{"VDCM_MON_UPGRADE_MAX_BYTES": &f.MaxBytes, "VDCM_MON_UPGRADE_MIN_FREE_BYTES": &f.MinFreeBytes} {
		if v := env(key); v != "" {
			n, err := strconv.ParseInt(v, 10, 64)
			if err != nil || n <= 0 {
				return nil, fmt.Errorf("%s: want a positive number of bytes", key)
			}
			*dst = n
		}
	}
	return f, nil
}

// privilegedUpgraders opens the upgrade session of a device with its privileged credential, decrypted only for the
// session. It never falls back to the read credential.
func privilegedUpgraders(st *registry.PGStore, keys *crypto.Keyring) upgrade.UpgraderSource {
	return func(ctx context.Context, v *registry.VDCM) (upgrade.DeviceUpgrader, error) {
		cred, err := st.Credential(ctx, v.ID, "privileged")
		if err != nil || cred == nil || cred.Username == "" || cred.SecretEnc == "" {
			return nil, vdcm.ErrNoPrivilegedCredential
		}
		pw, err := keys.Decrypt(cred.SecretEnc)
		if err != nil || pw.Reveal() == "" {
			return nil, fmt.Errorf("%w: it cannot be decrypted (was the master key changed?)", vdcm.ErrNoPrivilegedCredential)
		}
		return vdcm.NewUpgrader(vdcm.Config{
			Host: v.MgmtHost, Port: v.RESTPort, Login: cred.Username, Password: pw,
			TLS: vdcm.TLSMode(v.TLSMode), Fingerprint: v.TLSFingerprint,
		})
	}
}

// mountUpgrade registers the device software upgrade (internal/upgrade): packages, plans, the pre-flight, jobs and
// settings backups, and starts the engine that drives running jobs in this process. Without a master key there is no
// privileged credential to upgrade with, so nothing is mounted.
func mountUpgrade(ctx context.Context, mux *http.ServeMux, pool *pgxpool.Pool, authSvc *auth.Service, d apiDeps, env func(string) string, log *slog.Logger) {
	if d.keys == nil || d.regStore == nil {
		return
	}
	files, err := upgradeFiles(env)
	if err != nil {
		log.Error("device upgrade is off", "error", err.Error())
		return
	}
	if files.Dir == "" {
		log.Info("device upgrade: no package directory (VDCM_MON_UPGRADE_DIR), uploads are off")
	}
	windows := &maintenance.Store{Pool: pool}
	svc := &upgrade.Service{
		Store: upgrade.PGStore{Pool: pool}, Files: files, Registry: d.regStore,
		Facts:     upgrade.PGFacts{Pool: pool, Windows: windows},
		Upgraders: privilegedUpgraders(d.regStore, d.keys),
		Windows:   windows,
		Record:    authSvc.Audit,
		Clock:     clock.Real{}, Log: log,
	}
	(&upgrade.Handlers{Service: svc, Auth: authSvc}).Register(mux)
	if pool != nil { // the route-table test builds the routes without a database
		go svc.Run(ctx)
	}
}

// osEnv is the environment of the process (a variable so that the route-table test can pass none).
var osEnv = os.Getenv
