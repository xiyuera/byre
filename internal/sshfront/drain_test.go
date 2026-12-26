package sshfront

import (
	"net"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// After SetDraining, a session that is already open keeps running commands (and port forwards) on its
// existing upstream connection, while any new TCP connection is closed immediately without running
// Route, the SSH handshake, or forwarding — and without inflating LiveConns. The listener stays open
// so refused clients get an immediate close rather than a hang until -drain-timeout.
func TestDrainKeepsExistingSessionAndRefusesNewWithoutForwardingOrSelfServe(t *testing.T) {
	h := startGateway(t)
	c, err := h.dial(t, h.signer)
	if err != nil {
		t.Fatalf("dial gateway: %v", err)
	}
	defer c.Close()

	waitConns(t, h.srv, 1)
	if out := strings.TrimSpace(runCommand(t, c, "before-drain")); out != "fake-1" {
		t.Fatalf("pre-drain exec = %q, want fake-1", out)
	}

	// If this front end later loses leadership (or is a follower whose Route would forward), drain must
	// still never invoke Route for a new connection.
	var routeCalls atomic.Int64
	h.srv.cfg.Route = func() (string, bool) {
		routeCalls.Add(1)
		return "127.0.0.1:1", true
	}
	h.srv.SetDraining(true)

	if !h.srv.Draining() {
		t.Fatal("Draining() is false after SetDraining(true)")
	}
	// Existing session: new channel + exec and direct-tcpip both run on the already-open session.
	if out := strings.TrimSpace(runCommand(t, c, "during-drain")); out != "fake-1" {
		t.Fatalf("during-drain exec = %q, want fake-1", out)
	}
	up, err := c.Dial("tcp", "service.internal:22")
	if err != nil {
		t.Fatalf("direct-tcpip during drain failed: %v", err)
	}
	_ = up.Close()

	// Listener must still accept (so refusal is immediate close, not a hang and not a closed port).
	raw, err := net.DialTimeout("tcp", h.addr, time.Second)
	if err != nil {
		t.Fatalf("listener was closed by drain: %v", err)
	}
	_ = raw.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 16)
	n, rerr := raw.Read(buf)
	_ = raw.Close()
	if rerr == nil || n != 0 {
		t.Fatalf("new TCP conn during drain got %d bytes (err=%v), want immediate close with no SSH banner", n, rerr)
	}

	// Full ssh.Dial to a drained pod must fail too, and Route must never have been called for it.
	if extra, derr := h.dial(t, h.signer); derr == nil {
		_ = extra.Close()
		t.Fatal("a new SSH session succeeded against a draining front end")
	}
	if got := routeCalls.Load(); got != 0 {
		t.Fatalf("Route was called %d times during drain: a drained pod must neither serve nor forward new conns", got)
	}
	if got := h.srv.LiveConns(); got != 1 {
		t.Fatalf("LiveConns during drain = %d, want 1 (only the pre-existing session; refused conns excluded)", got)
	}

	// Closing the original session brings LiveConns to 0 while the listener is still open.
	_ = c.Close()
	deadline := time.Now().Add(3 * time.Second)
	for h.srv.LiveConns() != 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got := h.srv.LiveConns(); got != 0 {
		t.Fatalf("LiveConns after closing the last session = %d, want 0", got)
	}
	// Either immediate EOF or ECONNRESET on a kernel where close races the read is an immediate close.
}

func waitConns(t *testing.T, s *Server, want int64) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if s.LiveConns() == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("LiveConns = %d, want %d", s.LiveConns(), want)
}
