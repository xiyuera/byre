package main

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/xiyuera/byre/internal/lease"
)

// statusHandler serves the read-only, backend-agnostic lease and instance view on the gateway's
// :8099 listener alongside /healthz, /readyz and /metrics. It has no auth of its own (same boundary
// as /metrics) and exposes no verbs that can acquire, release or touch lease TTLs.
type statusRuntime struct {
	draining func() bool
	role     func() string
}

func statusHandler(mgr *lease.Manager, runtimes ...statusRuntime) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed: /status is read-only", http.StatusMethodNotAllowed)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		defer cancel()
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		rep := mgr.Status(ctx)
		if len(runtimes) > 0 {
			if runtimes[0].draining != nil {
				rep.Draining = runtimes[0].draining()
			}
			if runtimes[0].role != nil {
				rep.Role = runtimes[0].role()
			}
		}
		_ = json.NewEncoder(w).Encode(rep)
	})
}
