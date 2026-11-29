package health

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestTargetStartsHealthy(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	tgt, err := NewTarget("a", srv.URL, "", time.Second, 2, 3, nil)
	if err != nil {
		t.Fatalf("NewTarget: %v", err)
	}
	if !tgt.Healthy() {
		t.Fatal("a new target must start healthy so boot does not fail traffic")
	}
	if got, want := tgt.ProbeURL(), srv.URL+"/healthz"; got != want {
		t.Fatalf("probe url = %q, want %q", got, want)
	}
}

func TestEjectsAfterThresholdAndReadmitsAfterThreshold(t *testing.T) {
	var failing atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if failing.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	var changes int
	tgt, err := NewTarget("a", srv.URL, "/healthz", time.Second, 2, 2, func(name string, healthy bool) {
		if name != "a" {
			t.Errorf("callback name = %q, want a", name)
		}
		changes++
	})
	if err != nil {
		t.Fatalf("NewTarget: %v", err)
	}

	failing.Store(true)
	// One failure is not enough: the threshold is two.
	_ = tgt.Check(context.Background())
	if !tgt.Healthy() {
		t.Fatal("ejected after a single failed probe")
	}
	_ = tgt.Check(context.Background())
	if tgt.Healthy() {
		t.Fatal("still healthy after two failed probes")
	}

	failing.Store(false)
	_ = tgt.Check(context.Background())
	if tgt.Healthy() {
		t.Fatal("re-admitted after a single successful probe; threshold is two")
	}
	_ = tgt.Check(context.Background())
	if !tgt.Healthy() {
		t.Fatal("not re-admitted after two successful probes")
	}

	if changes != 2 {
		t.Fatalf("change callbacks = %d, want 2 (eject, re-admit)", changes)
	}
}

func TestCheckReportsStatusInSnapshot(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()

	tgt, err := NewTarget("a", srv.URL, "/probe", time.Second, 1, 1, nil)
	if err != nil {
		t.Fatalf("NewTarget: %v", err)
	}
	if err := tgt.Check(context.Background()); err == nil {
		t.Fatal("expected an error for a 418 probe")
	}
	snap := tgt.Snapshot()
	if snap.LastStatus != http.StatusTeapot {
		t.Fatalf("last status = %d, want 418", snap.LastStatus)
	}
	if snap.Healthy {
		t.Fatal("4xx probe must eject the target at threshold 1")
	}
	if snap.LastCheck.IsZero() {
		t.Fatal("last check time was not recorded")
	}
}

func TestRunnerProbesUntilCancelled(t *testing.T) {
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	tgt, err := NewTarget("a", srv.URL, "/healthz", time.Second, 1, 1, nil)
	if err != nil {
		t.Fatalf("NewTarget: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	runner := NewRunner([]*Target{tgt}, 20*time.Millisecond, time.Second)
	done := make(chan struct{})
	go func() {
		runner.Run(ctx)
		close(done)
	}()

	deadline := time.After(2 * time.Second)
	for hits.Load() < 3 {
		select {
		case <-deadline:
			t.Fatalf("runner only probed %d times", hits.Load())
		case <-time.After(5 * time.Millisecond):
		}
	}

	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("runner did not stop after its context was cancelled")
	}
}

func TestNewTargetRejectsRelativePath(t *testing.T) {
	if _, err := NewTarget("a", "http://127.0.0.1:1", "healthz", time.Second, 1, 1, nil); err == nil {
		t.Fatal("a probe path without a leading slash must be rejected")
	}
}
