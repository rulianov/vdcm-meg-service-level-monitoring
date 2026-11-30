package tlsserve

import (
	"bufio"
	"crypto/tls"
	"errors"
	"fmt"
	"html"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// sniffTimeout is how long a new connection may stay silent before it is dropped. A TLS client speaks first, and
// so does an HTTP client.
const sniffTimeout = 10 * time.Second

// SniffListener accepts connections on one port and tells TLS from plain HTTP by the first byte: a TLS record
// starts with 0x16 (handshake), an HTTP request with a letter. TLS connections come out of Accept as *tls.Conn
// (net/http then negotiates HTTP/2 on them); plain ones come out as they are, with r.TLS == nil in the handler,
// which answers them with a redirect (Gate). This is what makes "http://host:8080" keep working, as a redirect to
// https, after TLS is switched on, without a second port.
type SniffListener struct {
	net.Listener
	cfg    *tls.Config
	conns  chan net.Conn
	done   chan struct{}
	once   sync.Once
	err    error
	mu     sync.Mutex
	closed bool
}

// NewSniffListener wraps ln. cfg is the TLS configuration of the TLS connections.
func NewSniffListener(ln net.Listener, cfg *tls.Config) *SniffListener {
	l := &SniffListener{Listener: ln, cfg: cfg, conns: make(chan net.Conn), done: make(chan struct{})}
	go l.acceptLoop()
	return l
}

func (l *SniffListener) acceptLoop() {
	var delay time.Duration
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() { // the same back-off net/http uses for temporary errors
				if delay == 0 {
					delay = 5 * time.Millisecond
				} else if delay *= 2; delay > time.Second {
					delay = time.Second
				}
				select {
				case <-time.After(delay):
					continue
				case <-l.done:
					return
				}
			}
			l.fail(err)
			return
		}
		delay = 0
		go l.classify(c)
	}
}

func (l *SniffListener) fail(err error) {
	l.once.Do(func() {
		l.mu.Lock()
		l.err, l.closed = err, true
		l.mu.Unlock()
		close(l.done)
	})
}

func (l *SniffListener) classify(c net.Conn) {
	_ = c.SetReadDeadline(time.Now().Add(sniffTimeout))
	br := bufio.NewReader(c)
	first, err := br.Peek(1)
	if err != nil {
		_ = c.Close()
		return
	}
	_ = c.SetReadDeadline(time.Time{})
	pc := &peekConn{Conn: c, r: br}
	var out net.Conn = pc
	if first[0] == 0x16 {
		out = tls.Server(pc, l.cfg)
	}
	select {
	case l.conns <- out:
	case <-l.done:
		_ = out.Close()
	}
}

// Accept returns the next connection, TLS or plain.
func (l *SniffListener) Accept() (net.Conn, error) {
	select {
	case c := <-l.conns:
		return c, nil
	case <-l.done:
		l.mu.Lock()
		defer l.mu.Unlock()
		return nil, l.err
	}
}

// Close stops accepting.
func (l *SniffListener) Close() error {
	err := l.Listener.Close()
	l.fail(net.ErrClosed)
	return err
}

// peekConn replays the byte that was read to classify the connection.
type peekConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *peekConn) Read(p []byte) (int, error) { return c.r.Read(p) }

// CloseWrite lets net/http close the sending side first, as it does on a bare TCP connection.
func (c *peekConn) CloseWrite() error {
	if cw, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return cw.CloseWrite()
	}
	return nil
}

// PlainPaths says which paths a plain-HTTP request may reach on the HTTPS port without being redirected.
// /healthz and /readyz are the container's health check and the deploy script's readiness wait (both speak plain HTTP
// to 127.0.0.1 and must keep working; they carry no secret). With a generated CA, /tls and /tls/... are the pages
// that hand the CA certificate to a browser that does not trust anything yet.
func PlainPaths(serveTrustPages bool) func(path string) bool {
	return func(p string) bool {
		switch p {
		case "/healthz", "/readyz":
			return true
		}
		return serveTrustPages && (p == "/tls" || strings.HasPrefix(p, "/tls/"))
	}
}

// Gate answers every plain-HTTP request that is not on the allow list with a redirect to the same URL over
// HTTPS (GET and HEAD: 307, not cached, so switching TLS off again leaves no sticky redirect in browsers) or a
// 400 (anything else: a browser must not be invited to resend a form body, and one that sent a password over
// plain HTTP has already leaked it, which the message says). TLS requests pass through.
func Gate(next http.Handler, allow func(path string) bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS != nil {
			next.ServeHTTP(w, r)
			return
		}
		ok := r.Method == http.MethodGet || r.Method == http.MethodHead
		if ok && allow(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		host := r.Host
		if !safeHost(host) {
			http.Error(w, "bad Host header", http.StatusBadRequest)
			return
		}
		target := "https://" + host + r.URL.RequestURI()
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if !ok {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, "<!doctype html><title>HTTPS required</title><p>This server only accepts %s requests over HTTPS: <a href=\"%s\">%s</a>. "+
				"Anything you sent over plain HTTP, including a password, was not protected.</p>\n",
				html.EscapeString(r.Method), html.EscapeString("https://"+host+"/"), html.EscapeString("https://"+host+"/"))
			return
		}
		w.Header().Set("Location", target)
		w.WriteHeader(http.StatusTemporaryRedirect)
		if r.Method == http.MethodGet {
			fmt.Fprintf(w, "<!doctype html><title>HTTPS</title><p>This server uses HTTPS: <a href=\"%s\">%s</a>.</p>\n", html.EscapeString(target), html.EscapeString(target))
		}
	})
}

// safeHost accepts host or host:port (IPv6 in brackets) and nothing that could turn the redirect into one to
// another site or inject a header.
func safeHost(h string) bool {
	if h == "" || len(h) > 300 {
		return false
	}
	for _, c := range h {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '-', c == ':', c == '[', c == ']', c == '_':
		default:
			return false
		}
	}
	return true
}
