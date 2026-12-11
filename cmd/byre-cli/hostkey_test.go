package main

import (
	"bytes"
	"crypto/ed25519"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func testHostKey(t *testing.T, seed byte) ssh.PublicKey {
	t.Helper()
	priv := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, ed25519.SeedSize))
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	return signer.PublicKey()
}

func TestHostKeyRecordsFirstContact(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2222}
	key := testHostKey(t, 1)

	cb, err := hostKeyCallback(settings{KnownHosts: path})
	if err != nil {
		t.Fatalf("hostKeyCallback: %v", err)
	}
	if err := cb("127.0.0.1:2222", addr, key); err != nil {
		t.Fatalf("first contact refused: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read known_hosts: %v", err)
	}
	if !strings.Contains(string(data), "[127.0.0.1]:2222") {
		t.Fatalf("known_hosts does not record the non-default port: %q", string(data))
	}

	// Second run, fresh callback: the recorded key verifies.
	cb2, err := hostKeyCallback(settings{KnownHosts: path})
	if err != nil {
		t.Fatalf("hostKeyCallback: %v", err)
	}
	if err := cb2("127.0.0.1:2222", addr, key); err != nil {
		t.Fatalf("recorded key refused: %v", err)
	}
}

func TestHostKeyRefusesChangedKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "known_hosts")
	addr := &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 2222}

	cb, err := hostKeyCallback(settings{KnownHosts: path})
	if err != nil {
		t.Fatalf("hostKeyCallback: %v", err)
	}
	if err := cb("127.0.0.1:2222", addr, testHostKey(t, 1)); err != nil {
		t.Fatalf("first contact refused: %v", err)
	}

	// A different key for a host that is already known is the one case that must never be accepted:
	// it is the signature of a swapped gateway. Each exec is a fresh process, so the callback is built
	// again here instead of reusing the one that wrote the line.
	cb2, err := hostKeyCallback(settings{KnownHosts: path})
	if err != nil {
		t.Fatalf("hostKeyCallback: %v", err)
	}
	err = cb2("127.0.0.1:2222", addr, testHostKey(t, 2))
	if err == nil {
		t.Fatal("changed host key was accepted")
	}
	if !strings.Contains(err.Error(), "not the one in") {
		t.Fatalf("error does not name the disagreement: %v", err)
	}
}

func TestInsecureSkipsVerification(t *testing.T) {
	cb, err := hostKeyCallback(settings{Insecure: true})
	if err != nil {
		t.Fatalf("hostKeyCallback: %v", err)
	}
	if err := cb("anything:2222", nil, testHostKey(t, 9)); err != nil {
		t.Fatalf("insecure callback refused a key: %v", err)
	}
}
