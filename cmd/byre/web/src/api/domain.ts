import type { BackendStatus, Lease, StatusReport } from '../api/types';
import type { MessageKey } from '../i18n/en';

export type LeaseStatusKind = 'active' | 'idle' | 'nearing' | 'expired' | 'draining' | 'pending';

// A zero TTL/grace pair is a transitional or legacy snapshot. Use a conservative one-hour window
// rather than divide by zero (grace_seconds defaults to 0 while grace is unconfigured).
export function reclaimWindowSeconds(ttlSeconds: number, graceSeconds?: number): number {
  const total = (Number(ttlSeconds) || 0) + (Number(graceSeconds) || 0);
  return total > 0 ? total : 3600;
}

export function budgetRatio(lease: Lease, windowSeconds: number): number {
  if (lease.refs > 0) return 0;
  return Math.max(0, lease.idle_seconds / windowSeconds);
}

export function classifyLease(lease: Lease, windowSeconds: number): LeaseStatusKind {
  const ratio = budgetRatio(lease, windowSeconds);
  if (lease.expired || ratio >= 1) return 'expired';
  if (lease.phase === 'Draining') return 'draining';
  if (lease.phase === 'Pending') return 'pending';
  if (lease.refs > 0) return 'active';
  if (ratio >= 0.75) return 'nearing';
  return 'idle';
}

export function statusMessageKey(kind: LeaseStatusKind): MessageKey {
  const map: Record<LeaseStatusKind, MessageKey> = {
    active: 'status.active', idle: 'status.idle', nearing: 'status.nearing',
    expired: 'status.expired', draining: 'status.draining', pending: 'status.pending',
  };
  return map[kind];
}

export function sortLeasesDefault(leases: Lease[], windowSeconds: number): Lease[] {
  const rank = (l: Lease) => {
    const s = classifyLease(l, windowSeconds);
    return s === 'expired' ? 0 : s === 'draining' ? 1 : 2;
  };
  return [...leases].sort((a, b) => rank(a) - rank(b) || b.idle_seconds - a.idle_seconds || a.identity.localeCompare(b.identity));
}

export function needsAttention(lease: Lease, windowSeconds: number): boolean {
  const s = classifyLease(lease, windowSeconds);
  return s === 'expired' || s === 'nearing' || s === 'draining';
}

export function isAbnormalLease(lease: Lease, windowSeconds: number): boolean {
  const s = classifyLease(lease, windowSeconds);
  const state = lease.state.toLowerCase();
  return s === 'pending' || s === 'draining' || state === 'error' || state === 'failed';
}

// Preserve a reported 0; only undefined/null means this backend does not report counts.
export function instanceCountDisplay(backend: Pick<BackendStatus, 'instances'>, notTrackedText: string): string | number {
  return backend.instances === undefined || backend.instances === null ? notTrackedText : backend.instances;
}

// Warm pool has three states, and "0 / 0" reads like a broken counter for two of them:
// a fixed host pool never warms instances, and a backend with no warm target creates
// instances on demand. Only a real target gets the ready/target pair.
export function warmPoolDisplay(
  backend: Pick<BackendStatus, 'instances' | 'warm_pool' | 'pool_target'>,
  texts: { notApplicable: string; notEnabled: string },
): string {
  if (backend.instances === undefined || backend.instances === null) return texts.notApplicable;
  if (!backend.pool_target || backend.pool_target <= 0) return texts.notEnabled;
  return `${backend.warm_pool ?? 0} / ${backend.pool_target}`;
}

export function filterAndSortLeases(leases: Lease[], opts: { q?: string; status?: string; backend?: string; sort?: string }, windowSeconds: number): Lease[] {
  const q = (opts.q || '').trim().toLowerCase();
  const filtered = leases.filter((l) => {
    if (q && ![l.name, l.identity, l.instance, l.backend].some((v) => (v || '').toLowerCase().includes(q))) return false;
    if (opts.backend && opts.backend !== 'all' && l.backend !== opts.backend) return false;
    if (opts.status && opts.status !== 'all') {
      const s = classifyLease(l, windowSeconds);
      if (opts.status === 'abnormal' ? !isAbnormalLease(l, windowSeconds) : s !== opts.status) return false;
    }
    return true;
  });
  if (opts.sort === 'name') return filtered.sort((a, b) => (a.name || a.identity).localeCompare(b.name || b.identity));
  if (opts.sort === 'idle') return filtered.sort((a, b) => b.idle_seconds - a.idle_seconds || a.identity.localeCompare(b.identity));
  return sortLeasesDefault(filtered, windowSeconds);
}

export function stableErrorKey(code: string): MessageKey {
  const known = new Set([
    'admin_disabled', 'unauthorized', 'invalid_json', 'invalid_request', 'not_found', 'lease_changed',
    'pool_target_changed', 'active_connections', 'unsupported', 'leader_unavailable', 'operation_not_found',
    'idempotency_conflict', 'backend_error', 'release_incomplete', 'internal_error', 'network',
  ]);
  return known.has(code) ? (`error.${code}` as MessageKey) : 'error.generic';
}

export function statusWindow(status?: StatusReport): number {
  return reclaimWindowSeconds(status?.ttl_seconds ?? 3600, status?.grace_seconds ?? 0);
}
