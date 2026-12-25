package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/xiyuera/byre/internal/lease"
)

const defaultStatusURL = "http://127.0.0.1:8099"

// runStatusCLI implements `byre status` (and the `byre ls` alias). It is a pure HTTP client of the
// read-only GET /status endpoint, so it works identically against a local gateway, a port-forward
// or an in-cluster Service DNS name and never touches Kubernetes or lease state itself.
func runStatusCLI(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("byre status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() { statusUsage(stderr) }

	defaultURL := getenv("BYRE_URL")
	if defaultURL == "" {
		defaultURL = defaultStatusURL
	}
	rawURL := fs.String("url", defaultURL, "gateway base URL (or full /status URL); env BYRE_URL")
	asJSON := fs.Bool("json", false, "print the raw JSON document from GET /status")
	timeout := fs.Duration("timeout", 10*time.Second, "HTTP request timeout")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "byre status: unexpected arguments: %s\n\n", strings.Join(fs.Args(), " "))
		statusUsage(stderr)
		return 2
	}

	endpoint, err := statusEndpointURL(*rawURL)
	if err != nil {
		fmt.Fprintf(stderr, "byre status: %v\n", err)
		return 2
	}

	client := &http.Client{Timeout: *timeout}
	resp, err := client.Get(endpoint)
	if err != nil {
		fmt.Fprintf(stderr, "byre status: GET %s failed: %v\n", endpoint, err)
		return 1
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		fmt.Fprintf(stderr, "byre status: reading response from %s: %v\n", endpoint, err)
		return 1
	}
	if resp.StatusCode != http.StatusOK {
		snippet := strings.TrimSpace(string(raw))
		if len(snippet) > 300 {
			snippet = snippet[:300]
		}
		fmt.Fprintf(stderr, "byre status: GET %s returned HTTP %d: %s\n", endpoint, resp.StatusCode, snippet)
		return 1
	}

	var rep lease.StatusReport
	if err := json.Unmarshal(raw, &rep); err != nil {
		fmt.Fprintf(stderr, "byre status: invalid JSON from %s: %v\n", endpoint, err)
		return 1
	}

	if *asJSON {
		_, _ = stdout.Write(raw)
		if len(raw) == 0 || raw[len(raw)-1] != '\n' {
			_, _ = io.WriteString(stdout, "\n")
		}
		return 0
	}

	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "IDENTITY\tBACKEND\tINSTANCE\tPHASE\tIDLE\tTTL\tLAST_SEEN")
	for _, row := range rep.Leases {
		id := row.Identity
		if id == "" {
			id = row.FingerprintPrefix
		}
		phase := row.Phase
		if phase == "" {
			phase = row.State
		}
		if row.Expired {
			phase += " (stale)"
		}
		lastSeen := row.LastSeen
		if lastSeen == "" {
			lastSeen = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			id, row.Backend, row.Instance, phase,
			formatStatusSeconds(row.IdleSeconds), formatStatusSeconds(rep.TTLSeconds), lastSeen)
	}
	if err := tw.Flush(); err != nil {
		fmt.Fprintf(stderr, "byre status: writing output: %v\n", err)
		return 1
	}
	return 0
}

// statusEndpointURL accepts either a base URL such as "http://host:8099" or a full
// ".../status" URL and returns the URL of the /status endpoint.
func statusEndpointURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid --url %q: %w", raw, err)
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", fmt.Errorf("invalid --url %q: expected an http(s) URL such as %s", raw, defaultStatusURL)
	}
	p := strings.TrimRight(u.Path, "/")
	if p == "" {
		p = "/status"
	}
	u.Path = p
	u.Fragment = ""
	return u.String(), nil
}

func formatStatusSeconds(sec float64) string {
	if sec <= 0 {
		return "0s"
	}
	return (time.Duration(sec * float64(time.Second)).Round(time.Second)).String()
}

func statusUsage(w io.Writer) {
	fmt.Fprint(w, `byre status — read-only table of current leases from GET /status

USAGE
  byre status [flags]       (alias: byre ls)

FLAGS
      --url URL      gateway base URL or full /status URL  (default from BYRE_URL, else http://127.0.0.1:8099)
      --json         print the same JSON document served by GET /status
      --timeout D    HTTP request timeout (default 10s)
  -h, --help

EXAMPLES
  kubectl exec -n byre-system deploy/byre -- byre status
  byre status --url http://127.0.0.1:8099      (with: kubectl port-forward -n byre-system svc/byre 8099:8099)
  byre status --json

The human HTML page is served at the same listener's /ui path (e.g. http://127.0.0.1:8099/ui).
`)
}
