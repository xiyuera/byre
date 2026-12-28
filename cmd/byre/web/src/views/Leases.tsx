import * as DropdownMenu from '@radix-ui/react-dropdown-menu';
import { Copy, MoreHorizontal, RotateCw, Search, Trash2, RefreshCw } from 'lucide-react';
import type { Lease } from '../api/types';
import { budgetRatio, classifyLease, filterAndSortLeases, statusMessageKey } from '../api/domain';
import { useConsole } from '../context';
import { formatDuration, formatNumber, useI18n } from '../i18n';
import { buildHash, navigateHash, useHashRoute } from '../router';
import { BudgetBar, StatusBadge } from '../components/ui';

export function LeasesView() {
  const ctx = useConsole();
  const { t, locale } = useI18n();
  const { params } = useHashRoute();
  const leases = ctx.status?.leases ?? [];
  const windowSeconds = ctx.windowSeconds;
  const q = params.get('q') || '';
  const status = params.get('status') || 'all';
  const backend = params.get('backend') || 'all';
  const sort = params.get('sort') || 'default';
  const selectedId = params.get('selected');
  const filtered = filterAndSortLeases(leases, { q, status, backend, sort }, windowSeconds);
  const hasFilters = !!q || status !== 'all' || backend !== 'all' || sort !== 'default';

  const setFilter = (key: string, value: string, replace = false) => {
    const next = new URLSearchParams(params);
    if (!value || value === 'all' || (key === 'sort' && value === 'default')) next.delete(key);
    else next.set(key, value);
    navigateHash(buildHash('leases', next), { replace });
  };

  const copyIdentity = async (identity: string) => {
    try { await navigator.clipboard.writeText(identity); } catch { /* clipboard may require permission */ }
    ctx.pushToast(t('common.copied'), 'info');
  };

  return (
    <div className="view-stack">
      <div className="toolbar panel">
        <label className="search-field">
          <span className="sr-only">{t('filters.searchLabel')}</span>
          <Search size={16} aria-hidden="true" />
          <input type="search" aria-label={t('filters.searchLabel')} placeholder={t('filters.searchPlaceholder')} value={q} onChange={(e) => setFilter('q', e.target.value, true)} />
        </label>
        <label className="field-inline"><span>{t('filters.statusLabel')}</span>
          <select aria-label={t('filters.statusLabel')} value={status} onChange={(e) => setFilter('status', e.target.value)}>
            <option value="all">{t('filters.allStatuses')}</option>
            <option value="active">{t('status.active')}</option>
            <option value="idle">{t('status.idle')}</option>
            <option value="nearing">{t('status.nearing')}</option>
            <option value="expired">{t('status.expired')}</option>
            <option value="abnormal">{t('filters.abnormalStatuses')}</option>
          </select>
        </label>
        <label className="field-inline"><span>{t('filters.backendLabel')}</span>
          <select aria-label={t('filters.backendLabel')} value={backend} onChange={(e) => setFilter('backend', e.target.value)}>
            <option value="all">{t('filters.allBackends')}</option>
            {(ctx.status?.backends ?? []).map((b) => <option key={b.name} value={b.name}>{b.name}</option>)}
          </select>
        </label>
        <label className="field-inline"><span className="sr-only">{t('filters.sortLabel')}</span>
          <select aria-label={t('filters.sortLabel')} value={sort} onChange={(e) => setFilter('sort', e.target.value)}>
            <option value="default">{t('filters.sortDefault')}</option>
            <option value="idle">{t('filters.sortIdle')}</option>
            <option value="name">{t('filters.sortName')}</option>
          </select>
        </label>
      </div>

      {rowErrorNotice(ctx.rowErrors, t('common.retry'), ctx)}

      <section className="panel table-panel">
        {leases.length === 0 ? (
          <div className="empty-state"><h2>{t('leases.emptyTitle')}</h2><p>{t('leases.emptyBody')}</p></div>
        ) : filtered.length === 0 ? (
          <div className="empty-state"><h2>{t('leases.noResults')}</h2><button className="button button-secondary" onClick={() => navigateHash('/leases')}>{t('common.clearFilters')}</button></div>
        ) : (
          <div className="table-wrap">
            <table className="data-table leases-table">
              <thead><tr>
                <th>{t('leases.colLease')}</th><th>{t('leases.colStatus')}</th><th>{t('leases.colBackend')}</th>
                <th className="col-instance">{t('leases.colInstance')}</th><th>{t('leases.colActivity')}</th>
                <th>{t('leases.colBudget')}</th><th className="actions-col">{t('leases.colActions')}</th>
              </tr></thead>
              <tbody>
                {filtered.map((l) => {
                  const kind = classifyLease(l, windowSeconds);
                  const ratio = budgetRatio(l, windowSeconds);
                  const backendCap = ctx.adminCaps?.backends?.find((b) => b.name === l.backend);
                  const canRebuild = backendCap?.can_rebuild === true && backendCap.release_behavior !== 'release_lease';
                  return (
                    <tr key={l.identity} data-testid="lease-row" data-identity={l.identity} data-selected={selectedId === l.identity ? 'true' : undefined} className={selectedId === l.identity ? 'row-selected' : undefined}>
                      <td data-label={t('leases.colLease')}>
                        <div className="lease-name"><strong>{l.name || l.identity.split(':')[0]}</strong><button className="copy-chip" onClick={() => copyIdentity(l.identity)} aria-label={`${t('drawer.copyIdentifier')}: ${l.identity}`} title={l.identity}><code>{l.identity}</code><Copy size={11} /></button></div>
                      </td>
                      <td data-label={t('leases.colStatus')}><StatusBadge kind={kind} label={t(statusMessageKey(kind))} /></td>
                      <td data-label={t('leases.colBackend')}>{l.backend}</td>
                      <td data-label={t('leases.colInstance')} className="col-instance"><span className="instance-id">{l.instance || t('common.unknown')}</span></td>
                      <td data-label={t('leases.colActivity')}>
                        {l.refs > 0 ? <span className="active-count">{l.refs === 1 ? t('leases.activeConnectionOne') : t('leases.activeConnections', { count: formatNumber(l.refs, locale) })}</span>
                          : <span className="muted">{t('leases.idleFor', { duration: formatDuration(l.idle_seconds, locale) })}</span>}
                      </td>
                      <td data-label={t('leases.colBudget')}>
                        {l.refs > 0 ? <span className="budget-active-note">{t('leases.activeNoReclaim')}</span> : (
                          <div className="budget-cell"><BudgetBar ratio={ratio} active={false} /><small>{t('leases.reclaimWindow', { duration: formatDuration(windowSeconds, locale) })}</small></div>
                        )}
                      </td>
                      <td data-label={t('leases.colActions')} className="actions-col">
                        <div className="row-actions">
                          <button className="button button-secondary button-sm details-btn" aria-label={t('leases.viewDetails', { id: l.identity })} onClick={() => ctx.openLease(l.identity)}>{t('common.details')}</button>
                          {ctx.isAdmin && (
                            <>
                              <button className="button button-ghost button-sm" disabled={ctx.renewingId === l.identity} onClick={() => ctx.renewLease(l)} title={t('admin.renew')}><RotateCw size={14} aria-hidden="true" /><span className="renew-label">{t('admin.renew')}</span></button>
                              <DropdownMenu.Root>
                                <DropdownMenu.Trigger asChild><button className="icon-button more-trigger" aria-label={t('common.moreFor', { id: l.identity })}><MoreHorizontal size={17} /></button></DropdownMenu.Trigger>
                                <DropdownMenu.Portal>
                                  <DropdownMenu.Content className="menu-content" align="end" sideOffset={4}>
                                    <DropdownMenu.Item className="menu-item danger-item" onSelect={() => ctx.openRelease(l, 'release')}><Trash2 size={14} />{t('admin.release')}</DropdownMenu.Item>
                                    {canRebuild && <DropdownMenu.Item className="menu-item danger-item" onSelect={() => ctx.openRelease(l, 'rebuild')}><RefreshCw size={14} />{t('admin.rebuild')}</DropdownMenu.Item>}
                                  </DropdownMenu.Content>
                                </DropdownMenu.Portal>
                              </DropdownMenu.Root>
                            </>
                          )}
                        </div>
                        {ctx.rowErrors[l.identity] && <div className="row-error" role="alert">{ctx.rowErrors[l.identity]}</div>}
                      </td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </div>
        )}
      </section>
    </div>
  );
}

function rowErrorNotice(errors: Record<string, string>, retry: string, ctx: ReturnType<typeof useConsole>) {
  return null;
}
