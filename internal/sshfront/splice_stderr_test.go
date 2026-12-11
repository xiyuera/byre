package sshfront

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// A session channel carries two independent streams in each direction: main data (stdout) and extended
// data of type 1 (stderr). The splice has to move both; copying the channel alone silently drops the
// second one.
//
// The fixtures in server_test.go answer an exec request by printing a name, which is enough for the
// request plumbing but cannot say anything about two streams. This target runs the requested command
// through a real shell with the command's stdout on the channel's main data and its stderr on the
// channel's extended stream, so "what the client sees" is decided by the shell and the splice rather
// than by the fixture.
//
// A command prefixed with "stderr-stdin " gets the client's extended stream as its stdin instead of
// the main one (`stderr-stdin cat` echoes back everything the client wrote on Stderr()). The prefix
// exists only so the reverse direction can be exercised with a real command.
func startShellTarget(t *testing.T) string {
	t.Helper()
	cfg := &ssh.ServerConfig{
		PublicKeyCallback: func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil },
	}
	cfg.AddHostKey(newSigner(t))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("shell target listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go serveShellTarget(c, cfg)
		}
	}()
	return ln.Addr().String()
}

func serveShellTarget(c net.Conn, cfg *ssh.ServerConfig) {
	defer c.Close()
	conn, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer conn.Close()
	go ssh.DiscardRequests(reqs)

	for newCh := range chans {
		if newCh.ChannelType() != "session" {
			_ = newCh.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		ch, chReqs, err := newCh.Accept()
		if err != nil {
			continue
		}
		go serveShellSession(ch, chReqs)
	}
}

func serveShellSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	for req := range reqs {
		var payload struct{ Command string }
		if req.Type != "exec" || ssh.Unmarshal(req.Payload, &payload) != nil {
			if req.WantReply {
				_ = req.Reply(false, nil)
			}
			continue
		}
		if req.WantReply {
			_ = req.Reply(true, nil)
		}
		status := runShellCommand(ch, payload.Command)
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
		_ = ch.Close()
		return
	}
}

func runShellCommand(ch ssh.Channel, command string) uint32 {
	cmdline, stdin := command, io.Reader(ch)
	if rest, ok := strings.CutPrefix(command, "stderr-stdin "); ok {
		cmdline, stdin = rest, ch.Stderr()
	}
	cmd := exec.Command("/bin/sh", "-c", cmdline)
	cmd.Stdin = stdin
	cmd.Stdout = ch
	cmd.Stderr = ch.Stderr()
	if err := cmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return uint32(ee.ExitCode())
		}
		return 127
	}
	return 0
}

// TestSessionStderrReachesClient is the regression: a command that writes only to stderr must have that
// byte reach the client's stderr stream, with stdout left empty.
func TestSessionStderrReachesClient(t *testing.T) {
	h := startGatewayWith(t, startShellTarget(t), nil)
	c, err := h.dial(t, h.signer)
	if err != nil {
		t.Fatalf("dial gateway: %v", err)
	}
	defer c.Close()

	sess, err := c.NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	defer sess.Close()

	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr
	if err := sess.Run(`sh -c 'echo e 1>&2'`); err != nil {
		t.Fatalf("run command: %v", err)
	}
	if got := stderr.String(); got != "e\n" {
		t.Fatalf("client stderr = %q, want %q", got, "e\n")
	}
	if got := stdout.String(); got != "" {
		t.Fatalf("client stdout = %q, want empty", got)
	}
}

