package config

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// genHostKeyFile writes a fresh ed25519 host key in the OpenSSH PEM format the gateway persists,
// and returns its path and signer.
func genHostKeyFile(t *testing.T) (string, ssh.Signer) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "byre-host")
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	pemBytes := pem.EncodeToMemory(block)
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pemBytes, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}
	signer, err := ssh.ParsePrivateKey(pemBytes)
	if err != nil {
		t.Fatalf("parse key: %v", err)
	}
	return path, signer
}

// signCertFile writes a certificate for pub signed by a fresh CA, in the authorized_keys format
// ssh-keygen -s produces, and returns its path.
func signCertFile(t *testing.T, pub ssh.PublicKey, certType uint32) string {
	t.Helper()
	_, caPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate CA: %v", err)
	}
	ca, err := ssh.NewSignerFromKey(caPriv)
	if err != nil {
		t.Fatalf("CA signer: %v", err)
	}
	now := time.Now()
	cert := &ssh.Certificate{
		Key:             pub,
		CertType:        certType,
		KeyId:           "byre-gateway",
		ValidPrincipals: []string{"gateway.example"},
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

// TestHostKeyCertValid: a certificate certifying exactly the configured host key passes Validate,
// which is what -check-config runs before a rollout.
func TestHostKeyCertValid(t *testing.T) {
	keyPath, signer := genHostKeyFile(t)
	certPath := signCertFile(t, signer.PublicKey(), ssh.HostCert)
	c := baseConfig(t)
	c.HostKey = keyPath
	c.HostKeyCert = certPath
	c.ApplyDefaults()
	if err := c.Validate(); err != nil {
		t.Fatalf("valid certificate rejected: %v", err)
	}
}

// TestHostKeyCertLoadsFromYAML: the yaml key is host_key_cert and reaches Validate through Load.
func TestHostKeyCertLoadsFromYAML(t *testing.T) {
	keyPath, signer := genHostKeyFile(t)
	certPath := signCertFile(t, signer.PublicKey(), ssh.HostCert)
	body := fmt.Sprintf(`
host_key: %s
host_key_cert: %s
backends:
  - name: s
    provision: endpoints
    endpoints: ["192.0.2.1:22"]
    ssh: {port: 22, user: u, private_key: /k}
identities:
  - fingerprint: "%s"
    backend: s
`, keyPath, certPath, goodFP)
	cfg, err := Load(writeTemp(t, body))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.HostKeyCert != certPath {
		t.Fatalf("host_key_cert = %q, want %q", cfg.HostKeyCert, certPath)
	}
}

func TestHostKeyCertRequiresHostKey(t *testing.T) {
	_, signer := genHostKeyFile(t)
	certPath := signCertFile(t, signer.PublicKey(), ssh.HostCert)
	c := baseConfig(t)
	c.HostKey = ""
	c.AllowEphemeralHostKey = true
	c.HostKeyCert = certPath
	c.ApplyDefaults()
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "host_key_cert requires host_key") {
		t.Fatalf("Validate error = %v, want host_key_cert to require host_key", err)
	}
}

func TestHostKeyCertMissingFileFails(t *testing.T) {
	keyPath, _ := genHostKeyFile(t)
	c := baseConfig(t)
	c.HostKey = keyPath
	c.HostKeyCert = filepath.Join(t.TempDir(), "absent-cert.pub")
	c.ApplyDefaults()
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "host_key_cert:") || !strings.Contains(err.Error(), "read certificate") {
		t.Fatalf("Validate error = %v, want a missing-certificate rejection", err)
	}
}

func TestHostKeyCertGarbageFails(t *testing.T) {
	keyPath, _ := genHostKeyFile(t)
	certPath := filepath.Join(t.TempDir(), "garbage.pub")
	if err := os.WriteFile(certPath, []byte("not a certificate\n"), 0o644); err != nil {
		t.Fatalf("seed: %v", err)
	}
	c := baseConfig(t)
	c.HostKey = keyPath
	c.HostKeyCert = certPath
	c.ApplyDefaults()
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "parse certificate") {
		t.Fatalf("Validate error = %v, want a parse rejection", err)
	}
}

func TestHostKeyCertMismatchFails(t *testing.T) {
	keyPath, _ := genHostKeyFile(t)
	_, other := genHostKeyFile(t)
	certPath := signCertFile(t, other.PublicKey(), ssh.HostCert) // certifies a different key
	c := baseConfig(t)
	c.HostKey = keyPath
	c.HostKeyCert = certPath
	c.ApplyDefaults()
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "certifies") {
		t.Fatalf("Validate error = %v, want a certificate/host-key mismatch rejection", err)
	}
}

func TestHostKeyCertUserCertFails(t *testing.T) {
	keyPath, signer := genHostKeyFile(t)
	certPath := signCertFile(t, signer.PublicKey(), ssh.UserCert)
	c := baseConfig(t)
	c.HostKey = keyPath
	c.HostKeyCert = certPath
	c.ApplyDefaults()
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "user certificate") {
		t.Fatalf("Validate error = %v, want a user-certificate rejection", err)
	}
}

// TestHostKeyCertNeedsExistingHostKey: a certificate cannot certify a key that has not been
// generated yet. The first start would create a fresh key and refuse the mismatch anyway, so
// -check-config says it before the rollout.
func TestHostKeyCertNeedsExistingHostKey(t *testing.T) {
	_, signer := genHostKeyFile(t)
	certPath := signCertFile(t, signer.PublicKey(), ssh.HostCert)
	c := baseConfig(t) // HostKey points at a not-yet-existing file in a writable temp dir
	c.HostKeyCert = certPath
	c.ApplyDefaults()
	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "start the gateway once") {
		t.Fatalf("Validate error = %v, want a missing-host-key rejection naming the remedy", err)
	}
}
