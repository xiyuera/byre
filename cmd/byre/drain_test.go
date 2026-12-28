package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xiyuera/byre/internal/backend"
	"github.com/xiyuera/byre/internal/backend/backendtest"
	"github.com/xiyuera/byre/internal/lease"
)

type drainFakeFront struct {
	live     atomic.Int64
	draining atomic.Bool
}

func (f *drainFakeFront) UnreachableTotal() int64             { return 0 }
func (f *drainFakeFront) ForwardStats() (int64, int64, int64) { return 0, 0, 0 }
func (f *drainFakeFront) LiveConns() int64                    { return f.live.Load() }
func (f *drainFakeFront) Draining() bool                      { return f.draining.Load() }

func drainTestManager(t *testing.T) *lease.Manager {
	t.Helper()
	drv, _ := backendtest.NewWorkloadDriver(t, "lab", "instances")
	m, err := lease.New(time.Minute, time.Second, map[string]backend.Backend{"lab": drv})
	if err != nil {
		t.Fatalf("lease.New: %v", err)
	}
	return m
}

func getPath(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestDrainReadinessMetricsOrderAndExitOnZeroConns(t *testing.T) {
	m := drainTestManager(t)
	front := &drainFakeFront{}
	front.live.Store(2)
	var shuttingDown atomic.Bool

	var mu sync.Mutex
	var order []string
	record := func(s string) {
		mu.Lock()
		order = append(order, s)
		mu.Unlock()
	}
	stepCalls := 0

	d := newDrainController(5*time.Second,
		func() { shuttingDown.Store(true); record("notReady") },
		func() { front.draining.Store(true); record("stopAccept") },
		func(context.Context) error { mu.Lock(); stepCalls++; mu.Unlock(); record("stepDown"); return nil },
		front.LiveConns,
	)
	d.pollInterval = 5 * time.Millisecond
	adminSvc := newAdminService(adminConfig{Token: testAdminToken, Manager: m, Backends: map[string]backend.Backend{}, Drain: d})
	mux := newHealthMux(m, map[string]backend.Backend{}, front, nil, &shuttingDown, d, adminSvc)

	if rec := getPath(mux, "GET", "/readyz"); rec.Code != http.StatusOK {
		t.Fatalf("pre-drain /readyz = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}
	if body := getPath(mux, "GET", "/metrics").Body.String(); !strings.Contains(body, "byre_draining 0") || !strings.Contains(body, "byre_ssh_live_conns 2") {
		t.Fatalf("pre-drain /metrics missing gauges:\n%s", body)
	}

	// Only POST triggers drain; GET (which is all a preStop httpGet probe could send) must not.
	if rec := getPath(mux, "GET", "/drain"); rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /drain = %d, want 405", rec.Code)
	}
	if d.isDraining() {
		t.Fatal("GET /drain started a drain")
	}

	postDrain := func() *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/drain", nil)
		req.Header.Set("Authorization", "Bearer "+testAdminToken)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}
	start := time.Now()
	if rec := postDrain(); rec.Code != http.StatusAccepted {
		t.Fatalf("POST /drain = %d, want 202", rec.Code)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("POST /drain blocked for %v; it must return 202 while sessions drain in background", elapsed)
	}

	// Both /readyz 503 and byre_draining 1 are true as soon as POST answers.
	if rec := getPath(mux, "GET", "/readyz"); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "draining") {
		t.Fatalf("draining /readyz = %d %q, want 503 draining", rec.Code, rec.Body.String())
	}
	if body := getPath(mux, "GET", "/metrics").Body.String(); !strings.Contains(body, "byre_draining 1") {
		t.Fatalf("draining /metrics missing byre_draining 1:\n%s", body)
	}

	// stepDown runs asynchronously right after the synchronous hooks; give it a moment and check order.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		n := len(order)
		mu.Unlock()
		if n == 3 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mu.Lock()
	gotOrder := append([]string(nil), order...)
	mu.Unlock()
	if strings.Join(gotOrder, ",") != "notReady,stopAccept,stepDown" {
		t.Fatalf("drain hook order = %v, want notReady -> stopAccept -> stepDown", gotOrder)
	}

	// Existing sessions stay alive: process must NOT be released to exit while live_conns > 0.
	select {
	case <-d.done:
		t.Fatal("drain finished while byre_ssh_live_conns was still 2")
	case <-time.After(80 * time.Millisecond):
	}

	// A second POST is idempotent: 202 and no second lease step-down.
	_ = postDrain()
	mu.Lock()
	calls := stepCalls
	mu.Unlock()
	if calls != 1 {
		t.Fatalf("stepDown called %d times for repeated POST /drain, want 1", calls)
	}

	front.live.Store(1)
	select {
	case <-d.done:
		t.Fatal("drain finished at live_conns=1")
	case <-time.After(50 * time.Millisecond):
	}
	front.live.Store(0)
	select {
	case <-d.done:
	case <-time.After(2 * time.Second):
		t.Fatal("drain did not finish after live_conns dropped to 0")
	}
	// main runs shutdownSequence(0, ...) after <-drain.done: verify the session-close step runs then
	// (and only then) so existing connections were never closed early.
	closed := false
	shutdownSequence(0, nil, nil, func() { closed = true })
	if !closed {
		t.Fatal("final shutdown after drain did not run closeSessions")
	}
}

