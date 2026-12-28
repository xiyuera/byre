import type { QueryClient } from '@tanstack/react-query';

export const ADMIN_CAPABILITIES_KEY = ['admin-capabilities'] as const;

export function clearAdminCapabilityQueries(queryClient: QueryClient): void {
  queryClient.removeQueries({
    predicate: (query) =>
      Array.isArray(query.queryKey) && query.queryKey[0] === ADMIN_CAPABILITIES_KEY[0],
  });
}
