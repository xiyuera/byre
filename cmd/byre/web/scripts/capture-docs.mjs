import { chromium } from '@playwright/test';
import { spawn } from 'node:child_process';
import { mkdirSync } from 'node:fs';
import { resolve } from 'node:path';

const OUT_DIR = process.env.SHOT_DIR || '/opt/data/work/ui-redesign/shots';
const REPO_ROOT = resolve(import.meta.dirname, '../../../..');
const NOW = Date.parse('2026-12-28T10:00:00+08:00');
const PORT = Number(process.env.CAPTURE_PORT || 4175);
const ORIGIN = `http://127.0.0.1:${PORT}`;
mkdirSync(OUT_DIR, { recursive: true });

function makeFixture() {
  const now = NOW;
  const ago = (sec) => new Date(now - sec * 1000).toISOString();
  return {
    collected_at: new Date(now).toISOString(), lease_count: 6, ttl_seconds: 3600, grace_seconds: 1200,
    draining: false, role: 'leader', build: { version: '1.4.0-dev', commit: '8e3187e', build_date: '2026-12-28T09:00:00Z' },
    leases: [
      { identity: 'product:7a91c2e4f001', name: 'product', fingerprint_prefix: '7a91c2e4f001', backend: 'sandbox', instance: 'sbx-product-01', state: 'Leased', phase: 'Leased', last_seen: ago(4320), idle_seconds: 4320, expired: false, refs: 0, revision: 'rev-product-1', address: '10.244.1.21:22' },
      { identity: 'ci:9d02be771234', name: 'ci', fingerprint_prefix: '9d02be771234', backend: 'sandbox', instance: 'sbx-ci-02', state: 'Leased', phase: 'Leased', last_seen: ago(5040), idle_seconds: 5040, expired: true, refs: 0, revision: 'rev-ci-1' },
      { identity: 'hermes:1caa8844d201', name: 'hermes', fingerprint_prefix: '1caa8844d201', backend: 'sandbox', instance: 'sbx-hermes-03', state: 'Leased', phase: 'Leased', last_seen: ago(35), idle_seconds: 35, expired: false, refs: 3, revision: 'rev-hermes-1' },
      { identity: 'devbox:55f02aa19b03', name: 'devbox', fingerprint_prefix: '55f02aa19b03', backend: 'sandbox', instance: 'sbx-devbox-04', state: 'Leased', phase: 'Leased', last_seen: ago(1800), idle_seconds: 1800, expired: false, refs: 0, revision: 'rev-devbox-1' },
      { identity: 'docs:31b4f77ce904', name: 'docs', fingerprint_prefix: '31b4f77ce904', backend: 'endpoints', instance: 'static-host-07', state: 'Leased', phase: 'Leased', last_seen: ago(900), idle_seconds: 900, expired: false, refs: 0, revision: 'rev-docs-1' },
      { identity: 'ops:88d1e0b3a205', name: 'ops', fingerprint_prefix: '88d1e0b3a205', backend: 'sandbox', instance: 'sbx-ops-05', state: 'Leased', phase: 'Leased', last_seen: ago(2700), idle_seconds: 2700, expired: false, refs: 0, revision: 'rev-ops-1' },
    ],
    backends: [
      { name: 'sandbox', instances: 5, warm_pool: 2, pool_target: 3, pool_inflight: 1 },
      { name: 'endpoints', warm_pool: 0, pool_target: 0, pool_inflight: 0 },
    ],
  };
}

const adminCaps = {
  mode: 'manage', role: 'leader', actions: { drain: true },
  backends: [
    { name: 'sandbox', release_behavior: 'delete_instance', can_rebuild: true, can_edit_pool: true, pool_target: 3 },
    { name: 'endpoints', release_behavior: 'release_lease', can_rebuild: false, can_edit_pool: false, pool_target: 0 },
  ],
};

const server = spawn('./node_modules/.bin/vite', ['preview', '--host', '127.0.0.1', '--port', String(PORT), '--strictPort'], { stdio: 'ignore' });
const deadline = Date.now() + 20000;
while (Date.now() < deadline) {
  try { const r = await fetch(`${ORIGIN}/ui/`); if (r.ok) break; } catch {}
  await new Promise((r) => setTimeout(r, 200));
}

const browser = await chromium.launch({ executablePath: '/usr/bin/chromium', args: ['--no-sandbox'], headless: true });

async function withPage(locale, viewport, fn) {
  const context = await browser.newContext({
    locale: locale === 'zh' ? 'zh-CN' : 'en-US', timezoneId: 'Asia/Shanghai',
    viewport, deviceScaleFactor: 1, reducedMotion: 'reduce', baseURL: ORIGIN,
  });
  await context.addInitScript((l) => localStorage.setItem('byre.locale', l), locale);
  await context.route('**/*', async (route) => {
    const u = new URL(route.request().url());
    if (u.origin !== ORIGIN) return route.abort();
    return route.continue();
  });
  await context.route('**/status', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(makeFixture()) }));
  await context.route('**/api/v1/**', (route) => {
    const url = new URL(route.request().url());
    const json = (status, body) => route.fulfill({ status, contentType: 'application/json', body: JSON.stringify(body) });
    if (url.pathname === '/api/v1/capabilities') return json(200, { admin_enabled: true });
    if (url.pathname === '/api/v1/admin/capabilities') {
      if (route.request().headers()['authorization'] !== 'Bearer screenshot-management-secret-1234567890') return json(401, { error: { code: 'unauthorized' } });
      return json(200, adminCaps);
    }
    return json(202, { operation_id: 'op-shot', status: 'succeeded' });
  });
  const page = await context.newPage();
  await page.clock.setFixedTime(new Date(NOW + 30000));
  await page.emulateMedia({ reducedMotion: 'reduce' });
  try { await fn(page); } finally { await context.close(); }
}

