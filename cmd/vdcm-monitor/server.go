package main

import (
	"crypto/tls"
	"net/http"
	"time"

	"vdcm-monitor/internal/api/secure"
	"vdcm-monitor/internal/auth"
	"vdcm-monitor/internal/platform/config"
)

// HTTP server timeouts. They bound what a slow or hostile client can hold
// open: a connection that does not send its request headers in 10 s, its body
// in 2 minutes (the 5 MB import on a slow link fits), or that does not read a
// response in 2 minutes, is closed; idle keep-alive connections go after 2
// minutes. The longest legitimate responses (exports, reports) take seconds.
// A WebSocket endpoint, when one is added, must take over the connection with
// http.ResponseController and clear these deadlines itself.
const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 2 * time.Minute
	writeTimeout      = 2 * time.Minute
	idleTimeout       = 2 * time.Minute
	maxHeaderBytes    = 64 << 10
)

// newServer returns the HTTP server for the mux: the security wrapper
// (headers, body cap, rate limits on expensive endpoints) around every route,
// timeouts, and TLS 1.2 as the floor when the monitor serves TLS itself.
func newServer(cfg config.Config, mux http.Handler) *http.Server {
	return &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           secure.Wrap(mux, secure.Options{CookieName: auth.DefaultCookieName, NoHSTS: !cfg.SendHSTS()}),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       idleTimeout,
		MaxHeaderBytes:    maxHeaderBytes,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	}
}
