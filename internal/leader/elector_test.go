package leader

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes/fake"
	coordv1 "k8s.io/client-go/kubernetes/typed/coordination/v1"
	"k8s.io/client-go/rest"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelError}))
}

func testConfig() Config {
	return Config{
		Namespace:     "byre-system",
		LeaseName:     "byre-leader",
		Identity:      "byre-aaa",
		Address:       "10.42.2.10:2222",
		LeaseDuration: time.Second,
		RenewDeadline: 600 * time.Millisecond,
		RetryPeriod:   200 * time.Millisecond,
		Logger:        testLogger(),
	}
}

func TestValidateRejectsMissingFields(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*Config)
	}{
		{"namespace", func(c *Config) { c.Namespace = "" }},
		{"identity", func(c *Config) { c.Identity = "" }},
		{"address", func(c *Config) { c.Address = "" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := testConfig()
			tc.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatalf("Validate accepted a config without %s", tc.name)
			}
		})
	}
}

// A renew deadline at or beyond the lease duration means the holder can believe it still leads while a
// second replica has already taken over. ADR-0010 calls that the expensive failure, so the configuration
// is refused rather than clamped.
func TestValidateRejectsInvertedTimings(t *testing.T) {
	cfg := testConfig()
	cfg.RenewDeadline = cfg.LeaseDuration
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate accepted renew_deadline == lease_duration")
	}

	cfg = testConfig()
	cfg.RetryPeriod = cfg.RenewDeadline
	if err := cfg.Validate(); err == nil {
		t.Fatal("Validate accepted retry_period == renew_deadline")
	}
}

func TestLeaderAddressFrom(t *testing.T) {
	for _, tc := range []struct {
		holder string
		want   string
		ok     bool
	}{
		{"byre-aaa|10.42.2.10:2222", "10.42.2.10:2222", true},
		{"byre-aaa", "", false},                       // a replica built before this feature
		{"byre-aaa|", "", false},                      // an empty address is not an address
		{"|10.42.2.10:2222", "10.42.2.10:2222", true}, // odd but parseable
	} {
		got, ok := leaderAddressFrom(tc.holder)
		if got != tc.want || ok != tc.ok {
			t.Errorf("leaderAddressFrom(%q) = (%q, %v), want (%q, %v)", tc.holder, got, ok, tc.want, tc.ok)
		}
	}
}

// Before any election has completed there is no leader to forward to, and serving the connection here
// would be a second writer. Route must therefore say "forward, to nowhere" rather than "serve".
func TestRouteBeforeElectionRefusesRatherThanServing(t *testing.T) {
	e, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	addr, forward := e.Route()
	if !forward {
		t.Fatal("Route said serve before an election completed; that is a second writer")
	}
	if addr != "" {
		t.Fatalf("Route invented an address %q before any leader published one", addr)
	}
}

// The leader serves locally; nothing is forwarded from the replica that holds the lease.
func TestRouteAsLeaderServesLocally(t *testing.T) {
	e, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	self := e.cfg.Address
	e.leading.Store(true)
	e.leaderAddr.Store(&self)

	if addr, forward := e.Route(); forward || addr != "" {
		t.Fatalf("leader Route = (%q, %v), want (\"\", false)", addr, forward)
	}
}

// A follower forwards to the published leader, and never to itself.
func TestRouteAsFollowerForwards(t *testing.T) {
	e, err := New(testConfig())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	other := "10.42.2.11:2222"
	e.leaderAddr.Store(&other)

	addr, forward := e.Route()
	if !forward || addr != other {
		t.Fatalf("follower Route = (%q, %v), want (%q, true)", addr, forward, other)
	}
}

