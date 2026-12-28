package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xiyuera/byre/internal/backend"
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
	op, err := r.create("release", map[string]string{"identity": "team:abc"})
	if err != nil {
		t.Fatal(err)
	}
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
		op, err := r.create("release", map[string]string{"identity": fmt.Sprintf("i-%d", i)})
		if err != nil {
			t.Fatalf("create %d with completed history should evict LRU finished: %v", i, err)
		}
		r.finish(op.OperationID, map[string]any{"ok": true}, nil)
	}
	r.mu.Lock()
	n := len(r.ops)
	r.mu.Unlock()
	if n > 256 {
		t.Fatalf("operation store size = %d, want <= 256", n)
	}
}

func TestIdempotencyCacheNeverEvictsInFlightAndSignalsBusyWhenFull(t *testing.T) {
	c := newIdempotencyCache()
	inKey := "inflight-oldest-key-0001"
	if _, state, _ := c.begin(inKey, "fp-in"); state != idemNew {
		t.Fatalf("initial begin = %v, want idemNew", state)
	}
	for i := 0; i < 255; i++ {
		k := fmt.Sprintf("completed-key-%03d-abcdefgh", i)
		if _, state, _ := c.begin(k, k); state != idemNew {
			t.Fatalf("completed setup begin %d = %v", i, state)
		}
		c.complete(k, idemResult{status: 200, body: map[string]any{"n": i}})
	}

	// Oldest entry is in-flight; the 257th key may evict an LRU *completed* entry, never the in-flight one.
	if _, state, _ := c.begin("overflow-key-0001-abcdefgh", "fp-overflow"); state != idemNew {
		t.Fatalf("overflow begin with 255 completed slots available = %v, want idemNew", state)
	}
	if _, state, wait := c.begin(inKey, "fp-in"); state != idemInFlight || wait == nil {
		t.Fatalf("in-flight slot was evicted or replaced: state=%v, want idemInFlight", state)
	}
	wantOriginal := idemResult{status: 202, body: map[string]any{"operation_id": "op_original"}}
	c.complete(inKey, wantOriginal)
	got, state, _ := c.begin(inKey, "fp-in")
	if state != idemReplay || got.status != wantOriginal.status {
		t.Fatalf("same-key replay after capacity pressure = %+v state=%v, want original replay", got, state)
	}

	// All 256 slots in-flight: refuse new work with idemBusy instead of evicting any active key.
	c2 := newIdempotencyCache()
	for i := 0; i < adminCacheLimit; i++ {
		k := fmt.Sprintf("active-only-key-%03d-abcdef", i)
		if _, state, _ := c2.begin(k, k); state != idemNew {
			t.Fatalf("active slot %d = %v", i, state)
		}
	}
	if _, state, _ := c2.begin("one-key-too-many-0001-abcdef", "fp"); state != idemBusy {
		t.Fatalf("257th in-flight begin state = %v, want idemBusy", state)
	}
}

