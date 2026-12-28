package lease

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/xiyuera/byre/internal/backend"
)

type failingReleaseBackend struct {
	*fakeBackend
	onRelease func()
}

func (f *failingReleaseBackend) Release(ctx context.Context, in backend.Instance) error {
	if f.onRelease != nil {
		f.onRelease()
	}
	err := f.fakeBackend.Release(ctx, in)
	if f.failWith != nil {
		return f.failWith
	}
	return err
}

func TestRevisionUsesNanosecondsAndChangesOnActivity(t *testing.T) {
	m, _, clk := newManager(t)
	ctx := context.Background()
	if _, err := m.Acquire(ctx, "fp-1", "lab"); err != nil {
		t.Fatal(err)
	}
	m.ReleaseConn("fp-1")
	rep := m.Status(ctx)
	rev1 := rep.Leases[0].Revision
	if rev1 == "" || rep.GraceSeconds != 60 || rep.Role != "standalone" {
		t.Fatalf("unexpected status extensions: %+v", rep)
	}
	// Advance inside the same second: JSON last_seen rounds to seconds, revision must not.
	clk.advance(250 * time.Millisecond)
	m.KeepAlive("fp-1")
	rev2 := m.Status(ctx).Leases[0].Revision
	if rev2 == rev1 {
		t.Fatalf("revision unchanged across sub-second LastSeen change: %s", rev1)
	}
}

func TestResolveShortIdentityRejectsCollisionAndUnknown(t *testing.T) {
	m, _, _ := newManager(t)
	m.SetIdentityNames(map[string]string{
		"sharedprefixaaaa1111111111111": "team",
		"sharedprefixbbbb2222222222222": "team",
	})
	// Inject distinct entries sharing the same name + 12-char prefix.
	m.mu.Lock()
	m.byIdentity["sharedprefixaaaa1111111111111"] = &Entry{Identity: "sharedprefixaaaa1111111111111", Backend: "lab", state: stateLeased, done: make(chan struct{})}
	m.byIdentity["sharedprefixbbbb2222222222222"] = &Entry{Identity: "sharedprefixbbbb2222222222222", Backend: "lab", state: stateLeased, done: make(chan struct{})}
	m.mu.Unlock()

	short := "team:sharedprefix"
	if _, err := m.ResolveShortIdentity(short); !errors.Is(err, ErrAmbiguousIdentity) {
		t.Fatalf("ResolveShortIdentity collision err = %v, want ErrAmbiguousIdentity", err)
	}
	if _, err := m.ResolveShortIdentity("missing:000000000000"); !errors.Is(err, ErrLeaseNotFound) {
		t.Fatalf("ResolveShortIdentity missing err = %v, want ErrLeaseNotFound", err)
	}
}

func TestForceReleaseChecksRevisionClosesBeforeBackendAndReportsPartialFailure(t *testing.T) {
	events := make(chan string, 10)
	fb := &fakeBackend{name: "lab"}
	drv := &failingReleaseBackend{fakeBackend: fb, onRelease: func() { events <- "backend_release" }}
	m, err := New(time.Minute, time.Second, map[string]backend.Backend{"lab": drv})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := m.Acquire(ctx, "fp-live", "lab"); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	e := m.byIdentity["fp-live"]
	rev := leaseRevision("fp-live", e.Instance, e.LastSeen, e.refs, e.state.String())
	m.mu.Unlock()

	// Stale revision: no side effects, session closer never called.
	out, err := m.ForceRelease(ctx, "fp-live", "stale", true, func(string) { events <- "close" }, "release")
	if !errors.Is(err, ErrLeaseChanged) || out.LeaseRemoved {
		t.Fatalf("stale ForceRelease = %+v, %v", out, err)
	}
	if len(fb.Released()) != 0 || m.Lookup("fp-live") == nil {
		t.Fatal("stale release mutated lease or backend")
	}

	drv.failWith = errors.New("backend delete denied")
	out, err = m.ForceRelease(ctx, "fp-live", rev, true, func(full string) {
		if full != "fp-live" {
			t.Errorf("close callback got %q", full)
		}
		events <- "close"
	}, "rebuild")
	close(events)
	if !out.LeaseRemoved || out.InstanceDeleted || err == nil {
		t.Fatalf("partial failure outcome = %+v err=%v", out, err)
	}
	var gotEvents []string
	for ev := range events {
		gotEvents = append(gotEvents, ev)
	}
	if len(gotEvents) == 0 || gotEvents[0] != "close" {
		t.Fatalf("close must precede backend Release, events=%v", gotEvents)
	}
	if m.Lookup("fp-live") != nil {
		t.Fatal("lease row was not removed after failed backend release")
	}

	// Active connections with force=false are rejected before closing anything.
	drv.failWith = nil
	if _, err := m.Acquire(ctx, "fp-busy", "lab"); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	busyRev := leaseRevision("fp-busy", m.byIdentity["fp-busy"].Instance, m.byIdentity["fp-busy"].LastSeen, m.byIdentity["fp-busy"].refs, m.byIdentity["fp-busy"].state.String())
	m.mu.Unlock()
	if _, err := m.ForceRelease(ctx, "fp-busy", busyRev, false, func(string) { t.Fatal("closed active lease without force") }, "release"); !errors.Is(err, ErrActiveConnections) {
		t.Fatalf("force=false active err = %v, want ErrActiveConnections", err)
	}
}

