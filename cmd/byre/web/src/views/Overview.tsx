import { Activity, AlertTriangle, Boxes, Layers, ArrowUpRight, CheckCircle2 } from 'lucide-react';
import { classifyLease, instanceCountDisplay, needsAttention, warmPoolDisplay } from '../api/domain';
import type { Lease } from '../api/types';
import { useConsole } from '../context';
import { useI18n } from '../i18n';
import { navigateHash } from '../router';
import { InfoBanner, StatusBadge } from '../components/ui';

export function OverviewView() {
  const { status, windowSeconds, openLease } = useConsole();
  const { t, locale } = useI18n();
  const leases = status?.leases ?? [];
  const backends = status?.backends ?? [];
  const activeCount = leases.filter((l) => l.refs > 0).length;
  const nearingCount = leases.filter((l) => classifyLease(l, windowSeconds) === 'nearing').length;
  const badBackends = backends.filter((b) => !!b.error);
  const attention = leases.filter((l) => needsAttention(l, windowSeconds))
    .sort((a, b) => (a.expired ? 0 : 1) - (b.expired ? 0 : 1) || b.idle_seconds - a.idle_seconds)
    .slice(0, 5);
  const fullyHealthy = !status?.store_error && badBackends.length === 0 && attention.length === 0 && !status?.draining;

  return (
    <div className="view-stack">
      {status?.store_error && <InfoBanner tone="danger" body={t('banner.storeError')} />}
      {badBackends.length > 0 && <InfoBanner tone="warning" body={t('banner.backendError')} />}
      {status?.draining && <InfoBanner tone="warning" body={t('banner.draining')} />}
      {fullyHealthy && (
        <div className="health-strip"><CheckCircle2 size={17} aria-hidden="true" /><span>{t('overview.healthySummary')}</span></div>
      )}
      <section className="kpi-grid" aria-label={t('nav.overview')}>
        <div className="kpi-card"><div className="kpi-icon"><Layers size={18} /></div><div><div className="kpi-label">{t('metric.leases')}</div><div className="kpi-value">{new Intl.NumberFormat(locale === 'zh' ? 'zh-CN' : 'en').format(leases.length)}</div></div></div>
        <div className="kpi-card"><div className="kpi-icon teal"><Activity size={18} /></div><div><div className="kpi-label">{t('metric.activeLeases')}</div><div className="kpi-value">{activeCount}</div></div></div>
        <div className={`kpi-card ${nearingCount > 0 ? 'kpi-warn' : ''}`}><div className="kpi-icon amber"><AlertTriangle size={18} /></div><div><div className="kpi-label">{t('metric.nearing')}</div><div className="kpi-value">{nearingCount}</div></div></div>
        <div className={`kpi-card ${badBackends.length > 0 ? 'kpi-warn' : ''}`}><div className="kpi-icon"><Boxes size={18} /></div><div><div className="kpi-label">{t('metric.backendAttention')}</div><div className="kpi-value">{badBackends.length}</div></div></div>
      </section>

      <section className="panel">
        <div className="panel-header">
          <div><h2>{t('overview.attentionTitle')}</h2><p>{t('overview.attentionSubtitle')}</p></div>
          <span className="count-pill">{t('overview.itemCount', { count: attention.length })}</span>
        </div>
        {attention.length === 0 ? (
          <div className="empty-inline"><CheckCircle2 size={18} /><span>{t('overview.noAttention')}</span></div>
        ) : (
          <ul className="attention-list">
            {attention.map((l) => {
              const kind = classifyLease(l, windowSeconds);
              const reason = kind === 'expired' ? t('overview.reasonExpired') : kind === 'nearing' ? t('overview.reasonNearing') : t('overview.reasonDraining');
              const action = kind === 'expired' ? t('overview.actionExpired') : kind === 'nearing' ? t('overview.actionNearing') : t('overview.actionDraining');
              return (
                <li key={l.identity} className="attention-item">
                  <div className="attention-main">
                    <div className="attention-title"><strong>{l.name || l.identity.split(':')[0]}</strong><code>{l.identity}</code><StatusBadge kind={kind} /></div>
                    <p>{reason} · {action}</p>
                  </div>
                  <button className="button button-secondary button-sm" onClick={() => openLease(l.identity)}>{t('overview.viewLeases')}<ArrowUpRight size={14} /></button>
                </li>
              );
            })}
          </ul>
        )}
      </section>

      <section className="panel">
        <div className="panel-header">
          <div><h2>{t('overview.capacityTitle')}</h2><p>{t('overview.capacitySubtitle')}</p></div>
        </div>
        <div className="capacity-list">
          <div className="capacity-head" aria-hidden="true">
            <span>{t('backends.colName')}</span>
            <span>{t('backends.colInstances')}</span>
            <span>{t('backends.colWarmPool')}</span>
            <span>{t('backends.colInflight')}</span>
            <span>{t('backends.colStatus')}</span>
            <span />
          </div>
          {backends.map((b) => (
            <button key={b.name} className="capacity-row" onClick={() => navigateHash(`/backends?selected=${encodeURIComponent(b.name)}`)}>
              <div className="capacity-name"><strong>{b.name}</strong></div>
              <div className={`capacity-stat instances-cell ${b.instances == null ? 'static-pool-value' : ''}`}>
                {b.instances == null ? null : <span className="mobile-stat-label">{t('backends.colInstances')}</span>}
                <strong>{instanceCountDisplay(b, t('backends.staticPool'))}</strong>
              </div>
              <div className="capacity-stat"><strong>{warmPoolDisplay(b, { notApplicable: t('backends.warmPoolNotApplicable'), notEnabled: t('backends.warmPoolNotEnabled') })}</strong></div>
              <div className="capacity-stat"><strong>{b.pool_inflight ?? 0}</strong></div>
              <StatusBadge kind={b.error ? 'error' : 'healthy'} />
              <ArrowUpRight size={16} aria-hidden="true" />
            </button>
          ))}
        </div>
        {backends.some((b) => b.instances == null) && <p className="capacity-note">{t('backends.fixedPoolNote')}</p>}
      </section>
    </div>
  );
}
