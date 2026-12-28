import type { AdminCapabilities, StatusReport } from '../api/types';

export function makeStatus(now = Date.now()): StatusReport {
  const ago = (sec: number) => new Date(now - sec * 1000).toISOString();
  return {
    collected_at: new Date(now).toISOString(),
    lease_count: 6,
    ttl_seconds: 3600,
    grace_seconds: 1200,
    draining: false,
    role: 'leader',
    build: { version: '1.4.0-dev', commit: '8e3187e', build_date: '2026-12-28T09:00:00Z' },
    leases: [
      { identity: 'product:7a91c2e4f001', name: 'product', fingerprint_prefix: '7a91c2e4f001', backend: 'sandbox', instance: 'sbx-product-01', state: 'Leased', phase: 'Leased', last_seen: ago(4320), idle_seconds: 4320, expired: false, refs: 0, revision: 'rev-product-1', address: '10.244.1.21:22' },
      { identity: 'ci:9d02be771234', name: 'ci', fingerprint_prefix: '9d02be771234', backend: 'sandbox', instance: 'sbx-ci-02', state: 'Leased', phase: 'Leased', last_seen: ago(5040), idle_seconds: 5040, expired: true, refs: 0, revision: 'rev-ci-1' },
      { identity: 'hermes:1caa8844d201', name: 'hermes', fingerprint_prefix: '1caa8844d201', backend: 'sandbox', instance: 'sbx-hermes-03', state: 'Leased', phase: 'Leased', last_seen: ago(35), idle_seconds: 35, expired: false, refs: 3, revision: 'rev-hermes-1' },
      { identity: 'devbox:55f02aa19b03', name: 'devbox', fingerprint_prefix: '55f02aa19b03', backend: 'sandbox', instance: 'sbx-devbox-04', state: 'Leased', phase: 'Leased', last_seen: ago(1800), idle_seconds: 1800, expired: false, refs: 0, revision: 'rev-devbox-1' },
      { identity: 'docs:31b4f77ce904', name: 'docs', fingerprint_prefix: '31b4f77ce904', backend: 'endpoints', instance: 'static-host-07', state: 'Leased', phase: 'Leased', last_seen: ago(900), idle_seconds: 900, expired: false, refs: 0, revision: 'rev-docs-1' },
      { identity: 'ops:88d1e0b3a205', name: 'ops', fingerprint_prefix: '88d1e0b3a205', backend: 'sandbox', instance: 'sbx-ops-05', state: 'Leased', phase: 'Leased', last_seen: ago(2700), idle_seconds: 2700, expired: false, refs: 0, revision: 'rev-ops-1' },
    ],
    backends: [
      { name: 'sandbox', instances: 5, warm_pool: 2, pool_target: 3, pool_inflight: 1 },
      { name: 'endpoints', instances: undefined, warm_pool: 0, pool_target: 0, pool_inflight: 0 },
    ],
  };
}

export const makeAdminCaps = (): AdminCapabilities => ({
  mode: 'manage',
  role: 'leader',
  actions: { drain: true, renew: true, release: true },
  backends: [
    { name: 'sandbox', release_behavior: 'delete_instance', can_rebuild: true, can_edit_pool: true, pool_target: 3 },
    { name: 'endpoints', release_behavior: 'release_lease', can_rebuild: false, can_edit_pool: false, pool_target: 0 },
  ],
});
