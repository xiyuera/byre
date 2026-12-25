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
func statusHandler(mgr *lease.Manager) http.Handler {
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
		_ = json.NewEncoder(w).Encode(mgr.Status(ctx))
	})
}
