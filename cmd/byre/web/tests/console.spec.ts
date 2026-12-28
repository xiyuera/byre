import { test, expect, type Page } from '@playwright/test';
import { makeStatus, makeAdminCaps } from '../src/test/fixtures';
import type { StatusReport } from '../src/api/types';

const ORIGIN = 'http://127.0.0.1:4173';
export const VALID_TOKEN = 'test-management-credential-1234567890';

type MockState = {
  statusGets: number;
  failStatus: boolean;
  adminEnabled: boolean;
  status: StatusReport;
  posts: Array<{ path: string; body: any; headers: Record<string, string> }>;
  externalRequests: string[];
  onPost?: (path: string, body: any) => { status: number; body: any } | undefined;
};

async function mockApi(page: Page, initial?: Partial<Pick<MockState, 'adminEnabled' | 'onPost' | 'status'>>): Promise<MockState> {
  const status = initial?.status ?? makeStatus(Date.now());
  const state: MockState = { statusGets: 0, failStatus: false, adminEnabled: initial?.adminEnabled ?? true, status, posts: [], externalRequests: [], onPost: initial?.onPost };
  page.on('request', (req) => { if (new URL(req.url()).origin !== ORIGIN) state.externalRequests.push(req.url()); });
  await page.route('**/*', async (route) => {
    const url = new URL(route.request().url());
    if (url.origin !== ORIGIN) {
      if (!state.externalRequests.includes(url.href)) state.externalRequests.push(url.href);
      return route.abort();
    }
    return route.continue();
  });
  await page.route('**/status', async (route) => {
    if (new URL(route.request().url()).origin !== ORIGIN) return route.abort();
    state.statusGets++;
    if (state.failStatus) return route.fulfill({ status: 500, contentType: 'application/json', body: JSON.stringify({ error: { code: 'internal_error', message: 'backend internal detail' } }) });
    return route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(status) });
  });
  await page.route('**/api/v1/**', async (route) => {
    const req = route.request();
    const url = new URL(req.url());
    if (url.origin !== ORIGIN) return route.abort();
    const json = (statusCode: number, body: unknown) => route.fulfill({ status: statusCode, contentType: 'application/json', body: JSON.stringify(body) });
    if (url.pathname === '/api/v1/capabilities') return json(200, { admin_enabled: state.adminEnabled });
    if (url.pathname === '/api/v1/admin/capabilities') {
      if (req.headers()['authorization'] !== `Bearer ${VALID_TOKEN}`) return json(401, { error: { code: 'unauthorized', message: 'bad credential' } });
      return json(200, makeAdminCaps());
    }
    if (url.pathname.startsWith('/api/v1/admin/operations/')) {
      const id = url.pathname.split('/').pop() || '';
      (state as any).polls ??= {};
      (state as any).polls[id] = ((state as any).polls[id] || 0) + 1;
      const incomplete = (state as any).incompleteOps?.has(id);
      if ((state as any).partialRelease) return json(200, { operation_id: id, status: 'failed', result: { lease_removed: true, instance_deleted: false }, error: { code: 'release_incomplete' } });
      if (((state as any).polls[id] as number) < 2) return json(200, { operation_id: id, status: 'running', result: null, error: null });
      if (incomplete) return json(200, { operation_id: id, status: 'failed', result: { lease_removed: true, instance_deleted: false }, error: { code: 'release_incomplete', message: 'backend delete failed' } });
      return json(200, { operation_id: id, status: 'succeeded', result: { lease_removed: true, instance_deleted: true }, error: null });
    }
    if (req.method() === 'POST') {
      let body: any = {};
      try { body = req.postDataJSON(); } catch { body = {}; }
      state.posts.push({ path: url.pathname, body, headers: req.headers() });
      const custom = state.onPost?.(url.pathname, body);
      if (custom) return json(custom.status, custom.body);
      if (url.pathname.endsWith('/renew')) return json(200, { identity: body.identity, last_seen: new Date().toISOString(), revision: 'rev-after-renew', ttl_seconds: 3600, grace_seconds: 1200 });
      if (url.pathname.endsWith('/drain')) return json(202, { status: 'draining', request_id: 'req-drain-1' });
      const id = `op-${state.posts.length}`;
      if (url.pathname.endsWith('/pool-target')) return json(202, { operation_id: id, action: 'pool', status: 'running', result: null, error: null });
      return json(202, { operation_id: id, action: 'release', status: 'queued', result: null, error: null });
    }
    return json(404, { error: { code: 'not_found' } });
  });
  return state;
}

