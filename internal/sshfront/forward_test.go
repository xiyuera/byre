package sshfront

import (
	"context"
	"io"
	"log/slog"
	"net"
	"testing"
	"time"
)

func testServer() *Server {
	return &Server{log: slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))}
}

// A follower must be a transparent byte pipe: the client's SSH handshake happens with the leader, so
// anything this function does to the stream (buffering it, parsing it, waiting for a greeting) would show
// up as a broken handshake that only happens on the replica that is not leading.
func TestForwardToLeaderPipesBytesVerbatim(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	// The "leader": echo whatever arrives, so a byte-for-byte round trip is observable.
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		_, _ = io.Copy(c, c)
	}()

	clientSide, replicaSide := net.Pipe()
	defer clientSide.Close()

	s := testServer()
	go s.forwardToLeader(context.Background(), replicaSide, ln.Addr().String())

	// SSH banner-shaped payload, including a NUL, to catch anything that assumes text.
	payload := []byte("SSH-2.0-byre_test\r\n\x00binary\xff")
	go func() { _, _ = clientSide.Write(payload) }()

	got := make([]byte, len(payload))
	_ = clientSide.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.ReadFull(clientSide, got); err != nil {
		t.Fatalf("reading the echoed payload: %v", err)
	}
	for i := range payload {
		if got[i] != payload[i] {
			t.Fatalf("byte %d = %#x, want %#x (payload was not forwarded verbatim)", i, got[i], payload[i])
		}
	}

	if n := s.forwarded.Load(); n != 1 {
		t.Fatalf("forwarded counter = %d, want 1", n)
	}
}

// With no leader published yet, the connection must be dropped promptly rather than held open: a client
// that reconnects gets a working replica, while a hung connection looks like a network fault.
func TestForwardToLeaderRefusesPromptlyWithoutAddress(t *testing.T) {
	clientSide, replicaSide := net.Pipe()
	defer clientSide.Close()

	s := testServer()
	done := make(chan struct{})
	go func() {
		s.forwardToLeader(context.Background(), replicaSide, "")
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("forwardToLeader did not return when there was no leader address")
	}

	if n := s.refused.Load(); n != 1 {
		t.Fatalf("refused counter = %d, want 1", n)
	}
	if n := s.forwarded.Load(); n != 0 {
		t.Fatalf("forwarded counter = %d, want 0", n)
	}
}

// An unreachable leader is counted separately from a refusal: one means the cluster has no leader yet, the
// other means the leader's address is wrong or its pod is gone. Conflating them hides which one to fix.
func TestForwardToLeaderCountsDialFailure(t *testing.T) {
	// Bind and immediately close, so the address is well-formed but nothing is listening.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	clientSide, replicaSide := net.Pipe()
	defer clientSide.Close()

	s := testServer()
	s.forwardToLeader(context.Background(), replicaSide, addr)

	if n := s.forwardFailed.Load(); n != 1 {
		t.Fatalf("forwardFailed counter = %d, want 1", n)
	}
}

// A nil Route is the single-replica deployment: the front end serves locally and the forwarding path is
// never entered. This is asserted because a non-nil default would silently turn every pod into a follower.
func TestNilRouteMeansServeLocally(t *testing.T) {
	cfg := Config{}
	if cfg.Route != nil {
		t.Fatal("zero Config has a non-nil Route; single-replica service would break")
	}
}
