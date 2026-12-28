package lease

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/xiyuera/byre/internal/backend"
)

// Stable errors mapped by the admin HTTP layer to its public error codes.
var (
	ErrLeaseNotFound     = errors.New("lease: lease not found")
	ErrAmbiguousIdentity = errors.New("lease: short identity is ambiguous")
	ErrLeaseChanged      = errors.New("lease: lease changed")
	ErrActiveConnections = errors.New("lease: lease has active connections")
	ErrPoolUnsupported   = errors.New("lease: backend does not support a warm pool")
	ErrPoolTargetChanged = errors.New("lease: pool target changed")
	ErrInvalidPoolTarget = errors.New("lease: pool target must be between 0 and 100")
)

// LeaseChangedError is returned when expected_revision does not match the current
// lease revision. It unwraps to ErrLeaseChanged and carries CurrentRevision for
// the HTTP 409 details.current_revision field. The current token itself is an
// opaque hash, safe to return to an authenticated operator.
type LeaseChangedError struct {
	CurrentRevision string
}

func (e *LeaseChangedError) Error() string { return ErrLeaseChanged.Error() }
func (e *LeaseChangedError) Unwrap() error { return ErrLeaseChanged }

// ReleaseOutcome distinguishes removing the lease row from deleting its backend instance.
type ReleaseOutcome struct {
	LeaseRemoved    bool `json:"lease_removed"`
	InstanceDeleted bool `json:"instance_deleted"`
}

// ReleaseInfo is the preflight view of a lease targeted by an admin write.
type ReleaseInfo struct {
	Identity      string
	ShortIdentity string
	Backend       string
	Instance      string
	Refs          int
}

// RenewResult is returned after a lease idle timer was reset.
type RenewResult struct {
	LastSeen     time.Time
	Revision     string
	TTLSeconds   float64
	GraceSeconds float64
}

func displayIdentity(name, fullIdentity string) string {
	prefix := fingerprintPrefix(fullIdentity)
	if name != "" {
		return name + ":" + prefix
	}
	return prefix
}

// leaseRevision is an opaque optimistic-concurrency token over the authoritative in-memory row.
// LastSeen uses UnixNano rather than the second-granularity JSON timestamp.
func leaseRevision(identity string, inst backend.Instance, lastSeen time.Time, refs int, state string) string {
	var nanos int64
	if !lastSeen.IsZero() {
		nanos = lastSeen.UnixNano()
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%d\x00%d\x00%s",
		identity, inst.ID, inst.UID, nanos, refs, state)))
	return "rev_" + hex.EncodeToString(sum[:16])
}

