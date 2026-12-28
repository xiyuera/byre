import { useRef } from 'react';
import * as DialogPrimitive from '@radix-ui/react-dialog';
import { Copy, X } from 'lucide-react';
import type { Lease } from '../api/types';
import { classifyLease, reclaimWindowSeconds, statusMessageKey } from '../api/domain';
import { useConsole } from '../context';
import { formatAbsolute, formatDuration, formatRelative, useI18n } from '../i18n';
import { StatusBadge } from '../components/ui';

export function LeaseDrawer({ lease }: { lease?: Lease }) {
  const ctx = useConsole();
  const { t, locale } = useI18n();
  const open = !!lease;
  const returnFocusRef = useRef<HTMLElement | null>(null);
  if (open && !returnFocusRef.current && typeof document !== 'undefined' && document.activeElement instanceof HTMLElement) {
    returnFocusRef.current = document.activeElement;
  }
  const windowSeconds = ctx.status ? reclaimWindowSeconds(ctx.status.ttl_seconds, ctx.status.grace_seconds) : ctx.windowSeconds;
  if (!lease) return null;
  const kind = classifyLease(lease, windowSeconds);
  const ttl = ctx.status?.ttl_seconds ?? 0;
  const grace = ctx.status?.grace_seconds ?? 0;
  const backendErr = ctx.status?.backends?.find((b) => b.name === lease.backend)?.error;

  return (
    <DialogPrimitive.Root open={open} onOpenChange={(o) => { if (!o) ctx.closeSelected(); }}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="dialog-overlay drawer-overlay" />
        <DialogPrimitive.Content className="drawer-content" aria-describedby={undefined} onCloseAutoFocus={(event) => { event.preventDefault(); returnFocusRef.current?.focus(); returnFocusRef.current = null; }}>
          <div className="drawer-top">
            <div>
              <div className="drawer-eyebrow">{t('drawer.leaseDetails')}</div>
              <DialogPrimitive.Title className="drawer-title">{lease.name || lease.identity.split(':')[0]}</DialogPrimitive.Title>
            </div>
            <DialogPrimitive.Close className="icon-button" aria-label={t('common.close')}><X size={19} /></DialogPrimitive.Close>
          </div>
          <div className="drawer-body">
            <div className="drawer-status-row"><StatusBadge kind={kind} label={t(statusMessageKey(kind))} /></div>
            {backendErr && (
              <div className="tech-box">
                <p><strong>{t('drawer.backendStatusError')}</strong></p>
                <details className="tech-details"><summary>{t('drawer.technicalDetails')}</summary><pre>{backendErr}</pre></details>
              </div>
            )}
            <dl className="detail-list">
              <div><dt>{t('drawer.identity')}</dt><dd className="identity-line"><code>{lease.identity}</code><button className="icon-button" aria-label={t('drawer.copyIdentifier')} onClick={() => { navigator.clipboard?.writeText(lease.identity).catch(() => {}); ctx.pushToast(t('common.copied'), 'info'); }}><Copy size={14} /></button></dd></div>
              <div><dt>{t('drawer.backend')}</dt><dd>{lease.backend}</dd></div>
              <div><dt>{t('drawer.instance')}</dt><dd className="mono-wrap">{lease.instance || t('common.unknown')}</dd></div>
              <div><dt>{t('drawer.connections')}</dt><dd>{lease.refs}</dd></div>
              <div><dt>{t('drawer.lastSeen')}</dt><dd>{lease.last_seen ? <time dateTime={lease.last_seen}>{formatRelative(lease.last_seen, locale, ctx.now)}</time> : t('common.unknown')}</dd></div>
              <div><dt>{t('drawer.localTime')}</dt><dd>{lease.last_seen ? <time dateTime={lease.last_seen}>{formatAbsolute(lease.last_seen, locale)}</time> : t('common.unknown')}</dd></div>
              <div><dt>{t('drawer.idleTimeout')}</dt><dd>{formatDuration(ttl, locale)}</dd></div>
              <div><dt>{t('drawer.gracePeriod')}</dt><dd>{formatDuration(grace, locale)}</dd></div>
            </dl>
            <div className="rule-card"><strong>{t('drawer.reclaimRule')}</strong><p>{t(lease.refs > 0 ? 'drawer.reclaimRuleActive' : 'drawer.reclaimRuleIdle', { window: formatDuration(windowSeconds, locale) })}</p></div>
            {ctx.rowErrors[lease.identity] && <div className="row-error" role="alert">{ctx.rowErrors[lease.identity]}</div>}
          </div>
          {ctx.isAdmin && (
            <div className="drawer-footer">
              <button className="button button-secondary" disabled={ctx.renewingId === lease.identity} onClick={() => ctx.renewLease(lease)}>{t('admin.renew')}</button>
              <button className="button button-danger-outline" onClick={() => ctx.openRelease(lease, 'release')}>{t('admin.release')}</button>
              {canRebuild(ctx.adminCaps?.backends, lease.backend) && <button className="button button-danger-outline" onClick={() => ctx.openRelease(lease, 'rebuild')}>{t('admin.rebuild')}</button>}
            </div>
          )}
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}

function canRebuild(caps: { name: string; can_rebuild: boolean; release_behavior: string }[] | undefined, backend: string) {
  const cap = caps?.find((c) => c.name === backend);
  return cap?.can_rebuild === true && cap.release_behavior !== 'release_lease';
}