func TestRunIdempotentFullInFlightCacheReturns503RetryableWithoutExecuting(t *testing.T) {
	svc := &adminService{idem: newIdempotencyCache()}
	for i := 0; i < adminCacheLimit; i++ {
		k := fmt.Sprintf("http-inflight-key-%03d-abcd", i)
		svc.idem.begin(k, k)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/leases/renew", nil)
	req.Header.Set("Idempotency-Key", "brand-new-http-key-0001")
	rec := httptest.NewRecorder()
	var called atomic.Int32
	svc.runIdempotent(req, rec, "renew", []byte(`{}`), func() (int, any, *apiErrorSpec) {
		called.Add(1)
		return 200, map[string]any{}, nil
	})
	body := decodeRec(t, rec)
	errObj, _ := body["error"].(map[string]any)
	if rec.Code != http.StatusServiceUnavailable || errObj["code"] != "capacity_exhausted" || errObj["retryable"] != true || called.Load() != 0 {
		t.Fatalf("full in-flight HTTP idempotency response = %d %s, produce called %d times", rec.Code, rec.Body.String(), called.Load())
	}
}

func TestOperationRegistryNeverEvictsActiveAndPollableUntilDone(t *testing.T) {
	drv := &adminTestBackend{name: "sandbox"}
	mgr := newAdminTestManager(t, drv)
	svc := newAdminService(adminConfig{Token: testAdminToken, Manager: mgr, Backends: map[string]backend.Backend{"sandbox": drv}})
	mux := testMuxForAdmin(t, svc, mgr, map[string]backend.Backend{"sandbox": drv}, nil)
	r := svc.ops

	ids := make([]string, 0, adminCacheLimit)
	for i := 0; i < adminCacheLimit; i++ {
		op, err := r.create("release", map[string]string{"identity": fmt.Sprintf("active:%d", i)})
		if err != nil {
			t.Fatalf("create active op %d: %v", i, err)
		}
		if i%2 == 1 {
			r.start(op.OperationID)
		}
		ids = append(ids, op.OperationID)
	}

	// Over-subscription while all 256 are queued/running is refused; active IDs remain pollable (HTTP 200).
	for i := 0; i < 10; i++ {
		if _, err := r.create("release", map[string]string{"identity": "extra"}); err == nil {
			t.Fatal("create succeeded when 256 operations were all active")
		}
	}
	for i, id := range ids {
		rec := adminRequest(mux, http.MethodGet, "/api/v1/admin/operations/"+id, nil, testAdminToken, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET active op %d (%s) = %d %s, want 200", i, id, rec.Code, rec.Body.String())
		}
	}

	// Finish 200; 100 new finished operations may evict finished LRU entries, never the 56 still active.
	for _, id := range ids[:200] {
		r.finish(id, map[string]any{"ok": true}, nil)
	}
	for i := 0; i < 100; i++ {
		op, err := r.create("release", map[string]string{"identity": fmt.Sprintf("next:%d", i)})
		if err != nil {
			t.Fatalf("create with finished LRU headroom failed at %d: %v", i, err)
		}
		r.finish(op.OperationID, map[string]any{"ok": true}, nil)
	}
	for _, id := range ids[200:] {
		if rec := adminRequest(mux, http.MethodGet, "/api/v1/admin/operations/"+id, nil, testAdminToken, "", ""); rec.Code != http.StatusOK {
			t.Fatalf("still-active op %s after LRU churn = %d, want 200", id, rec.Code)
		}
	}
	// Oldest finished operations were evicted in FIFO/LRU order once capacity was reused.
	if _, ok := r.get(ids[0]); ok {
		t.Fatalf("oldest finished operation %s was not evicted by finished LRU pressure", ids[0])
	}
}

func TestAdminAsyncWriteReturns503CapacityExhaustedWhenAllOperationsActive(t *testing.T) {
	drv := &adminTestBackend{name: "sandbox"}
	mgr := newAdminTestManager(t, drv)
	if _, err := mgr.Acquire(context.Background(), "capacityfp012345678901234567890", "sandbox"); err != nil {
		t.Fatal(err)
	}
	svc := newAdminService(adminConfig{Token: testAdminToken, Manager: mgr, Backends: map[string]backend.Backend{"sandbox": drv}})
	mux := testMuxForAdmin(t, svc, mgr, map[string]backend.Backend{"sandbox": drv}, nil)
	for i := 0; i < adminCacheLimit; i++ {
		if _, err := svc.ops.create("release", map[string]string{"identity": "active"}); err != nil {
			t.Fatal(err)
		}
	}
	row := testStatusRow(t, mgr, 0)
	body := []byte(fmt.Sprintf(`{"identity":%q,"expected_revision":%q,"confirmation":%q,"force":true}`, row.Identity, row.Revision, row.Identity))
	rec := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/release", body, testAdminToken, "capacity-release-key-0001", "")
	errObj, _ := decodeRec(t, rec)["error"].(map[string]any)
	if rec.Code != http.StatusServiceUnavailable || errObj["code"] != "capacity_exhausted" || errObj["retryable"] != true {
		t.Fatalf("capacity-full release response = %d %s", rec.Code, rec.Body.String())
	}
	if mgr.Lookup("capacityfp012345678901234567890") == nil {
		t.Fatal("capacity-rejected release still executed the write")
	}
}
