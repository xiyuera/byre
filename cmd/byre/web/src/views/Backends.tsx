import { instanceCountDisplay, warmPoolDisplay } from '../api/domain';
import { SlidersHorizontal } from 'lucide-react';
import { useConsole } from '../context';
import { useI18n } from '../i18n';
import { buildHash, navigateHash } from '../router';
import { StatusBadge } from '../components/ui';
import { useHashRoute } from '../router';
import { Modal } from '../components/ui';

export function BackendsView() {
  const ctx = useConsole();
  const { t } = useI18n();
  const { params } = useHashRoute();
  const selectedName = params.get('selected');
  const backends = ctx.status?.backends ?? [];
  const selected = backends.find((b) => b.name === selectedName);

  const openDetails = (name: string) => {
    const next = new URLSearchParams(params);
    next.set('selected', name);
    navigateHash(buildHash('backends', next));
  };
  const closeDetails = () => {
    const next = new URLSearchParams(params);
    next.delete('selected');
    navigateHash(buildHash('backends', next), { replace: true });
  };

  return (
    <div className="view-stack">
      <section className="panel table-panel">
        {backends.length === 0 ? (
          <div className="empty-state"><p>{t('backends.empty')}</p></div>
        ) : (
          <div className="table-wrap"><table className="data-table">
            <thead><tr><th>{t('backends.colName')}</th><th>{t('backends.colInstances')}</th><th>{t('backends.colWarmPool')}</th><th>{t('backends.colInflight')}</th><th>{t('backends.colStatus')}</th><th className="actions-col">{t('backends.colActions')}</th></tr></thead>
            <tbody>{backends.map((b) => {
              const cap = ctx.adminCaps?.backends?.find((c) => c.name === b.name);
              return (
                <tr key={b.name}>
                  <td data-label={t('backends.colName')}><strong>{b.name}</strong></td>
                  <td data-label={t('backends.colInstances')} className={`numeric ${b.instances == null ? 'static-pool-value' : ''}`}>{instanceCountDisplay(b, t('backends.staticPool'))}</td>
                  <td data-label={t('backends.colWarmPool')} className="numeric">{warmPoolDisplay(b, { notApplicable: t('backends.warmPoolNotApplicable'), notEnabled: t('backends.warmPoolNotEnabled') })}</td>
                  <td data-label={t('backends.colInflight')} className="numeric">{b.pool_inflight ?? 0}</td>
                  <td data-label={t('backends.colStatus')}><StatusBadge kind={b.error ? 'error' : 'healthy'} /></td>
                  <td data-label={t('backends.colActions')} className="actions-col"><div className="row-actions">
                    <button className="button button-secondary button-sm" onClick={() => openDetails(b.name)}>{t('common.details')}</button>
                    {ctx.isAdmin && cap?.can_edit_pool && <button className="button button-ghost button-sm" aria-label={t('backends.adjustPool', { name: b.name })} onClick={() => ctx.openPool(b)}><SlidersHorizontal size={14} />{t('admin.poolTarget')}</button>}
                  </div></td>
                </tr>
              );
            })}</tbody>
          </table></div>
        )}
      </section>
      {selected && (
        <Modal open={true} onOpenChange={(o) => { if (!o) closeDetails(); }} title={t('drawer.backendDetails')} description={selected.name}>
          <dl className="detail-list">
            <div><dt>{t('backends.colStatus')}</dt><dd><StatusBadge kind={selected.error ? 'error' : 'healthy'} /></dd></div>
            <div><dt>{t('backends.colInstances')}</dt><dd>{instanceCountDisplay(selected, t('backends.staticPool'))}</dd></div>
            <div><dt>{t('backends.colWarmPool')}</dt><dd>{warmPoolDisplay(selected, { notApplicable: t('backends.warmPoolNotApplicable'), notEnabled: t('backends.warmPoolNotEnabled') })}</dd></div>
            <div><dt>{t('backends.colInflight')}</dt><dd>{selected.pool_inflight ?? 0}</dd></div>
          </dl>
          <p className="muted explanatory">{t('drawer.warmPoolExplanation')}</p>
          {selected.error && <details className="tech-details"><summary>{t('drawer.technicalDetails')}</summary><pre>{selected.error}</pre></details>}
          <div className="dialog-actions">
            {ctx.isAdmin && ctx.adminCaps?.backends?.find((c) => c.name === selected.name)?.can_edit_pool && (
              <button className="button button-primary" onClick={() => ctx.openPool(selected)}>{t('admin.poolTarget')}</button>
            )}
            <button className="button button-secondary" onClick={() => navigateHash(buildHash('leases', { backend: selected.name }))}>{t('drawer.viewBackendLeases')}</button>
          </div>
        </Modal>
      )}
    </div>
  );
}
