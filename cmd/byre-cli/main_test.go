package main

import (
	"bytes"
	"strings"
	"testing"
)

func emptyEnv(string) string { return "" }

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestHelpStatesWhatThisIsNot(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"--help"}, strings.NewReader(""), &stdout, &stderr, emptyEnv); code != 0 {
		t.Fatalf("--help exit code = %d, want 0", code)
	}
	help := stdout.String()
	// The help text is the only place that can stop someone from expecting a job queue, so it is
	// asserted rather than left to review.
	for _, want := range []string{"not a job queue", "ssh", "125", "255", "exec"} {
		if !strings.Contains(help, want) {
			t.Errorf("help text does not mention %q", want)
		}
	}
	if !strings.Contains(help, "no queue, no concurrency limit, no retry") {
		t.Error("help text does not spell out the absent features")
	}
}

func TestExecHelpOnStdout(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run([]string{"exec", "--help"}, strings.NewReader(""), &stdout, &stderr, emptyEnv); code != 0 {
		t.Fatalf("exec --help exit code = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "-- <command> [args...]") {
		t.Fatalf("stdout does not carry the usage form: %q", stdout.String())
	}
}

func TestNoArgumentsPrintsUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(nil, strings.NewReader(""), &stdout, &stderr, emptyEnv); code != exitUsage {
		t.Fatalf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(stdout.String(), "USAGE") {
		t.Fatalf("stdout %q has no usage", stdout.String())
	}
}

func TestUsageErrors(t *testing.T) {
	cases := []struct {
		name   string
		args   []string
		stderr string
	}{
		{"unknown command", []string{"run", "--", "make"}, "unknown command"},
		{"no command", []string{"exec"}, "nothing to run"},
		{"unknown flag", []string{"exec", "--nope", "--", "true"}, "flag provided but not defined"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := run(tc.args, strings.NewReader(""), &stdout, &stderr, emptyEnv)
			if code != exitUsage {
				t.Fatalf("exit code = %d, want %d", code, exitUsage)
			}
			if !strings.Contains(stderr.String(), tc.stderr) {
				t.Fatalf("stderr %q does not contain %q", stderr.String(), tc.stderr)
			}
		})
	}
}

func TestNoGatewayIsAUsageError(t *testing.T) {
	// Point --config at an empty file so the test does not read the machine's real config, and pass an
	// empty environment so BYRE_* cannot rescue it.
	cfg := writeTempFile(t, "config.toml", "")
	var stdout, stderr bytes.Buffer
	code := run([]string{"exec", "--config", cfg, "--", "true"}, strings.NewReader(""), &stdout, &stderr, emptyEnv)
	if code != exitUsage {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitUsage, stderr.String())
	}
	if !strings.Contains(stderr.String(), "no gateway") {
		t.Fatalf("stderr %q does not explain the missing gateway", stderr.String())
	}
}
