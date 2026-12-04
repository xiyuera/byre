package lease

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/xiyuera/byre/internal/backend"
)

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestWarmFillsPoolToSize(t *testing.T) {
	m, fb, _ := newManager(t)
	m.SetPool("lab", 2, fb)

	if err := m.Warm(context.Background()); err != nil {
		t.Fatalf("warm: %v", err)
	}
	if got := m.WarmSize("lab"); got != 2 {
		t.Fatalf("warm size = %d, want 2", got)
	}
	if fb.creates != 2 {
		t.Fatalf("Create called %d times, want 2", fb.creates)
	}
	if fb.acquires != 0 {
		t.Fatalf("pool warming used Acquire (%d calls); it must use Create", fb.acquires)
	}
}

func TestAcquireTakesFromPoolAndRefills(t *testing.T) {
	m, fb, _ := newManager(t)
	m.SetPool("lab", 1, fb)
	if err := m.Warm(context.Background()); err != nil {
		t.Fatalf("warm: %v", err)
	}

	e, err := m.Acquire(context.Background(), "id-a", "lab")
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if fb.acquires != 0 {
		t.Fatalf("a warm instance was available but Acquire was used (%d times)", fb.acquires)
	}
	if e.Instance.ID != "lab-warm-1" {
		t.Fatalf("instance = %q, want the warm one (lab-warm-1)", e.Instance.ID)
	}

	// The pool must refill in the background after the checkout.
	waitFor(t, "pool refill", func() bool { return m.WarmSize("lab") == 1 })
	if fb.creates != 2 {
		t.Fatalf("Create called %d times, want 2 (initial + refill)", fb.creates)
	}
}

func TestAcquireFallsBackToDriverWhenPoolEmpty(t *testing.T) {
	m, fb, _ := newManager(t)
	m.SetPool("lab", 1, fb)
	// No Warm call: the pool starts empty.
	if _, err := m.Acquire(context.Background(), "id-a", "lab"); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	if fb.acquires != 1 {
		t.Fatalf("Acquire called %d times, want 1", fb.acquires)
	}
}

func TestPoolDisabledWhenSizeZero(t *testing.T) {
	m, fb, _ := newManager(t)
	m.SetPool("lab", 0, fb)
	if err := m.Warm(context.Background()); err != nil {
		t.Fatalf("warm: %v", err)
	}
	if got := m.WarmSize("lab"); got != 0 {
		t.Fatalf("warm size = %d, want 0", got)
	}
	if fb.creates != 0 {
		t.Fatalf("Create called %d times with a disabled pool", fb.creates)
	}
}

func TestPoolNeverOvershootsSize(t *testing.T) {
	m, fb, _ := newManager(t)
	m.SetPool("lab", 2, fb)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		if err := m.Warm(ctx); err != nil {
			t.Fatalf("warm #%d: %v", i, err)
		}
	}
	if got := m.WarmSize("lab"); got != 2 {
		t.Fatalf("warm size = %d after repeated Warm, want 2", got)
	}
	if fb.creates != 2 {
		t.Fatalf("Create called %d times, want 2", fb.creates)
	}
}

func TestReapReleasesAndRefills(t *testing.T) {
	m, fb, c := newManager(t)
	m.SetPool("lab", 1, fb)
	ctx := context.Background()
	if err := m.Warm(ctx); err != nil {
		t.Fatalf("warm: %v", err)
	}

	if _, err := m.Acquire(ctx, "id-a", "lab"); err != nil {
		t.Fatalf("acquire: %v", err)
	}
	m.ReleaseConn("id-a")

	c.advance(420 * time.Second)
	if n, err := m.Reap(ctx); err != nil || n != 1 {
		t.Fatalf("reap: n=%d err=%v", n, err)
	}
	if len(fb.released) != 1 {
		t.Fatalf("released = %v, want one instance", fb.released)
	}
	waitFor(t, "pool refill after reap", func() bool { return m.WarmSize("lab") == 1 })
}