// electorFor builds an elector wired to one shared fake API server.
func electorFor(t *testing.T, cs *fake.Clientset, identity, address string) *Elector {
	t.Helper()
	cfg := testConfig()
	cfg.Identity = identity
	cfg.Address = address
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

// This is the assertion ADR-0010 asks for: two processes, one API server. Exactly one may lead, and the
// other must end up pointing at it.
//
// A fake coordination client is enough because the property under test is about our configuration
// (timings, holder identity, callbacks), not about etcd's linearizability: the election library arbitrates
// and is covered upstream.
func TestTwoElectorsYieldExactlyOneLeader(t *testing.T) {
	cs := fake.NewSimpleClientset()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	electors := []*Elector{
		electorFor(t, cs, "byre-aaa", "10.42.2.10:2222"),
		electorFor(t, cs, "byre-bbb", "10.42.2.11:2222"),
	}

	var wg sync.WaitGroup
	for _, e := range electors {
		wg.Add(1)
		go func(e *Elector) {
			defer wg.Done()
			_ = e.Run(ctx)
		}(e)
	}

	deadline := time.Now().Add(8 * time.Second)
	var leaders int
	for time.Now().Before(deadline) {
		leaders = 0
		for _, e := range electors {
			if e.IsLeader() {
				leaders++
			}
		}
		if leaders == 1 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if leaders != 1 {
		t.Fatalf("after settling, %d leaders; want exactly 1", leaders)
	}

	// The follower must know where the leader is: that is what makes it useful instead of a refusal.
	//
	// Poll rather than check once. The address arrives through OnNewLeader, which needs an informer cycle
	// after the leader writes the Lease, so a single read can legitimately see "forward, to nowhere" for a
	// moment — including under -race, where everything is slower. That window is real in production too
	// (documented as "connections are refused for up to one lease_duration after a leader change"), so the
	// assertion is "it converges", not "it was already there".
	var follower *Elector
	for _, e := range electors {
		if !e.IsLeader() {
			follower = e
		}
	}
	if follower == nil {
		t.Fatal("no follower among two electors")
	}
	var addr string
	var forward bool
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); {
		addr, forward = follower.Route()
		if forward && addr != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !forward || addr == "" {
		t.Fatalf("follower Route = (%q, %v) after 5s; want the leader's address", addr, forward)
	}

	cancel()
	wg.Wait()
}

// The defect this closes: the allocation work (recovering the table, reaping, warming) used to start
// unconditionally, so a follower created and reclaimed instances on its own schedule while the leader did
// the same — the exact double-writer ADR-0010 describes, and the reason `replicas: 2` had never shipped.
// OnStartedLeading is the only place that work may be started from.
func TestOnlyTheLeaderStartsAllocating(t *testing.T) {
	cs := fake.NewSimpleClientset()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var started []string
	var mu sync.Mutex

	mk := func(identity, address string) *Elector {
		cfg := testConfig() // 1s lease / 600ms renew / 200ms retry: a term that actually renews
		cfg.Identity = identity
		cfg.Address = address
		cfg.OnStartedLeading = func(context.Context) {
			mu.Lock()
			started = append(started, identity)
			mu.Unlock()
		}
		e, err := New(cfg)
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		e.restConfigFn = func() (*rest.Config, error) { return &rest.Config{}, nil }
		e.newCoordination = func(*rest.Config) (coordv1.CoordinationV1Interface, error) {
			return cs.CoordinationV1(), nil
		}
		return e
	}

	electors := []*Elector{
		mk("byre-aaa", "10.42.2.10:2222"),
		mk("byre-bbb", "10.42.2.11:2222"),
	}
	var wg sync.WaitGroup
	for _, e := range electors {
		wg.Add(1)
		go func(e *Elector) { defer wg.Done(); _ = e.Run(ctx) }(e)
	}

	// Wait for exactly one leader, then let any stray callback fire before counting.
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		n := 0
		for _, e := range electors {
			if e.IsLeader() {
				n++
			}
		}
		if n == 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)

	mu.Lock()
	got := append([]string(nil), started...)
	mu.Unlock()
	if len(got) != 1 {
		t.Fatalf("allocation started %d times (%v); only the leader may start it", len(got), got)
	}
	if got[0] != "byre-aaa" && got[0] != "byre-bbb" {
		t.Fatalf("unexpected starter %q", got[0])
	}
	cancel()
	wg.Wait()
}
