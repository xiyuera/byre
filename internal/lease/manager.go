// Package lease decides which instance an identity talks to, and for how long.
//
// The invariant everything else depends on (ADR-0002): one identity has at most one live lease, and a
// lease outlives individual TCP connections. A reconnect within the lease window must return the same
// instance, because the client is not going to re-sync what it already synced.
package lease

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/xiyuera/byre/internal/backend"
	"github.com/xiyuera/byre/internal/lease/crd"
	"github.com/xiyuera/byre/internal/metrics"
)

// defaultLivenessTimeout bounds the "does this instance still exist" read taken on the reuse path. It is
// short on purpose: an apiserver that cannot answer within this window produces an *inconclusive* probe,
// and an inconclusive probe keeps the lease. Waiting longer would turn an API blip into a slow connect
// for every client.
const defaultLivenessTimeout = 2 * time.Second

// maxBindRetries bounds how many times Acquire discards an instance because another process already
// holds the identity. Small on purpose: the point of the store is that exactly one process wins, so a
// repeated loss means the other holder is not going away, and spinning is worse than an error the
// caller can act on.
const maxBindRetries = 3

// The two numbers behind the reaper's sweep for instances that belong to nobody.
//
// reclaimEvery is how often a List is spent on the question. It is deliberately not the reap interval: a
// reap is arithmetic on the lease table, while a sweep is an API call, and one every 30 seconds for a
// condition that only a crash or a failed release produces is noise.
//
// reclaimAge is the age an anonymous instance must exceed before it can be destroyed. It is the guard
// that makes the sweep safe rather than clever: a create that is still waiting for its endpoint is
// invisible to the lease table (the instance has no ID yet), so only age separates "abandoned" from
// "in flight". It must therefore stay comfortably above the largest provider.ready_timeout.
const (
	defaultReclaimEvery = 5 * time.Minute
	defaultReclaimAge   = 15 * time.Minute
)

// defaultTouchInterval bounds how often the idle clock is written to the store.
//
// The clock has to be durable (a restart used to reset it to "now", which is the defect this
// interval exists to fix), but it must not become an API write per connection or per keepalive. One
// write per identity per five minutes is enough: the worst a crash can lose is five minutes of
// activity, which is far below any sane ttl.
const defaultTouchInterval = 5 * time.Minute

// entryState is the lifecycle of one table row. Each state says what a caller may do with the entry:
//
//	pending   an instance is being created; another connection for the same identity waits for the
//	          outcome instead of creating a second instance
//	leased    the instance is usable and can be referenced by another connection
//	draining  the backend is destroying the instance; the row is on its way out and must not be reused
//
// The distinction exists because "an instance exists" and "the table says who owns it" are two facts
// that a backend call separates in time.
type entryState uint8

const (
	statePending entryState = iota
	stateLeased
	stateDraining
)

func (s entryState) String() string {
	switch s {
	case statePending:
		return "pending"
	case stateLeased:
		return "leased"
	case stateDraining:
		return "draining"
	default:
		return "unknown"
	}
}

// Entry is one live lease.
type Entry struct {
	Identity string
	Backend  string
	Instance backend.Instance

	Created  time.Time
	LastSeen time.Time

	// refs counts open connections. A lease with refs > 0 is never reaped.
	refs int

	state entryState
	// done is closed when the entry leaves pending (it became leased, or creation failed) or leaves
	// draining (the instance is gone). Waiters block on this channel rather than on the manager mutex,
	// which is what keeps one slow backend call from stopping every other identity.
	done chan struct{}

	// adopted marks a lease rebuilt from an existing object at startup. Such a lease has refs == 0 by
	// definition (no connection has arrived yet), which is why it must be reported separately from the
	// ordinary idle count: an operator watching "active back to its old value" would otherwise compare
	// against a number that is structurally zero.
	adopted bool

	// unpersisted marks a lease the store never recorded. It happens when the store is unreachable at
	// the moment the lease becomes usable, and it is load-bearing rather than cosmetic: while this is
	// set, the CR does not say this identity is bound, so another replica would happily hand out a
	// second instance. The reuse path retries the write, so a transient outage repairs itself; a
	// permanent one is visible as byre_leases_unpersisted.
	unpersisted bool

	// persistedSeen is the LastSeen value the store last accepted. Zero means "nothing written yet".
	// It is what makes the touch throttled: the clock moves on every connection and keepalive, but
	// only the part that moved past touchEvery is worth an API write.
	persistedSeen time.Time
}

// Refs reports the number of open connections.
func (e *Entry) Refs() int { return e.refs }

// State reports the lifecycle state of the row (draining and pending rows are not returned by Lookup).
func (e *Entry) State() string { return e.state.String() }

// Manager owns the identity → lease table.
type Manager struct {
	ttl   time.Duration
	grace time.Duration
	now   func() time.Time

	backends map[string]backend.Backend

	// livenessTimeout bounds the existence check on the reuse path; see defaultLivenessTimeout.
	livenessTimeout time.Duration

	// deadInstances counts leases dropped because their instance was gone. It is the number the incident
	// had no way to show: leases kept pointing at deleted pods and nothing in the process said so.
	deadInstances  atomic.Int64
	livenessErrors atomic.Int64

	mu         sync.Mutex
	byIdentity map[string]*Entry
	pools      map[string]*pool
	logger     *slog.Logger
	adopted    int
	discarded  int
	reclaimed  int

	// store persists the binding so a restart and a second replica read the same truth (ADR-0013).
	// nil means "in-memory only", which is the correct mode for backends that provision nothing
	// (`endpoints`, `command`): there is no cluster to hold a CR, and no second replica to agree with.
	store LeaseStore

	// unusable counts consecutive session-open failures per instance. Keyed by instance rather than by
	// identity: a replacement must start at zero, and an identity can be rebound while the old count is
	// still interesting only for the log line. Cleared by NoteHealthy.
	//
	// This exists for the failure no other check can see: the object exists, the port is open,
	// authentication succeeds, and the sshd refuses every channel anyway (ADR-0013, part 5).
	unusable map[string]int
	// names maps a fingerprint to the configured stable name (identities[].name). Read on the write
	// path only, to fill spec.name of the CR; the lease key stays the fingerprint, because that is
	// what a connection authenticates as.
	names map[string]string

	// allowed is the set of identities this process is configured to serve, without the "SHA256:" label.
	// Nil means no restriction, which is the behaviour before this existed.
	//
	// It exists because adoption is not owner-scoped: List returns every annotated instance the
	// credentials can see, so without this a process pointed at a shared namespace takes over its
	// neighbours' leases -- and once their ttl expires, the reaper releases their instances. That is not
	// hypothetical, it is how a canary once deleted a production fleet.
	allowed map[string]bool
	// retired is the explicit set of identities this deployment once served and may reclaim from the
	// store (never from the TTL reaper). retiredGrace and retiredSince guard the grace period.
	retired      map[string]bool
	retiredGrace time.Duration
	retiredSince map[string]time.Time
	// storeRowsUnmanaged mirrors byre_store_rows_unmanaged (store rows with no in-memory lease).
	storeRowsUnmanaged atomic.Int64
	// persistErrors counts failed writes to store. A non-zero value means the table and the CR are
	// out of step -- the number an operator needs before blaming the backend.
	persistErrors atomic.Int64

	// reap-age bookkeeping for the sweep; see defaultReclaimEvery.
	reclaimEvery time.Duration
	reclaimAge   time.Duration
	lastReclaim  time.Time

	// touchEvery is how far the idle clock must advance before it is written back; see
	// defaultTouchInterval. Tests lower it so a sweep is observable without sleeping for minutes.
	touchEvery time.Duration
}