async function enableAdmin(page: Page) {
  await page.getByRole('button', { name: 'Enable management mode' }).click();
  await page.getByLabel('Access credential').fill(VALID_TOKEN);
  await page.getByRole('button', { name: 'Verify and enable' }).click();
  await expect(page.getByRole('button', { name: 'Exit management mode' })).toBeVisible();
}

test('defaults to browser language (zh-CN vs en) and sets html lang and title', async ({ page, browser }) => {
  await mockApi(page);
  await page.goto('/ui/');
  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
  await expect(page).toHaveTitle('Overview · byre Console');
  await expect(page.locator('h1')).toHaveText('Overview');

  const ctx = await browser.newContext({ locale: 'zh-CN', baseURL: ORIGIN });
  const zhPage = await ctx.newPage();
  await mockApi(zhPage);
  await zhPage.goto('/ui/');
  await expect(zhPage.locator('html')).toHaveAttribute('lang', 'zh-CN');
  await expect(zhPage).toHaveTitle('概览 · byre 控制台');
  await expect(zhPage.locator('h1')).toHaveText('概览');
  await ctx.close();
});

test('language switch updates immediately, persists, and wins over browser locale', async ({ page }) => {
  await mockApi(page);
  await page.goto('/ui/');
  await page.getByLabel('Language').selectOption('zh');
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
  expect(await page.evaluate(() => localStorage.getItem('byre.locale'))).toBe('zh');
  await page.reload();
  await expect(page.locator('h1')).toHaveText('概览');
  await page.getByLabel('语言').selectOption('en');
  await expect(page).toHaveTitle('Overview · byre Console');
  expect(await page.evaluate(() => localStorage.getItem('byre.locale'))).toBe('en');
});

