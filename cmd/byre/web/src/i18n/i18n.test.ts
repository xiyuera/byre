import { describe, expect, it } from 'vitest';
import { en, type MessageKey } from './en';
import { zh } from './zh';
import { detectLocale, formatAbsolute, formatDuration, formatRelative, translate } from './index';

describe('i18n', () => {
  it('keeps English and Chinese message keys identical and interpolates safely', () => {
    expect(Object.keys(zh).sort()).toEqual(Object.keys(en).sort());
    expect(translate('zh', 'leases.activeConnections', { count: 3 })).toBe('3 个活动连接');
    expect(translate('en', 'leases.activeConnections', { count: 3 })).toBe('3 active connections');
  });

  it('prefers persisted locale, otherwise browser zh*, otherwise English', () => {
    const storage = (v: string | null) => ({ getItem: () => v });
    expect(detectLocale(storage('zh'), 'en-US')).toBe('zh');
    expect(detectLocale(storage('en'), 'zh-CN')).toBe('en');
    expect(detectLocale(storage('fr'), 'zh-Hant-TW')).toBe('zh');
    expect(detectLocale(storage(null), 'fr-FR')).toBe('en');
    expect(detectLocale(storage(null), 'en-GB')).toBe('en');
  });

  it('formats localized durations and relative times without Go durations or bare UTC', () => {
    expect(formatDuration(7320, 'zh')).toBe('2 小时 2 分钟');
    expect(formatDuration(45, 'en')).toBe('45 sec');
    for (const locale of ['zh', 'en'] as const) {
      const value = formatDuration(7200, locale);
      expect(value).not.toMatch(/\d+h\d+m/);
    }
    const now = Date.parse('2026-12-28T10:00:00Z');
    expect(formatRelative('2026-12-28T09:47:00Z', 'zh', now)).toBe('13 分钟前');
    expect(formatRelative(new Date(now - 3600_000).toISOString(), 'zh', now)).toBe('1 小时前');
    expect(formatAbsolute('2026-12-28T00:48:00Z', 'zh')).toMatch(/^\d{4}年\d{1,2}月\d{1,2}日 \d{2}:\d{2}:\d{2} \(UTC(?:[+-]\d+)?\)$/);
    expect(formatAbsolute('2026-12-28T00:48:00Z', 'en')).toMatch(/^[A-Z][a-z]{2} \d{1,2}, \d{4}, \d{2}:\d{2}:\d{2} \(UTC(?:[+-]\d+)?\)$/);
    expect(formatAbsolute('2026-12-28T00:48:00Z', 'zh')).not.toContain('GMT');
    expect(formatRelative('2026-12-28T09:47:00Z', 'en', now)).toBe('13 minutes ago');
  });

  it('compile-time key union covers error messages', () => {
    const key: MessageKey = 'error.release_incomplete';
    expect(translate('zh', key)).toBeTruthy();
  });
});