// TestClientStderrReachesTarget is the other direction: bytes the client writes on its extended stream
// have to arrive at the target's extended stream. The target echoes them back on stdout, so one read
// observes the whole round trip.
func TestClientStderrReachesTarget(t *testing.T) {
	h := startGatewayWith(t, startShellTarget(t), nil)
	c, err := h.dial(t, h.signer)
	if err != nil {
		t.Fatalf("dial gateway: %v", err)
	}
	defer c.Close()

	ch, reqs, err := c.OpenChannel("session", nil)
	if err != nil {
		t.Fatalf("open session channel: %v", err)
	}
	go ssh.DiscardRequests(reqs)

	var reply struct{ Command string }
	reply.Command = "stderr-stdin cat"
	if _, err := ch.SendRequest("exec", true, ssh.Marshal(&reply)); err != nil {
		t.Fatalf("exec request: %v", err)
	}

	const payload = "payload-through-stderr\n"
	if _, err := ch.Stderr().Write([]byte(payload)); err != nil {
		t.Fatalf("write to extended stream: %v", err)
	}
	// Channel EOF ends both streams; the target's `cat` then exits and closes the channel.
	if err := ch.CloseWrite(); err != nil {
		t.Fatalf("close write: %v", err)
	}

	got, err := io.ReadAll(ch)
	if err != nil {
		t.Fatalf("read echoed payload: %v", err)
	}
	if string(got) != payload {
		t.Fatalf("target read %q from the extended stream, want %q", got, payload)
	}
}

// TestExitStatusSurvivesStderrTraffic pins the ordering the splice already relied on: a target sends
// exit-status right before it closes the channel, so the gateway has to deliver it before the client
// sees EOF. Moving stderr must not push that status behind the client's end of stream.
func TestExitStatusSurvivesStderrTraffic(t *testing.T) {
	h := startGatewayWith(t, startShellTarget(t), nil)
	c, err := h.dial(t, h.signer)
	if err != nil {
		t.Fatalf("dial gateway: %v", err)
	}
	defer c.Close()

	sess, err := c.NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	defer sess.Close()

	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr
	err = sess.Run(`sh -c 'echo out; echo err 1>&2; exit 3'`)
	if err == nil {
		t.Fatal("command exited 3 but Run reported success")
	}
	var exit *ssh.ExitError
	if !errors.As(err, &exit) {
		t.Fatalf("Run error = %v, want an *ssh.ExitError", err)
	}
	if got := exit.ExitStatus(); got != 3 {
		t.Fatalf("exit status = %d, want 3", got)
	}
	if got := stdout.String(); got != "out\n" {
		t.Fatalf("stdout = %q, want %q", got, "out\n")
	}
	if got := stderr.String(); got != "err\n" {
		t.Fatalf("stderr = %q, want %q", got, "err\n")
	}
}

// TestLargeStderrDoesNotStall covers the second half of the defect: reading the extended stream is
// also what returns window credit to the sender. The window is 64 packets (2 MiB), so a command that
// writes more than that to stderr blocks on its next write unless the gateway reads, and its stdout
// stops behind it.
func TestLargeStderrDoesNotStall(t *testing.T) {
	const bytesOnStderr = 3 << 20 // one and a half windows
	h := startGatewayWith(t, startShellTarget(t), nil)
	c, err := h.dial(t, h.signer)
	if err != nil {
		t.Fatalf("dial gateway: %v", err)
	}
	defer c.Close()

	sess, err := c.NewSession()
	if err != nil {
		t.Fatalf("new session: %v", err)
	}
	defer sess.Close()

	var stdout, stderr bytes.Buffer
	sess.Stdout = &stdout
	sess.Stderr = &stderr

	done := make(chan error, 1)
	go func() { done <- sess.Run(`sh -c 'head -c 3145728 /dev/zero 1>&2'`) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run command: %v", err)
		}
	case <-time.After(60 * time.Second):
		t.Fatalf("session stalled with %d of %d stderr bytes delivered: the gateway is not reading the extended stream", stderr.Len(), bytesOnStderr)
	}
	if got := stderr.Len(); got != bytesOnStderr {
		t.Fatalf("stderr = %d bytes, want %d", got, bytesOnStderr)
	}
	if got := stdout.Len(); got != 0 {
		t.Fatalf("stdout = %d bytes, want 0", got)
	}
}
