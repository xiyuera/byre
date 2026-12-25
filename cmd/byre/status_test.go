package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"

	"github.com/xiyuera/byre/internal/backend"
	"github.com/xiyuera/byre/internal/backend/backendtest"
	"github.com/xiyuera/byre/internal/lease"
	"github.com/xiyuera/byre/internal/lease/crd"
)

func statusTestMux(mgr *lease.Manager) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /status", statusHandler(mgr))
	return mux
}

// TestStatusHandlerDistinguishesClaimsAndEndpoints is the card's unit-test acceptance criterion:
// two fake backends — a claims-style Kubernetes driver and an endpoints-style static driver — each
// produce their own distinguishable rows through the same backend-agnostic JSON view.
func TestStatusHandlerDistinguishesClaimsAndEndpoints(t *testing.T) {
	ctx := context.Background()
	claimsDrv, _ := backendtest.NewClaimDriver(t, "claims-b", "ns")
	epDrv, err := backend.NewStatic(backend.StaticConfig{
		Name: "endpoints-b", Endpoints: []string{"10.10.0.11:2222", "10.10.0.12:2222"},
		User: "root", PrivateKey: "/keys/pool", HostKeyPolicy: "accept-new",
	})
	if err != nil {
		t.Fatalf("NewStatic: %v", err)
	}
	backends := map[string]backend.Backend{"claims-b": claimsDrv, "endpoints-b": epDrv}
	mgr, err := lease.New(360_000_000_000, 60_000_000_000, backends)
	if err != nil {
		t.Fatalf("lease.New: %v", err)
	}
	mgr.SetIdentityNames(map[string]string{
		"WcHWo47zy7eNKb8CgeTkYX4rjr4CoNcp+xtNo63NYRE": "eng",
		"MuyOj7oc1wM3poJ2nDYJ6vHvCU14erxfuAfKDCHiK4g": "ops",
	})

	if _, err := mgr.Acquire(ctx, "WcHWo47zy7eNKb8CgeTkYX4rjr4CoNcp+xtNo63NYRE", "claims-b"); err != nil {
		t.Fatalf("Acquire claims: %v", err)
	}
	if _, err := mgr.Acquire(ctx, "MuyOj7oc1wM3poJ2nDYJ6vHvCU14erxfuAfKDCHiK4g", "endpoints-b"); err != nil {
		t.Fatalf("Acquire endpoints: %v", err)
	}

	srv := httptest.NewServer(statusTestMux(mgr))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/status")
	if err != nil {
		t.Fatalf("GET /status: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("status=%d content-type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	var rep lease.StatusReport
	if err := json.NewDecoder(resp.Body).Decode(&rep); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if rep.LeaseCount != 2 || len(rep.Leases) != 2 {
		t.Fatalf("lease_count=%d rows=%d, want 2", rep.LeaseCount, len(rep.Leases))
	}
	if rep.TTLSeconds != 360 {
		t.Fatalf("ttl_seconds = %v, want 360", rep.TTLSeconds)
	}
	byBackend := map[string]lease.LeaseStatus{}
	for _, row := range rep.Leases {
		byBackend[row.Backend] = row
		if row.Address == "" || row.Instance == "" || row.Phase != "Leased" || row.State != "leased" {
			t.Fatalf("incomplete row: %+v", row)
		}
	}
	cl, ep := byBackend["claims-b"], byBackend["endpoints-b"]
	if cl.Instance == ep.Instance || cl.Name != "eng" || ep.Name != "ops" {
		t.Fatalf("rows not distinguishable: %+v", byBackend)
	}
	if !strings.HasPrefix(cl.Address, "sandbox-") || ep.Address != "10.10.0.11:2222" {
		t.Fatalf("backend-specific addresses missing: claims=%q ep=%q", cl.Address, ep.Address)
	}
	if len(rep.Backends) != 2 {
		t.Fatalf("backends summary = %+v", rep.Backends)
	}
	for _, b := range rep.Backends {
		if b.Instances == nil {
			t.Fatalf("instances must be populated for list-capable backends: %+v", b)
		}
	}
}

func TestStatusHandlerOnlyAllowsReadMethodsAndKeepsMemoryAndCRDStores(t *testing.T) {
	ctx := context.Background()
	emptyDrv, err := backend.NewStatic(backend.StaticConfig{
		Name: "empty", Endpoints: []string{"127.0.0.1:22022"}, User: "root", PrivateKey: "/keys/pool",
	})
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := lease.New(60_000_000_000, 10_000_000_000, map[string]backend.Backend{"empty": emptyDrv})
	if err != nil {
		t.Fatal(err)
	}

	// Memory store (no LeaseStore): empty table serialises as [] rather than null.
	srv := httptest.NewServer(statusTestMux(mgr))
	defer srv.Close()
	for _, method := range []string{http.MethodPost, http.MethodPut, http.MethodDelete, http.MethodPatch} {
		req, _ := http.NewRequestWithContext(ctx, method, srv.URL+"/status", nil)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", method, err)
		}
		r.Body.Close()
		if r.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("%s /status status = %d, want 405", method, r.StatusCode)
		}
	}
	r, err := http.Get(srv.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	json.NewDecoder(r.Body).Decode(&raw)
	r.Body.Close()
	if raw["leases"] == nil {
		t.Fatalf("leases must be an array, got %v", raw)
	}

	// CRD store: row written to ByreLease objects is served even though memory is empty.
	gvr := crd.GVR()
	st := crd.New(dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(),
		map[schema.GroupVersionResource]string{gvr: "ByreLeaseList"}), "ns")
	if _, err := st.Put(ctx, crd.Binding{
		Identity: "fp1234567890abcdef", Name: "ops", Backend: "endpoints",
		Instance: "10.1.0.1:22", Phase: crd.PhaseLeased,
	}); err != nil {
		t.Fatalf("Put: %v", err)
	}
	mgr.SetStore(lease.NewCRDStore(st))
	r2, err := http.Get(srv.URL + "/status")
	if err != nil {
		t.Fatal(err)
	}
	var rep lease.StatusReport
	json.NewDecoder(r2.Body).Decode(&rep)
	r2.Body.Close()
	if rep.LeaseCount != 1 || rep.Leases[0].Instance != "10.1.0.1:22" || rep.Leases[0].Name != "ops" {
		t.Fatalf("CRD store row missing from /status: %+v", rep)
	}
}