test('three hash views, browser back/forward, filters and drawer deep links restore state', async ({ page }) => {
  await mockApi(page);
  await page.goto('/ui/#/overview');
  await page.getByRole('link', { name: 'Leases', exact: true }).first().click();
  await expect(page.locator('h1')).toHaveText('Leases');
  await page.getByRole('link', { name: 'Backends', exact: true }).first().click();
  await expect(page.locator('h1')).toHaveText('Backends');
  await page.goBack();
  await expect(page.locator('h1')).toHaveText('Leases');
  await page.goForward();
  await expect(page.locator('h1')).toHaveText('Backends');
  await page.goBack();

  await page.getByLabel('Filter by status').selectOption('nearing');
  await expect(page).toHaveURL(/#\/leases\?.*status=nearing/);
  const firstRow = page.getByTestId('lease-row').first();
  const detailsButton = firstRow.getByRole('button', { name: /^View details for/ });
  await detailsButton.click();
  await expect(page).toHaveURL(/selected=/);
  await expect(page.getByRole('dialog')).toBeVisible();
  await expect(page.getByRole('dialog').getByText('Technical details')).toHaveCount(0);

  await page.goBack();
  await expect(page.getByRole('dialog')).toBeHidden();
  await page.goForward();
  await expect(page.getByRole('dialog')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.getByRole('dialog')).toBeHidden();

  await page.getByRole('link', { name: 'Overview', exact: true }).first().click();
  await page.goBack();
  await expect(page.getByLabel('Filter by status')).toHaveValue('nearing');
});

test('search, status/backend filters and risk-first ordering work; fixed pools show pool label', async ({ page }) => {
  await mockApi(page);
  await page.goto('/ui/#/leases');
  await expect(page.getByTestId('lease-row')).toHaveCount(6);
  expect(await page.getByTestId('lease-row').nth(0).getAttribute('data-identity')).toBe('ci:9d02be771234');
  expect(await page.getByTestId('lease-row').nth(1).getAttribute('data-identity')).toBe('product:7a91c2e4f001');
  await expect(page.getByText('3 active connections')).toBeVisible();
  await expect(page.getByText('Active — not automatically reclaimed')).toBeVisible();
  await expect(page.locator('main')).not.toContainText('10.244.');

  await page.getByLabel('Search leases').fill('static-host');
  await expect(page.getByTestId('lease-row')).toHaveCount(1);
  await page.getByLabel('Search leases').fill('no-such-lease');
  await expect(page.getByText('No leases match the current filters.')).toBeVisible();
  await page.getByRole('button', { name: 'Clear filters' }).click();
  await expect(page.getByTestId('lease-row')).toHaveCount(6);

  await page.getByLabel('Filter by status').selectOption('active');
  await expect(page.getByTestId('lease-row')).toHaveCount(1);
  await page.getByLabel('Filter by status').selectOption('all');
  await page.getByLabel('Filter by backend').selectOption('endpoints');
  await expect(page.getByTestId('lease-row')).toHaveCount(1);

  await page.getByRole('link', { name: 'Backends', exact: true }).first().click();
  const endpointsRow = page.locator('tbody tr').filter({ hasText: 'endpoints' });
  await expect(endpointsRow).toContainText('Fixed host pool');
  await expect(endpointsRow).not.toContainText('Unknown');
});

test('overview presents an unreported instance count as a fixed host pool with one shared header row', async ({ page }) => {
  const custom = makeStatus(Date.now());
  custom.backends[0].instances = 0; // reported zero must stay numeric
  await mockApi(page, { status: custom });
  await page.goto('/ui/');
  await expect(page.locator('.capacity-head')).toContainText('Instances');
  const sandbox = page.locator('.capacity-row').filter({ hasText: 'sandbox' });
  await expect(sandbox.locator('.instances-cell strong')).toHaveText('0');
  const endpoints = page.locator('.capacity-row').filter({ hasText: 'endpoints' });
  await expect(endpoints).toContainText('Fixed host pool');
  await expect(endpoints).not.toContainText('Unknown');
  await expect(endpoints.getByText('Healthy', { exact: true })).toBeVisible();
  await expect(page.locator('.capacity-note')).toContainText('do not report an instance count');
  await expect(page.locator('.count-pill')).toHaveText('2 items');
});

test('failed refresh retains previous snapshot and offers retry; success clears stale banner', async ({ page }) => {
  const mock = await mockApi(page);
  await page.goto('/ui/#/leases');
  await expect(page.getByTestId('lease-row')).toHaveCount(6);
  mock.failStatus = true;
  await page.getByRole('button', { name: 'Refresh now' }).click();
  await expect(page.getByText('Data may be out of date')).toBeVisible();
  await expect(page.getByTestId('lease-row')).toHaveCount(6);
  await expect(page.getByText(/Last successful update/)).toBeVisible();
  mock.failStatus = false;
  await page.getByRole('button', { name: 'Retry' }).click();
  await expect(page.getByText('Data may be out of date')).toBeHidden();
});

test('user pause stops polling and resume restarts it', async ({ page }) => {
  const mock = await mockApi(page);
  await page.goto('/ui/#/overview');
  await expect(page.locator('.kpi-card').first()).toBeVisible();
  await page.waitForTimeout(250);
  await page.getByRole('button', { name: 'Pause refresh', exact: true }).click();
  const countAfterPause = mock.statusGets;
  await page.waitForTimeout(10500);
  expect(mock.statusGets).toBe(countAfterPause);
  await expect(page.locator('.refresh-state')).toHaveText('Refresh paused');
  await page.getByRole('button', { name: 'Resume refresh', exact: true }).click();
  await expect(page.getByRole('button', { name: 'Pause refresh', exact: true })).toBeVisible();
});

test('409 lease_changed refreshes GET status without automatically retrying the write', async ({ page }) => {
  let renewAttempts = 0;
  const mock = await mockApi(page, {
    onPost: (path) => {
      if (path.endsWith('/renew')) {
        renewAttempts++;
        return { status: 409, body: { error: { code: 'lease_changed', message: 'stale revision' } } };
      }
      return undefined;
    },
  });
  await page.goto('/ui/#/leases');
  await enableAdmin(page);
  const beforeGet = mock.statusGets;
  await page.getByTestId('lease-row').first().getByRole('button', { name: 'Renew idle timer' }).click();
  await expect(page.locator('.sticky-notice')).toContainText('The lease changed before the operation');
  await page.waitForTimeout(1800);
  expect(renewAttempts).toBe(1);
  expect(mock.statusGets).toBeGreaterThan(beforeGet);
});

test('read-only by default; admin entry only when public capabilities allow it; token stays in sessionStorage', async ({ page }) => {
  await mockApi(page);
  await page.goto('/ui/#/leases');
  await expect(page.getByText('Read-only', { exact: true }).first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Release lease' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Renew idle timer' })).toHaveCount(0);
  await enableAdmin(page);
  const stored = await page.evaluate((k) => ({ session: sessionStorage.getItem(k), local: localStorage.getItem(k) }), 'byre.admin-token');
  expect(stored.session).toBe(VALID_TOKEN);
  expect(stored.local).toBeNull();
  await expect(page.getByRole('button', { name: 'Release lease' })).toHaveCount(0); // danger actions live in More menus
  await page.getByRole('button', { name: 'Exit management mode' }).click();
  expect(await page.evaluate((k) => sessionStorage.getItem(k), 'byre.admin-token')).toBeNull();

  const ctx = await page.context().browser()!.newContext({ baseURL: ORIGIN });
  const p2 = await ctx.newPage();
  await mockApi(p2, { adminEnabled: false });
  await p2.goto('/ui/#/overview');
  await expect(p2.locator('h1')).toHaveText('Overview');
  await expect(p2.getByRole('button', { name: 'Enable management mode' })).toHaveCount(0);
  await ctx.close();
});

