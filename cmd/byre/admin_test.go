package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/xiyuera/byre/internal/backend"
	"github.com/xiyuera/byre/internal/leader"
	"github.com/xiyuera/byre/internal/lease"
)

const testAdminToken = "0123456789abcdef0123456789abcdef" // 32 bytes

type adminTestBackend struct {
	name string
	mu   sync.Mutex
	seq  int
	list []backend.Instance

	relMu      sync.Mutex
	released   []string
	releaseErr error
	onRelease  func(string)
}

func (d *adminTestBackend) Name() string { return d.name }
func (d *adminTestBackend) Acquire(_ context.Context, id string) (backend.Instance, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.seq++
	in := backend.Instance{ID: fmt.Sprintf("%s-%d", d.name, d.seq), UID: fmt.Sprintf("uid-%d", d.seq), Addr: "127.0.0.1:22", User: "root", PrivateKey: "/keys/pool", HostKeyPolicy: "accept-new", Annotations: map[string]string{"identity": id}}
	d.list = append(d.list, in)
	return in, nil
}
func (d *adminTestBackend) Create(ctx context.Context) (backend.Instance, error) {
	return d.Acquire(ctx, "")
}
func (d *adminTestBackend) Release(_ context.Context, in backend.Instance) error {
	d.relMu.Lock()
	d.released = append(d.released, in.ID)
	err := d.releaseErr
	d.relMu.Unlock()
	if d.onRelease != nil {
		d.onRelease(in.ID)
	}
	return err
}
func (d *adminTestBackend) List(context.Context) ([]backend.Instance, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]backend.Instance(nil), d.list...), nil
}
func (d *adminTestBackend) Adopt(context.Context, []backend.Instance) error { return nil }
func (d *adminTestBackend) releasedCount() int {
	d.relMu.Lock()
	defer d.relMu.Unlock()
	return len(d.released)
}

func newAdminTestManager(t *testing.T, drv backend.Backend) *lease.Manager {
	t.Helper()
	m, err := lease.New(time.Hour, 2*time.Minute, map[string]backend.Backend{drv.Name(): drv})
	if err != nil {
		t.Fatal(err)
	}
	if p, ok := drv.(lease.Pooler); ok {
		m.SetPool(drv.Name(), 0, p)
	}
	return m
}

func testStatusRow(t *testing.T, m *lease.Manager, index int) lease.LeaseStatus {
	t.Helper()
	rep := m.Status(context.Background())
	if index >= len(rep.Leases) {
		t.Fatalf("status rows = %d, need index %d", len(rep.Leases), index)
	}
	return rep.Leases[index]
}

func testMuxForAdmin(t *testing.T, svc *adminService, mgr *lease.Manager, backends map[string]backend.Backend, drain *drainController) *http.ServeMux {
	t.Helper()
	front := &drainFakeFront{}
	var shutting atomic.Bool
	return newHealthMux(mgr, backends, front, nil, &shutting, drain, svc)
}

func adminRequest(h http.Handler, method, path string, body []byte, token, key, origin string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if origin != "" {
		req.Header.Set("Origin", origin)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func decodeRec(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("non-JSON response %d %q: %v", rec.Code, rec.Body.String(), err)
	}
	return m
}

func errorCode(rec *httptest.ResponseRecorder) string {
	var env struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &env)
	return env.Error.Code
}