// SetLogger attaches a logger (optional).
func (m *Manager) SetLogger(l *slog.Logger) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.logger = l
}

// SetStore makes the manager persist bindings (ADR-0013). Call it before the first Acquire.
//
// A manager without a store keeps its table in memory, which is the only option for backends with no
// cluster behind them: `endpoints` and `command` provision nothing, so there is nothing for a second
// replica to agree about and no CRD installed to hold it.
func (m *Manager) SetStore(s LeaseStore) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.store = s
}

// SetIdentityNames gives the manager the fingerprint -> stable name mapping. Optional: a CR written
// without it carries no spec.name, and an operator reading `kubectl get byreleases` sees the
// fingerprint instead.
func (m *Manager) SetIdentityNames(names map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.names = names
}

// SetAllowedIdentities limits adoption and recovery to the identities this process serves. Fingerprints
// are compared without the "SHA256:" label, which is how the SSH layer reports them and what the lease
// key is built from.
//
// Pass every configured identity, not only the named ones. An empty list disables the restriction, which
// is what a manager built by an embedder or a test gets.
//
// Adopting an instance is not reversible by inspection: once it is in the table, the reaper will release
// it when the ttl expires. In a shared namespace that means a process can destroy instances belonging to
// a deployment it knows nothing about, so "which identities are mine" has to be answerable here rather
// than inferred from an annotation somebody else wrote.
func (m *Manager) SetAllowedIdentities(fingerprints []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(fingerprints) == 0 {
		m.allowed = nil
		return
	}
	set := make(map[string]bool, len(fingerprints))
	for _, fp := range fingerprints {
		set[strings.TrimPrefix(fp, "SHA256:")] = true
	}
	m.allowed = set
}

// identityAllowed reports whether this process serves an identity. Call it with mu held.
func (m *Manager) identityAllowed(id string) bool {
	return m.allowed == nil || m.allowed[id]
}

// PersistErrors reports how many bindings could not be written. A non-zero value means the CR and
// the in-memory table disagree -- the number an operator needs before blaming the backend.
func (m *Manager) PersistErrors() int64 { return m.persistErrors.Load() }

// persist writes the binding for a lease that has just become usable. A manager with no store is a
// no-op, not an error: in-memory is a supported mode.
func (m *Manager) persist(ctx context.Context, e Entry) error {
	m.mu.Lock()
	store, name, known := m.store, m.names[e.Identity], len(m.names)
	m.mu.Unlock()
	if store == nil {
		return nil
	}
	if name == "" && known > 0 && m.log() != nil {
		// A configured name that does not reach the object is worse than no name feature at all: a
		// persistent home is derived from it, so a silent miss means a fresh home on every acquisition.
		m.log().Warn("identity has no configured name though names are configured",
			"identity", shortIdentity(e.Identity), "backend", e.Backend, "configured_names", known)
	}
	return store.Put(ctx, StoredBinding{
		Identity:    e.Identity,
		Name:        name,
		Backend:     e.Backend,
		Instance:    e.Instance.ID,
		InstanceUID: e.Instance.UID,
	})
}

// recordAdopted writes the row for a lease that was taken over from its annotation alone.
//
// An existing row is not a failure. Adoption lists objects and then writes, so another replica can
// record the same identity in between: if the row it wrote names the instance we adopted, the binding
// is already correct and nothing is left to do. If it names a different instance, the store wins
// (ADR-0013) -- this lease is the leftover, and returning an error is what marks it unpersisted, which
// is precisely the condition the gauge reports.
func (m *Manager) recordAdopted(ctx context.Context, e Entry) error {
	err := m.persist(ctx, e)
	if err == nil || !errors.Is(err, ErrBindingExists) {
		return err
	}
	b, ok, listErr := m.storedBinding(ctx, e.Identity)
	if listErr != nil {
		return fmt.Errorf("%w (and the table could not be re-read: %v)", err, listErr)
	}
	if ok && b.Instance == e.Instance.ID {
		return nil
	}
	return fmt.Errorf("%w: the table binds %s to %q", err, shortIdentity(e.Identity), b.Instance)
}

// storedBinding reads one binding back from the store. It exists for the adoption race above: the
// store's Put cannot report *what* it found, and the answer decides whether a lease is recorded or
// merely stranded.
func (m *Manager) storedBinding(ctx context.Context, identity string) (StoredBinding, bool, error) {
	m.mu.Lock()
	store := m.store
	m.mu.Unlock()
	if store == nil {
		return StoredBinding{}, false, nil
	}
	all, err := store.List(ctx)
	if err != nil {
		return StoredBinding{}, false, err
	}
	for _, b := range all {
		if b.Identity == identity {
			return b, true, nil
		}
	}
	return StoredBinding{}, false, nil
}

// forget removes a binding. No store means in-memory only, which is not an error.
func (m *Manager) forget(ctx context.Context, identity string) error {
	m.mu.Lock()
	store := m.store
	m.mu.Unlock()
	if store == nil {
		return nil
	}
	return store.Delete(ctx, identity)
}

// markUnpersisted records that a lease exists only in memory. Both markers check the instance ID, so a
// lease that was replaced while a write was in flight is never wrongly flagged or cleared.
func (m *Manager) markUnpersisted(identity, instanceID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.byIdentity[identity]; ok && e.Instance.ID == instanceID {
		e.unpersisted = true
	}
}

// touchStore writes the idle clock for one lease and records it as persisted.
//
// A lease that disappeared under the touch is not an error: the row was released while the sweep was
// in flight, and counting that as a store failure would make a normal race look like an outage.
// Only the row the touch was taken from is stamped, so a lease that was replaced mid-write cannot
// inherit an older timestamp.
func (m *Manager) touchStore(ctx context.Context, identity, instanceID string, at time.Time) error {
	m.mu.Lock()
	store := m.store
	m.mu.Unlock()
	if store == nil {
		return nil
	}
	if err := store.Touch(ctx, identity, at); err != nil {
		if errors.Is(err, ErrBindingNotFound) {
			return nil
		}
		return fmt.Errorf("touch the lease for %s: %w", shortIdentity(identity), err)
	}
	m.mu.Lock()
	if e, ok := m.byIdentity[identity]; ok && e.Instance.ID == instanceID && at.After(e.persistedSeen) {
		e.persistedSeen = at
	}
	m.mu.Unlock()
	return nil
}

// markPersisted clears the flag after a successful retry.
func (m *Manager) markPersisted(identity, instanceID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.byIdentity[identity]; ok && e.Instance.ID == instanceID {
		e.unpersisted = false
	}
}

// UnpersistedCount reports how many live leases the store does not know about. Anything above zero is a
// correctness problem while a second replica exists -- that replica cannot see these bindings, so it
// could hand the same identity a different instance. It is a gauge rather than a counter because the
// condition can heal, and an operator wants to know whether it is currently true.
func (m *Manager) UnpersistedCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, e := range m.byIdentity {
		if e.unpersisted {
			n++
		}
	}
	return n
}

