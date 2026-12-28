import React, { useRef } from 'react';
import * as DialogPrimitive from '@radix-ui/react-dialog';
import { CheckCircle2, Activity, AlertTriangle, XCircle, Clock, Info, X } from 'lucide-react';
import type { LeaseStatusKind } from '../api/domain';
import { useI18n } from '../i18n';
import { statusMessageKey } from '../api/domain';

export function StatusBadge({ kind, label }: { kind: LeaseStatusKind | 'healthy' | 'error' | 'info'; label?: string }) {
  const { t } = useI18n();
  const text = label ?? (kind === 'healthy' ? t('status.healthy') : kind === 'error' ? t('status.error') : kind === 'info' ? t('status.degraded') : t(statusMessageKey(kind)));
  const Icon = kind === 'active' || kind === 'healthy' ? (kind === 'healthy' ? CheckCircle2 : Activity)
    : kind === 'nearing' || kind === 'draining' || kind === 'info' ? AlertTriangle
    : kind === 'expired' || kind === 'error' ? XCircle : kind === 'pending' ? Clock : CheckCircle2;
  const tone = kind === 'active' || kind === 'healthy' ? 'success' : kind === 'nearing' || kind === 'draining' || kind === 'info' ? 'warning' : kind === 'expired' || kind === 'error' ? 'danger' : kind === 'pending' ? 'info' : 'neutral';
  return <span className={`status-badge status-${tone}`}><Icon size={14} aria-hidden="true" /><span>{text}</span></span>;
}

export function Modal({ open, onOpenChange, title, description, children, className = '', labelledBy }: {
  open: boolean; onOpenChange: (open: boolean) => void; title: string; description?: string;
  children: React.ReactNode; className?: string; labelledBy?: string;
}) {
  const { t } = useI18n();
  const returnFocusRef = useRef<HTMLElement | null>(null);
  const wasOpenRef = useRef(false);
  if (open && !wasOpenRef.current) {
    wasOpenRef.current = true;
    returnFocusRef.current = typeof document !== 'undefined' && document.activeElement instanceof HTMLElement ? document.activeElement : null;
  } else if (!open) {
    wasOpenRef.current = false;
  }
  return (
    <DialogPrimitive.Root open={open} onOpenChange={onOpenChange}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="dialog-overlay" />
        <DialogPrimitive.Content
          className={`dialog-content ${className}`}
          onCloseAutoFocus={(event) => { if (returnFocusRef.current?.isConnected) { event.preventDefault(); returnFocusRef.current.focus(); } }}
          aria-describedby={description ? undefined : undefined}
          {...(labelledBy ? { 'aria-labelledby': labelledBy } : {})}
        >
          <div className="dialog-header">
            <div>
              <DialogPrimitive.Title className="dialog-title">{title}</DialogPrimitive.Title>
              {description && <DialogPrimitive.Description className="dialog-description">{description}</DialogPrimitive.Description>}
            </div>
            <DialogPrimitive.Close className="icon-button" aria-label={t('common.close')}><X size={18} /></DialogPrimitive.Close>
          </div>
          <div className="dialog-body">{children}</div>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}

export function BudgetBar({ ratio, active }: { ratio: number; active: boolean }) {
  const { t } = useI18n();
  const pct = active ? 0 : Math.min(100, Math.round(ratio * 100));
  const tone = !active && ratio >= 1 ? 'danger' : !active && ratio >= 0.75 ? 'warning' : 'ok';
  return (
    <div className="budget-meter" role="progressbar" aria-label={t('leases.colBudget')} aria-valuemin={0} aria-valuemax={100} aria-valuenow={pct}>
      <div className="budget-track"><div className={`budget-fill budget-${tone}`} style={{ width: `${active ? 100 : Math.min(100, Math.max(2, pct))}%` }} /></div>
      <span className="budget-pct">{active ? '—' : `${pct}%`}</span>
    </div>
  );
}

export function InfoBanner({ tone = 'info', title, body, action }: { tone?: 'info' | 'warning' | 'danger'; title?: string; body: string; action?: React.ReactNode }) {
  const Icon = tone === 'danger' ? XCircle : tone === 'warning' ? AlertTriangle : Info;
  return (
    <div className={`info-banner banner-${tone}`} role={tone === 'danger' ? 'alert' : 'status'}>
      <Icon size={18} aria-hidden="true" />
      <div className="banner-text">{title && <strong>{title}</strong>}<span>{body}</span></div>
      {action}
    </div>
  );
}