test('a persisted token rejected with 401 is cleared and returns UI to read-only', async ({ page }) => {
  await mockApi(page);
  await page.goto('/ui/');
  await page.evaluate((t) => sessionStorage.setItem('byre.admin-token', t), 'wrong-token-value-that-is-32-bytes');
  await page.reload();
  await expect(page.getByText(/Management session expired|access credential is invalid/i).first()).toBeVisible();
  await expect.poll(() => page.evaluate(() => sessionStorage.getItem('byre.admin-token'))).toBeNull();
  await expect(page.getByText('Read-only', { exact: true }).first()).toBeVisible();
});

test('release requires exact identity, sends revision/idempotency headers, and polls operation to completion', async ({ page }) => {
  const mock = await mockApi(page);
  await page.goto('/ui/#/leases');
  await enableAdmin(page);
  const row = page.getByTestId('lease-row').filter({ hasText: 'product' }).first();
  await row.getByRole('button', { name: /More actions for/ }).click();
  await page.getByRole('menuitem', { name: 'Release lease' }).click();
  const dialog = page.getByRole('dialog');
  const submit = dialog.getByRole('button', { name: 'Release lease', exact: true });
  await expect(submit).toBeDisabled();
  await dialog.getByLabel('Full lease identifier').fill('product:wrong');
  await expect(submit).toBeDisabled();
  await dialog.getByLabel('Full lease identifier').fill('product:7a91c2e4f001');
  await expect(submit).toBeEnabled();
  await submit.click();
  await expect(page.locator('.toast-region')).toContainText('Lease released: product:7a91c2e4f001');
  const post = mock.posts.find((p) => p.path.endsWith('/leases/release'))!;
  expect(post.body).toEqual({ identity: 'product:7a91c2e4f001', expected_revision: 'rev-product-1', confirmation: 'product:7a91c2e4f001', force: true });
  expect(post.headers['authorization']).toBe(`Bearer ${VALID_TOKEN}`);
  expect(post.headers['idempotency-key'].length).toBeGreaterThanOrEqual(16);

  const docsRow = page.getByTestId('lease-row').filter({ hasText: 'docs' });
  await docsRow.getByRole('button', { name: /More actions for/ }).click();
  await expect(page.getByRole('menuitem', { name: 'Release lease' })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: 'Rebuild instance' })).toHaveCount(0);
  await page.keyboard.press('Escape');
});