// New builds a manager over the given drivers. Keys are backend names.
func New(ttl, grace time.Duration, backends map[string]backend.Backend) (*Manager, error) {
	if ttl <= 0 {
		return nil, fmt.Errorf("lease: ttl must be > 0, got %s", ttl)
	}
	if grace < 0 {
		return nil, fmt.Errorf("lease: grace must be >= 0, got %s", grace)
	}
	if len(backends) == 0 {
		return nil, fmt.Errorf("lease: at least one backend is required")
	}
	return &Manager{
		ttl:             ttl,
		grace:           grace,
		now:             time.Now,
		livenessTimeout: defaultLivenessTimeout,
		reclaimEvery:    defaultReclaimEvery,
		reclaimAge:      defaultReclaimAge,
		touchEvery:      defaultTouchInterval,
		backends:        backends,
		byIdentity:      make(map[string]*Entry),
	}, nil
}

// Acquire returns a snapshot of the identity's live lease, creating one if there is none. The lease is
// marked as referenced by one connection; the caller must call ReleaseConn when that connection ends.
//
// The manager mutex is only ever held for map updates and field arithmetic. Everything that can block
// on the outside world — creating an instance, binding it to an identity, checking that it still
// exists, destroying it — happens outside the lock, so a backend that is slow for one identity does
// not delay Lookup, KeepAlive, Stats, ReleaseConn or another identity's Acquire.
//
// The snapshot is a copy on purpose: the manager keeps mutating refs/LastSeen under its own lock, and
// handing out the internal pointer would race with the reaper.
func (m *Manager) Acquire(ctx context.Context, identity, backendName string) (Entry, error) {
	// Losing the bind race is transient: the winner may release at any moment, so one retry is worth
	// making. An unbounded retry is not -- if a second replica holds this identity indefinitely, this
	// loop would burn a core forever and the caller would never get an answer.
	bindRetries := 0
	for {
		m.mu.Lock()
		if e, ok := m.byIdentity[identity]; ok {
			switch e.state {
			case stateLeased:
				if e.Backend != backendName {
					// The mapping changed under a live lease: refuse rather than silently move the client.
					m.mu.Unlock()
					return Entry{}, fmt.Errorf("identity %s is already leased on backend %q, not %q", identity, e.Backend, backendName)
				}
				e.refs++
				e.LastSeen = m.now()
				snap := *e
				m.mu.Unlock()

				// A lease the store never recorded is one another replica cannot see. Retrying the write
				// here is what makes a transient store outage self-healing: the lease keeps working, and
				// the moment the API server answers again the binding appears. A permanent outage stays
				// visible as byre_leases_unpersisted rather than silently permitting a second instance.
				if snap.unpersisted {
					if perr := m.persist(ctx, snap); perr != nil {
						m.persistErrors.Add(1)
					} else {
						m.markPersisted(identity, snap.Instance.ID)
						snap.unpersisted = false
					}
				}

				// A lease is worth reusing only while the object behind it still exists. This is checked
				// on every reuse, not on a timer: the window being closed is exactly one connection, and
				// a timer would reproduce the defect with a shorter delay. The probe is a backend round
				// trip and therefore runs with no lock held — a slow apiserver for one identity must not
				// stop the other identities — and it validates the snapshot's own instance ID, so a lease
				// that was replaced while the probe was in flight is never dropped by this call.
				gone, probeErr := m.instanceGone(ctx, &snap)
				if !gone {
					if probeErr != nil {
						// The backend could not answer. Keeping the lease is the conservative choice:
						// dropping it would destroy an instance that is probably alive, and its files
						// with it.
						m.livenessErrors.Add(1)
						if log := m.log(); log != nil {
							log.Warn("instance liveness unknown; keeping the lease",
								"identity", shortIdentity(identity), "backend", snap.Backend,
								"instance", snap.Instance.ID, "error", probeErr,
								"action", "lease kept; an inconclusive probe is not a deletion")
						}
					}
					// The instance exists, but existing is not the whole question: a claim can outlive
					// the sandbox it selected, and the replacement has a new address under the same
					// claim. Refresh before handing the lease out, so a reconnect is not dialled at a
					// name that stopped resolving while the lease was idle.
					fresh, stale, refreshErr := m.refreshAddr(ctx, &snap)
					if stale {
						m.dropStale(identity, snap.Instance.ID, "instance no longer exists (address refresh)", refreshErr)
						continue
					}
					metrics.ObserveAcquire(backendName, "reuse")
					return fresh, nil
				}

				// The object is gone. Drop the row — only if the table still points at this very
				// instance — and loop: this connection provisions the replacement the client needs,
				// instead of being handed an error it cannot act on.
				m.dropStale(identity, snap.Instance.ID, "instance no longer exists", probeErr)
				continue
			case statePending, stateDraining:
				// Creation or teardown for this identity is already in flight. Wait for it and re-read
				// the table: we either join the new lease or create one ourselves.
				wait := e.done
				m.mu.Unlock()
				select {
				case <-wait:
					continue
				case <-ctx.Done():
					return Entry{}, fmt.Errorf("wait for identity %s: %w", identity, ctx.Err())
				}
			}
		}

		drv, ok := m.backends[backendName]
		if !ok {
			m.mu.Unlock()
			return Entry{}, fmt.Errorf("unknown backend %q", backendName)
		}

		// Claim the identity before talking to the backend. The placeholder is what a second connection
		// for this identity waits on, and it is the only thing that keeps two goroutines from creating
		// two instances for one identity — the lease exists to prevent exactly that.
		pending := &Entry{
			Identity: identity,
			Backend:  backendName,
			state:    statePending,
			done:     make(chan struct{}),
		}
		m.byIdentity[identity] = pending
		m.mu.Unlock()

		in, fromPool, err := m.provision(ctx, drv, backendName, identity)

		m.mu.Lock()
		if err != nil {
			if cur, ok := m.byIdentity[identity]; ok && cur == pending {
				delete(m.byIdentity, identity)
			}
			close(pending.done)
			m.mu.Unlock()
			return Entry{}, err
		}
		now := m.now()
		pending.Instance = in
		pending.Created = now
		pending.LastSeen = now
		pending.refs = 1
		pending.state = stateLeased
		close(pending.done)
		snap := *pending
		m.mu.Unlock()

		// Persist the binding after the table says the lease is usable, so a failure here has a
		// well-defined state to roll back to. This is one of only two write paths (the other is
		// release); nothing on the per-connection path touches the store.
		if err := m.persist(ctx, snap); err != nil {
			// Which failure this is decides the response:
			//
			//   ErrBindingExists -- another replica bound this identity first. Dropping our instance
			//   and re-reading is the only correct move: handing out two instances for one identity
			//   is the exact defect the store exists to prevent.
			//
			//   anything else -- the store is unreachable. Counting it and keeping the lease is the
			//   recoverable choice; destroying a working instance over a bookkeeping error would take
			//   the client's files with it.
			if errors.Is(err, ErrBindingExists) {
				if log := m.log(); log != nil {
					log.Warn("identity bound elsewhere; discarding the instance we just created",
						"identity", shortIdentity(identity), "backend", backendName,
						"instance", snap.Instance.ID, "action", "release and re-acquire")
				}
				m.mu.Lock()
				if cur, ok := m.byIdentity[identity]; ok && cur.Instance.ID == snap.Instance.ID {
					delete(m.byIdentity, identity)
				}
				m.mu.Unlock()
				// Hand the instance back directly rather than through release: release also closes
				// the entry's done channel, and snap is a copy sharing that channel -- closing it a
				// second time panics. The table row is already gone, so only the backend call is owed.
				if drv := m.driver(snap.Backend); drv != nil {
					if relErr := drv.Release(ctx, snap.Instance); relErr != nil {
						metrics.IncReleaseError()
						if log := m.log(); log != nil {
							log.Warn("could not release the instance we lost the bind race for; it is an orphan",
								"identity", shortIdentity(identity), "instance", snap.Instance.ID, "error", relErr)
						}
					}
				}
				bindRetries++
				if bindRetries > maxBindRetries {
					return Entry{}, fmt.Errorf(
						"identity %s is bound by another process and did not release after %d attempts: %w",
						shortIdentity(identity), maxBindRetries, ErrBindingExists)
				}
				continue
			}
			m.persistErrors.Add(1)
			m.markUnpersisted(identity, snap.Instance.ID)
			if log := m.log(); log != nil {
				log.Error("could not persist the binding; the table and the store are out of step",
					"identity", shortIdentity(identity), "backend", backendName,
					"instance", snap.Instance.ID, "error", err,
					"action", "lease kept; the write is retried on the next reuse")
			}
		}

		if fromPool {
			// Refill after the checkout, never during it.
			go m.refill(backendName)
		}
		return snap, nil
	}
}

