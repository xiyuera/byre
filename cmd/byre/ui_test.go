package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestUIHandlerServesReadOnlySelfContainedPage(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle("GET /ui", uiHandler())

	srv := httptest.NewServer(mux)
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/ui")
	if err != nil {
		t.Fatalf("GET /ui: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /ui status = %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Fatalf("Content-Type = %q, want text/html", ct)
	}
	if cc := resp.Header.Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	body := string(raw)

	if m := regexp.MustCompile(`https?://`).FindAllString(body, -1); len(m) != 0 {
		t.Fatalf("page must not reference external URLs, found %d matches", len(m))
	}
	for _, forbidden := range []string{"<script src=", "<link ", "<button", "<form", "<iframe"} {
		if strings.Contains(strings.ToLower(body), forbidden) {
			t.Fatalf("page is read-only and self-contained; found %q", forbidden)
		}
	}
	for _, want := range []string{"<style", "<script", "fetch(", "/status", "10000", "identity", "backend", "instance", "phase", "idle_seconds", "stale"} {
		if !strings.Contains(body, want) {
			t.Fatalf("page missing %q", want)
		}
	}

	// Write verbs are rejected with 405 and Allow: GET.
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/ui", nil)
	if err != nil {
		t.Fatal(err)
	}
	postResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	postResp.Body.Close()
	if postResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("POST /ui status = %d, want 405", postResp.StatusCode)
	}
	if allow := postResp.Header.Get("Allow"); !strings.Contains(allow, http.MethodGet) {
		t.Fatalf("POST /ui Allow = %q, want it to contain GET", allow)
	}
}
