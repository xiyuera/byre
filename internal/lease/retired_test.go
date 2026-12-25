package lease

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xiyuera/byre/internal/backend"
)

// retiredRecorder records release and store-delete events on one shared timeline so tests can assert
// the cross-actor order: backend instance first, ByreLease row second.
type retiredRecorder struct {
	mu     sync.Mutex
	events []string
}

func (r *retiredRecorder) add(e string) {
	r.mu.Lock()
	r.events = append(r.events, e)
	r.mu.Unlock()
}

func (r *retiredRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.events...)
}

func (r *retiredRecorder) has(substr string) bool {
	for _, e := range r.snapshot() {
		if strings.Contains(e, substr) {
			return true
		}
	}
	return false
}

func (r *retiredRecorder) indexOf(substr string) int {
	for i, e := range r.snapshot() {
		if e == substr {
			return i
		}
	}
	return -1
}

type retiredBackend struct {
	rec         *retiredRecorder
	name        string
	list        []backend.Instance
	released    []string
	failRelease map[string]error
}

func (b *retiredBackend) Name() string { return b.name }

func (b *retiredBackend) Acquire(ctx context.Context, identity string) (backend.Instance, error) {
	return backend.Instance{}, errors.New("not implemented in retiredBackend")
}

func (b *retiredBackend) Release(ctx context.Context, in backend.Instance) error {
	b.rec.add("release:" + in.ID)
	if err := b.failRelease[in.ID]; err != nil {
		return err
	}
	b.released = append(b.released, in.ID)
	return nil
}

func (b *retiredBackend) List(ctx context.Context) ([]backend.Instance, error) { return b.list, nil }

func (b *retiredBackend) Adopt(ctx context.Context, ins []backend.Instance) error { return nil }

type retiredStore struct {
	mu   sync.Mutex
	rec  *retiredRecorder
	rows map[string]StoredBinding
}

func (s *retiredStore) Put(ctx context.Context, b StoredBinding) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rows == nil {
		s.rows = map[string]StoredBinding{}
	}
	s.rows[b.Identity] = b
	return nil
}

func (s *retiredStore) Delete(ctx context.Context, identity string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rec.add("delete:" + identity)
	delete(s.rows, identity)
	return nil
}

func (s *retiredStore) List(ctx context.Context) ([]StoredBinding, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]StoredBinding, 0, len(s.rows))
	for _, b := range s.rows {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Identity < out[j].Identity })
	return out, nil
}

func (s *retiredStore) Touch(ctx context.Context, identity string, at time.Time) error { return nil }

func (s *retiredStore) has(identity string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.rows[identity]
	return ok
}

func newRetiredManager(t *testing.T) (*Manager, *retiredBackend, *retiredStore, *retiredRecorder, func(time.Duration)) {
	t.Helper()
	clk := &clock{t: time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)}
	rec := &retiredRecorder{}
	drv := &retiredBackend{name: "lab", rec: rec, failRelease: map[string]error{}}
	m, err := New(24*time.Hour, time.Minute, map[string]backend.Backend{"lab": drv})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	m.SetClock(clk.now)
	st := &retiredStore{rec: rec, rows: map[string]StoredBinding{}}
	m.SetStore(st)
	m.SetAllowedIdentities([]string{"ours-fp"})
	return m, drv, st, rec, clk.advance
}

