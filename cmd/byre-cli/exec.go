package main

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// execInLease is the whole program: dial, open one session, run one command, map the outcome.
//
// The mapping is the point. A remote exit status is forwarded as it is (255 included). Everything that
// stops the command from running at all — unreadable key, dial, handshake, authentication, opening the
// session, or a connection that dies without a status — becomes exitByreErr. That is what makes
// `byre-cli exec -- make` usable in a script where `ssh` is not: with ssh, 255 means both.
func execInLease(cfg settings, argv []string, stdin io.Reader, stdout, stderr io.Writer) int {
	signer, err := loadSigner(cfg.Key)
	if err != nil {
		fmt.Fprintf(stderr, "byre-cli: %v\n", err)
		return exitByreErr
	}
	hostKey, err := hostKeyCallback(cfg)
	if err != nil {
		fmt.Fprintf(stderr, "byre-cli: %v\n", err)
		return exitByreErr
	}

	clientCfg := &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: hostKey,
		// The handshake only covers authentication; the lease may be allocated after it, and Run below
		// waits for that without a deadline, because a deadline here would be a ttl negotiated by the
		// client (which this program deliberately does not do).
		Timeout: 15 * time.Second,
	}

	addr := net.JoinHostPort(cfg.Gateway, fmt.Sprint(cfg.Port))
	client, err := ssh.Dial("tcp", addr, clientCfg)
	if err != nil {
		fmt.Fprintf(stderr, "byre-cli: connect to %s: %v\n", addr, err)
		return exitByreErr
	}
	defer client.Close()

	session, err := client.NewSession()
	if err != nil {
		fmt.Fprintf(stderr, "byre-cli: open session: %v\n", err)
		return exitByreErr
	}
	defer session.Close()

	// No pty is requested (the equivalent of `ssh -T`): the command's bytes are the output, and a
	// terminal would make programs colourise, page, and echo. stdin is still forwarded, so a pipe works.
	session.Stdin = stdin
	session.Stdout = stdout
	session.Stderr = stderr

	// Arguments are joined with single spaces and handed to the remote shell, exactly as ssh does it.
	// Quoting happens in the caller's shell before we see argv; passing a command that needs quotes
	// through us means wrapping it: byre-cli exec -- sh -c '...'.
	err = session.Run(strings.Join(argv, " "))
	if err == nil {
		return 0
	}

	var exitErr *ssh.ExitError
	if errors.As(err, &exitErr) {
		status := exitErr.ExitStatus()
		if status < 0 {
			fmt.Fprintf(stderr, "byre-cli: connection closed without an exit status\n")
			return exitByreErr
		}
		// Forwarded, not interpreted: 255 here is a command that exited 255.
		return status
	}
	var missing *ssh.ExitMissingError
	if errors.As(err, &missing) {
		fmt.Fprintf(stderr, "byre-cli: connection closed before the command reported an exit status\n")
		return exitByreErr
	}
	fmt.Fprintf(stderr, "byre-cli: run: %v\n", err)
	return exitByreErr
}

func loadSigner(path string) (ssh.Signer, error) {
	key, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read key: %w", err)
	}
	signer, err := ssh.ParsePrivateKey(key)
	if err != nil {
		// The common cause is a passphrase, which this program cannot ask for: no terminal, no prompt.
		var passphrase *ssh.PassphraseMissingError
		if errors.As(err, &passphrase) {
			return nil, fmt.Errorf("key %s is encrypted; byre-cli cannot prompt for a passphrase (use ssh -i %s)", path, path)
		}
		return nil, fmt.Errorf("parse key %s: %w", path, err)
	}
	return signer, nil
}
