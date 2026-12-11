package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"golang.org/x/crypto/ssh"
)

// fakeGateway is as much sshd as these tests need: it authenticates any key, accepts one session per
// connection, and runs the requested command with `sh -c` inside the test process. Running a real shell
// is deliberate — it means the exit status, stdout/stderr split and stdin plumbing are exercised by the
// same mechanism the production path uses, not by a mock that could agree with a bug.
type fakeGateway struct {
	addr string
	key  ssh.PublicKey
}

func startFakeGateway(t *testing.T) *fakeGateway {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate host key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) {
			return nil, nil // any client key: authentication is not what these tests measure
		},
	}
	cfg.AddHostKey(signer)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	gw := &fakeGateway{addr: ln.Addr().String(), key: signer.PublicKey()}
	go func() {
		for {
			nc, err := ln.Accept()
			if err != nil {
				return
			}
			go gw.serve(nc, cfg)
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	return gw
}

func (g *fakeGateway) serve(nc net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(nc, cfg)
	if err != nil {
		return
	}
	defer sc.Close()
	go ssh.DiscardRequests(reqs)
	for nch := range chans {
		if nch.ChannelType() != "session" {
			_ = nch.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		ch, crev, err := nch.Accept()
		if err != nil {
			continue
		}
		go g.session(ch, crev)
	}
}

func (g *fakeGateway) session(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer ch.Close()
	for req := range reqs {
		if req.Type != "exec" {
			_ = req.Reply(false, nil)
			continue
		}
		var payload struct{ Command string }
		_ = ssh.Unmarshal(req.Payload, &payload)
		_ = req.Reply(true, nil)

		cmd := exec.Command("sh", "-c", payload.Command)
		cmd.Stdin = ch
		cmd.Stdout = ch
		cmd.Stderr = ch.Stderr()
		code := 0
		if err := cmd.Run(); err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) {
				code = ee.ExitCode()
				if code < 0 {
					code = 137 // killed by a signal; not something these tests exercise
				}
			} else {
				code = 127
			}
		}
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{uint32(code)}))
		return
	}
}

func clientKey(t *testing.T) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate client key: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	return path
}

// cfgFor points a settings value at a fake gateway with host key verification off, so each test measures
// only the thing it names.
func cfgFor(t *testing.T, gw *fakeGateway) settings {
	t.Helper()
	host, portStr, err := net.SplitHostPort(gw.addr)
	if err != nil {
		t.Fatalf("split %q: %v", gw.addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		t.Fatalf("port %q: %v", portStr, err)
	}
	return settings{
		Gateway:    host,
		Port:       port,
		Key:        clientKey(t),
		User:       defaultUser,
		KnownHosts: filepath.Join(t.TempDir(), "known_hosts"),
		Insecure:   true,
	}
}

func TestExecForwardsExitStatus(t *testing.T) {
	gw := startFakeGateway(t)
	cases := []struct {
		name string
		argv []string
		want int
	}{
		{"success", []string{"exit", "0"}, 0},
		{"failure", []string{"exit", "1"}, 1},
		// The case ssh cannot express: a command that really exits 255 must not be mistaken for a
		// transport error, so it comes back as 255 and byre-cli writes nothing of its own.
		{"command exits 255", []string{"exit", "255"}, 255},
		{"other status", []string{"exit", "42"}, 42},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := execInLease(cfgFor(t, gw), tc.argv, bytes.NewReader(nil), &stdout, &stderr)
			if code != tc.want {
				t.Fatalf("exit code = %d, want %d (stderr %q)", code, tc.want, stderr.String())
			}
			if stderr.Len() != 0 {
				t.Fatalf("byre-cli wrote to stderr for a command status: %q", stderr.String())
			}
		})
	}
}

func TestExecStreamsBothStreams(t *testing.T) {
	gw := startFakeGateway(t)
	var stdout, stderr bytes.Buffer
	code := execInLease(cfgFor(t, gw), []string{"sh", "-c", "'printf out; printf err >&2'"}, bytes.NewReader(nil), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	if got := stdout.String(); got != "out" {
		t.Errorf("stdout = %q, want %q", got, "out")
	}
	if got := stderr.String(); got != "err" {
		t.Errorf("stderr = %q, want %q", got, "err")
	}
}

func TestExecForwardsStdin(t *testing.T) {
	gw := startFakeGateway(t)
	var stdout, stderr bytes.Buffer
	code := execInLease(cfgFor(t, gw), []string{"cat"}, bytes.NewReader([]byte("piped through\n")), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr %q", code, stderr.String())
	}
	if got, want := stdout.String(), "piped through\n"; got != want {
		t.Fatalf("stdout = %q, want %q", got, want)
	}
}

func TestExecConnectionFailureUsesByreCode(t *testing.T) {
	// A port that was open a moment ago and is now closed: refusing or timing out both look like
	// "could not connect", which is the class that must not be 255.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	host, portStr, _ := net.SplitHostPort(addr)
	port, _ := strconv.Atoi(portStr)

	cfg := settings{
		Gateway: host, Port: port, Key: clientKey(t), User: defaultUser,
		KnownHosts: filepath.Join(t.TempDir(), "known_hosts"), Insecure: true,
	}
	var stdout, stderr bytes.Buffer
	code := execInLease(cfg, []string{"true"}, bytes.NewReader(nil), &stdout, &stderr)
	if code != exitByreErr {
		t.Fatalf("exit code = %d, want %d", code, exitByreErr)
	}
	if code == 255 {
		t.Fatal("connection failure must not reuse ssh's 255")
	}
	if !bytes.Contains(stderr.Bytes(), []byte("connect to")) {
		t.Fatalf("stderr %q does not name the connection failure", stderr.String())
	}
}

func TestExecUnreadableKeyUsesByreCode(t *testing.T) {
	gw := startFakeGateway(t)
	cfg := cfgFor(t, gw)
	cfg.Key = filepath.Join(t.TempDir(), "missing")
	var stdout, stderr bytes.Buffer
	if code := execInLease(cfg, []string{"true"}, bytes.NewReader(nil), &stdout, &stderr); code != exitByreErr {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitByreErr, stderr.String())
	}
}
