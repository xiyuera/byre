package crd

import (
	"context"
	"testing"
	"time"
)

// The idle clock used to be process-local, so a restart reset it to "now" and a lease whose client had
// been gone for days never expired. These tests pin the durable half: status.lastSeen is written,
// read back, and survives a phase transition.

func TestTouchWritesLastSeenWithoutLosingPhase(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	in := sample("SHA256:touch")
	if _, err := s.Put(ctx, in); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := s.SetPhase(ctx, in.Identity, PhaseLeased, "bound"); err != nil {
		t.Fatalf("SetPhase: %v", err)
	}

	at := time.Date(2026, 12, 2, 0, 30, 0, 0, time.UTC)
	if err := s.Touch(ctx, in.Identity, at); err != nil {
		t.Fatalf("Touch: %v", err)
	}

	back, err := s.Get(ctx, in.Identity)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !back.LastSeen.Equal(at) {
		t.Fatalf("LastSeen = %v, want %v", back.LastSeen, at)
	}
	if back.Phase != PhaseLeased {
		t.Fatalf("phase = %q after Touch, want %q (the clock must not clear the phase)", back.Phase, PhaseLeased)
	}
}

func TestSetPhaseKeepsLastSeen(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	in := sample("SHA256:phase")
	if _, err := s.Put(ctx, in); err != nil {
		t.Fatalf("Put: %v", err)
	}
	at := time.Date(2026, 12, 2, 0, 29, 0, 0, time.UTC)
	if err := s.Touch(ctx, in.Identity, at); err != nil {
		t.Fatalf("Touch: %v", err)
	}
	if err := s.SetPhase(ctx, in.Identity, PhaseDraining, "instance gone"); err != nil {
		t.Fatalf("SetPhase: %v", err)
	}

	back, err := s.Get(ctx, in.Identity)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !back.LastSeen.Equal(at) {
		t.Fatalf("LastSeen = %v after SetPhase, want %v (a draining transition must not erase the clock)",
			back.LastSeen, at)
	}
	if back.Phase != PhaseDraining {
		t.Fatalf("phase = %q, want %q", back.Phase, PhaseDraining)
	}
}

func TestTouchMissingIsNotFound(t *testing.T) {
	err := newStore(t).Touch(context.Background(), "SHA256:nobody", time.Now())
	if err == nil {
		t.Fatal("Touch on a missing binding returned nil, want ErrNotFound")
	}
	if !isNotFound(err) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// isNotFound keeps this test from importing errors just for one comparison.
func isNotFound(err error) bool { return err == ErrNotFound }
