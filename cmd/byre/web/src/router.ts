import { useLocation } from 'wouter';

export type ParsedRoute = {
  view: 'overview' | 'leases' | 'backends';
  params: URLSearchParams;
};

export function parseWouterLocation(raw: string): ParsedRoute {
  const clean = raw.replace(/^#/, '');
  const qIndex = clean.indexOf('?');
  const path = (qIndex >= 0 ? clean.slice(0, qIndex) : clean).replace(/^\//, '') || 'overview';
  const view = path === 'leases' || path === 'backends' ? path : 'overview';
  return { view, params: new URLSearchParams(qIndex >= 0 ? clean.slice(qIndex + 1) : '') };
}

export function useHashRoute(): ParsedRoute {
  const [raw] = useLocation();
  return parseWouterLocation(raw);
}

export function navigateHash(target: string, opts: { replace?: boolean } = {}): void {
  const normalized = target.startsWith('/') ? target : `/${target}`;
  const url = `${window.location.pathname}${window.location.search}#${normalized}`;
  const oldURL = window.location.href;
  if (opts.replace) window.history.replaceState(window.history.state, '', url);
  else window.history.pushState(window.history.state, '', url);
  window.dispatchEvent(new HashChangeEvent('hashchange', { oldURL, newURL: window.location.href }));
}

export function buildHash(view: string, params: URLSearchParams | Record<string, string | undefined>): string {
  const sp = params instanceof URLSearchParams ? new URLSearchParams(params) : new URLSearchParams();
  if (!(params instanceof URLSearchParams)) {
    for (const [k, v] of Object.entries(params)) if (v) sp.set(k, v);
  }
  for (const [k] of [...sp.entries()]) if (!sp.get(k)) sp.delete(k);
  const qs = sp.toString();
  return `/${view}${qs ? `?${qs}` : ''}`;
}
