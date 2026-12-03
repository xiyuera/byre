package sshfront

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// genPublicKey returns a fresh ed25519 public key, standing in for a host key.
func genPublicKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	return signer.PublicKey()
}

// hostKeyChangedOnAManagedInstanceIsAccepted is the regression for the sandbox-restart outage.
//
// byre creates its own sandbox pods. Their names outlive their host keys: a restarted or replaced
// pod presents a new key under the same name. `accept-new` treats that exactly like strict mode —
// it refuses — so every restart locked the affected profile out of its terminal until someone
// cleared known_hosts by hand (2026-12-03: designer was down from 14:24 until ~14:40).
//
// The fix is scoped: only an instance the caller manages rotates. Everything an operator
// provisioned by hand must still refuse, because there a changed key is the attack known_hosts
// exists to catch.
func TestHostKeyChangedOnAManagedInstanceIsAccepted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "known_hosts")

	const host = "sandbox-vgtv5.hermes.svc.cluster.local:22"
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 22}

	oldKey := genPublicKey(t)
	newKey := genPublicKey(t)

	// The pod that used to run under this name.
	if err := appendKnownHost(path, host, oldKey); err != nil {
		t.Fatalf("seed known_hosts: %v", err)
	}

	// Baseline: an unmanaged instance must still refuse a changed key. If this ever passes, the
	// fix has quietly turned accept-new into "trust anything" and the whole point is gone.
	unmanaged, err := trustOnFirstUse(path, false)
	if err != nil {
		t.Fatalf("callback (unmanaged): %v", err)
	}
	if err := unmanaged(host, remote, newKey); err == nil {
		t.Fatal("unmanaged instance accepted a changed host key; that must stay a hard failure")
	}

	// The managed path: same inputs, key rotation is a rebuild.
	managed, err := trustOnFirstUse(path, true)
	if err != nil {
		t.Fatalf("callback (managed): %v", err)
	}
	if err := managed(host, remote, newKey); err != nil {
		t.Fatalf("managed instance refused its own new host key: %v", err)
	}

	// The stale line must be gone, not merely shadowed by a newer one: two entries for one host
	// make knownhosts reject the connection outright on some Go versions.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read known_hosts: %v", err)
	}
	content := string(data)
	oldLine := knownhosts.Line([]string{host}, oldKey)
	newLine := knownhosts.Line([]string{host}, newKey)
	if strings.Contains(content, oldLine) {
		t.Errorf("stale line for the replaced key survived the rotation:\n%s", content)
	}
	if !strings.Contains(content, newLine) {
		t.Errorf("new key was not written to known_hosts:\n%s", content)
	}

	// And a fresh strict verifier must accept the connection afterwards — this is the state the
	// next connection will actually see.
	base, err := knownhosts.New(path)
	if err != nil {
		t.Fatalf("knownhosts.New after rotation: %v", err)
	}
	if err := base(host, remote, newKey); err != nil {
		t.Fatalf("known_hosts still rejects the key that was just accepted: %v", err)
	}

	// The rotated entry must verify on the *next* connection through the managed path too, i.e.
	// the fix leaves the file in a state that needs no further repair.
	again, err := trustOnFirstUse(path, true)
	if err != nil {
		t.Fatalf("callback (managed, second time): %v", err)
	}
	if err := again(host, remote, newKey); err != nil {
		t.Fatalf("second connection with the rotated key failed: %v", err)
	}
}

// The rotation must touch only the host whose key changed. A known_hosts that loses unrelated
// lines locks out every *other* profile, which is a worse outage than the one being fixed.
func TestHostKeyRotationLeavesOtherHostsAlone(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "known_hosts")

	const changing = "sandbox-aaaaa.hermes.svc.cluster.local:22"
	const bystander = "sandbox-bbbbb.hermes.svc.cluster.local:22"
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 22}

	oldKey := genPublicKey(t)
	newKey := genPublicKey(t)
	otherKey := genPublicKey(t)

	if err := appendKnownHost(path, changing, oldKey); err != nil {
		t.Fatalf("seed changing host: %v", err)
	}
	if err := appendKnownHost(path, bystander, otherKey); err != nil {
		t.Fatalf("seed bystander host: %v", err)
	}

	managed, err := trustOnFirstUse(path, true)
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	if err := managed(changing, remote, newKey); err != nil {
		t.Fatalf("rotation failed: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read known_hosts: %v", err)
	}
	if !strings.Contains(string(data), knownhosts.Line([]string{bystander}, otherKey)) {
		t.Errorf("rotation dropped an unrelated host:\n%s", data)
	}

	// The bystander must still verify with its original key.
	base, err := knownhosts.New(path)
	if err != nil {
		t.Fatalf("knownhosts.New: %v", err)
	}
	if err := base(bystander, remote, otherKey); err != nil {
		t.Fatalf("unrelated host no longer verifies: %v", err)
	}
}
