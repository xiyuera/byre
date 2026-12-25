package lease

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/xiyuera/byre/internal/backend"
)

// SetRetiredIdentities configures identities that used to belong to this deployment and may now be
// reclaimed from the lease store. Entries are fingerprints, with or without the SHA256: label or base64
// padding. grace is the wait between first observing a retired binding and reclaiming it; it defaults
// from config, not from lease.ttl.
//
// Names are not accepted, and that is a safety property rather than a missing convenience. The lease
// store is shared with other deployments, and a row's spec.name is the label the deployment that WROTE
// that row gave its identity -- a neighbour may have used the same label for a different fingerprint.
// Matching a row by name would therefore reclaim a neighbour's row and release the neighbour's
// instance, which is exactly the destruction identityAllowed exists to prevent (see
// SetAllowedIdentities). A fingerprint is the identity's own key, so a row carrying it is the row
// that identity owns.
//
// An identity on this list is still NOT adopted into memory and never enters the TTL reaper. Instead a
// dedicated store sweep releases its backend instance first and only deletes the ByreLease row after
// the instance release succeeds. Rows for identities not on this list (foreign deployments, or removed
// identities the operator has not listed) keep the existing untouched behaviour.
func (m *Manager) SetRetiredIdentities(identities []string, grace time.Duration) {
	if grace < 0 {
		grace = 0
	}
	set := make(map[string]bool, len(identities))
	for _, raw := range identities {
		if key := normalizeRetiredIdentity(raw); key != "" {
			set[key] = true
		}
	}
	m.mu.Lock()
	m.retired = set
	m.retiredGrace = grace
	m.mu.Unlock()
}

func normalizeRetiredIdentity(s string) string {
	s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "SHA256:"))
	return strings.TrimRight(s, "=")
}

func (m *Manager) retiredBindingLocked(b StoredBinding) bool {
	if len(m.retired) == 0 {
		return false
	}
	return m.retired[normalizeRetiredIdentity(b.Identity)]
}

// instanceInUseLocked reports whether any live in-memory lease currently holds the named instance.
// Call it with mu held. A retired row can point at an instance another identity holds right now (a
// rotated key rebuilt onto the same persistent claim), and releasing it would take the live lease's
// instance away; the retired sweep skips such a row instead.
func (m *Manager) instanceInUseLocked(instance string) bool {
	for _, e := range m.byIdentity {
		if e != nil && e.Instance.ID == instance {
			return true
		}
	}
	return false
}

// UnmanagedStoreRows reports the number of lease-store rows that have no entry in this process's
// in-memory lease table. Maintained by the allocating leader at Recover and on each Reap sweep; 0 when
// no lease store is configured. Non-retired rows (including foreign deployments' rows) stay unmanaged
// and keep counting, so a persistent foreign neighbour is visible without ever being deleted.
func (m *Manager) UnmanagedStoreRows() int64 { return m.storeRowsUnmanaged.Load() }

// sweepStore refreshes byre_store_rows_unmanaged and reclaims retired rows. It never holds m.mu across
// backend or store calls. A binding currently present in m.byIdentity is never touched.
func (m *Manager) sweepStore(ctx context.Context, now time.Time) error {
	m.mu.Lock()
	store := m.store
	grace := m.retiredGrace
	hasRetired := len(m.retired) > 0
	active := make(map[string]bool, len(m.byIdentity))
	for id := range m.byIdentity {
		active[id] = true
	}
	m.mu.Unlock()

	if store == nil {
		m.storeRowsUnmanaged.Store(0)
		return nil
	}
	bindings, err := store.List(ctx)
	if err != nil {
		// Keep the last known gauge rather than reporting 0 for an unreadable store.
		return fmt.Errorf("list lease bindings to count unmanaged rows: %w", err)
	}

	var unmanaged int64
	present := make(map[string]bool, len(bindings))
	for _, b := range bindings {
		present[b.Identity] = true
		if !active[b.Identity] {
			unmanaged++
		}
	}
	m.storeRowsUnmanaged.Store(unmanaged)

	var reclaimed int64
	var firstErr error
	if hasRetired {
		for _, b := range bindings {
			// Decide and refresh the grace clock under the lock, also re-checking byIdentity in case a
			// lease for this identity appeared since the snapshot above.
			m.mu.Lock()
			isRetired := m.retiredBindingLocked(b)
			_, managed := m.byIdentity[b.Identity]
			if !isRetired || managed {
				m.mu.Unlock()
				continue
			}
			// The instance this retired row names may be someone else's live lease right now (a
			// rotated key rebuilt onto the same persistent claim leaves an old row pointing at the
			// instance the new identity is using). Releasing it would take that live lease's instance
			// away, so the row is left for a later sweep.
			if b.Instance != "" && m.instanceInUseLocked(b.Instance) {
				m.mu.Unlock()
				m.log().Warn("retired lease kept: its instance is currently leased in memory to another identity",
					"identity", shortIdentity(b.Identity), "instance", b.Instance)
				continue
			}
			if m.retiredSince == nil {
				m.retiredSince = make(map[string]time.Time)
			}
			firstSeen, seen := m.retiredSince[b.Identity]
			if !seen {
				firstSeen = now
				m.retiredSince[b.Identity] = firstSeen
			}
			ready := now.Sub(firstSeen) >= grace
			m.mu.Unlock()
			if !ready {
				continue
			}

			drv := m.driver(b.Backend)
			if drv == nil {
				// Without its backend driver we cannot release the instance; deleting the CR would hide
				// the leak. Keep the row and report the error.
				m.log().Warn("retired lease kept: backend is not configured, so its instance cannot be released",
					"identity", shortIdentity(b.Identity), "backend", b.Backend, "instance", b.Instance)
				if firstErr == nil {
					firstErr = fmt.Errorf("reclaim retired binding %s: backend %q is not configured", shortIdentity(b.Identity), b.Backend)
				}
				continue
			}
			if b.Instance != "" {
				if err := drv.Release(ctx, backend.Instance{ID: b.Instance, UID: b.InstanceUID}); err != nil {
					m.log().Warn("retired instance release failed; keeping its lease row for the next sweep",
						"identity", shortIdentity(b.Identity), "instance", b.Instance, "error", err)
					if firstErr == nil {
						firstErr = fmt.Errorf("release retired instance %s: %w", b.Instance, err)
					}
					continue
				}
			}
			if err := store.Delete(ctx, b.Identity); err != nil {
				m.log().Error("released the retired instance but could not delete its lease row; will retry",
					"identity", shortIdentity(b.Identity), "instance", b.Instance, "error", err)
				if firstErr == nil {
					firstErr = fmt.Errorf("delete retired binding %s: %w", shortIdentity(b.Identity), err)
				}
				continue
			}
			reclaimed++
			m.mu.Lock()
			delete(m.retiredSince, b.Identity)
			m.mu.Unlock()
			m.log().Info("retired lease reclaimed: instance released and lease row deleted",
				"identity", shortIdentity(b.Identity), "name", b.Name, "backend", b.Backend, "instance", b.Instance)
		}
	}

	m.mu.Lock()
	for id := range m.retiredSince {
		if !present[id] {
			delete(m.retiredSince, id)
		}
	}
	m.mu.Unlock()

	remaining := unmanaged - reclaimed
	if remaining < 0 {
		remaining = 0
	}
	m.storeRowsUnmanaged.Store(remaining)
	return firstErr
}