func TestAdoptRebuildsIdentityTable(t *testing.T) {
	m, fb, _ := newManager(t)
	ctx := context.Background()

	fb.list = []backend.Instance{
		{
			ID: "lab-1", Addr: "127.0.0.1:22", User: "sandbox", PrivateKey: "/keys/pool",
			HostKeyPolicy: "accept-new",
			Annotations:   map[string]string{backend.LabelIdentity: "id-a"},
		},
		{
			// A warm instance with no identity must not become a lease.
			ID: "lab-2", Addr: "127.0.0.1:22", User: "sandbox", PrivateKey: "/keys/pool",
			HostKeyPolicy: "accept-new",
			Annotations:   map[string]string{},
		},
	}

	n, err := m.Adopt(ctx)
	if err != nil {
		t.Fatalf("adopt: %v", err)
	}
	if n != 1 {
		t.Fatalf("adopted %d leases, want 1", n)
	}
	e := m.Lookup("id-a")
	if e == nil || e.Instance.ID != "lab-1" {
		t.Fatalf("adopted entry = %+v", e)
	}
	if m.AdoptedTotal() != 1 {
		t.Fatalf("AdoptedTotal = %d, want 1", m.AdoptedTotal())
	}

	// The identity keeps using the adopted instance, and the driver is not asked for a new one.
	again, err := m.Acquire(ctx, "id-a", "lab")
	if err != nil {
		t.Fatalf("acquire after adopt: %v", err)
	}
	if again.Instance.ID != "lab-1" {
		t.Fatalf("instance after restart = %q, want lab-1", again.Instance.ID)
	}
	if fb.acquires != 0 {
		t.Fatalf("driver Acquire called %d times after adoption", fb.acquires)
	}
}

func TestAdoptReportsListFailureButKeepsGoing(t *testing.T) {
	m, fb, _ := newManager(t)
	fb.listErr = errors.New("api down")
	n, err := m.Adopt(context.Background())
	if err == nil || !strings.Contains(err.Error(), "api down") {
		t.Fatalf("err = %v, want the list failure surfaced", err)
	}
	if n != 0 {
		t.Fatalf("adopted %d with a failing driver", n)
	}
}

// A lowered pool_size used to mean nothing on a running process: fill only ever created, so the gateway kept
// every instance it had ever warmed and an operator who reduced the number saw no change until a restart --
// which is the one thing a warm pool exists to avoid.
func TestPoolShrinksWhenTargetIsLowered(t *testing.T) {
	m, fb, _ := newManager(t)
	m.SetPool("lab", 3, fb)
	if err := m.Warm(context.Background()); err != nil {
		t.Fatalf("warm: %v", err)
	}
	if got := m.WarmSize("lab"); got != 3 {
		t.Fatalf("warm size = %d, want 3", got)
	}
	before := len(fb.Released())

	// Lower the target in place, the way a config reload does.
	m.mu.Lock()
	m.pools["lab"].size = 1
	m.mu.Unlock()
	if err := m.Warm(context.Background()); err != nil {
		t.Fatalf("warm after lowering: %v", err)
	}

	if got := m.WarmSize("lab"); got != 1 {
		t.Fatalf("warm size = %d after lowering the target to 1, want 1", got)
	}
	if released := len(fb.Released()) - before; released != 2 {
		t.Fatalf("released %d instances, want 2", released)
	}
}

// releaseFailer destroys nothing and says so. The pool must keep the record: an instance that failed to be
// released still exists, so forgetting it turns a failed destroy into an untracked pod -- the leak the shrink
// was supposed to fix, one layer down.
type releaseFailer struct {
	mu       sync.Mutex
	creates  int
	released []string
	err      error
}

func (r *releaseFailer) Create(context.Context) (backend.Instance, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.creates++
	return backend.Instance{ID: "created-" + string(rune('a'+r.creates))}, nil
}

func (r *releaseFailer) Release(_ context.Context, in backend.Instance) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.released = append(r.released, in.ID)
	return r.err
}

func TestPoolKeepsAnInstanceItCouldNotRelease(t *testing.T) {
	drv := &releaseFailer{err: errors.New("still there")}
	p := &pool{driver: drv, size: 1}
	p.warm = []backend.Instance{{ID: "a"}, {ID: "b"}}

	p.shrink(context.Background(), nil)

	drv.mu.Lock()
	tried := append([]string(nil), drv.released...)
	drv.mu.Unlock()
	if len(tried) != 1 {
		t.Fatalf("tried to release %d instances, want 1: %v", len(tried), tried)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.warm) != 2 {
		t.Fatalf("warm = %d after a failed release, want 2 (the instance is still running)", len(p.warm))
	}
	ids := map[string]bool{}
	for _, in := range p.warm {
		ids[in.ID] = true
	}
	if !ids["a"] || !ids["b"] {
		t.Fatalf("the instance whose release failed was dropped: %v", ids)
	}
}
