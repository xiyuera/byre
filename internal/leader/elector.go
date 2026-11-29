// Package leader elects one byre replica to own instances, and tells the others where to forward.
//
// Why this exists: ADR-0010 records that two replicas without coordination both adopt the same object
// for the same identity, both believe they hold it, and hand the same instance to two clients. Each
// process's own log stays consistent, so the failure is invisible from the inside. The gate was "leader
// election or CAS before replicas: 2"; this is the leader election half.
//
// Division of labour, which is the whole design:
//
//   - the leader is the only process that may create, bind or release an instance. It behaves exactly
//     like a single replica did, so nothing in internal/lease changes.
//   - a follower owns nothing. Before the SSH handshake it forwards the raw TCP stream to the leader and
//     keeps no state about it, which means a follower can be killed at any moment without losing a lease.
//
// The address a follower dials travels in the Lease's holderIdentity field ("<pod>|<ip:port>"). It is a
// string the election library treats as opaque, and putting it there avoids a headless Service: the
// follower reads the same object it already reads to learn who leads.
package leader

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	coordinationv1 "k8s.io/client-go/kubernetes/typed/coordination/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
)

// Defaults are the values Kubernetes itself uses for kube-controller-manager. They are deliberately not
// tighter: the cost of a false failover is two leaders for one renewal window, and ADR-0010 says what that
// costs. The cost of a slow failover is a few seconds of refusals, which a client retries through.
const (
	DefaultLeaseDuration = 15 * time.Second
	DefaultRenewDeadline = 10 * time.Second
	DefaultRetryPeriod   = 2 * time.Second
	DefaultLeaseName     = "byre-leader"
)

// Config describes one replica's participation in the election.
type Config struct {
	// Kubeconfig is where to find the cluster. Empty means in-cluster credentials.
	Kubeconfig string
	// Namespace holds the Lease object. It does not have to be the instance namespace, but keeping them
	// together means one Role covers both.
	Namespace string
	// LeaseName is the Lease object. Defaults to DefaultLeaseName.
	LeaseName string
	// Identity is this replica's name in the election, normally the pod name. It must be unique per pod.
	Identity string
	// Address is what a follower dials to reach this replica, "<ip>:<port>". It is published only while
	// this replica leads; a follower never reads its own.
	Address string

	LeaseDuration time.Duration
	RenewDeadline time.Duration
	RetryPeriod   time.Duration

	// OnStartedLeading runs once per leadership term, in its own goroutine. It is where the allocation
	// work belongs: recovering the table, watching for deletions, reaping and warming are all writes, and
	// a follower that did them would be the second writer ADR-0010 warns about. The context is cancelled
	// when this term ends, so the work stops without coordinating with OnStoppedLeading.
	OnStartedLeading func(context.Context)
	// OnStoppedLeading runs when this replica stops leading. Use it only for things the cancelled context
	// does not cover.
	OnStoppedLeading func()

	Logger *slog.Logger
}

func (c *Config) defaults() {
	if c.LeaseName == "" {
		c.LeaseName = DefaultLeaseName
	}
	if c.LeaseDuration == 0 {
		c.LeaseDuration = DefaultLeaseDuration
	}
	if c.RenewDeadline == 0 {
		c.RenewDeadline = DefaultRenewDeadline
	}
	if c.RetryPeriod == 0 {
		c.RetryPeriod = DefaultRetryPeriod
	}
	if c.Logger == nil {
		c.Logger = slog.Default()
	}
}

// Validate rejects configurations that would elect two replicas or none.
func (c Config) Validate() error {
	var missing []string
	if c.Namespace == "" {
		missing = append(missing, "namespace")
	}
	if c.Identity == "" {
		missing = append(missing, "identity")
	}
	if c.Address == "" {
		missing = append(missing, "address")
	}
	if len(missing) > 0 {
		return fmt.Errorf("leader election: %s required", strings.Join(missing, ", "))
	}
	if c.RenewDeadline >= c.LeaseDuration {
		return fmt.Errorf("leader election: renew deadline %s must be shorter than lease duration %s", c.RenewDeadline, c.LeaseDuration)
	}
	if c.RetryPeriod >= c.RenewDeadline {
		return fmt.Errorf("leader election: retry period %s must be shorter than renew deadline %s", c.RetryPeriod, c.RenewDeadline)
	}
	return nil
}

