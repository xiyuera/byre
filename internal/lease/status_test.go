package lease

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/xiyuera/byre/internal/backend"
	"github.com/xiyuera/byre/internal/lease/crd"
)

const statusTestFP = "WcHWo47zy7eNKb8CgeTkYX4rjr4CoNcp+xtNo63NYRE" // 43 chars, bare base64 body

func TestStatusMemoryStoreLeaseTable(t *testing.T) {
	ctx := context.Background()
	m, fb, clk := newManager(t)
	m.SetIdentityNames(map[string]string{statusTestFP: "eng"})
	fb.list = []backend.Instance{{ID: "lab-1", Addr: "127.0.0.1:22"}}

	if _, err := m.Acquire(ctx, statusTestFP, "lab"); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	m.ReleaseConn(statusTestFP) // refs back to 0, LastSeen = current clock
	clk.advance(30 * time.Second)

	rep := m.Status(ctx)
	if rep.LeaseCount != 1 || len(rep.Leases) != 1 {
		t.Fatalf("leases = %d (%d rows), want 1", rep.LeaseCount, len(rep.Leases))
	}
	row := rep.Leases[0]
	if row.Name != "eng" || row.Backend != "lab" || row.Instance != "lab-1" {
		t.Fatalf("row identity/backend/instance = %+v", row)
	}
	if row.Address != "127.0.0.1:22" {
		t.Fatalf("address = %q, want 127.0.0.1:22", row.Address)
	}
	if row.State != "leased" || row.Phase != "Leased" {
		t.Fatalf("state/phase = %q/%q, want leased/Leased", row.State, row.Phase)
	}
	if row.LastSeen == "" || row.IdleSeconds < 29.9 || row.IdleSeconds > 30.1 {
		t.Fatalf("lastSeen/idle = %q / %v, want clock lastSeen and ~30s idle", row.LastSeen, row.IdleSeconds)
	}
	if row.Expired || row.Refs != 0 {
		t.Fatalf("expired/refs = %v/%d, want false/0 at 30s idle", row.Expired, row.Refs)
	}
	if row.FingerprintPrefix != statusTestFP[:12] || row.Identity != "eng:"+statusTestFP[:12] {
		t.Fatalf("identity/prefix = %q / %q", row.Identity, row.FingerprintPrefix)
	}
	raw, err := json.Marshal(rep)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if strings.Contains(string(raw), statusTestFP) {
		t.Fatalf("full fingerprint leaked in JSON: %s", raw)
	}

	// Reaper horizon is ttl+grace (360+60 = 420s), and expiry must not mutate TTL or reap anything.
	clk.advance(400 * time.Second) // 430s idle
	rep = m.Status(ctx)
	if !rep.Leases[0].Expired {
		t.Fatalf("lease idle 430s with ttl+grace 420s must be expired: %+v", rep.Leases[0])
	}
}