const shot = async (page, name) => {
  await page.waitForTimeout(180);
  const file = resolve(OUT_DIR, name);
  await page.screenshot({ path: file, fullPage: false });
  const text = await page.locator('body').innerText();
  if (/token/i.test(text)) throw new Error(`Screenshot ${name} contains forbidden word token`);
  if (text.includes('10.244.')) throw new Error(`Screenshot ${name} leaks address`);
  const docNames = {
    'overview.en.png': 'web-console-overview.en.png',
    'overview.zh-CN.png': 'web-console-overview.zh-CN.png',
    'lease-details.zh-CN.png': 'web-console-lease-details.zh-CN.png',
    'lease-details.en.png': 'web-console-lease-details.en.png',
  };
  if (docNames[name]) {
    const docDir = resolve(REPO_ROOT, 'docs/assets');
    mkdirSync(docDir, { recursive: true });
    if (name.startsWith('lease-details')) {
      // README detail figure: capture the complete drawer panel without a half-sliced table behind a dimming overlay.
      await page.locator('.drawer-content').screenshot({ path: resolve(docDir, docNames[name]), animations: 'disabled' });
    } else {
      await page.screenshot({ path: resolve(docDir, docNames[name]), fullPage: false });
    }
  }
  console.log(`captured ${file}`);
};

async function expectSubmitReady(page) {
  const button = page.getByRole('dialog').getByRole('button', { name: '释放租约' });
  await button.waitFor({ state: 'visible' });
  if (await button.isDisabled()) throw new Error('Expected release submit button to be enabled after full identity');
}

try {
  await withPage('en', { width: 1440, height: 960 }, async (page) => {
    await page.goto('/ui/#/overview');
    await page.getByRole('heading', { name: 'Overview', level: 1 }).waitFor();
    await shot(page, 'overview.en.png');
  });
  await withPage('zh', { width: 1440, height: 960 }, async (page) => {
    await page.goto('/ui/#/overview');
    await page.getByRole('heading', { name: '概览', level: 1 }).waitFor();
    await shot(page, 'overview.zh-CN.png');
  });
  await withPage('zh', { width: 1440, height: 960 }, async (page) => {
    await page.goto('/ui/#/leases');
    await page.getByTestId('lease-row').first().waitFor();
    await shot(page, 'leases.zh-CN.png');
    await page.getByTestId('lease-row').filter({ hasText: 'product' }).getByRole('button', { name: /的详情/ }).click();
    await page.getByRole('dialog').waitFor();
    await shot(page, 'lease-details.zh-CN.png');
  });
  await withPage('en', { width: 1440, height: 960 }, async (page) => {
    await page.goto('/ui/#/leases');
    await page.getByTestId('lease-row').first().waitFor();
    await page.getByTestId('lease-row').filter({ hasText: 'product' }).getByRole('button', { name: /View details/ }).click();
    await page.getByRole('dialog').waitFor();
    await shot(page, 'lease-details.en.png');
  });
  await withPage('zh', { width: 1440, height: 960 }, async (page) => {
    await page.goto('/ui/#/leases');
    await page.getByRole('button', { name: '启用管理模式' }).click();
    await page.getByLabel('访问凭据').fill('screenshot-management-secret-1234567890');
    await page.getByRole('button', { name: '验证并启用' }).click();
    await page.getByRole('button', { name: '退出管理模式' }).waitFor();
    await page.getByTestId('lease-row').filter({ hasText: 'hermes' }).getByRole('button', { name: /的更多操作/ }).click();
    await page.getByRole('menuitem', { name: '释放租约' }).click();
    await page.getByRole('dialog').getByText(/当前 3 个活动连接/).waitFor();
    await shot(page, 'admin-dialog.zh-CN.png');
    await page.getByLabel('完整租约标识').fill('hermes:1caa8844d201');
    await expectSubmitReady(page);
    await shot(page, 'admin-dialog-ready.zh-CN.png');
  });
  await withPage('zh', { width: 768, height: 1024 }, async (page) => {
    await page.goto('/ui/#/overview');
    await page.getByRole('heading', { name: '概览', level: 1 }).waitFor();
    const fits = await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth);
    if (!fits) throw new Error('768 viewport has horizontal overflow');
    await shot(page, 'mobile-768.zh-CN.png');
    const reviewDir = resolve(REPO_ROOT, 'docs-internal/reviews/web-console');
    mkdirSync(reviewDir, { recursive: true });
    await page.screenshot({ path: resolve(reviewDir, 'review-768x1024.zh-CN.png'), fullPage: false });
  });
  await withPage('en', { width: 1280, height: 900 }, async (page) => {
    await page.goto('/ui/#/overview');
    await page.getByRole('heading', { name: 'Overview', level: 1 }).waitFor();
    const reviewDir = resolve(REPO_ROOT, 'docs-internal/reviews/web-console');
    mkdirSync(reviewDir, { recursive: true });
    await page.screenshot({ path: resolve(reviewDir, 'review-1280x900.en.png'), fullPage: false });
  });
} finally {
  await browser.close();
  server.kill('SIGTERM');
}
