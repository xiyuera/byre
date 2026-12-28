package sshfront

import (
	"net"
	"testing"
	"time"
)

func TestCloseIdentityClosesOnlyMatchingConnections(t *testing.T) {
	s := &Server{}
	a1, a2 := net.Pipe()
	b1, b2 := net.Pipe()
	defer a2.Close()
	defer b2.Close()

	s.track(a1)
	s.track(b1)
	s.mu.Lock()
	s.identities[a1] = "full-fingerprint-A"
	s.identities[b1] = "full-fingerprint-B"
	s.mu.Unlock()

	_ = a1.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	closed := make(chan error, 1)
	go func() { _, err := a1.Read(make([]byte, 1)); closed <- err }()

	if n := s.CloseIdentity("full-fingerprint-A"); n != 1 {
		t.Fatalf("CloseIdentity closed %d connections, want 1", n)
	}
	if err := <-closed; err == nil {
		t.Fatal("matching connection was not closed")
	}
	if err := b1.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if _, err := b1.Read(make([]byte, 1)); err == nil {
		t.Fatal("non-matching connection was closed")
	}
}
