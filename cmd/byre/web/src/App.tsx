import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { useQuery, useQueryClient } from '@tanstack/react-query';
import {
  Activity, Info, Layers, LayoutDashboard, LogOut, Pause, Play, RefreshCw, Server, ShieldCheck, Globe, KeyRound, X, ArrowRightToLine,
} from 'lucide-react';
import { fetchAdminCapabilities, fetchPublicCapabilities, fetchStatus, isOperation, pollOperation, adminPost, errorCodeOf, ApiError, TOKEN_SESSION_KEY } from './api/client';
import { reclaimWindowSeconds, stableErrorKey } from './api/domain';
import { clearAdminCapabilityQueries } from './api/queryCache';
import type { AdminCapabilities, BackendStatus, Lease } from './api/types';
import { I18nProvider, useI18n, type MessageKey } from './i18n';
import { buildHash, navigateHash, parseWouterLocation, useHashRoute, type ParsedRoute } from './router';
import { ConsoleContext, type ConsoleContextValue, type StickyNotice, type ReleaseMode, type ToastItem } from './context';
import { OverviewView } from './views/Overview';
import { LeasesView } from './views/Leases';
import { BackendsView } from './views/Backends';
import { LeaseDrawer } from './components/LeaseDrawer';
import { AdminDialogs, type AdminActionOptions, type RunResult } from './components/AdminDialogs';
import { InfoBanner, Modal } from './components/ui';
import { formatAbsolute, formatRelative } from './i18n';

function readSessionToken(): string | undefined {
  try { return sessionStorage.getItem(TOKEN_SESSION_KEY) || undefined; } catch { return undefined; }
}