// provision obtains an instance for identity: warm capacity first, then the driver, then the binding
// that makes a restart survivable. It is the whole of Acquire that talks to a backend and therefore
// runs with no manager lock held.
func (m *Manager) provision(ctx context.Context, drv backend.Backend, backendName, identity string) (backend.Instance, bool, error) {
	var in backend.Instance
	var fromPool bool
	if p := m.pool(backendName); p != nil {
		in, fromPool = p.take()
	}
	if !fromPool {
		var err error
		// Warm capacity first: an instance that already exists is the difference between a 300ms and a
		// 30s first connection. The pool is refilled after the checkout, never during it.
		in, err = drv.Acquire(ctx, identity)
		if err != nil {
			metrics.ObserveAcquire(backendName, "error")
			return backend.Instance{}, false, fmt.Errorf("acquire on backend %q: %w", backendName, err)
		}
	}
	if err := in.Validate(); err != nil {
		// The driver created something it cannot describe. Hand it back before returning: an instance
		// that no lease references and no driver tracks is an orphan only `kubectl get` can find.
		_ = drv.Release(ctx, in)
		metrics.ObserveAcquire(backendName, "error")
		return backend.Instance{}, false, fmt.Errorf("backend %q returned an unusable instance: %w", backendName, err)
	}

	// A pooled instance exists before the identity does, so the binding has to be written now. Without
	// it a restart cannot distinguish a live lease from stale warm capacity.
	if fromPool {
		if binder, ok := drv.(backend.Binder); ok {
			if err := binder.Bind(ctx, in, identity); err != nil {
				_ = drv.Release(ctx, in)
				metrics.ObserveAcquire(backendName, "error")
				return backend.Instance{}, false, fmt.Errorf("bind pooled instance on %q: %w", backendName, err)
			}
		}
		metrics.ObserveAcquire(backendName, "pool")
	} else {
		metrics.ObserveAcquire(backendName, "created")
	}
	return in, fromPool, nil
}

// instanceGone asks the backend whether the entry's instance still exists.
//
// Call it with no manager lock held: it is a bounded GET, not a map read, and a backend that hangs for
// one identity must not stall the table. The bound is livenessTimeout — past it the answer is
// "unknown", not "gone". Unknown keeps the lease, because destroying an instance that is probably
// alive is worse than one slow reconnect.
func (m *Manager) instanceGone(ctx context.Context, e *Entry) (bool, error) {
	drv := m.driver(e.Backend)
	if drv == nil {
		return false, nil
	}
	lv, ok := drv.(backend.Liveness)
	if !ok {
		// A driver with no object to ask (a static host list, a provisioning script) has no notion of
		// "gone" that the gateway can check, so the lease behaves as it did before.
		return false, nil
	}
	pctx, cancel := context.WithTimeout(ctx, m.livenessTimeout)
	defer cancel()
	err := lv.Alive(pctx, e.Instance)
	switch {
	case err == nil:
		return false, nil
	case errors.Is(err, backend.ErrInstanceGone):
		return true, err
	default:
		return false, err
	}
}

// refreshAddr asks a driver that implements backend.Refresher for the instance's current address and
// updates the live lease in place when it moved.
//
// This runs after Alive said the instance exists, and it exists because existence is not enough for a
// claim: the claim is a stable name for an object a controller may rebuild under a new name, so the
// address cached at creation outlives the process it pointed at while the claim itself never
// disappears. The lease is *not* dropped in that case — the claim is still this identity's handle, and
// its files are behind it — so the row's address is corrected under the same instance ID, no object is
// released, and byre_lease_dead_instance_total stays where it was.
//
// Three outcomes, mirroring instanceGone:
//   - an address (possibly unchanged): the entry to hand out;
//   - ErrInstanceGone: the handle went away between the liveness check and this read. Reported so the
//     caller drops the row and provisions, exactly as a gone liveness check would;
//   - any other error, including "the claim advertises no address yet": unknown. The cached address is
//     kept and counted, because the replacement may simply not be ready.
//
// The table is only updated when it still points at this very instance, so a refresh that raced a
// replacement cannot stamp an old address onto a new lease.
func (m *Manager) refreshAddr(ctx context.Context, e *Entry) (Entry, bool, error) {
	drv := m.driver(e.Backend)
	if drv == nil {
		return *e, false, nil
	}
	rf, ok := drv.(backend.Refresher)
	if !ok {
		return *e, false, nil
	}

	pctx, cancel := context.WithTimeout(ctx, m.livenessTimeout)
	defer cancel()
	fresh, err := rf.Refresh(pctx, e.Instance)
	if err != nil {
		if errors.Is(err, backend.ErrInstanceGone) {
			return *e, true, err
		}
		m.livenessErrors.Add(1)
		if log := m.log(); log != nil {
			log.Warn("instance address unknown; keeping the cached address",
				"identity", shortIdentity(e.Identity), "backend", e.Backend,
				"instance", e.Instance.ID, "addr", e.Instance.Addr, "error", err,
				"action", "lease kept; the next reconnect asks again")
		}
		return *e, false, nil
	}
	if fresh.Addr == e.Instance.Addr {
		return *e, false, nil
	}

	m.mu.Lock()
	cur, ok := m.byIdentity[e.Identity]
	if !ok || cur.state != stateLeased || cur.Instance.ID != e.Instance.ID {
		m.mu.Unlock()
		return *e, false, nil
	}
	old := cur.Instance.Addr
	cur.Instance.Addr = fresh.Addr
	out := *cur
	m.mu.Unlock()

	if log := m.log(); log != nil {
		log.Info("lease address refreshed",
			"identity", shortIdentity(e.Identity), "backend", e.Backend,
			"instance", e.Instance.ID, "old", old, "new", fresh.Addr,
			"action", "lease kept; the instance was replaced behind a stable name")
	}
	return out, false, nil
}

