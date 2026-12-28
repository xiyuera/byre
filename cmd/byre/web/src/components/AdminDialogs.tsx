import { useEffect, useState } from 'react';
import type { BackendStatus, Lease } from '../api/types';
import { useConsole, type ReleaseMode } from '../context';
import { useI18n } from '../i18n';
import { Modal } from './ui';

export type RunResult = 'closed' | 'keep';

export function AdminDialogs({
  token, tokenOpen, onTokenOpenChange, onVerifyCredential,
  releaseTarget, onCloseRelease, drainOpen, onCloseDrain, poolBackend, onClosePool,
  runAdminAction, actionError, clearActionError,
}: {
  token?: string;
  tokenOpen: boolean;
  onTokenOpenChange: (o: boolean) => void;
  onVerifyCredential: (value: string) => Promise<boolean>;
  releaseTarget: { lease: Lease; mode: ReleaseMode } | null;
  onCloseRelease: () => void;
  drainOpen: boolean;
  onCloseDrain: () => void;
  poolBackend: BackendStatus | null;
  onClosePool: () => void;
  runAdminAction: (opts: { path: string; body: unknown; successMessage: string; onSuccess?: () => void }) => Promise<RunResult>;
  actionError: string;
  clearActionError: () => void;
}) {
  const { t } = useI18n();
  const { status, adminCaps } = useConsole();
  const [credential, setCredential] = useState('');
  const [verifying, setVerifying] = useState(false);
  const [confirmation, setConfirmation] = useState('');
  const [drainText, setDrainText] = useState('');
  const [poolTarget, setPoolTarget] = useState(0);
  const [poolConfirmed, setPoolConfirmed] = useState(false);
  const [pending, setPending] = useState(false);

  useEffect(() => { if (releaseTarget) { setConfirmation(''); clearActionError(); } }, [releaseTarget?.lease.identity, releaseTarget?.mode]);
  useEffect(() => { if (drainOpen) { setDrainText(''); clearActionError(); } }, [drainOpen]);
  useEffect(() => { if (poolBackend) { setPoolTarget(poolBackend.pool_target); setPoolConfirmed(false); clearActionError(); } }, [poolBackend?.name]);

  const verify = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!credential || verifying) return;
    setVerifying(true);
    clearActionError();
    const ok = await onVerifyCredential(credential);
    setVerifying(false);
    if (ok) { setCredential(''); onTokenOpenChange(false); }
  };

  const submitRelease = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!releaseTarget || confirmation !== releaseTarget.lease.identity || pending) return;
    const { lease, mode } = releaseTarget;
    setPending(true);
    const res = await runAdminAction({
      path: mode === 'release' ? '/api/v1/admin/leases/release' : '/api/v1/admin/leases/rebuild',
      body: { identity: lease.identity, expected_revision: lease.revision, confirmation, force: true },
      successMessage: t(mode === 'release' ? 'admin.releaseSuccess' : 'admin.rebuildSuccess', { id: lease.identity }),
    });
    setPending(false);
    if (res === 'closed') onCloseRelease();
  };

  const submitDrain = async (e: React.FormEvent) => {
    e.preventDefault();
    if (drainText !== 'DRAIN' || pending) return;
    setPending(true);
    const res = await runAdminAction({
      path: '/api/v1/admin/drain', body: { confirmation: 'DRAIN' }, successMessage: t('admin.drainSuccess'),
    });
    setPending(false);
    if (res === 'closed') onCloseDrain();
  };

  const submitPool = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!poolBackend || poolTarget < 0 || poolTarget > 100 || (poolTarget < poolBackend.pool_target && !poolConfirmed) || pending) return;
    setPending(true);
    const res = await runAdminAction({
      path: '/api/v1/admin/backends/pool-target',
      body: { backend: poolBackend.name, target: poolTarget, expected_target: poolBackend.pool_target, confirmation: poolTarget < poolBackend.pool_target ? poolConfirmed : true },
      successMessage: t('admin.poolSuccess', { backend: poolBackend.name }),
    });
    setPending(false);
    if (res === 'closed') onClosePool();
  };

  const liveConnections = (status?.leases ?? []).reduce((sum, l) => sum + (l.refs || 0), 0);
  const isStatic = (name: string) => adminCaps?.backends?.find((b) => b.name === name)?.release_behavior === 'release_lease';

  return (
    <>
      <Modal open={tokenOpen} onOpenChange={(o) => { if (!o) setCredential(''); onTokenOpenChange(o); }} title={t('admin.tokenDialogTitle')} description={t('admin.tokenDialogBody')}>
        <form onSubmit={verify} className="form-stack">
          <label className="form-field"><span>{t('admin.tokenLabel')}</span><input type="password" autoComplete="off" placeholder={t('admin.tokenPlaceholder')} value={credential} onChange={(e) => { setCredential(e.target.value); clearActionError(); }} required autoFocus /></label>
          {actionError && <div className="form-error" role="alert">{actionError}</div>}
          <div className="dialog-actions"><button type="button" className="button button-secondary" onClick={() => onTokenOpenChange(false)}>{t('common.cancel')}</button><button className="button button-primary" disabled={verifying || !credential}>{verifying ? t('admin.verifying') : t('admin.verify')}</button></div>
        </form>
      </Modal>

      <Modal open={!!releaseTarget} onOpenChange={(o) => { if (!o && !pending) onCloseRelease(); }} title={releaseTarget?.mode === 'rebuild' ? t('release.titleRebuild') : t('release.titleRelease')}>
        {releaseTarget && (
          <form onSubmit={submitRelease} className="form-stack">
            {releaseTarget.lease.refs > 0 && <div className="warning-callout" role="alert">{t('release.activeWarning', { count: releaseTarget.lease.refs })}</div>}
            <p className="consequence-text">{t(isStatic(releaseTarget.lease.backend) ? 'release.consequenceStatic' : releaseTarget.mode === 'rebuild' ? 'release.consequenceRebuild' : 'release.consequenceDynamicRelease')}</p>
            <div className="object-summary"><span>{t('release.objectLabel')}</span><code>{releaseTarget.lease.identity}</code><dl><div><dt>{t('drawer.instance')}</dt><dd>{releaseTarget.lease.instance}</dd></div><div><dt>{t('drawer.connections')}</dt><dd>{releaseTarget.lease.refs}</dd></div></dl></div>
            <label className="form-field"><span>{t('release.confirmLabel')}</span><small>{t('release.confirmPrompt')}</small><input type="text" autoComplete="off" value={confirmation} placeholder={t('release.confirmPlaceholder')} onChange={(e) => setConfirmation(e.target.value)} /></label>
            {actionError && <div className="form-error" role="alert">{actionError}</div>}
            <div className="dialog-actions"><button type="button" className="button button-secondary" disabled={pending} onClick={onCloseRelease}>{t('common.cancel')}</button><button type="submit" className="button button-danger" disabled={confirmation !== releaseTarget.lease.identity || pending}>{pending ? t('admin.operationRunning') : releaseTarget.mode === 'rebuild' ? t('release.submitRebuild') : t('release.submitRelease')}</button></div>
          </form>
        )}
      </Modal>

      <Modal open={drainOpen} onOpenChange={(o) => { if (!o && !pending) onCloseDrain(); }} title={t('drain.title')} description={t('drain.body')}>
        <form onSubmit={submitDrain} className="form-stack">
          <div className="warning-callout neutral-callout"><strong>{t('drain.liveConnections', { count: liveConnections })}</strong><ul><li>{t('drain.behaviorNew')}</li><li>{t('drain.behaviorExisting')}</li><li>{t('drain.behaviorExit')}</li></ul></div>
          <label className="form-field"><span>{t('drain.confirmLabel')}</span><input type="text" autoComplete="off" value={drainText} onChange={(e) => setDrainText(e.target.value)} placeholder="DRAIN" /></label>
          {actionError && <div className="form-error" role="alert">{actionError}</div>}
          <div className="dialog-actions"><button type="button" className="button button-secondary" disabled={pending} onClick={onCloseDrain}>{t('common.cancel')}</button><button type="submit" className="button button-danger" disabled={drainText !== 'DRAIN' || pending}>{t('drain.submit')}</button></div>
        </form>
      </Modal>

      <Modal open={!!poolBackend} onOpenChange={(o) => { if (!o && !pending) onClosePool(); }} title={t('pool.title')} description={poolBackend ? t('pool.body', { backend: poolBackend.name }) : undefined}>
        {poolBackend && (
          <form onSubmit={submitPool} className="form-stack">
            <p className="current-target">{t('pool.currentTarget', { target: poolBackend.pool_target })}</p>
            <label className="form-field"><span>{t('pool.targetLabel')}</span><input type="number" min={0} max={100} step={1} value={poolTarget} onChange={(e) => { setPoolTarget(Number(e.target.value)); setPoolConfirmed(false); }} /></label>
            {poolTarget < poolBackend.pool_target && <label className="checkbox-field"><input type="checkbox" checked={poolConfirmed} onChange={(e) => setPoolConfirmed(e.target.checked)} /><span>{t('pool.lowerConfirm')}</span></label>}
            <p className="muted small-note">{t('pool.restartNote')}</p>
            {actionError && <div className="form-error" role="alert">{actionError}</div>}
            <div className="dialog-actions"><button type="button" className="button button-secondary" disabled={pending} onClick={onClosePool}>{t('common.cancel')}</button><button type="submit" className="button button-primary" disabled={pending || (poolTarget < poolBackend.pool_target && !poolConfirmed)}>{t('pool.submit')}</button></div>
          </form>
        )}
      </Modal>
    </>
  );
}
