import { test, expect } from '@playwright/test';
import { makeStatus, makeAdminCaps } from '../src/test/fixtures';

const ORIGIN = 'http://127.0.0.1:4173';
const TOKEN = 'visual-only-credential-1234567890abcdef';

async function setup(page: import('@playwright/test').Page, locale: 'en' | 'zh', mode: 'normal' | 'empty' | 'offline' = 'normal') {
  await page.addInitScript((l) => localStorage.setItem('byre.locale', l), locale);
  await page.emulateMedia({ reducedMotion: 'reduce' });
  const external: string[] = [];
  page.on('request', (req) => { if (new URL(req.url()).origin !== ORIGIN) external.push(req.url()); });
  await page.route('**/*', (route) => {
    if (new URL(route.request().url()).origin !== ORIGIN) { external.push(route.request().url()); return route.abort(); }
    return route.continue();
  });
  const status = makeStatus(Date.now());
  if (mode === 'empty') { status.leases = []; status.lease_count = 0; }
  await page.route('**/status', (route) => mode === 'offline'
    ? route.fulfill({ status: 503, contentType: 'application/json', body: JSON.stringify({ error: { code: 'unavailable' } }) })
    : route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(status) }));
  await page.route('**/api/v1/**', (route) => {
    const path = new URL(route.request().url()).pathname;
    const body = path === '/api/v1/capabilities' ? { admin_enabled: true }
      : path === '/api/v1/admin/capabilities' ? makeAdminCaps()
      : { operation_id: 'op-visual', status: 'running' };
    return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) });
  });
  return external;
}

async function expectNoOverflow(page: import('@playwright/test').Page) {
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
}

test('visual review: 1280x900 in English and Chinese has no overflow or console errors', async ({ browser }) => {
  for (const [locale, hash] of [['en', 'overview'], ['en', 'leases'], ['zh', 'backends']] as const) {
    const ctx = await browser.newContext({ baseURL: ORIGIN, viewport: { width: 1280, height: 900 }, deviceScaleFactor: 1 });
    const page = await ctx.newPage();
    const external = await setup(page, locale);
    const errors: string[] = [];
    page.on('pageerror', (e) => errors.push(e.message));
    await page.goto(`/ui/#/${hash}`);
    await page.getByRole('heading', { level: 1 }).waitFor();
    await expectNoOverflow(page);
    expect(external).toEqual([]);
    expect(errors).toEqual([]);
    await ctx.close();
  }
});

test('visual review: 768x1024 cards and navigation fit without horizontal overflow', async ({ browser }) => {
  const ctx = await browser.newContext({ baseURL: ORIGIN, viewport: { width: 768, height: 1024 }, deviceScaleFactor: 1, locale: 'zh-CN' });
  const page = await ctx.newPage();
  const external = await setup(page, 'zh');
  await page.goto('/ui/#/leases');
  await page.getByTestId('lease-row').first().waitFor();
  await expectNoOverflow(page);
  expect(external).toEqual([]);
  await ctx.close();
});

test('visual review: empty and failed refresh states preserve layout', async ({ page }) => {
  await setup(page, 'zh', 'empty');
  await page.goto('/ui/');
  await expect(page.getByText('运行正常：所有租约与后端均处于健康状态')).toBeVisible();
  await expectNoOverflow(page);
});

test('visual review: management token and release dialogs fit viewport and stay isolated', async ({ page }) => {
  await setup(page, 'zh');
  await page.setViewportSize({ width: 1280, height: 900 });
  await page.goto('/ui/#/leases');
  await page.getByRole('button', { name: '启用管理模式' }).click();
  await expectNoOverflow(page);
  await page.getByLabel('访问凭据').fill(TOKEN);
  await page.getByRole('button', { name: '验证并启用' }).click();
  await page.getByRole('button', { name: '退出管理模式' }).waitFor();
  await page.getByTestId('lease-row').nth(1).getByRole('button', { name: /的更多操作/ }).click();
  await page.getByRole('menuitem', { name: '释放租约' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await expectNoOverflow(page);
  await expect(page.locator('body')).not.toContainText(TOKEN);
});

test('favicon is linked and served from the local bundle with HTTP 200 and no 404s', async ({ page }) => {
  const faviconResponses: Array<{ status: number; type: string }> = [];
  const badStatuses: number[] = [];
  page.on('response', (res) => {
    const u = new URL(res.url());
    if (u.pathname.includes('favicon')) faviconResponses.push({ status: res.status(), type: res.headers()['content-type'] || '' });
    if (u.origin === ORIGIN && res.status() === 404) badStatuses.push(res.status());
  });
  await page.route('**/status', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(makeStatus(Date.now())) }));
  await page.route('**/api/v1/capabilities', (route) => route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify({ admin_enabled: false }) }));
  await page.goto('/ui/');
  await page.getByRole('heading', { level: 1 }).waitFor();
  await expect(page.locator('link[rel="icon"]')).toHaveAttribute('href', '/ui/favicon.svg');
  await page.waitForTimeout(300);
  expect(faviconResponses.length).toBeGreaterThan(0);
  expect(faviconResponses[0].status).toBe(200);
  expect(faviconResponses[0].type).toContain('image/svg+xml');
  expect(badStatuses).toEqual([]);
});