func TestDrainTimeoutBoundsTheWait(t *testing.T) {
	front := &drainFakeFront{}
	front.live.Store(3) // never closes on its own
	d := newDrainController(60*time.Millisecond, nil, nil, nil, front.LiveConns)
	d.pollInterval = 5 * time.Millisecond
	d.begin()
	select {
	case <-d.done:
	case <-time.After(2 * time.Second):
		t.Fatal("-drain-timeout elapsed but drain never released main to close remaining conns")
	}
	if front.live.Load() != 3 {
		t.Fatal("drainController itself must not touch connections; closing belongs to main's closeSessions")
	}
}

// A SIGTERM during an active drain (k8s deleting an already-draining pod) must let the drain finish
// instead of falling back to the fixed -shutdown-delay cut; a plain SIGTERM keeps the old path.
func TestRunMainShutdownSignalDuringDrainWaitsForDrain(t *testing.T) {
	signalCh := make(chan struct{})
	drainCh := make(chan struct{})
	var gotDelay time.Duration
	got := make(chan struct{})
	go func() {
		runMainShutdown(signalCh, drainCh, func() bool { return true }, 2*time.Second, func(d time.Duration) {
			gotDelay = d
			close(got)
		})
	}()
	close(signalCh) // SIGTERM while draining
	select {
	case <-got:
		t.Fatal("shutdownSequence ran on SIGTERM before the drain finished")
	case <-time.After(100 * time.Millisecond):
	}
	close(drainCh)
	select {
	case <-got:
	case <-time.After(time.Second):
		t.Fatal("shutdownSequence did not run after drain finished")
	}
	if gotDelay != 0 {
		t.Fatalf("shutdown delay after drain = %v, want 0 (drain already dropped sessions)", gotDelay)
	}

	// Plain SIGTERM (never drained) keeps -shutdown-delay unchanged.
	signalCh2 := make(chan struct{})
	drainCh2 := make(chan struct{})
	done := make(chan time.Duration, 1)
	go func() {
		runMainShutdown(signalCh2, drainCh2, func() bool { return false }, 2*time.Second, func(d time.Duration) {
			done <- d
		})
	}()
	close(signalCh2)
	select {
	case d := <-done:
		if d != 2*time.Second {
			t.Fatalf("plain SIGTERM delay = %v, want 2s", d)
		}
	case <-time.After(time.Second):
		t.Fatal("plain SIGTERM did not shut down")
	}
}

func TestDrainTimeoutZeroDisablesDraining(t *testing.T) {
	front := &drainFakeFront{}
	front.live.Store(4)
	stepCalled := false
	d := newDrainController(0,
		nil,
		func() { front.draining.Store(true) },
		func(context.Context) error { stepCalled = true; return nil },
		front.LiveConns,
	)
	d.begin()
	select {
	case <-d.done:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("-drain-timeout=0 must not wait for live connections")
	}
	if stepCalled {
		t.Fatal("-drain-timeout=0 went through step-down/drain rather than the immediate shutdown path")
	}
	if front.live.Load() != 4 {
		t.Fatal("live count changed before closeSessions; expected closeSessions to drop them right after")
	}
}
