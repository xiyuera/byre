package sshfront

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/xiyuera/byre/internal/backend"
)

// rotatingTarget is a target instance whose SSH host key can change while its address stays the same.
// That is the claims-backend restart shape: the Sandbox keeps its name and serviceFQDN when only its
// Pod is recreated, so the next dial meets a known hostname with a new host key.
type rotatingTarget struct {
	addr string

	mu  sync.Mutex
	cfg *ssh.ServerConfig
	key ssh.PublicKey
}

func startRotatingTarget(t *testing.T, name string) *rotatingTarget {
	t.Helper()
	rt := &rotatingTarget{}
	rt.rotate(t) // install the first key before anyone can dial

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("rotating target listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	rt.addr = ln.Addr().String()

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			rt.mu.Lock()
			cfg := rt.cfg
			rt.mu.Unlock()
			go serveRotatingTarget(c, cfg, name)
		}
	}()
	return rt
}

func (rt *rotatingTarget) rotate(t *testing.T) (old, fresh ssh.PublicKey) {
	t.Helper()
	signer := newSigner(t)
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil },
	}
	cfg.AddHostKey(signer)

	rt.mu.Lock()
	old = rt.key
	rt.cfg = cfg
	rt.key = signer.PublicKey()
	fresh = rt.key
	rt.mu.Unlock()
	return old, fresh
}

func (rt *rotatingTarget) publicKey() ssh.PublicKey {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return rt.key
}

func serveRotatingTarget(c net.Conn, cfg *ssh.ServerConfig, name string) {
	defer c.Close()
	conn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)
	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "unsupported")
			continue
		}
		ch, chReqs, err := newCh.Accept()
		if err != nil {
			continue
		}
		go func() {
			for req := range chReqs {
				if req.Type != "exec" && req.Type != "shell" {
					if req.WantReply {
						_ = req.Reply(false, nil)
					}
					continue
				}
				if req.WantReply {
					_ = req.Reply(true, nil)
				}
				_, _ = fmt.Fprintf(ch, "%s\n", name)
				_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
				_ = ch.Close()
			}
		}()
	}
}

// managedFixedDriver hands out one managed instance at a fixed address, the way the Kubernetes
// claims driver does when a Sandbox pod is recreated under the same name.
type managedFixedDriver struct {
	addr    string
	keyPath string
}

func (d *managedFixedDriver) Name() string { return "lab" }

func (d *managedFixedDriver) Acquire(_ context.Context, identity string) (backend.Instance, error) {
	return backend.Instance{
		ID:             "byre-same",
		Addr:           d.addr,
		User:           "sandbox",
		PrivateKey:     d.keyPath,
		HostKeyPolicy:  "accept-new",
		ManagedHostKey: true,
		Annotations:    map[string]string{backend.LabelIdentity: identity},
	}, nil
}

func (d *managedFixedDriver) Release(context.Context, backend.Instance) error { return nil }
func (d *managedFixedDriver) List(context.Context) ([]backend.Instance, error) {
	return []backend.Instance{{
		ID:             "byre-same",
		Addr:           d.addr,
		User:           "sandbox",
		PrivateKey:     d.keyPath,
		HostKeyPolicy:  "accept-new",
		ManagedHostKey: true,
	}}, nil
}
func (d *managedFixedDriver) Adopt(context.Context, []backend.Instance) error { return nil }

// TestManagedHostKeyRotationUnderSameAddressReconnects drives the whole front end, not just the
// callback: a real client dials byre, byre dials the instance, and the same identity reconnects after
// the instance's host key changed at the same address. Two things must hold at once: the session
// succeeds, and known_hosts ends with exactly the new line (the stale one is replaced, not left beside
// it). The negative half — an unmanaged host must still refuse — is covered by
// hostkey_rotate_test.go and AC6-negative in test/e2e/k8s.sh.
func TestManagedHostKeyRotationUnderSameAddressReconnects(t *testing.T) {
	t.Setenv("HOME", t.TempDir())

	target := startRotatingTarget(t, "same-host")
	_, poolPriv := newKeyPair(t)
	drv := &managedFixedDriver{addr: target.addr, keyPath: writeKeyFile(t, poolPriv)}
	h := startGatewayWith(t, "", drv)

	c1, err := h.dial(t, h.signer)
	if err != nil {
		t.Fatalf("first dial: %v", err)
	}
	if got := strings.TrimSpace(runCommand(t, c1, "hostname")); got != "same-host" {
		t.Fatalf("first session reached %q, want same-host", got)
	}
	_ = c1.Close()

	khPath := filepath.Join(os.Getenv("HOME"), ".ssh", "known_hosts")
	firstKey := target.publicKey()
	firstLine := knownhosts.Line([]string{target.addr}, firstKey)
	first, err := os.ReadFile(khPath)
	if err != nil {
		t.Fatalf("read known_hosts after first session: %v", err)
	}
	if !strings.Contains(string(first), firstLine) {
		t.Fatalf("first contact did not record the host key:\n%s", first)
	}

	oldKey, newKey := target.rotate(t)
	if bytes.Equal(oldKey.Marshal(), newKey.Marshal()) {
		t.Fatal("rotation produced the same host key")
	}

	c2, err := h.dial(t, h.signer)
	if err != nil {
		t.Fatalf("second dial after host key rotation: %v", err)
	}
	if got := strings.TrimSpace(runCommand(t, c2, "hostname")); got != "same-host" {
		t.Fatalf("second session reached %q, want same-host", got)
	}
	_ = c2.Close()

	after, err := os.ReadFile(khPath)
	if err != nil {
		t.Fatalf("read known_hosts after rotation: %v", err)
	}
	content := string(after)
	if strings.Contains(content, knownhosts.Line([]string{target.addr}, oldKey)) {
		t.Fatalf("stale host key line survived the rotation:\n%s", content)
	}
	if !strings.Contains(content, knownhosts.Line([]string{target.addr}, newKey)) {
		t.Fatalf("new host key line is missing:\n%s", content)
	}
	normalized := knownhosts.Normalize(target.addr)
	lines := 0
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), normalized+" ") {
			lines++
		}
	}
	if lines != 1 {
		t.Fatalf("known_hosts has %d lines for %s, want exactly 1:\n%s", lines, target.addr, content)
	}

	// The next connection must be accepted by a plain strict verifier reading the file as it is now.
	verify, err := knownhosts.New(khPath)
	if err != nil {
		t.Fatalf("knownhosts.New after rotation: %v", err)
	}
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 22}
	if err := verify(target.addr, remote, newKey); err != nil {
		t.Fatalf("rotated known_hosts rejects the key that was just written: %v", err)
	}
	if err := verify(target.addr, remote, oldKey); err == nil {
		t.Fatal("rotated known_hosts still accepts the stale key")
	}
}
