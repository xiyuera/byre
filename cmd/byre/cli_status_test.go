package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

const cliSampleReport = `{"collected_at":"2026-12-26T01:20:00Z","lease_count":2,"leases":[{"identity":"eng:WcHWo47zy7eN","name":"eng","fingerprint_prefix":"WcHWo47zy7eN","backend":"sandbox","instance":"byre-0332de39","phase":"Leased","state":"leased","last_seen":"2026-12-25T17:15:33Z","idle_seconds":65,"expired":false,"refs":1},{"identity":"ops:MuyOj7oc1wM3","name":"ops","fingerprint_prefix":"MuyOj7oc1wM3","backend":"claims","instance":"byre-stale99","phase":"Leased","state":"leased","last_seen":"2026-12-25T16:00:00Z","idle_seconds":4800,"expired":true,"refs":0}],"backends":[{"name":"sandbox","instances":2,"warm_pool":0,"pool_target":0}],"ttl_seconds":1800}`

func emptyEnv(string) string { return "" }

func TestRunStatusCLITableAndJSON(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(cliSampleReport))
	}))
	defer srv.Close()

	t.Run("table from base URL", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		rc := runStatusCLI([]string{"--url", srv.URL}, &out, &errBuf, emptyEnv)
		if rc != 0 {
			t.Fatalf("rc=%d stderr=%s", rc, errBuf.String())
		}
		if gotPath != "/status" {
			t.Fatalf("requested path = %q, want /status", gotPath)
		}
		text := out.String()
		for _, want := range []string{"IDENTITY", "BACKEND", "INSTANCE", "PHASE", "IDLE", "TTL", "LAST_SEEN",
			"eng:WcHWo47zy7eN", "sandbox", "byre-0332de39", "Leased", "1m5s", "30m0s",
			"ops:MuyOj7oc1wM3", "claims", "byre-stale99", "1h20m0s"} {
			if !strings.Contains(text, want) {
				t.Fatalf("table output missing %q:\n%s", want, text)
			}
		}
	})

	t.Run("table from explicit /status URL with trailing slash", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		rc := runStatusCLI([]string{"--url", srv.URL + "/status/"}, &out, &errBuf, emptyEnv)
		if rc != 0 {
			t.Fatalf("rc=%d stderr=%s", rc, errBuf.String())
		}
		if gotPath != "/status" {
			t.Fatalf("requested path = %q, want /status", gotPath)
		}
	})

	t.Run("json passthrough matches server payload", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		rc := runStatusCLI([]string{"--url", srv.URL, "--json"}, &out, &errBuf, emptyEnv)
		if rc != 0 {
			t.Fatalf("rc=%d stderr=%s", rc, errBuf.String())
		}
		var got, want any
		if err := json.Unmarshal(out.Bytes(), &got); err != nil {
			t.Fatalf("stdout is not valid JSON: %v\n%s", err, out.String())
		}
		if err := json.Unmarshal([]byte(cliSampleReport), &want); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("json mismatch:\ngot  %s\nwant %s", out.String(), cliSampleReport)
		}
	})

	t.Run("BYRE_URL env fallback and flag override", func(t *testing.T) {
		env := func(k string) string {
			if k == "BYRE_URL" {
				return srv.URL
			}
			return ""
		}
		var out, errBuf bytes.Buffer
		if rc := runStatusCLI([]string{"--json"}, &out, &errBuf, env); rc != 0 {
			t.Fatalf("env URL failed: rc=%d stderr=%s", rc, errBuf.String())
		}
	})
}

func TestRunStatusCLIErrorPaths(t *testing.T) {
	t.Run("non-200 exits non-zero", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "boom", http.StatusInternalServerError)
		}))
		defer srv.Close()
		var out, errBuf bytes.Buffer
		if rc := runStatusCLI([]string{"--url", srv.URL, "--json"}, &out, &errBuf, emptyEnv); rc == 0 {
			t.Fatal("expected non-zero exit for HTTP 500")
		}
		if errBuf.Len() == 0 {
			t.Fatal("expected error message on stderr")
		}
	})

	t.Run("non-JSON 200 rejected even for --json", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("<html>not json</html>"))
		}))
		defer srv.Close()
		for _, args := range [][]string{{"--url", srv.URL}, {"--url", srv.URL, "--json"}} {
			var out, errBuf bytes.Buffer
			if rc := runStatusCLI(args, &out, &errBuf, emptyEnv); rc == 0 {
				t.Fatalf("expected non-zero exit for args %v", args)
			}
		}
	})

	t.Run("unreachable server exits non-zero", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		if rc := runStatusCLI([]string{"--url", "http://127.0.0.1:1"}, &out, &errBuf, emptyEnv); rc == 0 {
			t.Fatal("expected non-zero exit for closed port")
		}
	})

	t.Run("bad usage exits 2", func(t *testing.T) {
		var out, errBuf bytes.Buffer
		if rc := runStatusCLI([]string{"--bogus-flag"}, &out, &errBuf, emptyEnv); rc != 2 {
			t.Fatalf("rc = %d, want 2", rc)
		}
	})
}
