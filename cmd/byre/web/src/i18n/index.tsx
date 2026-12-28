import React, { createContext, useCallback, useContext, useEffect, useMemo, useState } from 'react';
import { en, type MessageKey } from './en';
export type { MessageKey } from './en';
import { zh } from './zh';

export type Locale = 'zh' | 'en';
export const LOCALE_STORAGE_KEY = 'byre.locale';
export const messages: Record<Locale, Record<MessageKey, string>> = { en, zh };

export function detectLocale(storage?: Pick<Storage, 'getItem'> | null, language?: string): Locale {
  try {
    const saved = (storage ?? (typeof localStorage !== 'undefined' ? localStorage : null))?.getItem(LOCALE_STORAGE_KEY);
    if (saved === 'zh' || saved === 'en') return saved;
  } catch { /* storage may be disabled */ }
  const lang = ((language ?? (typeof navigator !== 'undefined' ? navigator.language : 'en')) || 'en').toLowerCase();
  return lang.startsWith('zh') ? 'zh' : 'en';
}

export type Translate = (key: MessageKey, params?: Record<string, string | number>) => string;
export function translate(locale: Locale, key: MessageKey, params?: Record<string, string | number>): string {
  let text: string = messages[locale][key] || en[key];
  for (const [k, v] of Object.entries(params ?? {})) text = text.replaceAll(`{${k}}`, String(v));
  return text;
}

export function formatDuration(seconds: number, locale: Locale): string {
  const total = Math.max(0, Math.floor(Number.isFinite(seconds) ? seconds : 0));
  const h = Math.floor(total / 3600);
  const m = Math.floor((total % 3600) / 60);
  const s = total % 60;
  const parts: string[] = [];
  if (locale === 'zh') {
    if (h) parts.push(`${h} 小时`);
    if (m) parts.push(`${m} 分钟`);
    if (!h && !m) parts.push(`${s} 秒`);
    return parts.join(' ');
  }
  if (h) parts.push(`${h} hr`);
  if (m) parts.push(`${m} min`);
  if (!h && !m) parts.push(`${s} sec`);
  return parts.join(' ');
}

export function formatRelative(iso: string | undefined, locale: Locale, now = Date.now()): string {
  if (!iso) return locale === 'zh' ? '暂无记录' : 'Not recorded';
  const ts = Date.parse(iso);
  if (Number.isNaN(ts)) return locale === 'zh' ? '暂无记录' : 'Not recorded';
  const diffSec = Math.round((ts - now) / 1000);
  const abs = Math.abs(diffSec);
  const rtf = new Intl.RelativeTimeFormat(locale === 'zh' ? 'zh-CN' : 'en', { numeric: 'auto' });
  const raw = abs < 60
    ? rtf.format(diffSec, 'second')
    : abs < 3600
      ? rtf.format(Math.round(diffSec / 60), 'minute')
      : abs < 86400
        ? rtf.format(Math.round(diffSec / 3600), 'hour')
        : rtf.format(Math.round(diffSec / 86400), 'day');
  // ICU emits "1小时前" without a space; normalize CJK/number boundaries consistently.
  return locale === 'zh'
    ? raw.replace(/(\d)\s*([㐀-鿿])/g, '$1 $2').replace(/([㐀-鿿])\s*(\d)/g, '$1 $2')
    : raw;
}

function localOffsetLabel(date: Date): string {
  const raw = new Intl.DateTimeFormat('en-US', { timeZoneName: 'longOffset' })
    .formatToParts(date).find((p) => p.type === 'timeZoneName')?.value || 'GMT';
  const m = raw.match(/^GMT([+-])(\d{2}):(\d{2})$/);
  return m ? `UTC${m[1]}${Number(m[2])}${m[3] === '00' ? '' : `:${m[3]}`}` : 'UTC';
}

export function formatAbsolute(iso: string | undefined, locale: Locale): string {
  if (!iso || Number.isNaN(Date.parse(iso))) return locale === 'zh' ? '暂无记录' : 'Not recorded';
  const date = new Date(iso);
  const parts = Object.fromEntries(
    new Intl.DateTimeFormat('en-US', {
      year: 'numeric', month: 'short', day: '2-digit',
      hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23',
    }).formatToParts(date).filter((p) => p.type !== 'literal').map((p) => [p.type, p.value]),
  );
  const tz = localOffsetLabel(date);
  return locale === 'zh'
    ? `${parts.year}年${date.getMonth() + 1}月${Number(parts.day)}日 ${parts.hour}:${parts.minute}:${parts.second} (${tz})`
    : `${parts.month} ${Number(parts.day)}, ${parts.year}, ${parts.hour}:${parts.minute}:${parts.second} (${tz})`;
}

export function formatNumber(n: number, locale: Locale): string {
  return new Intl.NumberFormat(locale === 'zh' ? 'zh-CN' : 'en').format(n);
}

type I18nValue = { locale: Locale; setLocale: (l: Locale) => void; t: Translate; titleKey?: MessageKey };
const I18nContext = createContext<I18nValue | null>(null);

export function I18nProvider({ children, titleKey }: { children: React.ReactNode; titleKey?: MessageKey }) {
  const [locale, setLocaleState] = useState<Locale>(() => detectLocale());
  const setLocale = useCallback((l: Locale) => {
    setLocaleState(l);
    try { localStorage.setItem(LOCALE_STORAGE_KEY, l); } catch { /* ignore */ }
  }, []);
  const t = useCallback<Translate>((key, params) => translate(locale, key, params), [locale]);
  useEffect(() => {
    document.documentElement.lang = locale === 'zh' ? 'zh-CN' : 'en';
    document.title = titleKey ? `${t(titleKey)} · ${t('app.title')}` : t('app.title');
  }, [locale, titleKey, t]);
  const value = useMemo(() => ({ locale, setLocale, t }), [locale, setLocale, t]);
  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useI18n(): I18nValue {
  const ctx = useContext(I18nContext);
  if (!ctx) throw new Error('useI18n must be used inside I18nProvider');
  return ctx;
}