func TestRetiredIdentityReclaimedAfterGraceAndForeignKept(t *testing.T) {
	// dsh-agent's fingerprint from the t_6af39f1f incident, matched via a SHA256:-prefixed retired entry.
	const retiredFP = "t4bRm4xMhs9CLDWS6IMdimYskWm1ONKo0svRcRSNOwo"
	m, drv, st, rec, advance := newRetiredManager(t)
	ctx := context.Background()
	now := time.Now()

	drv.list = []backend.Instance{
		annotatedIn("claim-ours", "ours-fp"),
		annotatedIn("claim-retired", retiredFP),
		annotatedIn("claim-byname", "byname-fp"),
		annotatedIn("claim-foreign", "foreign-fp"),
	}
	st.rows["ours-fp"] = StoredBinding{Identity: "ours-fp", Name: "ours", Backend: "lab", Instance: "claim-ours", LastSeen: now}
	st.rows[retiredFP] = StoredBinding{Identity: retiredFP, Name: "old-dsh", Backend: "lab", Instance: "claim-retired", LastSeen: now}
	st.rows["byname-fp"] = StoredBinding{Identity: "byname-fp", Name: "retired-agent", Backend: "lab", Instance: "claim-byname", LastSeen: now}
	st.rows["foreign-fp"] = StoredBinding{Identity: "foreign-fp", Name: "neighbor", Backend: "lab", Instance: "claim-foreign", LastSeen: now}

	m.SetRetiredIdentities([]string{"SHA256:" + retiredFP, "retired-agent"}, 10*time.Minute)

	if _, err := m.Recover(ctx); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	if got := m.UnmanagedStoreRows(); got != 3 {
		t.Fatalf("after Recover UnmanagedStoreRows = %d, want 3 (two retired + one foreign)", got)
	}
	if rec.has("delete:") || rec.has("release:claim-") {
		t.Fatalf("retired resources reclaimed before grace elapsed: %v", rec.snapshot())
	}

	advance(5 * time.Minute)
	if _, err := m.Reap(ctx); err != nil {
		t.Fatalf("Reap at 5m: %v", err)
	}
	if st.has(retiredFP) == false || st.has("byname-fp") == false {
		t.Fatalf("retired rows removed before grace elapsed")
	}

	advance(5 * time.Minute)
	if _, err := m.Reap(ctx); err != nil {
		t.Fatalf("Reap at 10m: %v", err)
	}

	relRetired := rec.indexOf("release:claim-retired")
	delRetired := rec.indexOf("delete:" + retiredFP)
	if relRetired < 0 || delRetired < 0 || relRetired > delRetired {
		t.Fatalf("want instance release before lease delete for retired fp, got events %v", rec.snapshot())
	}
	relByName := rec.indexOf("release:claim-byname")
	delByName := rec.indexOf("delete:byname-fp")
	if relByName < 0 || delByName < 0 || relByName > delByName {
		t.Fatalf("want name-matched retired row reclaimed instance-first, got events %v", rec.snapshot())
	}

	if st.has(retiredFP) || st.has("byname-fp") {
		t.Fatalf("retired lease rows still in store")
	}
	if !st.has("foreign-fp") || !st.has("ours-fp") {
		t.Fatalf("foreign or active lease row wrongly deleted; remaining: %v", st.rows)
	}
	if rec.has("release:claim-foreign") || rec.has("release:claim-ours") {
		t.Fatalf("foreign or active instance wrongly released: %v", rec.snapshot())
	}
	if m.Lookup("foreign-fp") != nil {
		t.Fatalf("foreign identity must not be adopted into memory")
	}
	if got := m.UnmanagedStoreRows(); got != 1 {
		t.Fatalf("UnmanagedStoreRows after retired reclaim = %d, want 1 (foreign only)", got)
	}
}

func TestRetiredReclaimKeepsBindingWhenBackendReleaseFails(t *testing.T) {
	m, drv, st, rec, _ := newRetiredManager(t)
	ctx := context.Background()
	drv.failRelease["claim-retired"] = errors.New("apiserver unavailable")
	st.rows["retired-fp"] = StoredBinding{Identity: "retired-fp", Backend: "lab", Instance: "claim-retired"}

	m.SetRetiredIdentities([]string{"retired-fp"}, 0)
	_, _ = m.Recover(ctx) // startup sweep attempts the release; failure is reported but must not drop the row
	if rec.indexOf("delete:retired-fp") >= 0 || !st.has("retired-fp") {
		t.Fatalf("store row deleted after failed backend release: events=%v has=%v", rec.snapshot(), st.has("retired-fp"))
	}
	if got := m.UnmanagedStoreRows(); got != 1 {
		t.Fatalf("UnmanagedStoreRows = %d, want 1 while row survives", got)
	}

	delete(drv.failRelease, "claim-retired")
	if _, err := m.Reap(ctx); err != nil {
		t.Fatalf("Reap after backend recovered: %v", err)
	}
	if st.has("retired-fp") || rec.indexOf("release:claim-retired") < 0 {
		t.Fatalf("retired row not reclaimed on retry: events=%v", rec.snapshot())
	}
	if got := m.UnmanagedStoreRows(); got != 0 {
		t.Fatalf("UnmanagedStoreRows after retry = %d, want 0", got)
	}
}

func TestRetiredReclaimNeverTouchesManagedLeaseOrUnconfiguredBackend(t *testing.T) {
	m, drv, st, _, _ := newRetiredManager(t)
	ctx := context.Background()
	now := time.Now()

	// Even if an operator puts an identity in BOTH lists (or bypasses config validation), a lease this
	// process currently manages in memory must never be reclaimed by the store sweep.
	st.rows["ours-fp"] = StoredBinding{Identity: "ours-fp", Name: "ours", Backend: "lab", Instance: "claim-ours", LastSeen: now}
	drv.list = []backend.Instance{annotatedIn("claim-ours", "ours-fp")}
	st.rows["unconfigured-fp"] = StoredBinding{Identity: "unconfigured-fp", Backend: "gone-backend", Instance: "claim-gone"}

	m.SetRetiredIdentities([]string{"ours-fp", "unconfigured-fp"}, 0)
	_, _ = m.Recover(ctx)
	_, _ = m.Reap(ctx)

	if !st.has("ours-fp") || drvIndex(drv.released, "claim-ours") >= 0 {
		t.Fatalf("managed in-memory lease was reclaimed by retired sweep: released=%v rows=%v", drv.released, st.rows)
	}
	if !st.has("unconfigured-fp") {
		t.Fatalf("row for unconfigured backend must be kept (releasing its instance is impossible)")
	}
	if got := m.UnmanagedStoreRows(); got != 1 {
		t.Fatalf("UnmanagedStoreRows = %d, want 1 (only unconfigured-backend row is unmanaged)", got)
	}
}

func drvIndex(list []string, want string) int {
	for i, v := range list {
		if v == want {
			return i
		}
	}
	return -1
}
