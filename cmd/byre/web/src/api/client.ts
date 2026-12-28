import type { AdminCapabilities, Operation, PublicCapabilities, StatusReport } from './types';

export class ApiError extends Error {
  constructor(
    public status: number,
    public code: string,
    message?: string,
    public details?: Record<string, unknown>,
  ) { super(message || code); this.name = 'ApiError'; }
}

export const TOKEN_SESSION_KEY = 'byre.admin-token';

async function parseResponse<T>(res: Response): Promise<T> {
  if (!res.ok) {
    let body: any = null;
    try { body = await res.json(); } catch { /* non-json error */ }
    const e = body?.error;
    const code = e?.code || (res.status === 401 ? 'unauthorized' : res.status === 404 ? 'not_found' : 'generic');
    throw new ApiError(res.status, code, e?.message, e?.details);
  }
  if (res.status === 204) return undefined as T;
  return res.json() as Promise<T>;
}

export async function fetchStatus(signal?: AbortSignal): Promise<StatusReport> {
  try {
    const res = await fetch('/status', { headers: { Accept: 'application/json' }, signal, cache: 'no-store' });
    return await parseResponse<StatusReport>(res);
  } catch (err) {
    if (err instanceof ApiError) throw err;
    throw new ApiError(0, 'network');
  }
}

export async function fetchPublicCapabilities(): Promise<PublicCapabilities> {
  try {
    const res = await fetch('/api/v1/capabilities', { headers: { Accept: 'application/json' }, cache: 'no-store' });
    if (res.status === 404) return { admin_enabled: false };
    return await parseResponse<PublicCapabilities>(res);
  } catch (err) {
    if (err instanceof ApiError) return { admin_enabled: false };
    return { admin_enabled: false };
  }
}

export async function fetchAdminCapabilities(token: string): Promise<AdminCapabilities> {
  const res = await fetch('/api/v1/admin/capabilities', {
    headers: { Authorization: `Bearer ${token}`, Accept: 'application/json' },
    cache: 'no-store',
  });
  return parseResponse<AdminCapabilities>(res);
}

export function idempotencyKey(): string {
  return crypto.randomUUID();
}

export async function adminPost<T = any>(token: string, path: string, body: unknown): Promise<T> {
  try {
    const res = await fetch(path, {
      method: 'POST',
      headers: {
        Authorization: `Bearer ${token}`,
        'Content-Type': 'application/json',
        'Idempotency-Key': idempotencyKey(),
        Accept: 'application/json',
      },
      body: JSON.stringify(body),
    });
    return await parseResponse<T>(res);
  } catch (err) {
    if (err instanceof ApiError) throw err;
    throw new ApiError(0, 'network');
  }
}

export async function fetchOperation(token: string, id: string): Promise<Operation> {
  const res = await fetch(`/api/v1/admin/operations/${encodeURIComponent(id)}`, {
    headers: { Authorization: `Bearer ${token}`, Accept: 'application/json' },
    cache: 'no-store',
  });
  return parseResponse<Operation>(res);
}

export function isOperation(obj: unknown): obj is Operation {
  return !!obj && typeof obj === 'object' && typeof (obj as any).operation_id === 'string' && typeof (obj as any).status === 'string';
}

export async function pollOperation(
  token: string,
  initial: Operation,
  onTick?: () => void,
  signal?: AbortSignal,
): Promise<Operation> {
  let current = initial;
  while (current.status === 'queued' || current.status === 'running') {
    await new Promise<void>((resolve, reject) => {
      const timer = setTimeout(resolve, 1000);
      signal?.addEventListener('abort', () => { clearTimeout(timer); reject(new DOMException('Aborted', 'AbortError')); }, { once: true });
    });
    current = await fetchOperation(token, current.operation_id);
    onTick?.();
  }
  return current;
}

export function errorCodeOf(err: unknown): string {
  if (err instanceof ApiError) return err.code;
  return 'network';
}