func TestRenewLeaseAndPoolTargetZeroToTwoToZero(t *testing.T) {
	m, fb, clk := newManager(t)
	ctx := context.Background()
	m.SetPool("lab", 0, fb)
	if err := m.SetPoolTarget(ctx, "lab", 2, 0); err != nil {
		t.Fatalf("pool 0->2: %v", err)
	}
	if got := m.FillState().Targets["lab"]; got != 2 || m.WarmSize("lab") != 2 {
		t.Fatalf("after 0->2 target=%d warm=%d", got, m.WarmSize("lab"))
	}
	if err := m.SetPoolTarget(ctx, "lab", 0, 0); !errors.Is(err, ErrPoolTargetChanged) {
		t.Fatalf("expected target mismatch err=%v", err)
	}
	if err := m.SetPoolTarget(ctx, "lab", 0, 2); err != nil {
		t.Fatalf("pool 2->0: %v", err)
	}
	if m.WarmSize("lab") != 0 || m.FillState().Targets["lab"] != 0 {
		t.Fatalf("after 2->0 warm=%d target=%d", m.WarmSize("lab"), m.FillState().Targets["lab"])
	}
	if err := m.SetPoolTarget(ctx, "lab", 101, 0); !errors.Is(err, ErrInvalidPoolTarget) {
		t.Fatalf("out-of-range target err=%v", err)
	}

	if _, err := m.Acquire(ctx, "fp-renew", "lab"); err != nil {
		t.Fatal(err)
	}
	rep := m.Status(ctx)
	rev := rep.Leases[0].Revision
	clk.advance(5 * time.Second)
	res, err := m.RenewLease(ctx, "fp-renew", rev)
	if err != nil {
		t.Fatalf("RenewLease: %v", err)
	}
	if !res.LastSeen.Equal(clk.now()) || res.Revision == rev || res.TTLSeconds != 360 || res.GraceSeconds != 60 {
		t.Fatalf("renew result = %+v", res)
	}
	if _, err := m.RenewLease(ctx, "fp-renew", rev); !errors.Is(err, ErrLeaseChanged) {
		t.Fatalf("stale renew err=%v", err)
	}
}

func TestSetPoolTargetShrinkFailureReturnsErrorAndKeepsWarmTracked(t *testing.T) {
	m, _, _ := newManager(t)
	drv := &releaseFailer{}
	m.SetPool("lab", 0, drv)
	ctx := context.Background()

	// grow 0 -> 2
	if err := m.SetPoolTarget(ctx, "lab", 2, 0); err != nil {
		t.Fatalf("grow 0->2: %v", err)
	}
	if fs := m.FillState(); fs.Targets["lab"] != 2 || m.WarmSize("lab") != 2 {
		t.Fatalf("after grow: target=%d warm=%d", fs.Targets["lab"], m.WarmSize("lab"))
	}
	// shrink 2 -> 0 (success)
	if err := m.SetPoolTarget(ctx, "lab", 0, 2); err != nil {
		t.Fatalf("shrink 2->0: %v", err)
	}
	if m.WarmSize("lab") != 0 {
		t.Fatalf("after shrink warm=%d, want 0", m.WarmSize("lab"))
	}

	// grow back to 2 then inject Release failure on shrink 2 -> 0.
	if err := m.SetPoolTarget(ctx, "lab", 2, 0); err != nil {
		t.Fatalf("re-grow 0->2: %v", err)
	}
	drv.mu.Lock()
	drv.err = errors.New("backend delete denied")
	drv.mu.Unlock()
	err := m.SetPoolTarget(ctx, "lab", 0, 2)
	if err == nil {
		t.Fatalf("SetPoolTarget returned success although shrink failed; warm=%d target=%d", m.WarmSize("lab"), m.FillState().Targets["lab"])
	}
	if got := m.WarmSize("lab"); got != 2 {
		t.Fatalf("failed releases were not kept tracked in warm: warm=%d, want 2", got)
	}
}

func TestRenewLeaseTouchFailureStillSucceedsInMemoryAndCountsPersistError(t *testing.T) {
	m, _, clk := newManager(t)
	st := &fakeStore{}
	m.SetStore(st)
	ctx := context.Background()
	if _, err := m.Acquire(ctx, "fp-touch-fail", "lab"); err != nil {
		t.Fatal(err)
	}
	rev := m.Status(ctx).Leases[0].Revision
	clk.advance(3 * time.Second)
	st.mu.Lock()
	st.touchErr = errors.New("apiserver timeout on Touch")
	st.mu.Unlock()

	res, err := m.RenewLease(ctx, "fp-touch-fail", rev)
	if err != nil {
		t.Fatalf("RenewLease returned error after in-memory touch was applied: %v", err)
	}
	e := m.Lookup("fp-touch-fail")
	if e == nil || !res.LastSeen.Equal(e.LastSeen) || res.Revision != m.Status(ctx).Leases[0].Revision {
		t.Fatalf("returned renew result %+v disagrees with in-memory lease %+v", res, e)
	}
	if got := m.PersistErrors(); got != 1 {
		t.Fatalf("PersistErrors = %d, want 1", got)
	}
}
