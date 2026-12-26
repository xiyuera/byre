package leader

import (
	"context"
	"sync"
	"testing"
	"time"

	coordinationv1 "k8s.io/api/coordination/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
	coordv1 "k8s.io/client-go/kubernetes/typed/coordination/v1"
	"k8s.io/client-go/rest"
)

func stepDownElector(t *testing.T, cs *fake.Clientset, identity, address string, leaseDuration, retryPeriod time.Duration) *Elector {
	t.Helper()
	cfg := testConfig()
	cfg.Identity = identity
	cfg.Address = address
	cfg.LeaseDuration = leaseDuration
	cfg.RenewDeadline = leaseDuration / 2
	cfg.RetryPeriod = retryPeriod
	e, err := New(cfg)
	if err != nil {
		t.Fatalf("New(%s): %v", identity, err)
	}
	e.restConfigFn = func() (*rest.Config, error) { return &rest.Config{}, nil }
	e.newCoordination = func(*rest.Config) (coordv1.CoordinationV1Interface, error) {
		return cs.CoordinationV1(), nil
	}
	return e
}

func waitCondition(t *testing.T, timeout time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("timed out after %v waiting for %s", timeout, what)
}

// A voluntary drain must hand the lease to a peer in roughly one retry period, not after the 10s
// leaseDuration, and the stepped-down replica must never win it back while it drains its sessions.
// The term context passed to OnStartedLeading (which runs allocation/reaping) must also be cancelled.
func TestStepDownReleasesLeaseImmediatelyAndNeverReacquires(t *testing.T) {
	cs := fake.NewSimpleClientset()
	const leaseDuration = 10 * time.Second

	mkCfg := func(identity, address string) (*Elector, chan struct{}) {
		e := stepDownElector(t, cs, identity, address, leaseDuration, 100*time.Millisecond)
		termDone := make(chan struct{})
		e.cfg.OnStartedLeading = func(ctx context.Context) {
			<-ctx.Done()
			close(termDone)
		}
		return e, termDone
	}

	eA, cancelledA := mkCfg("byre-aaa", "10.42.2.10:2222")
	eB, cancelledB := mkCfg("byre-bbb", "10.42.2.11:2222")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wg sync.WaitGroup
	for _, e := range []*Elector{eA, eB} {
		wg.Add(1)
		go func(e *Elector) { defer wg.Done(); _ = e.Run(ctx) }(e)
	}
	defer wg.Wait()

	waitCondition(t, 5*time.Second, "one leader", func() bool { return eA.IsLeader() != eB.IsLeader() })
	oldLeader, peer, oldTermCancelled := eA, eB, cancelledA
	if eB.IsLeader() {
		oldLeader, peer, oldTermCancelled = eB, eA, cancelledB
	}
	// Let OnStartedLeading start before we cancel its context.
	time.Sleep(100 * time.Millisecond)

	start := time.Now()
	if err := oldLeader.StepDown(ctx); err != nil {
		t.Fatalf("StepDown: %v", err)
	}
	if oldLeader.IsLeader() {
		t.Fatal("StepDown returned while the replica still reports IsLeader()")
	}
	if addr, _ := oldLeader.Route(); addr == oldLeader.cfg.Address {
		t.Fatalf("Route after StepDown points at self (%q)", addr)
	}

	// Lease object on the API server must not still name the stepped-down replica as holder.
	leaseAfter, err := cs.CoordinationV1().Leases("byre-system").Get(ctx, "byre-leader", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Get Lease: %v", err)
	}
	if leaseAfter.Spec.HolderIdentity != nil && *leaseAfter.Spec.HolderIdentity == oldLeader.holderIdentity() {
		t.Fatalf("Lease still held by stepped-down replica immediately after StepDown: %q", *leaseAfter.Spec.HolderIdentity)
	}

	// Peer must take over in well under leaseDuration (10s): this is what active release buys.
	waitCondition(t, 3*time.Second, "peer to become leader", peer.IsLeader)
	if elapsed := time.Since(start); elapsed > 3*time.Second {
		t.Fatalf("peer took %v to become leader after StepDown; want well under leaseDuration (10s)", elapsed)
	}

	// The stepped-down term's allocation context must have been cancelled (reaper/warmer stop here).
	select {
	case <-oldTermCancelled:
	case <-time.After(2 * time.Second):
		t.Fatal("OnStartedLeading context was not cancelled by StepDown; leader-only allocation would keep running")
	}

	// Hold the drain window well past several retry/acquire cycles: old replica must stay out, and
	// Route must never offer local service (forward=false) nor point at this replica's own address.
	time.Sleep(1200 * time.Millisecond)
	if oldLeader.IsLeader() {
		t.Fatal("stepped-down replica re-acquired leadership during its drain window")
	}
	if !peer.IsLeader() {
		t.Fatal("peer lost leadership during old replica's drain")
	}
	if addr, forward := oldLeader.Route(); !forward || addr == oldLeader.cfg.Address {
		t.Fatalf("drained Route = (%q, %v): must be forward=true and never self (%q)", addr, forward, oldLeader.cfg.Address)
	}
	cancel()
}

func TestStepDownDoesNotOverwriteAnotherHoldersLease(t *testing.T) {
	cs := fake.NewSimpleClientset()
	other := "byre-other|10.42.9.9:2222"
	one := int32(15)
	_, err := cs.CoordinationV1().Leases("byre-system").Create(context.Background(), &coordinationv1.Lease{
		ObjectMeta: metav1.ObjectMeta{Name: "byre-leader", Namespace: "byre-system"},
		Spec:       coordinationv1.LeaseSpec{HolderIdentity: &other, LeaseDurationSeconds: &one},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("seed lease: %v", err)
	}

	e := stepDownElector(t, cs, "byre-aaa", "10.42.2.10:2222", time.Second, 100*time.Millisecond)
	// Populate the elector's coordination client without running an election loop.
	e.runMu.Lock()
	e.coord = cs.CoordinationV1()
	e.runMu.Unlock()

	if err := e.StepDown(context.Background()); err != nil {
		t.Fatalf("StepDown: %v", err)
	}
	got, err := cs.CoordinationV1().Leases("byre-system").Get(context.Background(), "byre-leader", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("Get Lease: %v", err)
	}
	if got.Spec.HolderIdentity == nil || *got.Spec.HolderIdentity != other {
		t.Fatalf("StepDown overwrote another holder's Lease: got %v, want %q", got.Spec.HolderIdentity, other)
	}
	if e.IsLeader() || !e.draining.Load() {
		t.Fatal("StepDown did not mark the replica draining and non-leading")
	}
	// Even before any Run loop: Route must refuse, not serve locally.
	if addr, forward := e.Route(); !forward || addr != "" {
		t.Fatalf("Route after StepDown = (%q, %v), want (\"\", true)", addr, forward)
	}
}
