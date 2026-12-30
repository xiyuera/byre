package sshfront

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"github.com/xiyuera/byre/internal/backend"
	"github.com/xiyuera/byre/internal/lease"
)

// signHostCertFile writes an OpenSSH host certificate for hostPub, signed by ca, in the
// authorized_keys format ssh-keygen produces (id_ed25519-cert.pub), and returns its path.
func signHostCertFile(t *testing.T, ca ssh.Signer, hostPub ssh.PublicKey, principals []string) string {
	t.Helper()
	now := time.Now()
	cert := &ssh.Certificate{
		Key:             hostPub,
		CertType:        ssh.HostCert,
		KeyId:           "byre-gateway",
		ValidPrincipals: principals,
		ValidAfter:      uint64(now.Add(-time.Hour).Unix()),
		ValidBefore:     uint64(now.Add(24 * time.Hour).Unix()),
	}
	if err := cert.SignCert(rand.Reader, ca); err != nil {
		t.Fatalf("sign cert: %v", err)
	}
	line := cert.Type() + " " + base64.StdEncoding.EncodeToString(cert.Marshal()) + " byre-gateway\n"
	path := filepath.Join(t.TempDir(), "id_ed25519-cert.pub")
	if err := os.WriteFile(path, []byte(line), 0o644); err != nil {
		t.Fatalf("write cert: %v", err)
	}
	return path
}