// dropStale forgets a lease whose instance no longer exists, and says so once.
//
// The instance is matched by ID before the row is removed, so a probe that finishes after the lease was
// replaced cannot delete the healthy row that took its place. The instance is not released: there is
// nothing left to release, and issuing a delete for an object that is already gone would turn one
// NotFound into a retry loop. The next Acquire provisions a replacement, which is what the client
// actually needs.
func (m *Manager) dropStale(identity, instanceID, reason string, cause error) bool {
	m.mu.Lock()
	e, ok := m.byIdentity[identity]
	if !ok || e.state != stateLeased || e.Instance.ID != instanceID {
		m.mu.Unlock()
		return false
	}
	delete(m.byIdentity, identity)
	m.deadInstances.Add(1)
	backendName, loggedID := e.Backend, e.Instance.ID
	logger := m.logger
	m.mu.Unlock()

	if logger != nil {
		logger.Warn("stale-binding",
			"identity", shortIdentity(identity), "backend", backendName, "instance", loggedID,
			"reason", reason, "cause", cause,
			"action", "lease dropped; the next connection provisions a replacement")
	}
	return true
}

// DiscardIfGone drops the lease when the backend confirms that its instance no longer exists, and
// reports whether it did.
//
// It exists for the dial path. A dial error on its own does not say what happened: the object may be gone
// (a deleted pod, whose address nothing answers on any more) or present but not answering (a wedged sshd,
// a refused port). Only the first justifies replacing the instance; the second must keep the lease,
// because replacing it would discard state the client is still entitled to.
//
// The instance is matched by ID before probing, so a connection that was holding an older object cannot
// discard a lease that has already been replaced under it.
func (m *Manager) DiscardIfGone(ctx context.Context, identity string, in backend.Instance) (bool, error) {
	m.mu.Lock()
	e, ok := m.byIdentity[identity]
	if !ok || e.state != stateLeased || e.Instance.ID != in.ID {
		m.mu.Unlock()
		return false, nil
	}
	snap := *e
	m.mu.Unlock()

	gone, probeErr := m.instanceGone(ctx, &snap)
	if !gone {
		return false, probeErr
	}
	return m.dropStale(identity, in.ID, "instance no longer exists (dial failed)", probeErr), probeErr
}

// UnusableThreshold is how many consecutive session-open failures make an instance unusable. Three outlasts
// a blip (a restarting sshd refuses for a moment) and is short enough that an operator does not sit through
// the same wait on every reconnect.
//
// Exported because it is an operational number, not an implementation detail: it decides how many failed
// reconnects an operator sees before the gateway replaces the instance behind them.
const UnusableThreshold = 3

// RecordUnusable counts a failed attempt to open a session on an instance that answered the handshake, and
// discards the instance once the failures stop looking like a blip. It reports whether the instance was
// discarded, so the caller can provision a replacement within the same connection attempt.
//
// This is the failure Alive() cannot see: the object exists, the port is open, authentication succeeds, and
// every session is refused anyway -- a container that was OOM-killed and restarted into a state where its
// sshd will not accept new channels. Dial-level classification keeps such a lease because the instance
// exists, which from the client's side is indistinguishable from a host that hangs up on every attempt.
//
// Counting instead of discarding on the first failure is deliberate: a restarting sshd refuses sessions for
// a moment, and replacing the instance at every such moment would churn pods for no reason.
func (m *Manager) RecordUnusable(ctx context.Context, identity string, in backend.Instance) bool {
	m.mu.Lock()
	e, ok := m.byIdentity[identity]
	if !ok || e.state != stateLeased || e.Instance.ID != in.ID {
		m.mu.Unlock()
		return false
	}
	if m.unusable == nil {
		m.unusable = make(map[string]int, 4)
	}
	m.unusable[in.ID]++
	n := m.unusable[in.ID]
	if n < UnusableThreshold {
		m.mu.Unlock()
		m.log().Warn("instance refused a session; keeping the lease for now",
			"identity", shortIdentity(identity), "instance", in.ID, "attempts", n, "threshold", UnusableThreshold)
		return false
	}
	delete(m.unusable, in.ID)
	// Mark before releasing, the same order Reap and the watch use: a connection arriving during the
	// backend call waits on the entry instead of being handed the address that just failed.
	e.state = stateDraining
	e.done = make(chan struct{})
	m.mu.Unlock()

	m.log().Warn("instance refused sessions repeatedly; replacing it",
		"identity", shortIdentity(identity), "instance", in.ID, "attempts", n)
	_ = m.release(ctx, e, "refused sessions")
	return true
}

// NoteHealthy clears the failure streak for an instance that accepted a session.
func (m *Manager) NoteHealthy(in backend.Instance) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.unusable, in.ID)
}

// shortIdentity truncates a fingerprint for logs: enough to correlate, not enough to reconstruct.
func shortIdentity(id string) string {
	if len(id) <= 16 {
		return id
	}
	return id[:16]
}

// DeadInstancesTotal reports leases dropped because the instance behind them disappeared.
func (m *Manager) DeadInstancesTotal() int64 { return m.deadInstances.Load() }

// LivenessErrorsTotal reports existence checks that could not answer; those leases were kept.
func (m *Manager) LivenessErrorsTotal() int64 { return m.livenessErrors.Load() }

// ReleaseConn records that one connection ended. The lease survives; only the idle clock moves.
func (m *Manager) ReleaseConn(identity string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.byIdentity[identity]
	if !ok || e.state != stateLeased {
		return
	}
	if e.refs > 0 {
		e.refs--
	}
	e.LastSeen = m.now()
}

// KeepAlive refreshes the idle clock for an active session.
func (m *Manager) KeepAlive(identity string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e, ok := m.byIdentity[identity]; ok && e.state == stateLeased {
		e.LastSeen = m.now()
	}
}

// Lookup returns a copy of the identity's live lease, or nil.
//
// Rows that are still being created or are already on their way out are not leases: handing one out
// would mean handing out an instance that is either not described yet or about to be destroyed.
func (m *Manager) Lookup(identity string) *Entry {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.byIdentity[identity]
	if !ok || e.state != stateLeased {
		return nil
	}
	cp := *e
	return &cp
}

// Invalidate drops the lease for identity because the instance behind it turned out to be unusable.
// The front end does not call it: a failed dial runs DiscardIfGone, which asks the backend whether the
// object is really gone and keeps a lease whose instance merely refuses connections (ADR-0008).
// Invalidate is for a caller that already knows the instance is unusable and does not want that question
// asked. It is kept because that is a different fact, and it has tests.
//
// instanceID narrows the call to one instance, so a caller holding a stale snapshot cannot evict the
// healthy lease that replaced it. Passing "" invalidates whatever the identity holds.
//
// It reports whether a lease was dropped.
func (m *Manager) Invalidate(ctx context.Context, identity, instanceID string) bool {
	m.mu.Lock()
	e, ok := m.byIdentity[identity]
	if !ok || e.state != stateLeased || (instanceID != "" && e.Instance.ID != instanceID) {
		m.mu.Unlock()
		return false
	}
	e.state = stateDraining
	e.done = make(chan struct{})
	m.mu.Unlock()

	_ = m.release(ctx, e, "invalidated")
	return true
}

