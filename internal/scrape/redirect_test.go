package scrape

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestScrapeDoesNotFollowRedirectsToOtherHosts(t *testing.T) {
	var hits atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte("# TYPE x gauge\nx 1\n"))
	}))
	t.Cleanup(other.Close)
	dev := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/metrics", http.StatusFound)
	}))
	t.Cleanup(dev.Close)

	if _, err := New(Config{}).ScrapeURL(context.Background(), dev.URL+"/", SourceHost); err == nil {
		t.Fatal("a redirect to another host must not be followed")
	}
	if hits.Load() != 0 {
		t.Fatalf("the other host was contacted %d times", hits.Load())
	}
}
