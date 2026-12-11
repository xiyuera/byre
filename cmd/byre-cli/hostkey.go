package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// hostKeyCallback verifies the gateway's host key against a known_hosts file, with the same policy a
// person gets from `ssh -o StrictHostKeyChecking=accept-new`: a host seen for the first time is
// accepted and recorded; a host whose key changed is refused.
//
// Refusing on a changed key is the whole value of the file. Accepting it (what
// StrictHostKeyChecking=no does) would make --insecure the default, and a gateway's host key is the
// only thing that tells a client it reached the gateway it meant to.
func hostKeyCallback(cfg settings) (ssh.HostKeyCallback, error) {
	if cfg.Insecure {
		return ssh.InsecureIgnoreHostKey(), nil
	}

	path := cfg.KnownHosts
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create %s: %w", filepath.Dir(path), err)
	}
	// knownhosts.New needs the file to exist; an empty file is a valid empty database.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	_ = f.Close()

	verify, err := knownhosts.New(path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}

	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		err := verify(hostname, remote, key)
		if err == nil {
			return nil
		}
		var keyErr *knownhosts.KeyError
		if errors.As(err, &keyErr) && len(keyErr.Want) == 0 {
			return recordHostKey(path, hostname, key)
		}
		// A known host whose key no longer matches. Name the file and the disagreement: "host key
		// verification failed" alone sends people to --insecure, which is the wrong fix.
		return fmt.Errorf("%w\n  the gateway's host key is not the one in %s; if it was rotated on purpose, "+
			"remove that host's line, otherwise you may be talking to something else", err, path)
	}, nil
}

// recordHostKey appends a first-contact key. Known hosts are written outside the SSH handshake, so a
// read-only or full filesystem fails the connection instead of silently disabling verification for the
// next run.
func recordHostKey(path, hostname string, key ssh.PublicKey) error {
	line := knownhosts.Line([]string{hostname}, key)
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("record host key: %w", err)
	}
	defer f.Close()
	if _, err := fmt.Fprintln(f, line); err != nil {
		return fmt.Errorf("record host key in %s: %w", path, err)
	}
	return nil
}
