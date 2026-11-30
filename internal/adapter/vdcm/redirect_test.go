package vdcm

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// A device (or anyone who can answer in its place) must not be able to make
// the monitor replay its login request, password included, to another host.
func TestRedirectsToOtherHostsAreNotFollowed(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(200)
	}))
	t.Cleanup(other.Close)

	f := newFake(t)
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		switch r.URL.Path {
		case "/api/authenticate":
			http.Redirect(w, r, other.URL+"/steal", http.StatusTemporaryRedirect) // 307 replays the POST body
			return true
		case "/api/v2/Elsewhere":
			http.Redirect(w, r, other.URL+"/ssrf", http.StatusFound)
			return true
		}
		return false
	}
	c := f.client(t)
	if err := c.Login(context.Background()); err == nil {
		t.Fatal("a login answered with a redirect to another host must fail")
	}
	if _, err := c.Get(context.Background(), "/api/v2/Elsewhere"); err == nil {
		t.Fatal("a redirect to another host must not succeed")
	}
	if hits.Load() != 0 {
		t.Fatalf("the other host received %d requests", hits.Load())
	}
}

func TestRedirectsWithinTheDeviceAreFollowed(t *testing.T) {
	f := newFake(t)
	f.handler = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api/v2/Old" {
			http.Redirect(w, r, "/api/v2/Sources", http.StatusMovedPermanently)
			return true
		}
		return false
	}
	c := f.client(t)
	if _, err := c.Get(context.Background(), "/api/v2/Old"); err != nil {
		t.Fatalf("a same-host redirect should work: %v", err)
	}
}
