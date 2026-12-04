package lease

import (
	"context"
	"testing"
	"time"

	"github.com/xiyuera/byre/internal/backend"
)

// The defect these tests pin: the idle clock lived only in memory, and recovery initialised it to
// "now". On a gateway that redeploys more often than its ttl -- which is every gateway with a 24h ttl
// and a weekly release -- no lease ever reached the ttl, and an instance whose client had been gone
// for 4.5 days was still running. See the task that found it (t_a1c85966).

// reclaimedInstance is a backend instance shaped like something adopt will accept: it carries the
// identity annotation and everything Validate requires.
func reclaimedInstance(id, identity string, created time.Time) backend.Instance {
	return backend.Instance{
		ID:            id,
		Addr:          "127.0.0.1:22",
		User:          "sandbox",
		PrivateKey:    "/keys/pool",
		HostKeyPolicy: "accept-new",
		Annotations:   map[string]string{backend.LabelIdentity: identity},
		Created:       created,
	}
}

// TestRecoveryUsesThePersistedIdleClock is the core regression: a lease whose last connection was
// longer ago than ttl+grace is reaped immediately after a restart, instead of being granted a fresh
// ttl by the restart itself.
func TestRecoveryUsesThePersistedIdleClock(t *testing.T) {
	m, fb, c := newManager(t)
	store := &fakeStore{}
	now := c.now()

	fb.list = []backend.Instance{reclaimedInstance("lab-9", "id-a", now.Add(-48*time.Hour))}
	store.list = []StoredBinding{{
		Identity: "id-a",
		Backend:  "lab",
		Instance: "lab-9",
		LastSeen: now.Add(-2 * time.Hour), // ttl is 6m + 1m grace in newManager
	}}
	m.SetStore(store)

	if n, err := m.Recover(context.Background()); err != nil || n != 1 {
		t.Fatalf("Recover = %d, %v; want 1 adopted", n, err)
	}
	reaped, err := m.Reap(context.Background())
	if err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if reaped != 1 {
		t.Fatalf("Reap = %d, want 1: a lease idle for 2h must not get a new ttl from the restart", reaped)
	}
	if got := fb.Released(); len(got) != 1 || got[0] != "lab-9" {
		t.Fatalf("released = %v, want [lab-9]", got)
	}
	if _, deletes := store.snapshot(); len(deletes) != 1 || deletes[0] != "id-a" {
		t.Fatalf("store deletes = %v, want [id-a]", deletes)
	}
}

// TestRecoveryWithoutADurableClockStartsItNow covers the upgrade path: objects written before
// status.lastSeen existed have no clock at all. Reading that as "ancient" is wrong in the expensive
// direction -- the first sweep after an upgrade would delete sandboxes that were in use minutes
// earlier -- so the clock starts at adoption time, once per row, and the first sweep persists it.
func TestRecoveryWithoutADurableClockStartsItNow(t *testing.T) {
	m, fb, c := newManager(t)
	store := &fakeStore{}
	now := c.now()

	fb.list = []backend.Instance{reclaimedInstance("lab-9", "id-a", now.Add(-48*time.Hour))}
	store.list = []StoredBinding{{Identity: "id-a", Backend: "lab", Instance: "lab-9"}} // no LastSeen
	m.SetStore(store)

	if _, err := m.Recover(context.Background()); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	reaped, err := m.Reap(context.Background())
	if err != nil {
		t.Fatalf("Reap: %v", err)
	}
	if reaped != 0 {
		t.Fatalf("Reap = %d, want 0: an unknown clock must not be read as an old one", reaped)
	}
	if got := fb.Released(); len(got) != 0 {
		t.Fatalf("released = %v, want nothing: a 48h-old instance adopted without a clock is not evidence of idleness", got)
	}

	// The clock has to become durable on that same sweep, or the next restart repeats the guess.
	touches := store.snapshotTouches()
	if len(touches) != 1 {
		t.Fatalf("touches = %d, want 1: the sweep must persist the seeded clock", len(touches))
	}
	if !touches[0].at.Equal(now) {
		t.Fatalf("seeded clock = %v, want %v (adoption time)", touches[0].at, now)
	}
	if touches[0].identity != "id-a" {
		t.Fatalf("touched %q, want id-a", touches[0].identity)
	}

	// Half a ttl later the row is still live: the seeded clock is what the reaper measures against.
	c.advance(m.ttl / 2)
	if reaped, err := m.Reap(context.Background()); err != nil || reaped != 0 {
		t.Fatalf("Reap after ttl/2 = %d, %v; want 0, nil", reaped, err)
	}
}

// TestReapPersistsTheIdleClockOncePerInterval pins the write budget: the clock is persisted, but not
// once per connection and not once per sweep. A repeated sweep inside the interval must not write.
func TestReapPersistsTheIdleClockOncePerInterval(t *testing.T) {
	m, _, c := newManager(t)
	store := &fakeStore{}
	m.SetStore(store)

	if _, err := m.Acquire(context.Background(), "id-a", "lab"); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	m.ReleaseConn("id-a")

	if _, err := m.Reap(context.Background()); err != nil {
		t.Fatalf("Reap: %v", err)
	}
	touches := store.snapshotTouches()
	if len(touches) != 1 {
		t.Fatalf("touches = %d, want 1: the first sweep must record the clock", len(touches))
	}
	if touches[0].identity != "id-a" {
		t.Fatalf("touched %q, want id-a", touches[0].identity)
	}

	if _, err := m.Reap(context.Background()); err != nil {
		t.Fatalf("Reap again: %v", err)
	}
	if got := len(store.snapshotTouches()); got != 1 {
		t.Fatalf("touches = %d after a second sweep inside the interval, want 1", got)
	}

	// Move the clock past the interval and let one more connection close: the next sweep writes again.
	c.advance(m.touchEvery + time.Second)
	if _, err := m.Acquire(context.Background(), "id-a", "lab"); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	m.ReleaseConn("id-a")
	if _, err := m.Reap(context.Background()); err != nil {
		t.Fatalf("Reap after interval: %v", err)
	}
	if got := len(store.snapshotTouches()); got != 2 {
		t.Fatalf("touches = %d after the interval elapsed, want 2", got)
	}
}

// TestTouchFailureIsCountedAndRetried: a failed write must stay visible and must not advance the
// throttle, or one API blip would freeze the durable clock for the rest of the process's life.
func TestTouchFailureIsCountedAndRetried(t *testing.T) {
	m, _, _ := newManager(t)
	store := &fakeStore{touchErr: context.DeadlineExceeded}
	m.SetStore(store)

	if _, err := m.Acquire(context.Background(), "id-a", "lab"); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	m.ReleaseConn("id-a")
	if _, err := m.Reap(context.Background()); err == nil {
		t.Fatal("Reap returned nil, want the touch error")
	}
	if m.PersistErrors() == 0 {
		t.Fatal("PersistErrors = 0 after a failed touch")
	}

	// The store recovers; the same clock must be retried on the very next sweep.
	store.mu.Lock()
	store.touchErr = nil
	store.mu.Unlock()
	if _, err := m.Reap(context.Background()); err != nil {
		t.Fatalf("Reap after recovery: %v", err)
	}
	if got := len(store.snapshotTouches()); got != 1 {
		t.Fatalf("touches = %d, want 1 after the store recovered", got)
	}
}
