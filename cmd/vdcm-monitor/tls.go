package main

import (
	"bytes"
	"context"
	stdlog "log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"vdcm-monitor/internal/platform/config"
	"vdcm-monitor/internal/tlsserve"
)

// setupTLS returns the certificate manager for the configured mode, or nil when the monitor serves plain HTTP
// (mode off, the default). It creates or loads the certificate now, so a bad setting stops the start.
func setupTLS(cfg config.Config, log *slog.Logger) (*tlsserve.Manager, error) {
	mode := cfg.EffectiveTLSMode()
	if mode == "off" || cfg.ListenAddr == "" {
		return nil, nil
	}
	mgr, err := tlsserve.New(tlsserve.Config{
		Mode:        tlsserve.Mode(mode),
		Dir:         cfg.TLSDir,
		Hosts:       cfg.TLSHosts,
		Detect:      cfg.DetectTLSNames(tlsserve.InContainer()),
		CertFile:    cfg.TLSCertFile,
		KeyFile:     cfg.TLSKeyFile,
		ReloadEvery: cfg.TLSReloadInterval,
		Log:         log,
	})
	if err != nil {
		return nil, err
	}
	mgr.LogStartup()
	if mgr.Mode() == tlsserve.ModeAuto {
		_, port, err := net.SplitHostPort(cfg.ListenAddr)
		if err != nil {
			port = "PORT"
		}
		log.Info("tls: to trust the CA on a device, open http://<this host>:" + port + "/tls and verify the fingerprint above")
	}
	return mgr, nil
}

// runTLS keeps the certificate fresh (renewal, changed addresses, replaced files) until ctx ends and re-checks it
// on SIGHUP.
func runTLS(ctx context.Context, mgr *tlsserve.Manager) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	defer signal.Stop(hup)
	go mgr.Run(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-hup:
			mgr.Reload()
		}
	}
}

// listen serves plain HTTP, or HTTPS (with a redirect for plain HTTP on the same port) when a certificate
// manager is given. The port stays the one that was configured: the compose file, the firewall, the container
// health check and old bookmarks keep working.
func listen(srv *http.Server, mgr *tlsserve.Manager) error {
	if mgr == nil {
		return srv.ListenAndServe()
	}
	addr := srv.Addr
	if addr == "" {
		addr = ":https"
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return err
	}
	return serveTLS(srv, ln, mgr)
}

// serveTLS serves srv on ln: TLS connections get the manager's configuration (TLS 1.2 or newer, HTTP/2 by ALPN),
// plain ones are answered by the gate in the handler.
func serveTLS(srv *http.Server, ln net.Listener, mgr *tlsserve.Manager) error {
	srv.TLSConfig = mgr.TLSConfig() // h2 in NextProtos makes net/http enable HTTP/2 on the TLS connections
	return srv.Serve(tlsserve.NewSniffListener(ln, srv.TLSConfig))
}

// withTLSGate adds what HTTPS needs around the handler: plain-HTTP requests are redirected except the health
// probes and, with a generated CA, the trust pages (tlsserve.Gate); the trust pages themselves are mounted on mux.
func withTLSGate(srv *http.Server, mux *http.ServeMux, mgr *tlsserve.Manager) {
	if mgr == nil {
		return
	}
	tlsserve.Mount(mux, mgr)
	srv.Handler = tlsserve.Gate(srv.Handler, tlsserve.PlainPaths(mgr.Mode() == tlsserve.ModeAuto))
}

// tlsErrorLog routes net/http's own error log into slog. A browser that does not trust the certificate closes
// the handshake with an alert and net/http logs "TLS handshake error"; that is the browser's warning page working,
// so it is logged at debug level, not as an error.
type tlsErrorLog struct{ log *slog.Logger }

func httpErrorLog(log *slog.Logger) *stdlog.Logger { return stdlog.New(tlsErrorLog{log}, "", 0) }

func (w tlsErrorLog) Write(p []byte) (int, error) {
	msg := string(bytes.TrimSpace(p))
	if bytes.Contains(p, []byte("TLS handshake error")) {
		w.log.Debug("http server: " + msg)
	} else {
		w.log.Warn("http server: " + msg)
	}
	return len(p), nil
}