// newCertFront builds the front end over a static backend without serving it, so a test can ask
// New itself whether a certificate configuration is accepted. clientSigner may be nil; the
// identity allowed in is its fingerprint.
func newCertFront(t *testing.T, hostKeyPath, certPath string, clientSigner ssh.Signer) (*Server, error) {
	t.Helper()
	if clientSigner == nil {
		clientSigner = newSigner(t)
	}
	_, poolPriv := newKeyPair(t)
	poolKeyPath := writeKeyFile(t, poolPriv)
	endpoint := startFakeTarget(t, "cert-target")
	static, err := backend.NewStatic(backend.StaticConfig{
		Name:          "lab",
		Endpoints:     []string{endpoint},
		User:          "sandbox",
		PrivateKey:    poolKeyPath,
		HostKeyPolicy: "insecure", // the fake target's host key is generated per test
	})
	if err != nil {
		t.Fatalf("static backend: %v", err)
	}
	mgr, err := lease.New(360*time.Second, 60*time.Second, map[string]backend.Backend{"lab": static})
	if err != nil {
		t.Fatalf("lease manager: %v", err)
	}
	fp := Fingerprint(clientSigner.PublicKey())
	return New(Config{
		Listen:          "127.0.0.1:0",
		HostKeyPath:     hostKeyPath,
		HostKeyCertPath: certPath,
		Identities: map[string]Identity{
			fp: {Fingerprint: fp, Backend: "lab", Aliases: []string{"test"}},
		},
		Leases: mgr,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
}

// startCertGateway serves a front end whose host identity is the key at hostKeyPath and, when
// certPath is set, its certificate. The wiring otherwise mirrors startGatewayDial.
func startCertGateway(t *testing.T, hostKeyPath, certPath string, clientSigner ssh.Signer) *harness {
	t.Helper()
	srv, err := newCertFront(t, hostKeyPath, certPath, clientSigner)
	if err != nil {
		t.Fatalf("front end: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		cancel()
		_ = srv.Close()
	})
	go func() { _ = srv.Serve(ctx) }()
	deadline := time.Now().Add(3 * time.Second)
	for srv.Addr() == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if srv.Addr() == "" {
		t.Fatal("front end did not bind")
	}
	return &harness{addr: srv.Addr(), srv: srv, signer: clientSigner}
}

// dialWithCallback dials the gateway with a caller-supplied host key verifier and proves the
// session works, not merely the handshake.
func dialWithCallback(t *testing.T, h *harness, cb ssh.HostKeyCallback) {
	t.Helper()
	c, err := ssh.Dial("tcp", h.addr, &ssh.ClientConfig{
		User:            "client",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(h.signer)},
		HostKeyCallback: cb,
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial gateway: %v", err)
	}
	defer c.Close()
	if got := strings.TrimSpace(runCommand(t, c, "hostname")); got != "cert-target" {
		t.Fatalf("session reached %q, want cert-target", got)
	}
}

// certGatewayFixture generates a CA, a persisted host key and its certificate, and serves a front
// end that presents the certificate.
func certGatewayFixture(t *testing.T) (h *harness, ca ssh.Signer, hostKeyPath, certPath string) {
	t.Helper()
	ca = newSigner(t)
	hostKeyPath = filepath.Join(t.TempDir(), "id_ed25519")
	hostSigner, err := loadOrCreateHostKey(hostKeyPath)
	if err != nil {
		t.Fatalf("host key: %v", err)
	}
	certPath = signHostCertFile(t, ca, hostSigner.PublicKey(), []string{"127.0.0.1"})
	clientSigner, _ := newKeyPair(t)
	h = startCertGateway(t, hostKeyPath, certPath, clientSigner)
	return h, ca, hostKeyPath, certPath
}

// TestHostCertificateAcceptedByCAPinnedClient is the zero-touch promise: a client whose
// known_hosts carries only the @cert-authority line completes a handshake and a session against
// a gateway presenting a certificate. knownhosts.New wraps ssh.CertChecker, so this exercises the
// same CA-signature, principal and validity checks an OpenSSH client performs.
func TestHostCertificateAcceptedByCAPinnedClient(t *testing.T) {
	h, ca, _, _ := certGatewayFixture(t)

	khPath := filepath.Join(t.TempDir(), "known_hosts")
	caLine := "@cert-authority " + knownhosts.Line([]string{h.addr}, ca.PublicKey()) + "\n"
	if err := os.WriteFile(khPath, []byte(caLine), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}
	verify, err := knownhosts.New(khPath)
	if err != nil {
		t.Fatalf("knownhosts.New: %v", err)
	}
	dialWithCallback(t, h, verify)
}

// TestPlainKnownHostsEntryRefusesPresentedCertificate documents the cutover hazard the dual-trust
// window exists for: a client holding only the old plain key does NOT accept the certificate that
// key was signed into. This is why the CA line must be distributed while the server is still plain.
func TestPlainKnownHostsEntryRefusesPresentedCertificate(t *testing.T) {
	h, _, hostKeyPath, _ := certGatewayFixture(t)
	hostSigner, err := loadOrCreateHostKey(hostKeyPath)
	if err != nil {
		t.Fatalf("reload host key: %v", err)
	}

	khPath := filepath.Join(t.TempDir(), "known_hosts")
	plainLine := knownhosts.Line([]string{h.addr}, hostSigner.PublicKey()) + "\n"
	if err := os.WriteFile(khPath, []byte(plainLine), 0o600); err != nil {
		t.Fatalf("write known_hosts: %v", err)
	}
	verify, err := knownhosts.New(khPath)
	if err != nil {
		t.Fatalf("knownhosts.New: %v", err)
	}
	_, err = ssh.Dial("tcp", h.addr, &ssh.ClientConfig{
		User:            "client",
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(h.signer)},
		HostKeyCallback: verify,
		Timeout:         5 * time.Second,
	})
	if err == nil {
		t.Fatal("a plain known_hosts entry accepted a presented certificate; the documented cutover hazard is gone")
	}
}

// TestRotationWithSameCARequiresNoClientChange: a new host key re-signed by the same CA is accepted
// by the same CA pin. The client's trust anchor never moves, which is the whole point of the
// certificate: rotation is a re-sign, not a known_hosts cutover.
func TestRotationWithSameCARequiresNoClientChange(t *testing.T) {
	ca := newSigner(t)
	caPin := (&ssh.CertChecker{
		IsHostAuthority: func(auth ssh.PublicKey, _ string) bool {
			return bytes.Equal(auth.Marshal(), ca.PublicKey().Marshal())
		},
	}).CheckHostKey
	clientSigner, _ := newKeyPair(t)

	key1 := filepath.Join(t.TempDir(), "id_ed25519")
	s1, err := loadOrCreateHostKey(key1)
	if err != nil {
		t.Fatalf("first host key: %v", err)
	}
	cert1 := signHostCertFile(t, ca, s1.PublicKey(), []string{"127.0.0.1"})
	h1 := startCertGateway(t, key1, cert1, clientSigner)
	dialWithCallback(t, h1, caPin)

	// Rotate: a different key, a fresh certificate from the same CA, a restarted front end.
	key2 := filepath.Join(t.TempDir(), "id_ed25519")
	s2, err := loadOrCreateHostKey(key2)
	if err != nil {
		t.Fatalf("second host key: %v", err)
	}
	if bytes.Equal(s1.PublicKey().Marshal(), s2.PublicKey().Marshal()) {
		t.Fatal("rotation produced the same host key")
	}
	cert2 := signHostCertFile(t, ca, s2.PublicKey(), []string{"127.0.0.1"})
	h2 := startCertGateway(t, key2, cert2, clientSigner)
	dialWithCallback(t, h2, caPin) // the same callback, unchanged: no client-side cutover
}

// TestHostCertificateMismatchFailsStartup: a certificate for some other key must refuse startup
// with both fingerprints named, not present an identity the gateway cannot prove.
func TestHostCertificateMismatchFailsStartup(t *testing.T) {
	ca := newSigner(t)
	hostKeyPath := filepath.Join(t.TempDir(), "id_ed25519")
	if _, err := loadOrCreateHostKey(hostKeyPath); err != nil {
		t.Fatalf("host key: %v", err)
	}
	other := newSigner(t)
	certPath := signHostCertFile(t, ca, other.PublicKey(), []string{"127.0.0.1"})

	_, err := newCertFront(t, hostKeyPath, certPath, nil)
	if err == nil || !strings.Contains(err.Error(), "certifies") {
		t.Fatalf("New error = %v, want a certificate/host-key mismatch rejection", err)
	}
}

// TestHostCertificateBadFilesFailStartup covers the file-level failures: missing, unparsable, a
// plain public key, and a user certificate. Each is a configuration error, never a silent fallback
// to the plain key.
func TestHostCertificateBadFilesFailStartup(t *testing.T) {
	ca := newSigner(t)
	hostKeyPath := filepath.Join(t.TempDir(), "id_ed25519")
	hostSigner, err := loadOrCreateHostKey(hostKeyPath)
	if err != nil {
		t.Fatalf("host key: %v", err)
	}

	dir := t.TempDir()
	garbage := filepath.Join(dir, "garbage.pub")
	if err := os.WriteFile(garbage, []byte("not a certificate\n"), 0o644); err != nil {
		t.Fatalf("seed garbage: %v", err)
	}
	plain := filepath.Join(dir, "plain.pub")
	plainLine := hostSigner.PublicKey().Type() + " " + base64.StdEncoding.EncodeToString(hostSigner.PublicKey().Marshal()) + "\n"
	if err := os.WriteFile(plain, []byte(plainLine), 0o644); err != nil {
		t.Fatalf("seed plain key: %v", err)
	}
	userCert := &ssh.Certificate{
		Key:         hostSigner.PublicKey(),
		CertType:    ssh.UserCert,
		KeyId:       "not-a-host",
		ValidAfter:  uint64(time.Now().Add(-time.Hour).Unix()),
		ValidBefore: uint64(time.Now().Add(time.Hour).Unix()),
	}
	if err := userCert.SignCert(rand.Reader, ca); err != nil {
		t.Fatalf("sign user cert: %v", err)
	}
	userPath := filepath.Join(dir, "user-cert.pub")
	userLine := userCert.Type() + " " + base64.StdEncoding.EncodeToString(userCert.Marshal()) + "\n"
	if err := os.WriteFile(userPath, []byte(userLine), 0o644); err != nil {
		t.Fatalf("seed user cert: %v", err)
	}

	tests := []struct {
		name, certPath, want string
	}{
		{"missing", filepath.Join(dir, "absent-cert.pub"), "read certificate"},
		{"garbage", garbage, "parse certificate"},
		{"plain key", plain, "not a certificate"},
		{"user certificate", userPath, "user certificate"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := newCertFront(t, hostKeyPath, tc.certPath, nil)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("New error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}