// Reap releases leases idle for longer than ttl+grace and returns how many were reaped.
// Instances with open connections are never reaped.
//
// A release that keeps failing is reported and then *not* followed by a refill. The old object still
// exists and is no longer tracked, so creating a replacement would turn one leaked instance into a leak
// that grows every reap interval. The lease itself is dropped either way — its client is gone — and the
// failure surfaces as a log line plus byre_release_errors_total, which is the whole point: the previous
// version returned the error to a caller that discarded it and refilled anyway.
func (m *Manager) Reap(ctx context.Context) (int, error) {
	m.mu.Lock()
	now := m.now()
	horizon := m.ttl + m.grace
	var draining []*Entry
	var retry []*Entry
	type touchPoint struct {
		identity string
		instance string
		at       time.Time
	}
	var touches []touchPoint
	for _, e := range m.byIdentity {
		if e.state != stateLeased {
			continue
		}
		if e.unpersisted {
			// Retried on the sweep as well as on reuse. A client that connects once and leaves would
			// otherwise keep the binding in memory only for the whole ttl -- hours, at the sizes this
			// runs at -- and a restart in that window leaves the instance orphaned, which is the
			// failure this change exists to prevent. The sweep already runs on a fixed interval, so
			// this costs no timer.
			cp := *e
			retry = append(retry, &cp)
		}
		if e.refs == 0 && now.Sub(e.LastSeen) >= horizon {
			// Mark, do not delete: between the marker and the backend's answer the instance still
			// exists, and a reconnect in that window must not be handed it (ADR-0012).
			e.state = stateDraining
			e.done = make(chan struct{})
			draining = append(draining, e)
			continue
		}
		// Persist the idle clock for every live row, including one with an open connection: a restart
		// loses the in-memory value, and a lease that was busy right up to the restart must not come
		// back looking ancient. The interval keeps this to one write per identity per few minutes,
		// never one per keystroke, and a row whose binding was never written is skipped -- its
		// retry above creates the object first.
		if m.store != nil && !e.unpersisted &&
			(e.persistedSeen.IsZero() || e.LastSeen.Sub(e.persistedSeen) >= m.touchEvery) {
			touches = append(touches, touchPoint{identity: e.Identity, instance: e.Instance.ID, at: e.LastSeen})
		}
	}
	m.mu.Unlock()

	var firstErr error
	for _, e := range retry {
		if err := m.persist(ctx, *e); err != nil {
			m.persistErrors.Add(1)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		m.markPersisted(e.Identity, e.Instance.ID)
	}
	for _, t := range touches {
		if err := m.touchStore(ctx, t.identity, t.instance, t.at); err != nil {
			m.persistErrors.Add(1)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	for _, e := range draining {
		if err := m.release(ctx, e, "expired"); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	// The sweep runs on its own, much slower clock; see defaultReclaimEvery. A driver that reports a
	// broken List must not make the reap itself look broken, so a sweep error is returned but the reap
	// count is unaffected.
	if err := m.reclaimAnonymous(ctx); err != nil && firstErr == nil {
		firstErr = err
	}
	if err := m.sweepStore(ctx, m.now()); err != nil && firstErr == nil {
		firstErr = err
	}
	return len(draining), firstErr
}

// reclaimAnonymous destroys instances that belong to nobody.
//
// Adopt already does this, but only at startup. An object can also be orphaned while the process runs —
// a create that lost its annotate step, a release that failed three times — and then it survives until
// the next restart, which with a long ttl is arbitrarily long. Measured on a live gateway: two claims
// with no identity annotation stayed Running for half an hour across a restart, because the lister never
// returned them at all.
//
// Three guards, because destroying a live lease is unrecoverable and leaving capacity behind is not:
//   - the driver must promise that an anonymous instance is stale (backend.StaleCapacity);
//   - the instance must be unreferenced: not in a lease row, not held as warm capacity;
//   - the driver must report a creation time, and it must be older than reclaimAge. No timestamp means
//     no decision — the instance could be a create that is still waiting for an address.
//
// It returns the first error (a List or a Release that failed); every other instance is still processed.
func (m *Manager) reclaimAnonymous(ctx context.Context) error {
	m.mu.Lock()
	now := m.now()
	if !m.lastReclaim.IsZero() && now.Sub(m.lastReclaim) < m.reclaimEvery {
		m.mu.Unlock()
		return nil
	}
	m.lastReclaim = now
	age := m.reclaimAge
	drivers := make(map[string]backend.Backend, len(m.backends))
	for name, drv := range m.backends {
		drivers[name] = drv
	}
	held := make(map[string]struct{}, len(m.byIdentity))
	for _, e := range m.byIdentity {
		if e.Instance.ID != "" {
			held[e.Instance.ID] = struct{}{}
		}
	}
	pools := make([]*pool, 0, len(m.pools))
	for _, p := range m.pools {
		pools = append(pools, p)
	}
	m.mu.Unlock()

	// Warm capacity is anonymous by definition; it is the pool's, not a leak.
	for _, p := range pools {
		p.mu.Lock()
		for _, in := range p.warm {
			held[in.ID] = struct{}{}
		}
		p.mu.Unlock()
	}

	var firstErr error
	for name, drv := range drivers {
		sc, ok := drv.(backend.StaleCapacity)
		if !ok || !sc.AnonymousInstancesAreStale() {
			continue
		}
		ins, err := drv.List(ctx)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("reclaim: list on %q: %w", name, err)
			}
			continue
		}
		for _, in := range ins {
			if in.Annotations[backend.LabelIdentity] != "" {
				continue
			}
			if _, ok := held[in.ID]; ok {
				continue
			}
			if in.Created.IsZero() || now.Sub(in.Created) < age {
				continue
			}
			if err := drv.Release(ctx, in); err != nil {
				metrics.IncReleaseError()
				if firstErr == nil {
					firstErr = fmt.Errorf("reclaim %s on %q: %w", in.ID, name, err)
				}
				continue
			}
			m.mu.Lock()
			m.discarded++
			m.reclaimed++
			logger := m.logger
			m.mu.Unlock()
			if logger != nil {
				logger.Warn("abandoned instance reclaimed",
					"backend", name, "instance", in.ID,
					"created", in.Created.UTC().Format(time.RFC3339),
					"reason", "no "+backend.LabelIdentity+" annotation and no lease holds it")
			}
		}
	}
	return firstErr
}

// release destroys the instance behind a draining entry and then removes the row. The backend call
// happens with no lock held; the row is removed only if the table still points at this very entry, so
// a release can never delete a lease that was created while it was in flight.
//
// A failed release is reported and then *not* followed by a refill: the old object still exists and is
// no longer tracked, and creating a replacement would turn one leaked instance into a leak that grows
// every reap interval.
//
// Called at most once per entry: it ends with close(e.done), which panics on a second call. Every caller
// establishes that by moving the entry to stateDraining under mu first -- Reap, the reuse path, and
// dropByInstance all do it that way. A fourth caller has to as well.
func (m *Manager) release(ctx context.Context, e *Entry, reason string) error {
	var releaseErr error
	if drv := m.driver(e.Backend); drv != nil {
		releaseErr = m.releaseWithRetry(ctx, drv, e)
	}

	m.mu.Lock()
	if cur, ok := m.byIdentity[e.Identity]; ok && cur == e {
		delete(m.byIdentity, e.Identity)
	}
	close(e.done)
	logger := m.logger
	m.mu.Unlock()

	// Forget the binding only when the instance is actually gone. A failed release means the object
	// still exists, and a CR pointing at it is the one record that lets a restart find it again;
	// deleting it would turn a leaked instance into an unreferenced one.
	if releaseErr == nil {
		if err := m.forget(ctx, e.Identity); err != nil {
			m.persistErrors.Add(1)
			if logger != nil {
				logger.Error("released the instance but could not delete its binding",
					"identity", shortIdentity(e.Identity), "instance", e.Instance.ID, "error", err)
			}
		}
	}

	if logger != nil {
		if releaseErr != nil {
			logger.Warn("lease release failed; instance is no longer tracked",
				"identity", shortIdentity(e.Identity), "backend", e.Backend,
				"instance", e.Instance.ID, "reason", reason, "error", releaseErr,
				"action", "inspect the backend for an orphan; no replacement was created")
		} else {
			logger.Info("lease released",
				"identity", shortIdentity(e.Identity),
				"backend", e.Backend,
				"instance", e.Instance.ID,
				"reason", reason,
			)
		}
	}
	if releaseErr == nil {
		m.refill(e.Backend)
		return nil
	}
	return fmt.Errorf("release %s on %q: %w", e.Instance.ID, e.Backend, releaseErr)
}

// releaseAttempts bounds the retries of one release. A release is a delete; the failures worth retrying
// are a slow API server or a transient conflict, not a permanent rejection.
const releaseAttempts = 3

func (m *Manager) releaseWithRetry(ctx context.Context, drv backend.Backend, e *Entry) error {
	var err error
	for attempt := 1; attempt <= releaseAttempts; attempt++ {
		if err = drv.Release(ctx, e.Instance); err == nil {
			return nil
		}
		metrics.IncReleaseError()
		if attempt == releaseAttempts {
			break
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("release %s on %q: %w", e.Instance.ID, e.Backend, err)
		case <-time.After(time.Duration(attempt) * 250 * time.Millisecond):
		}
	}
	return fmt.Errorf("release %s on %q failed %d times: %w", e.Instance.ID, e.Backend, releaseAttempts, err)
}

func (m *Manager) driver(name string) backend.Backend {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.backends[name]
}

func (m *Manager) pool(name string) *pool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.pools[name]
}

// Recover rebuilds the table from the store, then lets adoption fill in whatever the store does not know
// about.
//
// This is the reason the store exists. A restart empties in-memory state; before this, every identity
// cold-started while the instance it had been using was still running, which cut its operator off and
// left the old instance behind. The store is the durable copy, so it wins wherever the two disagree.
//
// Call this *instead of* Adopt at startup. Bindings that match no live instance are removed: an object
// that is gone cannot be handed out, and a row naming a backend this configuration dropped can never be
// satisfied either. Leaving them would make those identities permanently unusable.
//
// This is one of only two places that deletes a row this process did not just create (the other is
// Release). identityAllowed is what makes that safe: a row for an identity we do not serve may belong to
// another deployment that is using it right now. Any future deletion here needs the same guard.
func (m *Manager) Recover(ctx context.Context) (int, error) {
	m.mu.Lock()
	store := m.store
	m.mu.Unlock()
	if store == nil {
		// No store means in memory is the whole truth, which is what Adopt already assumes.
		adopted, err := m.adopt(ctx, nil)
		_ = m.sweepStore(ctx, m.now())
		return adopted, err
	}

	bindings, err := store.List(ctx)
	if err != nil {
		// An unreadable table is the pre-ADR world rather than a new failure: every identity cold-starts,
		// and instances are still discoverable through their annotations. Refusing to start would turn a
		// store outage into an outage of every session.
		m.log().Error("could not read the lease table at startup; falling back to the instances' annotations",
			"error", err, "action", "identities will cold-start until the store answers")
		return m.adopt(ctx, nil)
	}

	known := make(map[string]StoredBinding, len(bindings))
	for _, b := range bindings {
		if b.Identity == "" {
			continue
		}
		known[b.Identity] = b
	}

	// adopt records a row for every lease it takes over from its annotation alone, so the two sources
	// converge here: what the store already knew is not rewritten, and what only the annotations knew
	// becomes durable.
	adopted, firstErr := m.adopt(ctx, known)

	// Whatever is left matched no live instance.
	for identity, b := range known {
		// A row for an identity this process does not serve is not ours to clean up: another deployment
		// may be using it right now, and deleting it would make their next restart cold-start.
		if !m.identityAllowed(identity) {
			continue
		}
		drv := m.driver(b.Backend)
		if drv != nil && b.Instance != "" && b.Phase == crd.PhaseDraining {
			// Finish a release the previous process started, rather than leave the object running with
			// nothing pointing at it.
			if err := drv.Release(ctx, backend.Instance{ID: b.Instance, UID: b.InstanceUID}); err != nil && firstErr == nil {
				firstErr = fmt.Errorf("finish the release of %s: %w", b.Instance, err)
			}
		}
		if err := store.Delete(ctx, identity); err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("forget the binding for %s: %w", shortIdentity(identity), err)
			}
			continue
		}
		m.log().Info("binding dropped at startup: no live instance matches it",
			"identity", shortIdentity(identity), "backend", b.Backend, "instance", b.Instance, "phase", b.Phase)
	}
	if err := m.sweepStore(ctx, m.now()); err != nil && firstErr == nil {
		firstErr = err
	}
	return adopted, firstErr
}

