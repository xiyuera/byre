import { describe, expect, it } from 'vitest';
import { QueryClient } from '@tanstack/react-query';
import { clearAdminCapabilityQueries } from './queryCache';

describe('admin capabilities query cache cleanup', () => {
  it('removes every admin-capabilities cache entry keyed by token', () => {
    const client = new QueryClient();
    client.setQueryData(['admin-capabilities', 'old-token-1'], { mode: 'manage' });
    client.setQueryData(['admin-capabilities', 'old-token-2'], { mode: 'manage' });
    client.setQueryData(['status'], { leases: [] });
    expect(client.getQueryCache().findAll({ queryKey: ['admin-capabilities'] })).toHaveLength(2);
    clearAdminCapabilityQueries(client);
    expect(client.getQueryCache().findAll()).toHaveLength(1);
    expect(client.getQueryCache().findAll().every((q) => q.queryKey[0] === 'status')).toBe(true);
  });
});
