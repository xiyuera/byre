import { afterEach, describe, expect, it, vi } from 'vitest';
import { adminPost, ApiError, TOKEN_SESSION_KEY } from './client';

describe('admin HTTP client', () => {
  afterEach(() => vi.unstubAllGlobals());
  it('sends Bearer and a fresh UUID Idempotency-Key and never touches localStorage', async () => {
    const fetchMock = vi.fn().mockResolvedValue(new Response(JSON.stringify({ ok: true }), { status: 200, headers: { 'Content-Type': 'application/json' } }));
    vi.stubGlobal('fetch', fetchMock);
    const localSet = vi.spyOn(Storage.prototype, 'setItem');
    await adminPost('secret-value', '/api/v1/admin/leases/renew', { identity: 'a:b' });
    const [url, init] = fetchMock.mock.calls[0] as [string, RequestInit];
    expect(url).toBe('/api/v1/admin/leases/renew');
    const headers = init.headers as Record<string, string>;
    expect(headers.Authorization).toBe('Bearer secret-value');
    expect(headers['Idempotency-Key']).toMatch(/^[0-9a-f-]{36}$/);
    expect(TOKEN_SESSION_KEY).toBe('byre.admin-token');
    expect(localSet).not.toHaveBeenCalled();
  });

  it('maps structured error codes without echoing server text as the code', async () => {
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(JSON.stringify({ error: { code: 'lease_changed', message: 'internal detail' } }), { status: 409 })));
    await expect(adminPost('t'.repeat(32), '/x', {})).rejects.toMatchObject({ status: 409, code: 'lease_changed' });
    await expect(adminPost('t'.repeat(32), '/x', {})).rejects.toBeInstanceOf(ApiError);
  });
});