// ResolveShortIdentity maps a public display identity (name:fingerprintPrefix, or bare
// fingerprintPrefix for unnamed identities) to its unique internal lease key.
func (m *Manager) ResolveShortIdentity(query string) (string, error) {
	if query == "" {
		return "", ErrLeaseNotFound
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var found []string
	for id, e := range m.byIdentity {
		if e == nil {
			continue
		}
		candidate := displayIdentity(m.names[id], id)
		if query == candidate || query == id {
			found = append(found, id)
		}
	}
	switch len(found) {
	case 0:
		return "", ErrLeaseNotFound
	case 1:
		return found[0], nil
	default:
		return "", ErrAmbiguousIdentity
	}
}

// ShortIdentity returns the public display identity for an internal lease key.
func (m *Manager) ShortIdentity(identity string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return displayIdentity(m.names[identity], identity)
}

func checkRevisionLocked(m *Manager, id string, e *Entry, expected string) error {
	current := leaseRevision(id, e.Instance, e.LastSeen, e.refs, e.state.String())
	if expected == "" || expected != current || e.state != stateLeased {
		return &LeaseChangedError{CurrentRevision: current}
	}
	return nil
}

// CheckRelease validates a release without mutating the lease, for returning 409 before 202.
func (m *Manager) CheckRelease(identity, expectedRevision string, force bool) (ReleaseInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.byIdentity[identity]
	if !ok || e == nil {
		return ReleaseInfo{}, ErrLeaseNotFound
	}
	if err := checkRevisionLocked(m, identity, e, expectedRevision); err != nil {
		return ReleaseInfo{}, err
	}
	if e.refs > 0 && !force {
		return ReleaseInfo{}, ErrActiveConnections
	}
	return ReleaseInfo{
		Identity:      identity,
		ShortIdentity: displayIdentity(m.names[identity], identity),
		Backend:       e.Backend,
		Instance:      e.Instance.ID,
		Refs:          e.refs,
	}, nil
}

// ForceRelease moves a lease to draining while holding the manager lock, verifies the
// caller's revision, then closes active sessions before calling the existing release path.
// When the backend delete fails the lease row is still removed and outcome.LeaseRemoved is
// true while outcome.InstanceDeleted is false (partial failure, never a silent success).
func (m *Manager) ForceRelease(ctx context.Context, identity, expectedRevision string, force bool, closeIdentity func(string), reason string) (ReleaseOutcome, error) {
	m.mu.Lock()
	e, ok := m.byIdentity[identity]
	if !ok || e == nil {
		m.mu.Unlock()
		return ReleaseOutcome{}, ErrLeaseNotFound
	}
	if err := checkRevisionLocked(m, identity, e, expectedRevision); err != nil {
		m.mu.Unlock()
		return ReleaseOutcome{}, err
	}
	if e.refs > 0 && !force {
		m.mu.Unlock()
		return ReleaseOutcome{}, ErrActiveConnections
	}
	e.state = stateDraining
	e.done = make(chan struct{})
	drv := m.backends[e.Backend]
	m.mu.Unlock()

	// Close active sessions outside the manager lock, and strictly before backend.Release.
	if closeIdentity != nil {
		closeIdentity(identity)
	}
	_, isStatic := drv.(*backend.Static)
	err := m.release(ctx, e, reason)
	out := ReleaseOutcome{LeaseRemoved: true, InstanceDeleted: err == nil && !isStatic}
	return out, err
}

// RenewLease resets the idle clock for the identity if expectedRevision is still current.
func (m *Manager) RenewLease(ctx context.Context, identity, expectedRevision string) (RenewResult, error) {
	m.mu.Lock()
	e, ok := m.byIdentity[identity]
	if !ok || e == nil {
		m.mu.Unlock()
		return RenewResult{}, ErrLeaseNotFound
	}
	if err := checkRevisionLocked(m, identity, e, expectedRevision); err != nil {
		m.mu.Unlock()
		return RenewResult{}, err
	}
	now := m.now()
	e.LastSeen = now
	res := RenewResult{
		LastSeen:     now,
		Revision:     leaseRevision(identity, e.Instance, now, e.refs, e.state.String()),
		TTLSeconds:   m.ttl.Seconds(),
		GraceSeconds: m.grace.Seconds(),
	}
	instID := e.Instance.ID
	m.mu.Unlock()

	if err := m.touchStore(ctx, identity, instID, now); err != nil {
		// The in-memory idle clock is already updated and takes effect immediately.
		// Match the sweep/KeepAlive persistence policy: count the persist failure and
		// let background persistence retry, rather than reporting a false failure for
		// a renewal that actually took effect.
		m.persistErrors.Add(1)
		if logger := m.Logger(); logger != nil {
			logger.Warn("renewed lease in memory but could not persist last_seen; background touch will retry",
				"identity", shortIdentity(identity), "error", err)
		}
	}
	return res, nil
}

func (m *Manager) ensurePoolLocked(backendName string) (*pool, error) {
	if p := m.pools[backendName]; p != nil {
		return p, nil
	}
	if drv, ok := m.backends[backendName].(Pooler); ok {
		if m.pools == nil {
			m.pools = map[string]*pool{}
		}
		p := &pool{driver: drv}
		m.pools[backendName] = p
		return p, nil
	}
	return nil, ErrPoolUnsupported
}

// ValidatePoolTarget checks pool support, bounds, and expected_target without changing it.
func (m *Manager) ValidatePoolTarget(backendName string, target, expectedTarget int) error {
	if target < 0 || target > 100 {
		return ErrInvalidPoolTarget
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := m.ensurePoolLocked(backendName)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.size != expectedTarget {
		return ErrPoolTargetChanged
	}
	return nil
}

// SetPoolTarget changes a running pool's target on the leader and reconciles it
// (shrink first, then fill) before returning.
func (m *Manager) SetPoolTarget(ctx context.Context, backendName string, target, expectedTarget int) error {
	if target < 0 || target > 100 {
		return ErrInvalidPoolTarget
	}
	m.mu.Lock()
	p, err := m.ensurePoolLocked(backendName)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	p.mu.Lock()
	if p.size != expectedTarget {
		p.mu.Unlock()
		m.mu.Unlock()
		return ErrPoolTargetChanged
	}
	p.size = target
	p.mu.Unlock()
	m.mu.Unlock()

	return p.fill(ctx, m.Logger())
}

// PoolTarget returns the current runtime pool target and whether a pool exists.
func (m *Manager) PoolTarget(backendName string) (int, bool) {
	fs := m.FillState()
	v, ok := fs.Targets[backendName]
	return v, ok
}
