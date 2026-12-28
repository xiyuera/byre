package main

import (
	"fmt"
	"testing"
	"time"
)

func TestIdempotencyCacheReplayConflictTTLAndBound(t *testing.T) {
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	c := newIdempotencyCache()
	c.now = func() time.Time { return now }

	_, state, _ := c.begin("key-1234567890", "fp-a")
	if state != idemNew {
		t.Fatalf("first begin state=%v, want idemNew", state)
	}
	// A concurrent caller with the same key and body waits on the same in-flight record.
	_, state2, wait := c.begin("key-1234567890", "fp-a")
	if state2 != idemInFlight || wait == nil {
		t.Fatalf("concurrent begin state=%v", state2)
	}
	want := idemResult{status: 202, body: map[string]any{"operation_id": "op_1"}}
	c.complete("key-1234567890", want)
	select {
	case <-wait:
	case <-time.After(time.Second):
		t.Fatal("waiters were not released after complete")
	}
	got, state, _ := c.begin("key-1234567890", "fp-a")
	if state != idemReplay || got.status != 202 {
		t.Fatalf("replay = %+v state=%v", got, state)
	}
	if _, state, _ := c.begin("key-1234567890", "fp-other"); state != idemConflict {
		t.Fatalf("different body with same key state=%v, want idemConflict", state)
	}

	now = now.Add(61 * time.Minute)
	if _, state, _ := c.begin("key-1234567890", "fp-a"); state != idemNew {
		t.Fatalf("expired entry must be treated as new, state=%v", state)
	}

	for i := 0; i < 300; i++ {
		k := fmt.Sprintf("cache-key-%04d-abcdefghijkl", i)
		c.begin(k, k)
		c.complete(k, idemResult{status: 200})
	}
	c.mu.Lock()
	n := len(c.entries)
	c.mu.Unlock()
	if n > 256 {
		t.Fatalf("idempotency cache size = %d, want <= 256", n)
	}
}

func TestOperationRegistryTTLAndBound(t *testing.T) {
	now := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	r := newOperationRegistry()
	r.now = func() time.Time { return now }
	op := r.create("release", map[string]string{"identity": "team:abc"})
	r.start(op.OperationID)
	now = now.Add(time.Minute)
	r.finish(op.OperationID, map[string]any{"lease_removed": true}, nil)
	got, ok := r.get(op.OperationID)
	if !ok || got.Status != "succeeded" || got.FinishedAt == nil {
		t.Fatalf("completed op = %+v ok=%v", got, ok)
	}
	now = now.Add(61 * time.Minute)
	if _, ok := r.get(op.OperationID); ok {
		t.Fatal("operation older than 1h was not expired")
	}
	for i := 0; i < 300; i++ {
		r.create("release", map[string]string{"identity": fmt.Sprintf("i-%d", i)})
	}
	r.mu.Lock()
	n := len(r.ops)
	r.mu.Unlock()
	if n > 256 {
		t.Fatalf("operation store size = %d, want <= 256", n)
	}
}