export function App() {
  const route = useHashRoute();
  useEffect(() => {
    const raw = window.location.hash.replace(/^#\/?/, '').split('?')[0];
    if (!['overview', 'leases', 'backends'].includes(raw)) navigateHash('/overview', { replace: true });
  }, []);
  const titleKey: MessageKey = route.view === 'leases' ? 'leases.title' : route.view === 'backends' ? 'backends.title' : 'nav.overview';
  return <I18nProvider titleKey={titleKey}><ConsoleRuntime route={route} /></I18nProvider>;
}

function ConsoleRuntime({ route }: { route: ParsedRoute }) {
  const { t, locale, setLocale } = useI18n();
  const queryClient = useQueryClient();
  const [paused, setPaused] = useState(false);
  const [hidden, setHidden] = useState(() => typeof document !== 'undefined' && document.hidden);
  const [now, setNow] = useState(Date.now());
  const [token, setToken] = useState<string | undefined>(readSessionToken);
  const [adminCaps, setAdminCaps] = useState<AdminCapabilities | undefined>();
  const [tokenOpen, setTokenOpen] = useState(false);
  const [releaseTarget, setReleaseTarget] = useState<{ lease: Lease; mode: ReleaseMode } | null>(null);
  const [drainOpen, setDrainOpen] = useState(false);
  const [poolBackend, setPoolBackend] = useState<BackendStatus | null>(null);
  const [aboutOpen, setAboutOpen] = useState(false);
  const [actionError, setActionError] = useState('');
  const [rowErrors, setRowErrors] = useState<Record<string, string>>({});
  const [renewingId, setRenewingId] = useState<string | undefined>();
  const [sticky, setSticky] = useState<StickyNotice>(null);
  const [toasts, setToasts] = useState<ToastItem[]>([]);
  const [lastSuccessAt, setLastSuccessAt] = useState<number | undefined>();
  const toastSeq = useRef(0);

  const statusQuery = useQuery({
    queryKey: ['status'], queryFn: ({ signal }) => fetchStatus(signal), retry: false,
    refetchInterval: paused || hidden ? false : 10000,
    refetchOnWindowFocus: false,
  });
  useEffect(() => {
    if (statusQuery.data && !statusQuery.isError) setLastSuccessAt(statusQuery.dataUpdatedAt);
  }, [statusQuery.data, statusQuery.dataUpdatedAt, statusQuery.isError]);
  useEffect(() => {
    const onVis = () => { const h = document.hidden; setHidden(h); if (!h) void statusQuery.refetch(); };
    document.addEventListener('visibilitychange', onVis);
    return () => document.removeEventListener('visibilitychange', onVis);
  }, [statusQuery.refetch]);
  useEffect(() => {
    const timer = setInterval(() => setNow(Date.now()), 30000);
    return () => clearInterval(timer);
  }, []);

  const publicCaps = useQuery({ queryKey: ['public-capabilities'], queryFn: fetchPublicCapabilities, staleTime: 30000, retry: false });
  const adminCapQuery = useQuery({
    queryKey: ['admin-capabilities', token], enabled: !!token, retry: false, refetchOnWindowFocus: false,
    queryFn: () => fetchAdminCapabilities(token!),
  });

  const exitAdmin = useCallback(() => {
    clearAdminCapabilityQueries(queryClient);
    setToken(undefined);
    setAdminCaps(undefined);
    setReleaseTarget(null); setDrainOpen(false); setPoolBackend(null);
    try { sessionStorage.removeItem(TOKEN_SESSION_KEY); } catch { /* ignore */ }
  }, [queryClient]);

  useEffect(() => {
    if (adminCapQuery.data) setAdminCaps(adminCapQuery.data);
  }, [adminCapQuery.data]);
  useEffect(() => {
    const err = adminCapQuery.error;
    if (err instanceof ApiError && (err.status === 401 || err.status === 403)) {
      exitAdmin();
      setSticky({ id: Date.now(), kind: 'auth', text: t('banner.authExpired') });
    }
  }, [adminCapQuery.error, exitAdmin, t]);

  const pushToast = useCallback((text: string, tone: ToastItem['tone'] = 'success') => {
    const id = ++toastSeq.current;
    setToasts((prev) => [...prev.slice(-3), { id, text, tone }]);
    setTimeout(() => setToasts((prev) => prev.filter((item) => item.id !== id)), tone === 'success' ? 4500 : 7000);
  }, []);

  const refresh = useCallback(() => { void statusQuery.refetch(); }, [statusQuery.refetch]);
  const windowSeconds = reclaimWindowSeconds(statusQuery.data?.ttl_seconds ?? 3600, statusQuery.data?.grace_seconds ?? 0);
  const isAdmin = !!token && !!adminCaps && adminCaps.mode === 'manage';
  const selectedParam = route.view === 'leases' ? route.params.get('selected') : null;
  const selectedLease = selectedParam ? statusQuery.data?.leases?.find((l) => l.identity === selectedParam) : undefined;

  useEffect(() => {
    if (selectedParam && statusQuery.data && !statusQuery.isError && !statusQuery.data.leases.some((l) => l.identity === selectedParam)) {
      const next = new URLSearchParams(route.params); next.delete('selected');
      navigateHash(buildHash('leases', next), { replace: true });
    }
  }, [selectedParam, statusQuery.data, statusQuery.isError]);

  const openLease = useCallback((identity: string) => {
    const next = route.view === 'leases' ? new URLSearchParams(route.params) : new URLSearchParams();
    next.set('selected', identity);
    navigateHash(buildHash('leases', next));
  }, [route.view, route.params]);
  const closeSelected = useCallback(() => {
    const next = new URLSearchParams(route.params); next.delete('selected');
    navigateHash(buildHash('leases', next), { replace: true });
  }, [route.params]);
  const openBackend = useCallback((name: string) => navigateHash(`/backends?selected=${encodeURIComponent(name)}`), []);

  const verifyCredential = async (value: string): Promise<boolean> => {
    setActionError('');
    try {
      const caps = await fetchAdminCapabilities(value);
      setToken(value);
      setAdminCaps(caps);
      queryClient.setQueryData(['admin-capabilities', value], caps);
      try { sessionStorage.setItem(TOKEN_SESSION_KEY, value); } catch { /* ignore */ }
      return true;
    } catch (err) {
      setActionError(t(stableErrorKey(errorCodeOf(err))));
      return false;
    }
  };

  const fetchFreshStatusForWrite = async () => {
    // Bypass background-poll pause and query deduplication: every write sees a fresh /status read.
    await queryClient.cancelQueries({ queryKey: ['status'] });
    const fresh = await fetchStatus();
    queryClient.setQueryData(['status'], fresh);
    return fresh;
  };

  const runAdminAction = async (opts: AdminActionOptions): Promise<RunResult> => {
    const { path, body, successMessage, onSuccess } = opts;
    if (!token) return 'keep';
    setActionError('');
    const identity = typeof body.identity === 'string' ? body.identity : undefined;
    const isLeaseWrite = !!identity && (path.endsWith('/renew') || path.endsWith('/release') || path.endsWith('/rebuild'));
    const isPoolWrite = path.endsWith('/pool-target');

    // Phase 1: mandatory fresh preflight. If it fails, NO write is ever sent.
    let fresh;
    try {
      fresh = await fetchFreshStatusForWrite();
    } catch {
      const msg = t('banner.preflightFailed');
      setActionError(msg);
      if (identity) setRowErrors((prev) => ({ ...prev, [identity]: msg }));
      pushToast(msg, 'error');
      return 'keep';
    }

    const resolvedBody: Record<string, unknown> = { ...body };
    let changedNotice = '';
    if (isLeaseWrite && identity) {
      const current = fresh.leases?.find((l) => l.identity === identity);
      if (!current) {
        setSticky({ id: Date.now(), kind: 'error', text: t('banner.leaseGone') });
        return 'closed';
      }
      opts.onLeaseResolved?.(current);
      resolvedBody.expected_revision = current.revision;
      const src = opts.sourceLease;
      if (src && (src.revision !== current.revision || src.refs !== current.refs || src.instance !== current.instance || src.phase !== current.phase)) {
        changedNotice = t('banner.objectUpdated');
        opts.onLiveNotice?.(changedNotice);
      }
    } else if (isPoolWrite) {
      const current = fresh.backends?.find((b) => b.name === body.backend);
      if (!current) {
        setActionError(t('error.not_found'));
        return 'keep';
      }
      opts.onBackendResolved?.(current);
      const target = Number(body.target);
      resolvedBody.expected_target = current.pool_target;
      const lowering = target < current.pool_target;
      resolvedBody.confirmation = lowering ? Boolean(opts.lowerConfirmed) : true;
      if (lowering && !opts.lowerConfirmed) {
        const msg = t('pool.lowerConfirmNeeded');
        setActionError(msg);
        opts.onLiveNotice?.(msg);
        return 'keep';
      }
      if (opts.sourceBackend && opts.sourceBackend.pool_target !== current.pool_target) {
        changedNotice = t('banner.objectUpdated');
        opts.onLiveNotice?.(changedNotice);
      }
    }

    // Phase 2: send the write once, then poll an async operation to a terminal state.
    let phase: 'write' | 'poll' = 'write';
    try {
      let result = await adminPost(token, path, resolvedBody);
      if (isOperation(result)) {
        phase = 'poll';
        result = await pollOperation(token, result);
      }
      if (result && (result as any).status === 'failed') {
        const op = result as any;
        const code = op.error?.code || (op.result?.lease_removed ? 'release_incomplete' : 'generic');
        await statusQuery.refetch();
        if (code === 'release_incomplete' || (op.result?.lease_removed && op.result?.instance_deleted === false)) {
          setSticky({ id: Date.now(), kind: 'partial', text: t('banner.partialRelease') });
          return 'closed';
        }
        const msg = t(stableErrorKey(code));
        setSticky({ id: Date.now(), kind: 'error', text: msg });
        setActionError(msg);
        if (identity) setRowErrors((prev) => ({ ...prev, [identity]: msg }));
        pushToast(msg, 'error');
        return 'keep';
      }
      await statusQuery.refetch();
      if (identity) setRowErrors((prev) => { const next = { ...prev }; delete next[identity]; return next; });
      setSticky(changedNotice ? { id: Date.now(), kind: 'info', text: changedNotice } : (prev) => (prev?.kind === 'conflict' ? null : prev));
      pushToast(successMessage, 'success');
      onSuccess?.();
      return 'closed';
    } catch (err) {
      const code = errorCodeOf(err);
      if (err instanceof ApiError && err.status === 401) {
        exitAdmin();
        setSticky({ id: Date.now(), kind: 'auth', text: t('banner.authExpired') });
        return 'closed';
      }
      if (code === 'lease_changed' || code === 'pool_target_changed') {
        await statusQuery.refetch();
        setSticky({ id: Date.now(), kind: 'conflict', text: t(stableErrorKey(code)) });
        return 'closed';
      }
      // Result is unknown on network failure, or when a 202 operation poll breaks. Refresh
      // /status, surface a persistent non-success warning, close retry dialogs, never replay.
      if (phase === 'poll' || code === 'network' || code === 'operation_not_found') {
        await statusQuery.refetch();
        const msg = t('banner.unconfirmedResult');
        setSticky({ id: Date.now(), kind: 'error', text: msg });
        if (identity) setRowErrors((prev) => ({ ...prev, [identity]: msg }));
        return 'closed';
      }
      const msg = t(stableErrorKey(code));
      setActionError(msg);
      if (identity) setRowErrors((prev) => ({ ...prev, [identity]: msg }));
      pushToast(msg, 'error');
      return 'keep';
    }
  };

  const renewLease = async (lease: Lease) => {
    if (!token || renewingId) return;
    setRenewingId(lease.identity);
    setRowErrors((prev) => { const n = { ...prev }; delete n[lease.identity]; return n; });
    try {
      await runAdminAction({
        path: '/api/v1/admin/leases/renew',
        body: { identity: lease.identity },
        sourceLease: lease,
        successMessage: t('admin.renewSuccess', { id: lease.identity }),
      });
    } finally { setRenewingId(undefined); }
  };

  const ctxValue: ConsoleContextValue = {
    status: statusQuery.data, statusLoading: statusQuery.isLoading, statusError: statusQuery.isError,
    lastSuccessAt, paused, setPaused, hidden, refresh, windowSeconds, now, locale, t,
    adminEnabled: !!publicCaps.data?.admin_enabled, adminCaps, isAdmin, renewingId, rowErrors,
    selectedLease, openEnableAdmin: () => { setActionError(''); setTokenOpen(true); },
    exitAdmin, openRelease: (lease, mode) => { setActionError(''); setReleaseTarget({ lease, mode }); },
    openDrain: () => { setActionError(''); setDrainOpen(true); }, openPool: (b) => { setActionError(''); setPoolBackend(b); },
    renewLease, openLease, closeSelected, openBackend, notice: sticky, dismissNotice: () => setSticky(null),
    pushToast, toasts, setTokenInvalidHandler: () => {},
  };

  const viewTitle = t(route.view === 'leases' ? 'leases.title' : route.view === 'backends' ? 'backends.title' : 'nav.overview');
  const viewSubtitle = route.view === 'leases' ? t('leases.subtitle') : route.view === 'backends' ? t('backends.subtitle') : t('overview.subtitle');
  const navItems = [
    { key: 'overview', label: t('nav.overview'), Icon: LayoutDashboard },
    { key: 'leases', label: t('nav.leases'), Icon: Layers },
    { key: 'backends', label: t('nav.backends'), Icon: Server },
  ] as const;
  const updatedLabel = lastSuccessAt ? formatAbsolute(new Date(lastSuccessAt).toISOString(), locale) : '—';

  return (
    <ConsoleContext.Provider value={ctxValue}>
      <div className="app-shell">
        <aside className="sidebar">
          <div className="brand-block"><div className="brand-mark"><Activity size={22} /></div><div><div className="brand-name">byre</div><div className="brand-sub">{t('app.subtitle')}</div></div></div>
          <nav className="side-nav" aria-label={t('nav.primary')}>
            {navItems.map(({ key, label, Icon }) => (
              <a key={key} href={`#/${key}`} className={`nav-link ${route.view === key ? 'nav-active' : ''}`} aria-current={route.view === key ? 'page' : undefined}><Icon size={18} /><span>{label}</span></a>
            ))}
          </nav>
          <div className="sidebar-footer"><ShieldCheck size={15} /><span>{isAdmin ? t('common.management') : t('common.readOnly')}</span></div>
        </aside>
        <div className="main-area">
          <header className="topbar">
            <div className="mobile-brand"><div className="brand-mark"><Activity size={18} /></div><strong>byre</strong></div>
            <div className="title-block"><h1>{viewTitle}</h1><p>{viewSubtitle}</p></div>
            <div className="topbar-controls">
              <div className="freshness-info">
                <span className="last-updated">{lastSuccessAt ? (now - lastSuccessAt < 15000 ? t('common.justNow') : t('common.updatedAt', { time: formatRelative(new Date(lastSuccessAt).toISOString(), locale, now) })) : t('common.loading')}</span>
                <span className="refresh-state">{paused ? t('common.paused') : t('common.live')}</span>
              </div>
              <button className="icon-button bordered" aria-label={paused ? t('common.resumeRefresh') : t('common.pauseRefresh')} title={paused ? t('common.resumeRefresh') : t('common.pauseRefresh')} onClick={() => setPaused(!paused)}>{paused ? <Play size={16} /> : <Pause size={16} />}</button>
              <button className="icon-button bordered" aria-label={t('common.refresh')} title={t('common.refresh')} onClick={refresh}><RefreshCw size={16} className={statusQuery.isFetching ? 'spin' : ''} /></button>
              <label className="lang-select"><Globe size={15} aria-hidden="true" /><select aria-label={t('common.language')} value={locale} onChange={(e) => setLocale(e.target.value as 'zh' | 'en')}><option value="en">English</option><option value="zh">简体中文</option></select></label>
              <span className={`mode-badge ${isAdmin ? 'mode-manage' : ''}`}>{isAdmin ? t('common.management') : t('common.readOnly')}</span>
              {!isAdmin && publicCaps.data?.admin_enabled && <button className="button button-primary button-sm enable-admin-btn" onClick={() => { setActionError(''); setTokenOpen(true); }}><KeyRound size={14} />{t('common.enableManagement')}</button>}
              {isAdmin && <>
                {adminCaps?.actions?.drain && <button className="button button-danger-outline button-sm" onClick={() => { setActionError(''); setDrainOpen(true); }}><ArrowRightToLine size={14} />{t('admin.drain')}</button>}
                <button className="button button-secondary button-sm" onClick={exitAdmin}><LogOut size={14} />{t('common.exitManagement')}</button>
              </>}
              <button className="icon-button" aria-label={t('common.about')} title={t('common.about')} onClick={() => setAboutOpen(true)}><Info size={17} /></button>
            </div>
          </header>
          <nav className="mobile-nav" aria-label={t('nav.primary')}>
            {navItems.map(({ key, label, Icon }) => <a key={key} href={`#/${key}`} className={`nav-link ${route.view === key ? 'nav-active' : ''}`} aria-current={route.view === key ? 'page' : undefined}><Icon size={16} /><span>{label}</span></a>)}
          </nav>
          <main className="content" id="main-content">
            <div className="sr-only" role="status" aria-live="polite">{paused ? t('common.paused') : ''}{toasts[0]?.text || ''}</div>
            {statusQuery.isError && (
              <InfoBanner tone="warning" title={t('banner.staleTitle')} body={`${t('banner.staleBody')} ${lastSuccessAt ? t('common.lastSuccess', { time: updatedLabel }) : ''}`} action={<button className="button button-secondary button-sm" onClick={refresh}>{t('common.retry')}</button>} />
            )}
            {sticky && (
              <div className={`sticky-notice notice-${sticky.kind}`} role="alert">
                <InfoBanner tone={sticky.kind === 'info' ? 'info' : 'warning'} body={sticky.text} action={<button className="icon-button" aria-label={t('common.close')} onClick={() => setSticky(null)}><X size={15} /></button>} />
              </div>
            )}
            {!statusQuery.data && statusQuery.isLoading && <div className="panel loading-panel" aria-busy="true">{t('common.loading')}</div>}
            {!statusQuery.data && statusQuery.isError && (
              <div className="panel empty-state"><h2>{t('banner.staleTitle')}</h2><p>{t('error.network')}</p><button className="button button-primary" onClick={refresh}>{t('common.retry')}</button></div>
            )}
            {statusQuery.data && route.view === 'overview' && <OverviewView />}
            {statusQuery.data && route.view === 'leases' && <LeasesView />}
            {statusQuery.data && route.view === 'backends' && <BackendsView />}
          </main>
        </div>
      </div>

      <div className="toast-region" aria-live="polite" aria-atomic="false">
        {toasts.map((item) => <div key={item.id} className={`toast toast-${item.tone}`}><span>{item.text}</span><button className="icon-button" aria-label={t('common.close')} onClick={() => setToasts((prev) => prev.filter((x) => x.id !== item.id))}><X size={13} /></button></div>)}
      </div>

      {route.view === 'leases' && <LeaseDrawer lease={selectedLease} />}
      <AdminDialogs token={token} tokenOpen={tokenOpen} onTokenOpenChange={setTokenOpen} onVerifyCredential={verifyCredential}
        releaseTarget={releaseTarget} onCloseRelease={() => setReleaseTarget(null)} drainOpen={drainOpen} onCloseDrain={() => setDrainOpen(false)}
        poolBackend={poolBackend} onClosePool={() => setPoolBackend(null)} runAdminAction={runAdminAction} actionError={actionError} clearActionError={() => setActionError('')} />
      <Modal open={aboutOpen} onOpenChange={setAboutOpen} title={t('about.title')} description={t('about.body')}>
        <dl className="detail-list">
          <div><dt>{t('about.version')}</dt><dd>{statusQuery.data?.build?.version || '—'}</dd></div>
          <div><dt>{t('about.commit')}</dt><dd><code>{statusQuery.data?.build?.commit || '—'}</code></dd></div>
          <div><dt>{t('about.buildDate')}</dt><dd>{statusQuery.data?.build?.build_date || '—'}</dd></div>
        </dl>
      </Modal>
    </ConsoleContext.Provider>
  );
}