func waitAdminOperation(t *testing.T, h http.Handler, id string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		rec := adminRequest(h, http.MethodGet, "/api/v1/admin/operations/"+id, nil, testAdminToken, "", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET operation status=%d body=%s", rec.Code, rec.Body.String())
		}
		body := decodeRec(t, rec)
		st, _ := body["status"].(string)
		if st == "succeeded" || st == "failed" {
			return body
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("operation did not reach a terminal state")
	return nil
}

func TestAdminTokenConfigAndCapabilitiesAndLegacyDrainAuth(t *testing.T) {
	if err := validateAdminToken(""); err != nil {
		t.Fatalf("empty token must be allowed (read-only): %v", err)
	}
	if err := validateAdminToken("short"); err == nil {
		t.Fatal("short BYRE_ADMIN_TOKEN must fail startup validation")
	}
	if err := validateAdminToken(strings.Repeat("x", 32)); err != nil {
		t.Fatalf("32-byte token rejected: %v", err)
	}
	if err := validateAdminToken(string([]byte{0xff, 0xfe}) + strings.Repeat("a", 30)); err == nil {
		t.Fatal("invalid UTF-8 token accepted")
	}

	drv := &adminTestBackend{name: "sandbox"}
	mgr := newAdminTestManager(t, drv)
	// Read-only mode: even legacy /drain refuses anonymous and authenticated writes with 503.
	roDrain := newDrainController(time.Minute, nil, nil, nil, nil)
	roSvc := newAdminService(adminConfig{Manager: mgr, Backends: map[string]backend.Backend{"sandbox": drv}, Drain: roDrain})
	roMux := testMuxForAdmin(t, roSvc, mgr, map[string]backend.Backend{"sandbox": drv}, roDrain)
	if rec := adminRequest(roMux, http.MethodPost, "/drain", nil, "", "", ""); rec.Code != http.StatusServiceUnavailable || errorCode(rec) != "admin_disabled" {
		t.Fatalf("unauth /drain without admin token = %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminRequest(roMux, http.MethodPost, "/drain", nil, "bearer-of-any-length-0123456789", "", ""); rec.Code != http.StatusServiceUnavailable || errorCode(rec) != "admin_disabled" {
		t.Fatalf("authed /drain without configured admin = %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminRequest(roMux, http.MethodGet, "/api/v1/capabilities", nil, "", "", ""); rec.Code != 200 || decodeRec(t, rec)["admin_enabled"] != false {
		t.Fatalf("public capabilities read-only = %d %s", rec.Code, rec.Body.String())
	}
	if rec := adminRequest(roMux, http.MethodGet, "/status", nil, "", "", ""); rec.Code != 200 {
		t.Fatalf("GET /status must remain open, got %d", rec.Code)
	}

	// Configured admin.
	d := newDrainController(time.Minute, nil, nil, nil, func() int64 { return 1 })
	svc := newAdminService(adminConfig{Token: testAdminToken, Manager: mgr, Backends: map[string]backend.Backend{"sandbox": drv}, Drain: d})
	mux := testMuxForAdmin(t, svc, mgr, map[string]backend.Backend{"sandbox": drv}, d)
	if rec := adminRequest(mux, http.MethodGet, "/api/v1/capabilities", nil, "", "", ""); decodeRec(t, rec)["admin_enabled"] != true {
		t.Fatalf("admin_enabled = %v", decodeRec(t, rec))
	}
	for _, tok := range []string{"", "wrong-token-0123456789012345678901"} {
		rec := adminRequest(mux, http.MethodPost, "/api/v1/admin/drain", []byte(`{"confirmation":"DRAIN"}`), tok, "key-1234567890123456", "")
		if rec.Code != 401 || errorCode(rec) != "unauthorized" {
			t.Fatalf("bad/missing token got %d %s", rec.Code, rec.Body.String())
		}
		if strings.Contains(rec.Body.String(), testAdminToken) || strings.Contains(rec.Body.String(), tok) && tok != "" {
			t.Fatal("token echoed in response")
		}
	}
	// Legacy /drain requires Bearer and returns the JSON contract.
	if rec := adminRequest(mux, http.MethodPost, "/drain", nil, "", "", ""); rec.Code != 401 {
		t.Fatalf("legacy anonymous drain = %d, want 401", rec.Code)
	}
	if rec := adminRequest(mux, http.MethodPost, "/drain", nil, testAdminToken, "", ""); rec.Code != 202 || decodeRec(t, rec)["status"] != "draining" {
		t.Fatalf("legacy authed drain = %d %s", rec.Code, rec.Body.String())
	}

	capRec := adminRequest(mux, http.MethodGet, "/api/v1/admin/capabilities", nil, testAdminToken, "", "")
	if capRec.Code != 200 {
		t.Fatalf("admin capabilities = %d %s", capRec.Code, capRec.Body.String())
	}
	cm := decodeRec(t, capRec)
	if cm["mode"] != "manage" || cm["role"] != "standalone" {
		t.Fatalf("capabilities mode/role = %+v", cm)
	}
	caps := cm["backends"].([]any)
	b0 := caps[0].(map[string]any)
	if b0["release_behavior"] != "delete_instance" || b0["can_rebuild"] != true || b0["can_edit_pool"] != true {
		t.Fatalf("backend capability = %+v", b0)
	}
}

func TestAdminOriginBodyUnknownFieldIdempotencyAndRevision(t *testing.T) {
	drv := &adminTestBackend{name: "sandbox"}
	mgr := newAdminTestManager(t, drv)
	mgr.SetIdentityNames(map[string]string{"fullfp0000000000000000000000000001": "prod"})
	if _, err := mgr.Acquire(context.Background(), "fullfp0000000000000000000000000001", "sandbox"); err != nil {
		t.Fatal(err)
	}
	svc := newAdminService(adminConfig{Token: testAdminToken, Manager: mgr, Backends: map[string]backend.Backend{"sandbox": drv}})
	mux := testMuxForAdmin(t, svc, mgr, map[string]backend.Backend{"sandbox": drv}, nil)
	row := testStatusRow(t, mgr, 0)

	// Malformed inputs: unknown fields, trailing JSON, oversized body, wrong content-type, bad key, Origin.
	cases := []struct {
		name string
		body []byte
		key  string
		ct   string
	}{
		{"unknown field", []byte(`{"identity":"` + row.Identity + `","expected_revision":"` + row.Revision + `","extra":1}`), "key-1234567890123456", "application/json"},
		{"two json values", []byte(`{"identity":"x","expected_revision":"y"}{}`), "key-1234567890123456", "application/json"},
		{"oversized", []byte(`{"identity":"` + strings.Repeat("a", 17000) + `","expected_revision":"x"}`), "key-1234567890123456", "application/json"},
		{"short key", []byte(`{"identity":"` + row.Identity + `","expected_revision":"` + row.Revision + `"}`), "too-short", "application/json"},
		{"wrong ct", []byte(`{"identity":"` + row.Identity + `","expected_revision":"` + row.Revision + `"}`), "key-1234567890123456", "text/plain"},
	}
	for _, tc := range cases {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/admin/leases/renew", bytes.NewReader(tc.body))
		req.Header.Set("Content-Type", tc.ct)
		req.Header.Set("Authorization", "Bearer "+testAdminToken)
		req.Header.Set("Idempotency-Key", tc.key)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != 400 {
			t.Errorf("%s: status=%d body=%s, want 400", tc.name, rec.Code, rec.Body.String())
		}
	}
	// Origin mismatch is refused with no CORS allow header.
	originRec := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/renew", []byte(`{"identity":"`+row.Identity+`","expected_revision":"`+row.Revision+`"}`), testAdminToken, "key-1234567890123456", "http://evil.example")
	if originRec.Code != 403 || originRec.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("cross-origin write = %d headers=%v", originRec.Code, originRec.Header())
	}
	// Same-origin passes the Origin check.
	sameOrigin := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/renew", []byte(`{"identity":"`+row.Identity+`","expected_revision":"`+row.Revision+`"}`), testAdminToken, "key-1234567890123456", "http://example.com")
	if sameOrigin.Code != 200 {
		t.Fatalf("same-origin renew = %d %s", sameOrigin.Code, sameOrigin.Body.String())
	}

	// Idempotency: canonical equivalent body replays original response without re-executing.
	afterOrigin := testStatusRow(t, mgr, 0)
	b1 := []byte(`{"identity":"` + row.Identity + `","expected_revision":"` + afterOrigin.Revision + `"}`)
	key := "idem-renew-key-12345678"
	r1 := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/renew", b1, testAdminToken, key, "")
	if r1.Code != 200 {
		t.Fatalf("renew 1 = %d %s", r1.Code, r1.Body.String())
	}
	b2 := []byte(`{ "expected_revision" : "` + afterOrigin.Revision + `", "identity" : "` + row.Identity + `" }`)
	r2 := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/renew", b2, testAdminToken, key, "")
	if r2.Code != 200 || r2.Body.String() != r1.Body.String() {
		t.Fatalf("idempotent replay = %d %s vs %d %s", r1.Code, r1.Body.String(), r2.Code, r2.Body.String())
	}
	conflict := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/renew", []byte(`{"identity":"`+row.Identity+`","expected_revision":"different"}`), testAdminToken, key, "")
	if conflict.Code != 409 || errorCode(conflict) != "idempotency_conflict" {
		t.Fatalf("idempotency conflict = %d %s", conflict.Code, conflict.Body.String())
	}

	// Stale revision returns 409 lease_changed and has zero effect on LastSeen.
	beforeLastSeen := testStatusRow(t, mgr, 0).LastSeen
	stale := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/renew", []byte(`{"identity":"`+row.Identity+`","expected_revision":"rev_stale"}`), testAdminToken, "key-1234567890999999", "")
	if stale.Code != 409 || errorCode(stale) != "lease_changed" || testStatusRow(t, mgr, 0).LastSeen != beforeLastSeen {
		t.Fatalf("stale renew = %d %s", stale.Code, stale.Body.String())
	}
}

func TestAdminShortIdentityCollisionReleaseOrderingAndPartialFailure(t *testing.T) {
	drv := &adminTestBackend{name: "sandbox"}
	mgr := newAdminTestManager(t, drv)
	fpa := "abcdefghijklAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	fpb := "abcdefghijklBBBBBBBBBBBBBBBBBBBBBBBBBBBB"
	mgr.SetIdentityNames(map[string]string{fpa: "team", fpb: "team"})
	for _, fp := range []string{fpa, fpb} {
		if _, err := mgr.Acquire(context.Background(), fp, "sandbox"); err != nil {
			t.Fatal(err)
		}
	}
	var order []string
	var orderMu sync.Mutex
	drv.onRelease = func(string) { orderMu.Lock(); order = append(order, "release"); orderMu.Unlock() }

	var closeCalls atomic.Int32
	svc := newAdminService(adminConfig{
		Token:    testAdminToken,
		Manager:  mgr,
		Backends: map[string]backend.Backend{"sandbox": drv},
		CloseIdentity: func(full string) {
			closeCalls.Add(1)
			orderMu.Lock()
			order = append(order, "close")
			orderMu.Unlock()
		},
	})
	mux := testMuxForAdmin(t, svc, mgr, map[string]backend.Backend{"sandbox": drv}, nil)

	// Collision must never pick the first match.
	collide := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/renew", []byte(`{"identity":"team:abcdefghijkl","expected_revision":"x"}`), testAdminToken, "key-1234567890123456", "")
	if collide.Code != 409 {
		t.Fatalf("ambiguous identity = %d, want 409", collide.Code)
	}
	missing := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/renew", []byte(`{"identity":"nobody:000000000000","expected_revision":"x"}`), testAdminToken, "key-1234567890123457", "")
	if missing.Code != 404 || errorCode(missing) != "not_found" {
		t.Fatalf("missing identity = %d %s", missing.Code, missing.Body.String())
	}

	// Stale release has zero close/release side effects.
	relBody := fmt.Sprintf(`{"identity":%q,"expected_revision":"stale","confirmation":%q,"force":true}`, "team:abcdefghijkl", "team:abcdefghijkl")
	stale := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/release", []byte(relBody), testAdminToken, "key-1234567890123458", "")
	// Ambiguous identity resolves to 409; now test stale revision on a unique identity.
	if stale.Code != 409 {
		t.Fatalf("stale on collision = %d", stale.Code)
	}
	fpUnique := "uniquefp123456789012345678901234"
	if _, err := mgr.Acquire(context.Background(), fpUnique, "sandbox"); err != nil {
		t.Fatal(err)
	}
	rows := mgr.Status(context.Background()).Leases
	var target lease.LeaseStatus
	for _, r := range rows {
		if r.Instance == "sandbox-3" {
			target = r
		}
	}
	short := target.Identity
	staleRel := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/release", []byte(fmt.Sprintf(`{"identity":%q,"expected_revision":"rev_wrong","confirmation":%q,"force":true}`, short, short)), testAdminToken, "key-1234567890123459", "")
	if staleRel.Code != 409 || errorCode(staleRel) != "lease_changed" || closeCalls.Load() != 0 || drv.releasedCount() != 0 {
		t.Fatalf("stale release side effects: %d %s close=%d released=%d", staleRel.Code, staleRel.Body.String(), closeCalls.Load(), drv.releasedCount())
	}

	// refs > 0 with force=false -> 409 active_connections; then force=true succeeds and closes first.
	noForce := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/release", []byte(fmt.Sprintf(`{"identity":%q,"expected_revision":%q,"confirmation":%q,"force":false}`, short, target.Revision, short)), testAdminToken, "key-1234567890123460", "")
	if noForce.Code != 409 || errorCode(noForce) != "active_connections" {
		t.Fatalf("force=false active release = %d %s", noForce.Code, noForce.Body.String())
	}
	release := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/release", []byte(fmt.Sprintf(`{"identity":%q,"expected_revision":%q,"confirmation":%q,"force":true}`, short, target.Revision, short)), testAdminToken, "key-1234567890123461", "")
	if release.Code != 202 {
		t.Fatalf("release POST = %d %s", release.Code, release.Body.String())
	}
	opBody := waitAdminOperation(t, mux, decodeRec(t, release)["operation_id"].(string))
	if opBody["status"] != "succeeded" {
		t.Fatalf("release operation = %+v", opBody)
	}
	orderMu.Lock()
	gotOrder := append([]string(nil), order...)
	orderMu.Unlock()
	if len(gotOrder) < 2 || gotOrder[0] != "close" || gotOrder[1] != "release" {
		t.Fatalf("close/release order = %v, want close before release", gotOrder)
	}

	// Backend failure after lease removal yields failed + release_incomplete and explicit partial result.
	fpFail := "failurefp12345678901234567890123"
	if _, err := mgr.Acquire(context.Background(), fpFail, "sandbox"); err != nil {
		t.Fatal(err)
	}
	drv.relMu.Lock()
	drv.releaseErr = fmt.Errorf("permission denied deleting sandbox")
	drv.relMu.Unlock()
	var failRow lease.LeaseStatus
	for _, r := range mgr.Status(context.Background()).Leases {
		if r.Instance == "sandbox-4" {
			failRow = r
		}
	}
	rec := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/rebuild", []byte(fmt.Sprintf(`{"identity":%q,"expected_revision":%q,"confirmation":%q,"force":true}`, failRow.Identity, failRow.Revision, failRow.Identity)), testAdminToken, "key-1234567890123462", "")
	if rec.Code != 202 {
		t.Fatalf("rebuild POST = %d %s", rec.Code, rec.Body.String())
	}
	fop := waitAdminOperation(t, mux, decodeRec(t, rec)["operation_id"].(string))
	errObj, _ := fop["error"].(map[string]any)
	resObj, _ := fop["result"].(map[string]any)
	if fop["status"] != "failed" || errObj["code"] != "release_incomplete" || resObj["lease_removed"] != true || resObj["instance_deleted"] != false {
		t.Fatalf("partial release operation = %+v", fop)
	}

	// Static endpoints capabilities expose release_lease and can_rebuild=false.
	staticDrv, _ := backend.NewStatic(backend.StaticConfig{Name: "static", Endpoints: []string{"10.0.0.1:22"}, User: "u", PrivateKey: "/k", HostKeyPolicy: "accept-new"})
	sm := newAdminTestManager(t, staticDrv)
	ss := newAdminService(adminConfig{Token: testAdminToken, Manager: sm, Backends: map[string]backend.Backend{"static": staticDrv}})
	smux := testMuxForAdmin(t, ss, sm, map[string]backend.Backend{"static": staticDrv}, nil)
	scm := decodeRec(t, adminRequest(smux, http.MethodGet, "/api/v1/admin/capabilities", nil, testAdminToken, "", ""))
	sb := scm["backends"].([]any)[0].(map[string]any)
	if sb["release_behavior"] != "release_lease" || sb["can_rebuild"] != false || sb["can_edit_pool"] != false {
		t.Fatalf("static capabilities = %+v", sb)
	}
}

func TestAdminPoolTargetLifecycleAndDrainEndpoint(t *testing.T) {
	drv := &adminTestBackend{name: "sandbox"}
	mgr := newAdminTestManager(t, drv)
	d := newDrainController(time.Minute, nil, nil, nil, func() int64 { return 3 })
	svc := newAdminService(adminConfig{Token: testAdminToken, Manager: mgr, Backends: map[string]backend.Backend{"sandbox": drv}, Drain: d})
	mux := testMuxForAdmin(t, svc, mgr, map[string]backend.Backend{"sandbox": drv}, d)

	for i, tc := range []struct {
		target, expected int
		want             int
	}{{2, 0, 202}, {2, 0, 409}, {0, 2, 202}} {
		rec := adminRequest(mux, http.MethodPost, "/api/v1/admin/backends/pool-target", []byte(fmt.Sprintf(`{"backend":"sandbox","target":%d,"expected_target":%d,"confirmation":true}`, tc.target, tc.expected)), testAdminToken, fmt.Sprintf("pool-key-%d-%d-%d-abcdefgh", i, tc.target, tc.expected), "")
		if rec.Code != tc.want {
			t.Fatalf("pool %d/%d status=%d want %d body=%s", tc.target, tc.expected, rec.Code, tc.want, rec.Body.String())
		}
		if tc.want == 202 {
			op := waitAdminOperation(t, mux, decodeRec(t, rec)["operation_id"].(string))
			if op["status"] != "succeeded" {
				t.Fatalf("pool op failed: %+v", op)
			}
		}
	}
	if mgr.WarmSize("sandbox") != 0 || mgr.FillState().Targets["sandbox"] != 0 {
		t.Fatalf("pool did not shrink back to 0: warm=%d", mgr.WarmSize("sandbox"))
	}
	for _, target := range []int{-1, 101} {
		rec := adminRequest(mux, http.MethodPost, "/api/v1/admin/backends/pool-target", []byte(fmt.Sprintf(`{"backend":"sandbox","target":%d,"expected_target":0,"confirmation":true}`, target)), testAdminToken, fmt.Sprintf("pool-bounds-key-%d-abcd", target), "")
		if rec.Code != 400 {
			t.Fatalf("out-of-range pool target %d = %d", target, rec.Code)
		}
	}

	badConfirm := adminRequest(mux, http.MethodPost, "/api/v1/admin/drain", []byte(`{"confirmation":"yes"}`), testAdminToken, "drain-key-123456789012", "")
	if badConfirm.Code != 400 {
		t.Fatalf("bad drain confirmation = %d", badConfirm.Code)
	}
	okDrain := adminRequest(mux, http.MethodPost, "/api/v1/admin/drain", []byte(`{"confirmation":"DRAIN"}`), testAdminToken, "drain-key-123456789013", "")
	if okDrain.Code != 202 || decodeRec(t, okDrain)["status"] != "draining" {
		t.Fatalf("admin drain = %d %s", okDrain.Code, okDrain.Body.String())
	}
	if rec := adminRequest(mux, http.MethodGet, "/readyz", nil, "", "", ""); rec.Code != 503 {
		t.Fatalf("readyz after drain = %d", rec.Code)
	}
}

type lockedLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}
func (b *lockedLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestAdminAuditLogNeverLeaksTokenOrFullFingerprint(t *testing.T) {
	drv := &adminTestBackend{name: "sandbox"}
	mgr := newAdminTestManager(t, drv)
	fullFP := "secretfullfingerprint012345678901234567890"
	if _, err := mgr.Acquire(context.Background(), fullFP, "sandbox"); err != nil {
		t.Fatal(err)
	}
	row := testStatusRow(t, mgr, 0)
	logs := &lockedLogBuffer{}
	logger := slog.New(slog.NewJSONHandler(logs, nil))
	svc := newAdminService(adminConfig{Token: testAdminToken, Manager: mgr, Backends: map[string]backend.Backend{"sandbox": drv}, Logger: logger})
	mux := testMuxForAdmin(t, svc, mgr, map[string]backend.Backend{"sandbox": drv}, nil)
	rec := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/renew", []byte(`{"identity":"`+row.Identity+`","expected_revision":"`+row.Revision+`"}`), testAdminToken, "audit-key-1234567890", "")
	if rec.Code != 200 {
		t.Fatalf("renew = %d %s", rec.Code, rec.Body.String())
	}
	rawLogs := logs.String()
	if strings.Contains(rawLogs, testAdminToken) || strings.Contains(rawLogs, fullFP) {
		t.Fatalf("audit logs leaked token or full fingerprint: %s", rawLogs)
	}
	found := false
	for _, line := range strings.Split(strings.TrimSpace(rawLogs), "\n") {
		var fields map[string]any
		if json.Unmarshal([]byte(line), &fields) == nil && fields["action"] == "renew" && fields["request_id"] != nil {
			found = true
			prefix, _ := fields["actor_token_sha256_prefix12"].(string)
			wantHash := sha256.Sum256([]byte(testAdminToken))
			if len(prefix) != 12 || prefix != hex.EncodeToString(wantHash[:])[:12] || fields["identity"] != row.Identity {
				t.Fatalf("audit fields = %+v", fields)
			}
		}
	}
	if !found {
		t.Fatalf("no audit record emitted: %s", rawLogs)
	}
}

func TestAdminFollowerForwardsToLeaderAndNeverWritesLocally(t *testing.T) {
	leaderDrv := &adminTestBackend{name: "sandbox"}
	leaderMgr := newAdminTestManager(t, leaderDrv)
	// Use same identity name/fingerprint on follower to detect any accidental local write.
	fullFP := "followertestfingerprint01234567890123456"
	_, _ = leaderMgr.Acquire(context.Background(), fullFP, "sandbox")

	leaderSvc := newAdminService(adminConfig{Token: testAdminToken, Manager: leaderMgr, Backends: map[string]backend.Backend{"sandbox": leaderDrv}, StatsFn: func() leader.Stats { return leader.Stats{Leading: true, LeaderAddr: "127.0.0.1:2222"} }})
	leaderMux := testMuxForAdmin(t, leaderSvc, leaderMgr, map[string]backend.Backend{"sandbox": leaderDrv}, nil)
	leaderHTTP := httptest.NewServer(leaderMux)
	defer leaderHTTP.Close()
	httpPort := strings.Split(leaderHTTP.URL, ":")[2]

	followerDrv := &adminTestBackend{name: "sandbox"}
	followerMgr := newAdminTestManager(t, followerDrv)
	_, _ = followerMgr.Acquire(context.Background(), fullFP, "sandbox")
	fBefore := testStatusRow(t, followerMgr, 0)
	lBefore := testStatusRow(t, leaderMgr, 0)

	followerSvc := newAdminService(adminConfig{
		Token: testAdminToken, Manager: followerMgr, Backends: map[string]backend.Backend{"sandbox": followerDrv},
		HealthPort: httpPort,
		StatsFn:    func() leader.Stats { return leader.Stats{Leading: false, LeaderAddr: "127.0.0.1:2222"} },
	})
	followerMux := testMuxForAdmin(t, followerSvc, followerMgr, map[string]backend.Backend{"sandbox": followerDrv}, nil)

	rec := adminRequest(followerMux, http.MethodPost, "/api/v1/admin/leases/renew", []byte(`{"identity":"`+lBefore.Identity+`","expected_revision":"`+lBefore.Revision+`"}`), testAdminToken, "forward-key-1234567890", "")
	if rec.Code != 200 {
		t.Fatalf("forwarded renew = %d %s", rec.Code, rec.Body.String())
	}
	if testStatusRow(t, followerMgr, 0).Revision != fBefore.Revision {
		t.Fatal("follower mutated its local lease table during forwarded admin write")
	}
	if testStatusRow(t, leaderMgr, 0).Revision == lBefore.Revision {
		t.Fatal("leader lease was not renewed by forwarded request")
	}

	// No leader and public leader address both refuse with 503 leader_unavailable, never local write.
	for _, addr := range []string{"", "8.8.8.8:2222"} {
		followerSvc.statsFn = func() leader.Stats { return leader.Stats{Leading: false, LeaderAddr: addr} }
		r := adminRequest(followerMux, http.MethodPost, "/api/v1/admin/leases/renew", []byte(`{"identity":"`+fBefore.Identity+`","expected_revision":"`+fBefore.Revision+`"}`), testAdminToken, "forward-key-1234567891", "")
		if r.Code != 503 || errorCode(r) != "leader_unavailable" {
			t.Fatalf("addr %q follower response = %d %s", addr, r.Code, r.Body.String())
		}
	}
	if testStatusRow(t, followerMgr, 0).Revision != fBefore.Revision {
		t.Fatal("follower wrote locally when no safe leader was available")
	}
}

func TestStatusExtendedFieldsAndUnsupportedPool(t *testing.T) {
	drv := &adminTestBackend{name: "sandbox"}
	mgr := newAdminTestManager(t, drv)
	fullFP := "statusfieldsfullfingerprint01234567890123"
	if _, err := mgr.Acquire(context.Background(), fullFP, "sandbox"); err != nil {
		t.Fatal(err)
	}
	var shutting atomic.Bool
	shutting.Store(true)
	front := &drainFakeFront{}
	front.draining.Store(true)
	svc := newAdminService(adminConfig{Token: testAdminToken, Manager: mgr, Backends: map[string]backend.Backend{"sandbox": drv}})
	mux := newHealthMux(mgr, map[string]backend.Backend{"sandbox": drv}, front, nil, &shutting, nil, svc)
	rec := adminRequest(mux, http.MethodGet, "/status", nil, "", "", "")
	if rec.Code != 200 || strings.Contains(rec.Body.String(), fullFP) {
		t.Fatalf("/status status=%d leaked full fingerprint or failed", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body["grace_seconds"] != float64(120) || body["draining"] != true || body["role"] != "standalone" {
		t.Fatalf("status extended fields = grace:%v drain:%v role:%v", body["grace_seconds"], body["draining"], body["role"])
	}
	l0 := body["leases"].([]any)[0].(map[string]any)
	b0 := body["backends"].([]any)[0].(map[string]any)
	if rev, _ := l0["revision"].(string); !strings.HasPrefix(rev, "rev_") {
		t.Fatalf("lease revision = %v", l0["revision"])
	}
	if _, ok := b0["pool_inflight"].(float64); !ok {
		t.Fatalf("pool_inflight missing: %+v", b0)
	}

	staticDrv, _ := backend.NewStatic(backend.StaticConfig{Name: "static", Endpoints: []string{"10.0.0.1:22"}, User: "u", PrivateKey: "/k", HostKeyPolicy: "accept-new"})
	sm := newAdminTestManager(t, staticDrv)
	ss := newAdminService(adminConfig{Token: testAdminToken, Manager: sm, Backends: map[string]backend.Backend{"static": staticDrv}})
	smux := testMuxForAdmin(t, ss, sm, map[string]backend.Backend{"static": staticDrv}, nil)
	r := adminRequest(smux, http.MethodPost, "/api/v1/admin/backends/pool-target", []byte(`{"backend":"static","target":2,"expected_target":0,"confirmation":true}`), testAdminToken, "static-pool-key-123456", "")
	if r.Code != 409 || errorCode(r) != "unsupported" {
		t.Fatalf("static pool-target = %d %s, want 409 unsupported", r.Code, r.Body.String())
	}
}

func TestAdminPoolShrinkFailureOperationIsBackendErrorNotSucceeded(t *testing.T) {
	drv := &adminTestBackend{name: "sandbox"}
	mgr := newAdminTestManager(t, drv)
	svc := newAdminService(adminConfig{Token: testAdminToken, Manager: mgr, Backends: map[string]backend.Backend{"sandbox": drv}})
	mux := testMuxForAdmin(t, svc, mgr, map[string]backend.Backend{"sandbox": drv}, nil)

	rec := adminRequest(mux, http.MethodPost, "/api/v1/admin/backends/pool-target", []byte(`{"backend":"sandbox","target":2,"expected_target":0,"confirmation":true}`), testAdminToken, "pool-shrink-grow-0001", "")
	if rec.Code != 202 {
		t.Fatalf("grow POST = %d %s", rec.Code, rec.Body.String())
	}
	if op := waitAdminOperation(t, mux, decodeRec(t, rec)["operation_id"].(string)); op["status"] != "succeeded" {
		t.Fatalf("grow op = %+v", op)
	}

	drv.relMu.Lock()
	drv.releaseErr = errors.New("backend delete denied")
	drv.relMu.Unlock()
	rec = adminRequest(mux, http.MethodPost, "/api/v1/admin/backends/pool-target", []byte(`{"backend":"sandbox","target":0,"expected_target":2,"confirmation":true}`), testAdminToken, "pool-shrink-fail-0002", "")
	if rec.Code != 202 {
		t.Fatalf("shrink POST = %d %s", rec.Code, rec.Body.String())
	}
	op := waitAdminOperation(t, mux, decodeRec(t, rec)["operation_id"].(string))
	errObj, _ := op["error"].(map[string]any)
	details, _ := errObj["details"].(map[string]any)
	resObj, _ := op["result"].(map[string]any)
	warmFromDetails, _ := details["warm"].(float64)
	warmFromResult, _ := resObj["warm"].(float64)
	if op["status"] == "succeeded" || op["status"] != "failed" || errObj["code"] != "backend_error" {
		t.Fatalf("shrink failure operation = %+v", op)
	}
	if warmFromDetails != 2 || resObj["target"] != float64(0) || warmFromResult != 2 {
		t.Fatalf("shrink failure did not report actual warm=2 and target=0: details=%v result=%v", details, resObj)
	}
	if mgr.WarmSize("sandbox") != 2 {
		t.Fatalf("manager warm pool no longer tracks unreleased instances: %d", mgr.WarmSize("sandbox"))
	}
}

func TestAdminLeaseChangedIncludesCurrentRevisionDetails(t *testing.T) {
	drv := &adminTestBackend{name: "sandbox"}
	mgr := newAdminTestManager(t, drv)
	if _, err := mgr.Acquire(context.Background(), "revdetailsfp012345678901234567", "sandbox"); err != nil {
		t.Fatal(err)
	}
	svc := newAdminService(adminConfig{Token: testAdminToken, Manager: mgr, Backends: map[string]backend.Backend{"sandbox": drv}})
	mux := testMuxForAdmin(t, svc, mgr, map[string]backend.Backend{"sandbox": drv}, nil)
	row := testStatusRow(t, mgr, 0)
	rec := adminRequest(mux, http.MethodPost, "/api/v1/admin/leases/renew", []byte(`{"identity":"`+row.Identity+`","expected_revision":"rev_stale_value"}`), testAdminToken, "rev-details-key-0001", "")
	body := decodeRec(t, rec)
	errObj, _ := body["error"].(map[string]any)
	details, _ := errObj["details"].(map[string]any)
	if rec.Code != 409 || errObj["code"] != "lease_changed" || details["current_revision"] != row.Revision {
		t.Fatalf("lease_changed response missing current_revision: %d %s", rec.Code, rec.Body.String())
	}
}