// Adopt rebuilds the identity table from instances that already exist, so a restarted process hands
// the same instance back to the same client instead of orphaning it and cold-starting a new one.
//
// An instance that carries LabelIdentity is adopted. An instance that carries no annotation is *not*
// automatically destroyed: whether "no identity" means "stale warm capacity" or "a lister that predates
// the annotation contract" depends on the driver, and only a driver that promises the former
// (backend.StaleCapacity) gets its anonymous instances released. Everything else is kept and reported,
// because a gateway restart that silently kills a live lease is the worst possible outcome and it is
// indistinguishable from a tidy cleanup in the log (ADR-0009).
//
// Adoption stays forgiving in the other direction too: a driver that cannot list is reported and does
// not abort the others.
//
// Without a store this is the whole recovery story, and it is what Recover falls back to when the store
// cannot be read. With one, Recover drives it -- see there for which source wins.
func (m *Manager) Adopt(ctx context.Context) (int, error) {
	return m.adopt(ctx, nil)
}

// adopt is Adopt with an optional store-derived view of which instance each identity is already bound
// to. `known` is consumed: every identity it is consulted for is removed, so the caller can treat what
// is left as bindings that matched no live instance.
//
// The store wins where the two disagree. An instance whose annotation claims an identity that the store
// has bound elsewhere is the stale one -- it was created before the binding moved, or by a process that
// lost the race -- and adopting it would put two instances behind one identity.
func (m *Manager) adopt(ctx context.Context, known map[string]StoredBinding) (int, error) {
	m.mu.Lock()
	drivers := make(map[string]backend.Backend, len(m.backends))
	for name, drv := range m.backends {
		drivers[name] = drv
	}
	m.mu.Unlock()

	adopted := 0
	seeded := 0
	var firstErr error
	for name, drv := range drivers {
		ins, err := drv.List(ctx)
		if err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("list on %q: %w", name, err)
			}
			continue
		}
		if err := drv.Adopt(ctx, ins); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("adopt on %q: %w", name, err)
		}

		// Only a driver that can promise "every instance I lease out carries an identity" may have its
		// anonymous instances reclaimed. The command driver cannot, so its leftovers survive a restart.
		anonymousIsStale := false
		if sc, ok := drv.(backend.StaleCapacity); ok {
			anonymousIsStale = sc.AnonymousInstancesAreStale()
		}

		type discard struct {
			in     backend.Instance
			reason string
		}
		var doomed []discard
		var kept []backend.Instance
		// Leases taken over from their annotation alone have no row in the store. Writing one is what
		// makes the table durable instead of "recovered afresh on every restart"; it happens outside
		// the lock, below, after the rows are committed.
		var needsRow []Entry
		now := m.now()

		// Decide under the lock, act outside it: Release is a backend call, and holding the table lock
		// across backend calls is what ADR-0012 forbids.
		m.mu.Lock()
		for _, in := range ins {
			id := in.Annotations[backend.LabelIdentity]
			if id == "" {
				if anonymousIsStale {
					// Warm capacity left over from a previous process.
					doomed = append(doomed, discard{in, "no identity annotation (stale warm capacity)"})
				} else {
					kept = append(kept, in)
				}
				continue
			}
			// Not ours: another deployment's instance, or one whose identity was removed from this
			// configuration. Leave it completely alone. Adopting it would put it in our table, and the
			// reaper would then release somebody else's instance when its ttl expired -- which is not a
			// theoretical failure mode, it is how a canary once deleted a production fleet.
			if !m.identityAllowed(id) {
				continue
			}
			if verr := in.Validate(); verr != nil {
				doomed = append(doomed, discard{in, "unusable instance: " + verr.Error()})
				continue
			}
			if _, exists := m.byIdentity[id]; exists {
				doomed = append(doomed, discard{in, "duplicate identity annotation " + shortIdentity(id)})
				continue
			}
			// With a store present it decides which instance this identity is bound to, so an instance
			// whose annotation disagrees with it is the leftover: created before the binding moved, or
			// by a process that lost the race.
			hadRow := false
			var storedSeen time.Time
			if known != nil {
				if b, ok := known[id]; ok {
					hadRow = true
					storedSeen = b.LastSeen
					delete(known, id)
					if b.Instance != "" && b.Instance != in.ID {
						doomed = append(doomed, discard{in, "the lease table binds this identity to another instance"})
						continue
					}
					if b.Phase == crd.PhaseDraining {
						doomed = append(doomed, discard{in, "the lease table says this instance is being drained"})
						continue
					}
				}
			}
			// The idle clock has to survive the restart, or a gateway that restarts more often than
			// the ttl reaps nothing: every recovered row would look freshly used.
			//
			// When the store has no lastSeen the value is *unknown*, and unknown must not be read as
			// "ancient": falling back to the instance's creation time made the first sweep after an
			// upgrade delete sandboxes that had been in use ten minutes earlier (t_a1c85966 review,
			// F5). The clock starts now instead, once per row: the first sweep writes it, every later
			// restart reads it back, and the worst case is one ttl of grace for a row that predates
			// the field -- which is the safe direction, because a wrongly kept sandbox costs disk and
			// a wrongly deleted one costs the user's /root.
			lastSeen := storedSeen
			if lastSeen.IsZero() {
				lastSeen = now
				seeded++
			}
			entry := &Entry{
				Identity:      id,
				Backend:       name,
				Instance:      in,
				Created:       now,
				LastSeen:      lastSeen,
				persistedSeen: storedSeen,
				state:         stateLeased,
				adopted:       true,
			}
			m.byIdentity[id] = entry
			m.adopted++
			adopted++
			if !hadRow {
				needsRow = append(needsRow, *entry)
			}
		}
		m.mu.Unlock()

		// Record every lease that was taken over from an annotation alone. Leaving this to the caller
		// is what produced the state an operator could not explain: two leases in memory, zero
		// ByreLease objects, and byre_leases_unpersisted reporting zero -- the gauge only knew about
		// writes that failed, not about rows that were never attempted.
		for _, e := range needsRow {
			if err := m.recordAdopted(ctx, e); err != nil {
				m.persistErrors.Add(1)
				// The flag, not the counter, is what makes this heal: Reap and the reuse path both
				// look for it, so a lease whose row was never written gets retried instead of being
				// lost at the next restart.
				m.markUnpersisted(e.Identity, e.Instance.ID)
				if firstErr == nil {
					firstErr = fmt.Errorf("record the adopted lease for %s: %w", shortIdentity(e.Identity), err)
				}
			}
		}

		for _, d := range doomed {
			if err := drv.Release(ctx, d.in); err != nil {
				if firstErr == nil {
					firstErr = fmt.Errorf("release %s on %q: %w", d.in.ID, name, err)
				}
			}
			m.mu.Lock()
			m.discarded++
			logger := m.logger
			m.mu.Unlock()
			if logger != nil {
				logger.Warn("instance discarded at adoption",
					"backend", name, "instance", d.in.ID, "reason", d.reason)
			}
		}
		for _, in := range kept {
			m.log().Warn("instance kept at startup", "instance_id", in.ID, "backend", name,
				"reason", "no "+backend.LabelIdentity+" annotation and the driver cannot promise that anonymous instances are stale; destroying it could kill a live lease")
		}
	}
	if seeded > 0 {
		m.log().Warn("leases adopted without a durable idle clock; their clock starts now, so their first reap is one ttl away",
			"count", seeded, "ttl", m.ttl.String())
	}
	return adopted, firstErr
}

