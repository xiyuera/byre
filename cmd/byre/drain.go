package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"
)

// drainController drives a voluntary, non-fatal-at-first drain started by POST :8099/drain.
//
// Unlike SIGTERM, a drain keeps the process and its health listener alive: existing SSH sessions keep
// running while new ones are refused on the pod and the leader lease (when HA is enabled) is released
// to a peer immediately. The process exits only when live_conns reaches 0, -drain-timeout elapses, or
// SIGTERM arrives. A timeout <= 0 disables connection draining: the wait ends at once and main closes
// sessions straight away, like an ordinary immediate shutdown.
type drainController struct {
	timeout      time.Duration
	pollInterval time.Duration

	markNotReady func()
	stopAccept   func()
	stepDown     func(context.Context) error
	liveConns    func() int64

	draining atomic.Bool
	done     chan struct{}
	once     sync.Once
}

func newDrainController(
	timeout time.Duration,
	markNotReady, stopAccept func(),
	stepDown func(context.Context) error,
	liveConns func() int64,
) *drainController {
	return &drainController{
		timeout:      timeout,
		pollInterval: 500 * time.Millisecond,
		markNotReady: markNotReady,
		stopAccept:   stopAccept,
		stepDown:     stepDown,
		liveConns:    liveConns,
		done:         make(chan struct{}),
	}
}

// begin starts the drain at most once and returns true for the caller that actually started it.
// markNotReady and stopAccept run synchronously before begin returns, so when POST /drain answers 202
// both /readyz 503 and new-connection refusal are already in effect. The lease step-down and the wait
// for live connections run in the background so the HTTP request never blocks for the whole drain.
func (d *drainController) begin() bool {
	started := false
	d.once.Do(func() {
		started = true
		d.draining.Store(true)
		if d.markNotReady != nil {
			d.markNotReady()
		}
		if d.stopAccept != nil {
			d.stopAccept()
		}
		go d.run(context.Background())
	})
	return started
}

func (d *drainController) isDraining() bool { return d.draining.Load() }

// runMainShutdown picks the termination path once either a signal or a finished drain arrives.
//
// A SIGTERM arriving *during* a drain (k8s started deleting an already-draining pod) does not fall back
// to the fixed -shutdown-delay cut: readiness is already red and new connections are already refused,
// so the remaining live sessions keep their drain budget, bounded by the pod's
// terminationGracePeriodSeconds. run(0) is called after drain done; SIGTERM with no drain keeps the
// historical shutdownSequence(delay, ...) behaviour unchanged.
func runMainShutdown(signalDone <-chan struct{}, drainDone <-chan struct{}, isDraining func() bool, delay time.Duration, run func(time.Duration)) {
	select {
	case <-drainDone:
		run(0)
	case <-signalDone:
		if isDraining != nil && isDraining() {
			<-drainDone
			run(0)
			return
		}
		run(delay)
	}
}

func (d *drainController) handleHTTP(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	started := d.begin()
	w.WriteHeader(http.StatusAccepted)
	if started {
		fmt.Fprint(w, "draining started\n")
		return
	}
	fmt.Fprint(w, "drain already in progress\n")
}

// run performs the ordered hand-off and blocks until the process is allowed to exit. It is separated
// from begin so a unit test can drive it synchronously with fake hooks and assert ordering and timing.
func (d *drainController) run(ctx context.Context) {
	defer close(d.done)
	if d.timeout <= 0 {
		slog.Info("drain disabled by -drain-timeout=0; closing immediately")
		return
	}

	timer := time.NewTimer(d.timeout)
	defer timer.Stop()
	start := time.Now()

	if d.stepDown != nil {
		// Never let a slow API server spend the whole drain budget on the Lease release write.
		budget := 10 * time.Second
		if d.timeout < budget {
			budget = d.timeout
		}
		sctx, cancel := context.WithTimeout(ctx, budget)
		err := d.stepDown(sctx)
		cancel()
		if err != nil {
			slog.Error("leader step-down failed; continuing drain without leadership", "error", err)
		}
	}

	interval := d.pollInterval
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		conns := int64(0)
		if d.liveConns != nil {
			conns = d.liveConns()
		}
		if conns == 0 {
			slog.Info("drain complete: no live SSH connections", "elapsed", time.Since(start).Round(time.Millisecond).String())
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			slog.Warn("drain timeout reached; closing remaining SSH connections",
				"drain_timeout", d.timeout.String(),
				"live_conns", conns,
			)
			return
		case <-ticker.C:
		}
	}
}
