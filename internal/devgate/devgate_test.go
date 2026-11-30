package devgate

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestGateBoundsConcurrencyAndRemembersFailure(t *testing.T) {
	g := NewGate(1000)
	ctx := context.Background()
	if err := g.Acquire(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if err := g.Acquire(ctx, 2); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	if err := g.Acquire(short, 2); err == nil {
		t.Fatal("a third slot must wait while two are in flight")
	}
	g.Release()
	if err := g.Acquire(ctx, 2); err != nil {
		t.Fatalf("a released slot is free again: %v", err)
	}

	now := time.Now()
	if _, down := g.Down(now); down {
		t.Fatal("a new gate is not down")
	}
	g.MarkDown("timeout", now.Add(10*time.Second))
	if code, down := g.Down(now.Add(time.Second)); !down || code != "timeout" {
		t.Fatalf("down %q %v", code, down)
	}
	if _, down := g.Down(now.Add(11 * time.Second)); down {
		t.Fatal("the failure is forgotten after its time")
	}
	g.MarkDown("busy", now.Add(time.Hour))
	g.ClearDown()
	if _, down := g.Down(now); down {
		t.Fatal("ClearDown")
	}
}

func TestFlightsShareOneRun(t *testing.T) {
	var f Flights
	var runs atomic.Int32
	release := make(chan struct{})
	var wg sync.WaitGroup
	results := make([]any, 5)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := f.Do(context.Background(), "k", func() (any, error) {
				runs.Add(1)
				<-release
				return 42, nil
			})
			if err != nil {
				t.Error(err)
			}
			results[i] = v
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if runs.Load() != 1 {
		t.Fatalf("the function ran %d times", runs.Load())
	}
	for _, v := range results {
		if v != 42 {
			t.Fatalf("results %v", results)
		}
	}
	left, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.Do(left, "other", func() (any, error) { time.Sleep(20 * time.Millisecond); return 1, nil }); err == nil {
		t.Fatal("a caller that left gets its context error")
	}
}