func TestStatusCRDStoreOnFollowerWithoutMemoryRows(t *testing.T) {
	ctx := context.Background()
	gvr := crd.GVR()
	scheme := runtime.NewScheme()
	st := crd.New(dynamicfake.NewSimpleDynamicClientWithCustomListKinds(scheme,
		map[schema.GroupVersionResource]string{gvr: "ByreLeaseList"}), "hermes")
	if _, err := st.Put(ctx, crd.Binding{
		Identity: statusTestFP, Name: "eng", Backend: "sandbox",
		Instance: "byre-0332de39", InstanceUID: "uid-1",
	}); err != nil {
		t.Fatalf("crd Put: %v", err)
	}
	seen := time.Date(2026, 12, 25, 17, 15, 33, 0, time.UTC)
	if err := st.Touch(ctx, statusTestFP, seen); err != nil {
		t.Fatalf("crd Touch: %v", err)
	}

	fb := &fakeBackend{name: "sandbox", list: []backend.Instance{{
		ID: "byre-0332de39", UID: "uid-1", Addr: "sandbox-cthkq.hermes.svc:22",
	}}}
	// A follower never ran Recover: its in-memory table is empty, but the CRD store has the lease.
	m, err := New(360*time.Second, 60*time.Second, map[string]backend.Backend{"sandbox": fb})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.SetStore(NewCRDStore(st))
	m.SetClock(func() time.Time { return seen.Add(65 * time.Second) })

	rep := m.Status(ctx)
	if rep.StoreError != "" || len(rep.Leases) != 1 {
		t.Fatalf("store_error=%q rows=%d, want one lease from crd store", rep.StoreError, len(rep.Leases))
	}
	r := rep.Leases[0]
	if r.Instance != "byre-0332de39" || r.InstanceUID != "uid-1" ||
		r.Address != "sandbox-cthkq.hermes.svc:22" || r.Name != "eng" {
		t.Fatalf("unexpected CRD row: %+v", r)
	}
	if r.Phase != "Leased" || r.LastSeen != seen.Format(time.RFC3339) || r.IdleSeconds != 65 {
		t.Fatalf("phase/lastSeen/idle mismatch: %+v", r)
	}
	if len(rep.Backends) != 1 || rep.Backends[0].Name != "sandbox" ||
		rep.Backends[0].Instances == nil || *rep.Backends[0].Instances != 1 {
		t.Fatalf("backend inventory missing: %+v", rep.Backends)
	}
}

func TestStatusMergesStoreWithFresherMemoryAndPoolCounts(t *testing.T) {
	ctx := context.Background()
	m, fb, clk := newManager(t)
	st := &fakeStore{list: []StoredBinding{
		{Identity: "id-eng", Name: "eng", Backend: "lab", Instance: "lab-1", LastSeen: clk.now().Add(-10 * time.Minute), Phase: "Leased"},
	}}
	m.SetStore(st)
	fb.list = []backend.Instance{{ID: "lab-1", Addr: "10.0.0.5:22"}}
	if _, err := m.Acquire(ctx, "id-eng", "lab"); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	// Keep the same instance ID so memory and store refer to one row, then advance the idle clock.
	clk.advance(15 * time.Second)
	m.KeepAlive("id-eng")
	m.SetPool("lab", 2, fb)
	if err := m.Warm(ctx); err != nil {
		t.Fatalf("Warm: %v", err)
	}

	rep := m.Status(ctx)
	if len(rep.Leases) != 1 {
		t.Fatalf("memory and store rows for one identity must merge, got %+v", rep.Leases)
	}
	r := rep.Leases[0]
	if r.Refs != 1 || r.IdleSeconds > 16 {
		t.Fatalf("fresher in-memory LastSeen/refs must win: %+v", r)
	}
	if r.Address != "10.0.0.5:22" {
		t.Fatalf("address from backend List missing: %+v", r)
	}
	b := rep.Backends[0]
	if b.PoolTarget != 2 || b.WarmPool != 2 {
		t.Fatalf("warm pool counts = %+v, want target=2 warm=2", b)
	}
}

func TestStatusReportsStoreAndListErrorsWithoutPanicking(t *testing.T) {
	ctx := context.Background()
	m, fb, _ := newManager(t)
	m.SetStore(&fakeStore{listErr: errors.New("byreleases forbidden")})
	fb.listErr = errors.New("claims forbidden")
	if _, err := m.Acquire(ctx, "id-a", "lab"); err != nil {
		t.Fatalf("Acquire: %v", err)
	}
	rep := m.Status(ctx)
	if !strings.Contains(rep.StoreError, "byreleases forbidden") {
		t.Fatalf("StoreError = %q", rep.StoreError)
	}
	if len(rep.Leases) != 1 {
		t.Fatalf("in-memory lease must survive a store outage: %+v", rep)
	}
	b := rep.Backends[0]
	if b.Instances != nil || !strings.Contains(b.Error, "claims forbidden") {
		t.Fatalf("backend list error not reported: %+v", b)
	}
}
