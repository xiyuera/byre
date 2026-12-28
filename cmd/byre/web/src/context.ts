import { createContext, useContext } from 'react';
import type { AdminCapabilities, BackendStatus, Lease, StatusReport } from './api/types';
import type { Locale, Translate } from './i18n';

export type ToastItem = { id: number; text: string; tone: 'success' | 'error' | 'info' };
export type StickyNotice = { id: number; kind: 'conflict' | 'partial' | 'error' | 'auth' | 'info'; text: string } | null;
export type ReleaseMode = 'release' | 'rebuild';

export type ConsoleContextValue = {
  status?: StatusReport;
  statusLoading: boolean;
  statusError: boolean;
  lastSuccessAt?: number;
  paused: boolean;
  setPaused: (p: boolean) => void;
  hidden: boolean;
  refresh: () => void;
  windowSeconds: number;
  now: number;
  locale: Locale;
  t: Translate;
  adminEnabled: boolean;
  adminCaps?: AdminCapabilities;
  isAdmin: boolean;
  renewingId?: string;
  rowErrors: Record<string, string>;
  selectedLease?: Lease;
  openEnableAdmin: () => void;
  exitAdmin: () => void;
  openRelease: (lease: Lease, mode: ReleaseMode) => void;
  openDrain: () => void;
  openPool: (backend: BackendStatus) => void;
  renewLease: (lease: Lease) => void;
  openLease: (identity: string) => void;
  closeSelected: () => void;
  openBackend: (name: string) => void;
  dismissNotice: () => void;
  notice: StickyNotice;
  pushToast: (text: string, tone?: ToastItem['tone']) => void;
  toasts: ToastItem[];
  setTokenInvalidHandler: () => void;
};

export const ConsoleContext = createContext<ConsoleContextValue | null>(null);
export function useConsole(): ConsoleContextValue {
  const ctx = useContext(ConsoleContext);
  if (!ctx) throw new Error('ConsoleContext missing');
  return ctx;
}