// Elector participates in the election and answers the two questions the front end asks.
//
// Both answers are read on the connection path, so they are atomic scalars rather than a mutex: a
// follower handling a thousand connections must not contend with a renewal goroutine.
type Elector struct {
	cfg Config
	log *slog.Logger

	leading    atomic.Bool
	leaderAddr atomic.Pointer[string]

	// elected counts how many times this replica became leader. It is a diagnostic: a value that keeps
	// climbing on both pods is a sign the Lease is being lost, not that the cluster is healthy.
	elected atomic.Int64
	// lostRenewal counts transitions out of leadership.
	lostRenewal atomic.Int64

	// NewCoordination and RestConfigFn are test seams. Production builds a client from the configuration; a
	// test supplies a fake so two electors can race against one API server without a cluster. Nil means the
	// real path.
	newCoordination func(*rest.Config) (coordinationv1.CoordinationV1Interface, error)
	restConfigFn    func() (*rest.Config, error)
}

// New validates the configuration and builds an elector that has not run yet.
func New(cfg Config) (*Elector, error) {
	cfg.defaults()
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return &Elector{cfg: cfg, log: cfg.Logger}, nil
}

// holderIdentity is what the election library compares, and what a follower parses to find the leader's
// address. The address is part of the string on purpose: see the package comment.
func (e *Elector) holderIdentity() string {
	return e.cfg.Identity + "|" + e.cfg.Address
}

// leaderAddressFrom parses a holderIdentity written by holderIdentity. It reports ok=false for a value
// that carries no address, which is what an older binary in a mixed-version rollout writes.
func leaderAddressFrom(holder string) (addr string, ok bool) {
	i := strings.LastIndex(holder, "|")
	if i < 0 || i == len(holder)-1 {
		return "", false
	}
	return holder[i+1:], true
}

// Run blocks until ctx is cancelled, re-entering the election after every lost lease.
//
// Losing a lease does not stop this process: it stops leading. The instances it already handed out stay
// in use by their clients, which is the behaviour a rolling update depends on, and the process becomes a
// follower that forwards new connections to whoever won. Exiting instead would drop live sessions on a
// lease flap that the clients cannot see the reason for.
func (e *Elector) Run(ctx context.Context) error {
	restCfg, err := e.restConfig()
	if err != nil {
		return err
	}
	// The coordination sub-client, not the full clientset: this binary is shipped as a static blob and
	// has no use for the other twenty API groups.
	newClient := e.newCoordination
	if newClient == nil {
		newClient = func(c *rest.Config) (coordinationv1.CoordinationV1Interface, error) {
			return coordinationv1.NewForConfig(c)
		}
	}
	coordination, err := newClient(restCfg)
	if err != nil {
		return fmt.Errorf("leader election client: %w", err)
	}

	lock := &resourcelock.LeaseLock{
		LeaseMeta: metav1.ObjectMeta{Name: e.cfg.LeaseName, Namespace: e.cfg.Namespace},
		Client:    coordination,
		LockConfig: resourcelock.ResourceLockConfig{
			Identity: e.holderIdentity(),
		},
	}

	for {
		if ctx.Err() != nil {
			return nil
		}
		elector, err := leaderelection.NewLeaderElector(leaderelection.LeaderElectionConfig{
			Lock:          lock,
			LeaseDuration: e.cfg.LeaseDuration,
			RenewDeadline: e.cfg.RenewDeadline,
			RetryPeriod:   e.cfg.RetryPeriod,
			Callbacks: leaderelection.LeaderCallbacks{
				OnStartedLeading: func(ctx context.Context) {
					e.leading.Store(true)
					e.elected.Add(1)
					self := e.cfg.Address
					e.leaderAddr.Store(&self)
					e.log.Info("became leader",
						"identity", e.cfg.Identity,
						"lease", e.cfg.LeaseName,
						"address", self,
					)
					if e.cfg.OnStartedLeading != nil {
						// Its own goroutine: this callback runs on the election loop, and allocation work
						// (recovery, warming) must not delay a renewal.
						go e.cfg.OnStartedLeading(ctx)
					}
				},
				OnStoppedLeading: func() {
					if e.cfg.OnStoppedLeading != nil {
						e.cfg.OnStoppedLeading()
					}
					wasLeading := e.leading.Swap(false)
					// Keep the last known address: it is what this replica forwards to until the next
					// holder publishes itself, and refusing traffic is worse than forwarding to a replica
					// that is about to be replaced by us.
					if wasLeading {
						e.lostRenewal.Add(1)
						e.log.Warn("stopped leading",
							"identity", e.cfg.Identity,
							"lease", e.cfg.LeaseName,
							"action", "new connections are forwarded to the holder; live sessions continue",
						)
					}
				},
				OnNewLeader: func(identity string) {
					if identity == e.holderIdentity() {
						return
					}
					if addr, ok := leaderAddressFrom(identity); ok {
						e.leaderAddr.Store(&addr)
						e.log.Info("leader is another replica", "holder", identity, "address", addr)
						return
					}
					// A holder that publishes no address is a replica built before this feature. It leads,
					// and this process cannot forward to it — being explicit beats dialling something
					// arbitrary.
					e.log.Warn("leader publishes no address; cannot forward",
						"holder", identity,
						"action", "upgrade every replica to a build that publishes one",
					)
				},
			},
			// We are not kube-controller-manager: a release on cancel would give up the lease during a
			// graceful shutdown while sessions are still being drained on this pod.
			ReleaseOnCancel: false,
			Name:            "byre",
		})
		if err != nil {
			return fmt.Errorf("leader election: %w", err)
		}

		elector.Run(ctx)

		if ctx.Err() != nil {
			return nil
		}
		// Run returned without the context ending: the lease was lost and not re-acquired within the
		// retry budget. Back off one retry period and enter again.
		e.log.Info("re-entering the election", "after", e.cfg.RetryPeriod)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(e.cfg.RetryPeriod):
		}
	}
}

