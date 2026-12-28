package main

import (
	"embed"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

// webDist ships the prebuilt React console inside the single Go binary. The dist tree is
// committed so pure-Go builds and releases never need Node or external network access.
//
//go:embed all:web/dist
var webDist embed.FS

const uiContentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src 'self' data:; font-src 'self'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'self'"

// uiHandler serves /ui and the /ui/ subtree. Hash routing means only real embedded files
// are served: unknown paths return 404 and directory listings are never exposed.
func uiHandler() http.Handler {
	sub, err := fs.Sub(webDist, "web/dist")
	if err != nil {
		panic(err)
	}
	files := http.StripPrefix("/ui/", http.FileServer(http.FS(sub)))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", uiContentSecurityPolicy)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if r.URL.Path == "/ui" {
			w.Header().Set("Cache-Control", "no-cache")
			http.Redirect(w, r, "/ui/", http.StatusMovedPermanently)
			return
		}

		rel := strings.TrimPrefix(r.URL.Path, "/ui/")
		if strings.Contains(rel, "..") {
			http.NotFound(w, r)
			return
		}
		target := strings.TrimPrefix(path.Clean("/"+rel), "/")
		if target == "." || target == "" {
			target = "index.html"
		}
		info, err := fs.Stat(sub, target)
		if err != nil || info.IsDir() {
			http.NotFound(w, r)
			return
		}

		if target == "index.html" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-cache")
		} else if strings.HasPrefix(target, "assets/") {
			w.Header().Set("Cache-Control", "public,max-age=31536000,immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}
