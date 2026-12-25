package main

import (
	_ "embed"
	"net/http"
)

// uiPage is embedded so the read-only human view ships inside the single static byre binary with
// no external files, templates or CDN dependencies.
//
//go:embed ui.html
var uiPage string

// uiHandler serves the read-only HTML lease dashboard on :8099 alongside /status and /metrics.
// It has no auth of its own (the same network boundary as /metrics and /status), serves only GET,
// and the page itself only fetches /status — it offers no action buttons or mutating endpoints.
func uiHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed: /ui is read-only", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write([]byte(uiPage))
	})
}