func (e *Elector) restConfig() (*rest.Config, error) {
	if e.restConfigFn != nil {
		return e.restConfigFn()
	}
	if e.cfg.Kubeconfig != "" {
		cfg, err := clientcmd.BuildConfigFromFlags("", e.cfg.Kubeconfig)
		if err != nil {
			return nil, fmt.Errorf("leader election kubeconfig %s: %w", e.cfg.Kubeconfig, err)
		}
		return cfg, nil
	}
	cfg, err := rest.InClusterConfig()
	if err != nil {
		return nil, fmt.Errorf("leader election has no kubeconfig and no in-cluster credentials: %w", err)
	}
	return cfg, nil
}

// Route answers what the front end should do with a connection that has not been authenticated yet.
//
//	("", false)   serve it here — this replica is the leader
//	(addr, true)  forward the raw stream to addr
//	("", true)    there is no leader to forward to; refuse the connection
//
// The third case only happens before the first election completes, or when every replica is a build that
// predates this feature. Refusing is deliberate: serving it here would be a second writer, and ADR-0010
// is about how quiet that failure is.
func (e *Elector) Route() (string, bool) {
	if e.leading.Load() {
		return "", false
	}
	if p := e.leaderAddr.Load(); p != nil && *p != "" && *p != e.cfg.Address {
		return *p, true
	}
	return "", true
}

// IsLeader reports whether this replica currently holds the lease.
func (e *Elector) IsLeader() bool { return e.leading.Load() }

// Stats is for the metrics endpoint: enough to tell "one leader" from "two leaders flapping".
type Stats struct {
	Leading     bool
	Elected     int64
	LostRenewal int64
	LeaderAddr  string
}

// Stats returns a consistent-enough snapshot for a scrape.
func (e *Elector) Stats() Stats {
	s := Stats{Leading: e.leading.Load(), Elected: e.elected.Load(), LostRenewal: e.lostRenewal.Load()}
	if p := e.leaderAddr.Load(); p != nil {
		s.LeaderAddr = *p
	}
	return s
}

// ErrNotConfigured is returned by the helper that builds an elector from optional configuration, so a
// caller can tell "single replica by design" from "misconfigured".
var ErrNotConfigured = errors.New("leader election not configured")
