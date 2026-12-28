import { describe, expect, it } from 'vitest';
import { budgetRatio, classifyLease, filterAndSortLeases, instanceCountDisplay, isAbnormalLease, reclaimWindowSeconds, sortLeasesDefault, warmPoolDisplay } from './domain';
import { makeStatus } from '../test/fixtures';

describe('lease domain rules', () => {
  const status = makeStatus(Date.UTC(2026, 11, 28, 10));
  const win = reclaimWindowSeconds(status.ttl_seconds, status.grace_seconds);

  it('uses TTL plus grace as denominator with fallback for zero', () => {
    expect(win).toBe(4800);
    expect(reclaimWindowSeconds(0, 0)).toBe(3600);
    expect(budgetRatio(status.leases[0], win)).toBeCloseTo(0.9);
  });

  it('prioritizes active sessions over idle timers and thresholds at 75% and 100%', () => {
    const active = { ...status.leases[0], refs: 2, idle_seconds: 99999 };
    expect(classifyLease(active, win)).toBe('active');
    expect(budgetRatio(active, win)).toBe(0);
    expect(classifyLease({ ...status.leases[0], idle_seconds: 3600, expired: false }, win)).toBe('nearing');
    expect(classifyLease({ ...status.leases[0], idle_seconds: 4800, expired: false }, win)).toBe('expired');
  });

  it('sorts expired first then longest idle and filters cleanly', () => {
    const sorted = sortLeasesDefault(status.leases, win);
    expect(sorted[0].identity).toBe('ci:9d02be771234');
    expect(sorted[1].identity).toBe('product:7a91c2e4f001');
    expect(filterAndSortLeases(status.leases, { q: 'static-host' }, win)).toHaveLength(1);
    expect(filterAndSortLeases(status.leases, { status: 'active' }, win).map((l) => l.name)).toEqual(['hermes']);
    expect(filterAndSortLeases(status.leases, { backend: 'endpoints', status: 'nearing' }, win)).toHaveLength(0);
  });

  it('distinguishes a real warm pool from a fixed host pool and a disabled one', () => {
    const texts = { notApplicable: 'Not applicable', notEnabled: 'Not enabled' };
    expect(warmPoolDisplay({ instances: 5, warm_pool: 2, pool_target: 3 }, texts)).toBe('2 / 3');
    expect(warmPoolDisplay({ instances: 0, warm_pool: 0, pool_target: 2 }, texts)).toBe('0 / 2');
    // A fixed host pool never warms instances, and a zero target means "create on demand".
    expect(warmPoolDisplay({ instances: undefined, warm_pool: 0, pool_target: 0 }, texts)).toBe('Not applicable');
    expect(warmPoolDisplay({ instances: 6, warm_pool: 0, pool_target: 0 }, texts)).toBe('Not enabled');
  });

  it('aggregates pending, draining and error states for the abnormal filter without mixing them into expired', () => {
    const pending = { ...status.leases[0], identity: 'pending:1', phase: 'Pending' as const };
    const draining = { ...status.leases[0], identity: 'draining:1', phase: 'Draining' as const };
    const failed = { ...status.leases[0], identity: 'failed:1', phase: 'Leased' as const, state: 'Error' };
    const expired = { ...status.leases[0], identity: 'expired:1', expired: true, idle_seconds: 5000 };
    const list = [status.leases[0], pending, draining, failed, expired];
    const abnormal = filterAndSortLeases(list, { status: 'abnormal' }, win).map((l) => l.identity);
    expect(abnormal.sort()).toEqual(['draining:1', 'failed:1', 'pending:1']);
    expect(filterAndSortLeases(list, { status: 'expired' }, win).map((l) => l.identity)).toEqual(['expired:1']);
    expect(isAbnormalLease(pending, win)).toBe(true);
  });

  it('distinguishes an unreported instance count from a real zero', () => {
    expect(instanceCountDisplay({ instances: undefined }, 'Fixed host pool')).toBe('Fixed host pool');
    expect(instanceCountDisplay({ instances: 0 }, 'Fixed host pool')).toBe(0);
    expect(instanceCountDisplay({ instances: 5 }, 'Fixed host pool')).toBe(5);
  });
});
