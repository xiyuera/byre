package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func newUITestMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("GET /ui", uiHandler())
	mux.Handle("GET /ui/", uiHandler())
	return mux
}

func TestUIHandlerRedirectsAndServesEmbeddedSPA(t *testing.T) {
	srv := httptest.NewServer(newUITestMux())
	defer srv.Close()
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}

	redir, err := client.Get(srv.URL + "/ui")
	if err != nil {
		t.Fatalf("GET /ui: %v", err)
	}
	redir.Body.Close()
	if redir.StatusCode != http.StatusMovedPermanently || redir.Header.Get("Location") != "/ui/" {
		t.Fatalf("GET /ui = %d location %q, want 301 /ui/", redir.StatusCode, redir.Header.Get("Location"))
	}

	resp, err := client.Get(srv.URL + "/ui/")
	if err != nil {
		t.Fatalf("GET /ui/: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /ui/ status = %d, want 200", resp.StatusCode)
	}
	if cc := resp.Header.Get("Cache-Control"); cc != "no-cache" {
		t.Fatalf("index Cache-Control = %q, want no-cache", cc)
	}
	csp := resp.Header.Get("Content-Security-Policy")
	for _, directive := range []string{"default-src 'self'", "script-src 'self'", "connect-src 'self'", "object-src 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, directive) {
			t.Fatalf("CSP missing %q: %s", directive, csp)
		}
	}
	if strings.Contains(csp, "'unsafe-eval'") || strings.Contains(csp[strings.Index(csp, "script-src"):strings.Index(csp, "style-src")], "'unsafe-inline'") {
		t.Fatalf("script-src must forbid inline/eval: %s", csp)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)
	if strings.Contains(body, "/src/main.tsx") || strings.Contains(body, "http://") || strings.Contains(body, "https://") {
		t.Fatalf("embedded index must reference only self-hosted production assets: %s", body)
	}
	assets := regexp.MustCompile(`/ui/assets/[^"'<> ]+`).FindAllString(body, -1)
	if len(assets) < 2 {
		t.Fatalf("expected JS and CSS asset references in index, got %v", assets)
	}
	for _, asset := range assets {
		assetResp, err := client.Get(srv.URL + asset)
		if err != nil {
			t.Fatalf("GET %s: %v", asset, err)
		}
		assetBytes, _ := io.ReadAll(assetResp.Body)
		assetResp.Body.Close()
		if assetResp.StatusCode != http.StatusOK || len(assetBytes) == 0 {
			t.Fatalf("asset %s status %d bytes %d", asset, assetResp.StatusCode, len(assetBytes))
		}
		if cc := assetResp.Header.Get("Cache-Control"); cc != "public,max-age=31536000,immutable" {
			t.Fatalf("asset %s Cache-Control = %q", asset, cc)
		}
	}
	faviconMatch := regexp.MustCompile(`href="(/ui/favicon[^"]+)"`).FindStringSubmatch(body)
	if len(faviconMatch) != 2 {
		t.Fatalf("embedded index must declare a self-hosted /ui favicon: %s", body)
	}
	favResp, err := client.Get(srv.URL + faviconMatch[1])
	if err != nil {
		t.Fatalf("GET %s: %v", faviconMatch[1], err)
	}
	favBytes, _ := io.ReadAll(favResp.Body)
	favResp.Body.Close()
	if favResp.StatusCode != http.StatusOK || !strings.Contains(favResp.Header.Get("Content-Type"), "image/svg+xml") || !strings.Contains(string(favBytes), "<svg") {
		t.Fatalf("favicon %s status %d content-type %q", faviconMatch[1], favResp.StatusCode, favResp.Header.Get("Content-Type"))
	}
	if favResp.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("favicon Cache-Control = %q, want no-cache for non-hashed static file", favResp.Header.Get("Cache-Control"))
	}
}

func TestUIHandlerRejectsUnknownPathsDirectoriesAndWrites(t *testing.T) {
	srv := httptest.NewServer(newUITestMux())
	defer srv.Close()
	client := &http.Client{CheckRedirect: func(req *http.Request, via []*http.Request) error { return http.ErrUseLastResponse }}

	for _, p := range []string{"/ui/does-not-exist", "/ui/assets/", "/ui/sub/dir"} {
		resp, err := client.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", p, resp.StatusCode)
		}
	}
	for _, p := range []string{"/ui", "/ui/"} {
		req, _ := http.NewRequest(http.MethodPost, srv.URL+p, strings.NewReader("x"))
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusMethodNotAllowed || !strings.Contains(resp.Header.Get("Allow"), "GET") {
			t.Errorf("POST %s = %d Allow=%q, want 405 GET", p, resp.StatusCode, resp.Header.Get("Allow"))
		}
	}
}
