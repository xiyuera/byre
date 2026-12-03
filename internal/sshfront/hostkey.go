package sshfront

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// hostKeyCallback builds the verifier for the target instance's host key.
//
// policy:
//   - strict:     the host must already be in known_hosts; unknown and changed keys both fail.
//   - accept-new: trust on first use — an unknown host is appended, a *changed* key still fails,
//     unless managed is set (see below).
//   - insecure:   accept anything. Only acceptable for throwaway instances.
//
// managed says the caller owns the instance's lifecycle and recreates it with a fresh host key as
// a matter of course — a sandbox pod that restarts, or is replaced under the same name. Under
// accept-new that turns "the key changed" from an intrusion signal into a rebuild, so the stale
// known_hosts line is replaced rather than refused. Without it, byre's own sandbox restarts are
// indistinguishable from a man-in-the-middle, and every restart locks every profile out of its
// terminal until someone clears known_hosts by hand.
//
// Callers that did not create the target must leave managed false: for a host an operator
// provisioned by hand, a changed key is exactly the event known_hosts exists to catch.
func hostKeyCallback(policy string, managed bool) (ssh.HostKeyCallback, error) {
	switch policy {
	case "insecure":
		return ssh.InsecureIgnoreHostKey(), nil
	case "strict":
		path, err := knownHostsPath()
		if err != nil {
			return nil, err
		}
		cb, err := knownhosts.New(path)
		if err != nil {
			return nil, fmt.Errorf("strict host key policy needs a readable known_hosts (%s): %w", path, err)
		}
		return cb, nil
	case "accept-new":
		path, err := knownHostsPath()
		if err != nil {
			return nil, err
		}
		return trustOnFirstUse(path, managed)
	default:
		return nil, fmt.Errorf("unknown host key policy %q", policy)
	}
}

func knownHostsPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory for known_hosts: %w", err)
	}
	return filepath.Join(home, ".ssh", "known_hosts"), nil
}

func trustOnFirstUse(path string, managed bool) (ssh.HostKeyCallback, error) {
	base, baseErr := knownhosts.New(path)
	if baseErr != nil && !errors.Is(baseErr, os.ErrNotExist) {
		// A malformed known_hosts must not silently degrade into "trust everything".
		return nil, fmt.Errorf("read known_hosts %s: %w", path, baseErr)
	}

	return func(hostname string, remote net.Addr, key ssh.PublicKey) error {
		if base != nil {
			err := base(hostname, remote, key)
			if err == nil {
				return nil
			}
			var keyErr *knownhosts.KeyError
			if !errors.As(err, &keyErr) || len(keyErr.Want) > 0 {
				if !managed {
					// Known host, different key: refuse, exactly like strict mode.
					return err
				}
				// The key changed on an instance we created, which means it was rebuilt (the pod
				// restarted, or was replaced under the same name). Accept the new key — but only
				// if the stale lines were actually replaced, because a known_hosts edit that half
				// succeeded refuses every later connection with a much less obvious error.
				if rmErr := replaceKnownHost(path, hostname, key); rmErr != nil {
					return fmt.Errorf("%w (replacing the stale known_hosts line also failed: %v)", err, rmErr)
				}
				return nil
			}
		}
		return appendKnownHost(path, hostname, key)
	}, nil
}

// replaceKnownHost drops every known_hosts line naming hostname and writes the key now presented.
//
// This is the one place where a changed key is accepted, and it exists for one reason: byre
// creates its own sandbox pods, their names outlive their host keys, and accept-new's "a changed
// key is fatal" rule turns every pod restart into a profile-wide outage that no amount of
// reconnecting repairs. It is deliberately not applied to hosts the operator provisioned.
//
// The rewrite is atomic (temp file + rename) and read back, because a known_hosts that lost a line
// does not degrade to "trust anything" — it refuses every later connection (see trustOnFirstUse).
func replaceKnownHost(path, hostname string, key ssh.PublicKey) error {
	line := knownhosts.Line([]string{hostname}, key) + "\n"
	normalized := knownhosts.Normalize(hostname)

	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read known_hosts %s: %w", path, err)
	}

	var kept []string
	for _, l := range strings.Split(string(existing), "\n") {
		trimmed := strings.TrimSpace(l)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) == 0 {
			continue
		}
		// The first field is a comma-separated host list; any match means this line is the stale one.
		stale := false
		for _, h := range strings.Split(fields[0], ",") {
			if h == normalized || h == hostname {
				stale = true
				break
			}
		}
		if !stale {
			kept = append(kept, trimmed)
		}
	}
	kept = append(kept, strings.TrimSuffix(line, "\n"))
	out := strings.Join(kept, "\n") + "\n"

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	tmp, err := os.CreateTemp(dir, "known_hosts.*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file beside %s: %w", path, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod %s: %w", tmpName, err)
	}
	if _, err := tmp.WriteString(out); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", tmpName, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("flush %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}

	got, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("verify %s: %w", path, err)
	}
	if !strings.Contains(string(got), strings.TrimSuffix(line, "\n")) {
		return fmt.Errorf("known_hosts %s does not contain the key just written", path)
	}
	return nil
}

// appendKnownHost records a key for an unknown host and verifies the write landed.
//
// The read-back matters: a known_hosts that silently lost a line does not degrade to "trust anything",
// it refuses every later connection (see trustOnFirstUse). "The write returned no error" is not the
// same statement as "the line is on disk", and the second one is the only one worth acting on.
func appendKnownHost(path, hostname string, key ssh.PublicKey) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}
	line := knownhosts.Line([]string{hostname}, key) + "\n"

	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open known_hosts %s: %w", path, err)
	}
	defer f.Close()

	// Two connections can discover the same host at the same moment; without a lock their lines can
	// interleave into an unparsable file, which refuses every connection from then on.
	if err := lockFile(f); err != nil {
		return fmt.Errorf("lock known_hosts %s: %w", path, err)
	}
	defer func() { _ = unlockFile(f) }()

	if _, err := f.WriteString(line); err != nil {
		return fmt.Errorf("append known_hosts %s: %w", path, err)
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("flush known_hosts %s: %w", path, err)
	}

	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return fmt.Errorf("verify known_hosts %s: %w", path, err)
	}
	start := end - int64(len(line))
	if start < 0 {
		return fmt.Errorf("verify known_hosts %s: file is shorter than the line just written", path)
	}
	got := make([]byte, len(line))
	if _, err := f.ReadAt(got, start); err != nil {
		return fmt.Errorf("verify known_hosts %s: %w", path, err)
	}
	if string(got) != line {
		return fmt.Errorf("known_hosts %s does not contain the line that was just written", path)
	}
	return nil
}