// log returns the manager's logger, or the default one. Call it without holding the table lock.
func (m *Manager) log() *slog.Logger {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.logger == nil {
		return slog.Default()
	}
	return m.logger
}

// AdoptedTotal reports how many leases were recovered from existing instances.
func (m *Manager) AdoptedTotal() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.adopted
}

// DiscardedTotal reports how many instances were destroyed because nothing could own them
// (no identity annotation, a duplicate identity, or a description that could not be dialled). It counts
// both decisions: the one taken at startup and the one taken by the sweep.
func (m *Manager) DiscardedTotal() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.discarded
}

// ReclaimedTotal reports how many of those were destroyed by the running sweep rather than at startup.
// The two are worth telling apart: a non-zero reclaimed count after a long uptime means objects are
// being orphaned while the gateway runs, which is a defect in the create/bind/release path, not leftovers.
func (m *Manager) ReclaimedTotal() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return int64(m.reclaimed)
}

// RunReaper reaps expired leases every interval until ctx is done.
func (m *Manager) RunReaper(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			_, _ = m.Reap(ctx)
		}
	}
}

// Stats reports the number of active (refs > 0) and idle leases. Rows that are being created or
// destroyed are neither: they are transitions, not leases.
func (m *Manager) Stats() (active, idle int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.byIdentity {
		if e.state != stateLeased {
			continue
		}
		if e.refs > 0 {
			active++
		} else {
			idle++
		}
	}
	return active, idle
}

// AdoptedPending reports adopted leases that no connection has picked up yet.
//
// An adopted entry starts with refs == 0, so it is "idle" by definition even though its client is still
// entitled to it. Reporting it separately makes the documented post-restart check honest: the number to
// compare with "before the restart" is active + adopted_pending, not active alone.
func (m *Manager) AdoptedPending() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, e := range m.byIdentity {
		if e.adopted && e.refs == 0 {
			n++
		}
	}
	return n
}

// OldestIdleAge reports how long the oldest lease has been without a connection; zero when none is idle.
// It is the leading indicator for "leases stop being reaped" — the reaper runs on a fixed interval, so a
// value that keeps growing past ttl+grace means the reaper is not finishing its work.
func (m *Manager) OldestIdleAge() time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	var oldest time.Duration
	for _, e := range m.byIdentity {
		if e.refs > 0 {
			continue
		}
		if age := now.Sub(e.LastSeen); age > oldest {
			oldest = age
		}
	}
	if oldest < 0 {
		return 0
	}
	return oldest
}

// SetClock replaces the clock; tests only.
func (m *Manager) SetClock(now func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}
