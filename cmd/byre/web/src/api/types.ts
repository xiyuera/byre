export type BuildInfo = { version: string; commit: string; build_date: string };

export type Lease = {
  identity: string;
  name?: string;
  fingerprint_prefix: string;
  backend: string;
  instance: string;
  instance_uid?: string;
  address?: string;
  state: string;
  phase: 'Pending' | 'Leased' | 'Draining';
  last_seen?: string;
  idle_seconds: number;
  expired: boolean;
  refs: number;
  revision: string;
};

export type BackendStatus = {
  name: string;
  instances?: number;
  warm_pool: number;
  pool_target: number;
  pool_inflight: number;
  error?: string;
  kind?: string;
};

export type StatusReport = {
  collected_at: string;
  lease_count: number;
  ttl_seconds: number;
  grace_seconds: number;
  draining: boolean;
  role: 'standalone' | 'leader' | 'follower';
  build?: BuildInfo;
  leases: Lease[];
  backends: BackendStatus[];
  store_error?: string;
};

export type PublicCapabilities = { admin_enabled: boolean };
export type BackendCapability = {
  name: string;
  release_behavior: 'delete_instance' | 'release_lease' | string;
  can_rebuild: boolean;
  can_edit_pool: boolean;
  pool_target: number;
};
export type AdminCapabilities = {
  mode: 'manage';
  role?: string;
  actions: { drain?: boolean; renew?: boolean; release?: boolean };
  backends: BackendCapability[];
};

export type Operation = {
  operation_id: string;
  action?: string;
  status: 'queued' | 'running' | 'succeeded' | 'failed';
  subject?: { identity?: string };
  submitted_at?: string;
  finished_at?: string;
  result?: { lease_removed?: boolean; instance_deleted?: boolean; target?: number } | null;
  error?: { code?: string; message?: string } | null;
};

export type ApiErrorShape = {
  code: string;
  message?: string;
  retryable?: boolean;
  details?: Record<string, unknown>;
};