test('drain requires fixed DRAIN confirmation and explains session semantics', async ({ page }) => {
  const mock = await mockApi(page);
  await page.goto('/ui/#/overview');
  await enableAdmin(page);
  await page.getByRole('button', { name: 'Drain gateway', exact: true }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toContainText('Existing sessions remain open');
  const submit = dialog.getByRole('button', { name: 'Drain gateway', exact: true });
  await dialog.getByLabel('Type DRAIN to confirm').fill('drain');
  await expect(submit).toBeDisabled();
  await dialog.getByLabel('Type DRAIN to confirm').fill('DRAIN');
  await submit.click();
  await expect(page.locator('.toast-region')).toContainText('Gateway is now draining new connections');
  expect(mock.posts.find((p) => p.path === '/api/v1/admin/drain')?.body).toEqual({ confirmation: 'DRAIN' });
});

test('pool target lowering requires confirmation and sends expected_target', async ({ page }) => {
  const mock = await mockApi(page);
  await page.goto('/ui/#/backends');
  await enableAdmin(page);
  await page.getByRole('button', { name: 'Adjust warm pool target for sandbox' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Target warm instances (0–100)').fill('1');
  const submit = dialog.getByRole('button', { name: 'Apply target' });
  await expect(submit).toBeDisabled();
  await dialog.getByRole('checkbox').check();
  await submit.click();
  await expect(page.locator('.toast-region')).toContainText('Warm pool target updated for sandbox');
  expect(mock.posts.find((p) => p.path.endsWith('/pool-target'))?.body).toEqual({ backend: 'sandbox', target: 1, expected_target: 3, confirmation: true });
});

test('release_incomplete produces a persistent warning and never a green success toast', async ({ page }) => {
  const mock = await mockApi(page);
  (mock as any).partialRelease = true;
  await page.goto('/ui/#/leases');
  await enableAdmin(page);
  const row = page.getByTestId('lease-row').filter({ hasText: 'product' }).first();
  await row.getByRole('button', { name: /More actions for/ }).click();
  await page.getByRole('menuitem', { name: 'Release lease' }).click();
  await page.getByLabel('Full lease identifier').fill('product:7a91c2e4f001');
  await page.getByRole('dialog').getByRole('button', { name: 'Release lease', exact: true }).click();
  const warning = page.getByText('Lease removed, but the instance may still exist').first();
  await expect(warning).toBeVisible({ timeout: 10000 });
  await page.waitForTimeout(1600);
  await expect(warning).toBeVisible();
  await expect(page.locator('.toast-success')).toHaveCount(0);
});

test('1280 hides instance column and 768 uses horizontal cards without horizontal overflow', async ({ browser }) => {
  const ctx = await browser.newContext({ locale: 'zh-CN', viewport: { width: 768, height: 1024 }, deviceScaleFactor: 1, baseURL: ORIGIN });
  const page = await ctx.newPage();
  const mock = await mockApi(page);
  await page.goto('/ui/#/overview');
  await expect(page.locator('h1')).toHaveText('概览');
  for (const hash of ['#/overview', '#/leases', '#/backends']) {
    await page.evaluate((h) => { window.location.hash = h; }, hash);
    await page.waitForTimeout(200);
    const dims = await page.evaluate(() => ({ scroll: document.documentElement.scrollWidth, inner: window.innerWidth }));
    expect(dims.scroll).toBeLessThanOrEqual(dims.inner);
  }
  await page.evaluate(() => { window.location.hash = '#/leases'; });
  await page.getByTestId('lease-row').first().getByRole('button', { name: /查看 .* 的详情/ }).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth)).toBe(true);
  expect(mock.externalRequests).toEqual([]);
  await ctx.close();

  const ctx2 = await browser.newContext({ viewport: { width: 1280, height: 900 }, baseURL: ORIGIN });
  const p2 = await ctx2.newPage();
  await mockApi(p2);
  await p2.goto('/ui/#/leases');
  await expect.poll(() => p2.locator('th.col-instance').evaluate((el) => getComputedStyle(el).display)).toBe('none');
  await p2.setViewportSize({ width: 1440, height: 960 });
  await expect.poll(() => p2.locator('th.col-instance').evaluate((el) => getComputedStyle(el).display)).not.toBe('none');
  await ctx2.close();
});

test('dialogs trap keyboard focus, close on Escape and return focus to their trigger; no external requests', async ({ page }) => {
  const mock = await mockApi(page);
  await page.goto('/ui/#/leases');
  const details = page.getByTestId('lease-row').first().getByRole('button', { name: /^View details for/ });
  await details.focus();
  await details.click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  const handle = await dialog.elementHandle();
  for (let i = 0; i < 14; i++) {
    await page.keyboard.press('Tab');
    expect(await page.evaluate((el) => !!el && el.contains(document.activeElement), handle)).toBe(true);
  }
  await page.keyboard.press('Escape');
  await expect(dialog).toBeHidden();
  await expect(details).toBeFocused();
  expect(mock.externalRequests).toEqual([]);
});

test('status filter abnormal aggregates pending and draining without merging them into expired', async ({ page }) => {
  const custom = makeStatus(Date.now());
  custom.leases[1].phase = 'Pending';
  custom.leases[1].expired = false;
  custom.leases[1].idle_seconds = 60;
  custom.leases[5].phase = 'Draining';
  custom.leases[3].expired = true;
  await mockApi(page, { status: custom });
  await page.goto('/ui/#/leases');
  await expect(page.getByTestId('lease-row')).toHaveCount(6);
  await page.getByLabel('Filter by status').selectOption('abnormal');
  await expect(page.getByTestId('lease-row')).toHaveCount(2);
  await expect(page.getByTestId('lease-row').filter({ hasText: 'ci' })).toHaveCount(1);
  await expect(page.getByTestId('lease-row').filter({ hasText: 'ops' })).toHaveCount(1);
  await page.getByLabel('Filter by status').selectOption('expired');
  await expect(page.getByTestId('lease-row')).toHaveCount(1);
  await expect(page.getByTestId('lease-row')).toContainText('devbox');
});

test('P1-1 renew while paused fetches latest /status revision and aborts on preflight failure', async ({ page }) => {
  const mock = await mockApi(page);
  await page.goto('/ui/#/leases');
  await page.getByTestId('lease-row').first().waitFor();
  await enableAdmin(page);
  await page.getByRole('button', { name: 'Pause refresh', exact: true }).click();
  const getsAtPause = mock.statusGets;
  const product = mock.status.leases.find((l) => l.name === 'product')!;
  product.revision = 'rev-changed-by-other-client-99';
  await page.waitForTimeout(300);
  expect(mock.statusGets).toBe(getsAtPause);

  const row = page.getByTestId('lease-row').filter({ hasText: 'product' });
  await row.getByRole('button', { name: 'Renew idle timer' }).click();
  await expect(page.locator('.toast-region')).toContainText('Idle timer reset for product');
  const renews = mock.posts.filter((p) => p.path.endsWith('/renew'));
  expect(renews).toHaveLength(1);
  expect(renews[0].body.expected_revision).toBe('rev-changed-by-other-client-99');
  expect(mock.statusGets).toBeGreaterThan(getsAtPause + 1); // preflight GET plus post-write refetch

  // Next renewal with preflight /status failing must send ZERO writes.
  mock.failStatus = true;
  const devboxRow = page.getByTestId('lease-row').filter({ hasText: 'devbox' });
  await devboxRow.getByRole('button', { name: 'Renew idle timer' }).click();
  await expect(devboxRow).toContainText('Could not load the latest state');
  expect(mock.posts.filter((p) => p.body?.identity === 'devbox:55f02aa19b03')).toHaveLength(0);
  mock.failStatus = false;
});

test('P1-1 release submit refreshes changed target info in the open dialog and sends fresh revision', async ({ page }) => {
  const custom = makeStatus(Date.now());
  const mockRef = await mockApi(page, {
    status: custom,
    onPost: (path) => path.endsWith('/release') ? { status: 400, body: { error: { code: 'invalid_request', message: 'keep dialog open' } } } : undefined,
  });
  await page.goto('/ui/#/leases');
  await page.getByTestId('lease-row').first().waitFor();
  await enableAdmin(page);
  await page.getByRole('button', { name: 'Pause refresh', exact: true }).click();
  const row = page.getByTestId('lease-row').filter({ hasText: 'devbox' });
  await row.getByRole('button', { name: /More actions/ }).click();
  await page.getByRole('menuitem', { name: 'Release lease' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Full lease identifier').fill('devbox:55f02aa19b03');
  const strongs = await dialog.locator('.consequence-text strong').allInnerTexts();
  expect(strongs).toContain('deletes the dynamic instance');
  expect(strongs.some((s) => s.includes('will be lost'))).toBe(true);
  // Another actor opens 2 connections and bumps the revision while confirmation is open.
  const live = custom.leases.find((l) => l.name === 'devbox')!;
  live.refs = 2; live.revision = 'rev-release-fresh-42';
  await dialog.getByRole('button', { name: 'Release lease', exact: true }).click();
  await expect(dialog.locator('.info-banner')).toContainText('target changed before submission');
  await expect(dialog.locator('.object-summary')).toContainText('2');
  await expect(dialog.locator('.warning-callout')).toContainText('2 active SSH connection(s)');
  await expect(dialog.locator('.form-error')).toBeVisible();
  const releasePosts = mockRef.posts.filter((p) => p.path.endsWith('/release'));
  expect(releasePosts).toHaveLength(1);
  expect(releasePosts[0].body.expected_revision).toBe('rev-release-fresh-42');
});

test('P1-1 release network error refreshes status, warns persistently, and never replays POST', async ({ page }) => {
  const mock = await mockApi(page);
  let releaseCalls = 0;
  await page.route('**/api/v1/admin/leases/release', async (route) => {
    releaseCalls++;
    return route.abort('failed'); // network-level failure: outcome unknown
  });
  await page.goto('/ui/#/leases');
  await page.getByTestId('lease-row').first().waitFor();
  await enableAdmin(page);
  const row = page.getByTestId('lease-row').filter({ hasText: 'devbox' });
  await row.getByRole('button', { name: /More actions/ }).click();
  await page.getByRole('menuitem', { name: 'Release lease' }).click();
  const dialog = page.getByRole('dialog');
  const submit = dialog.getByRole('button', { name: 'Release lease', exact: true });
  await expect(submit).toBeDisabled();
  expect(await submit.evaluate((el) => getComputedStyle(el).cursor)).toBe('not-allowed');
  expect(await submit.evaluate((el) => getComputedStyle(el).opacity)).toBe('1');
  await dialog.getByLabel('Full lease identifier').fill('devbox:55f02aa19b03');
  await expect(submit).toBeEnabled();
  const disabledColor = 'rgb(228, 231, 236)';
  expect(await submit.evaluate((el) => getComputedStyle(el).backgroundColor)).not.toBe(disabledColor);
  const getsBefore = mock.statusGets;
  await submit.click();
  await expect(page.locator('.sticky-notice')).toContainText('Result unconfirmed');
  await expect(dialog).toBeHidden();
  expect(releaseCalls).toBe(1);
  expect(mock.statusGets).toBeGreaterThanOrEqual(getsBefore + 2); // preflight + post-failure refetch
  await page.waitForTimeout(2300);
  expect(releaseCalls).toBe(1); // never auto-replayed
});

test('P1-2 poll disconnect after 202 refetches status and closes modal without replay', async ({ page }) => {
  const mock = await mockApi(page);
  let releaseCalls = 0;
  let pollCalls = 0;
  let getsWhenPollFailed = 0;
  await page.route('**/api/v1/admin/leases/release', async (route) => {
    releaseCalls++;
    return route.fulfill({ status: 202, contentType: 'application/json', body: JSON.stringify({ operation_id: 'op-drop-net', status: 'queued', result: null, error: null }) });
  });
  await page.route('**/api/v1/admin/operations/op-drop-net', async (route) => {
    pollCalls++;
    getsWhenPollFailed = mock.statusGets;
    return route.abort('failed');
  });
  await page.goto('/ui/#/leases');
  await page.getByTestId('lease-row').first().waitFor();
  await enableAdmin(page);
  const row = page.getByTestId('lease-row').filter({ hasText: 'devbox' });
  await row.getByRole('button', { name: /More actions/ }).click();
  await page.getByRole('menuitem', { name: 'Release lease' }).click();
  const dialog = page.getByRole('dialog');
  await dialog.getByLabel('Full lease identifier').fill('devbox:55f02aa19b03');
  await dialog.getByRole('button', { name: 'Release lease', exact: true }).click();
  await expect(page.locator('.sticky-notice')).toContainText('Result unconfirmed', { timeout: 10000 });
  await expect(dialog).toBeHidden();
  expect(releaseCalls).toBe(1);
  expect(pollCalls).toBe(1);
  expect(mock.statusGets).toBeGreaterThan(getsWhenPollFailed);
  await page.waitForTimeout(2200);
  expect(releaseCalls).toBe(1);
});

test('capacity table headers align with row cells and selected lease row is highlighted', async ({ page }) => {
  await mockApi(page);
  await page.goto('/ui/#/overview');
  await page.getByRole('heading', { name: 'Overview', level: 1 }).waitFor();
  const positions = await page.evaluate(() => {
    const head = Array.from(document.querySelectorAll('.capacity-head > span')).slice(0, 5).map((el) => el.getBoundingClientRect().left);
    const row = Array.from(document.querySelectorAll('.capacity-row')).slice(0, 1)[0];
    const cells = Array.from(row.children).slice(0, 5).map((el) => el.getBoundingClientRect().left);
    return head.map((x, i) => Math.abs(x - cells[i]));
  });
  for (const diff of positions) expect(diff).toBeLessThanOrEqual(2);

  await page.goto('/ui/#/leases');
  await page.getByTestId('lease-row').first().waitFor();
  await page.getByTestId('lease-row').filter({ hasText: 'devbox' }).getByRole('button', { name: /View details/ }).click();
  await page.getByRole('dialog').waitFor();
  const selected = page.getByTestId('lease-row').filter({ hasText: 'devbox' });
  await expect(selected).toHaveAttribute('data-selected', 'true');
});
