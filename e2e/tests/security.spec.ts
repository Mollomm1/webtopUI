import { expect, test, type APIRequestContext } from '@playwright/test';
import { ADMIN_PASSWORD, ADMIN_USER, apiAs, login } from './helpers';

/*
 * Phase 3 admin console: web filter policies (with the URL tester and a group
 * applying one), custom web categories, egress gateways, log forwarding sinks,
 * recordings and reports. These run without a desktop session. The Phase 3
 * exit criteria need browser traffic, a VPN server and recordings; they were
 * checked by hand (docs/testing.md).
 */
test.describe.configure({ mode: 'serial' });

let admin: APIRequestContext;
const suffix = Date.now().toString(36);
const cleanup: (() => Promise<unknown>)[] = [];

test.beforeAll(async () => {
  expect(ADMIN_PASSWORD, 'set WEBTOPUI_E2E_PASSWORD').not.toBe('');
  admin = await apiAs(ADMIN_USER, ADMIN_PASSWORD);
});

test.afterAll(async () => {
  for (const fn of cleanup.reverse()) await fn().catch(() => undefined);
  await admin.dispose();
});

test('an admin builds a deny-by-default web filter, tests URLs and applies it to a group', async ({ page }) => {
  const category = `e2e-cat-${suffix}`;
  const filterName = `e2e-filter-${suffix}`;
  await login(page, ADMIN_USER, ADMIN_PASSWORD);

  // A custom category, created in the Categories tab.
  await page.goto('/admin/network/categories');
  await page.getByTestId('category-create').click();
  await page.getByTestId('category-name').fill(category);
  await page.getByTestId('category-label').fill('E2E category');
  await page.getByTestId('category-domains-input').fill('categorized.example\nalso-categorized.example');
  await page.getByTestId('category-save').click();
  const catRow = page.getByTestId('row').and(page.locator(`[data-name="${category}"]`));
  await expect(catRow).toContainText('2');
  cleanup.push(() => admin.delete(`/api/v1/admin/web-categories/${category}`));

  // The filter: allow one domain, block one, block the category.
  await page.goto('/admin/network/web-filters');
  await page.getByTestId('web-filter-create').click();
  await page.getByTestId('wf-name').fill(filterName);
  await page.getByTestId('wf-allow').fill('allowed.example');
  await page.getByTestId('wf-deny').fill('denied.example');
  await page.getByTestId('wf-categories').locator(`input[data-value="${category}"]`).check();
  await page.getByTestId('save').click();
  await expect(page).toHaveURL(/\/admin\/network\/web-filters\/[0-9a-f-]{36}$/);
  const filterId = page.url().split('/').pop()!;
  cleanup.push(() => admin.delete(`/api/v1/admin/web-filters/${filterId}`));

  const tryUrl = async (url: string, action: 'allow' | 'deny') => {
    await page.getByTestId('wf-test-url').fill(url);
    await page.getByTestId('wf-test-run').click();
    await expect(page.getByTestId('wf-test-result')).toHaveAttribute('data-action', action);
  };
  await tryUrl('https://www.allowed.example/page', 'allow');
  await tryUrl('https://denied.example/', 'deny');
  await tryUrl('http://sub.categorized.example/x', 'deny');
  await tryUrl('unlisted.example', 'allow');

  // Deny by default: unlisted domains are blocked, allowed ones still open.
  await page.getByTestId('wf-default-action').selectOption('deny');
  await page.getByTestId('save').click();
  await expect(page.getByTestId('toast-success')).toBeVisible();
  await tryUrl('unlisted.example', 'deny');
  await tryUrl('allowed.example', 'allow');

  // A group applies it through the Web filter setting.
  const res = await admin.post('/api/v1/admin/groups', { data: { name: `e2e-filtered-${suffix}`, priority: 10 } });
  expect(res.status(), await res.text()).toBe(201);
  const groupId = (await res.json()).id as string;
  cleanup.push(() => admin.delete(`/api/v1/admin/groups/${groupId}`));
  await page.goto(`/admin/groups/${groupId}`);
  await page.getByTestId('policy-set-web_filter').check();
  await page.getByTestId('policy-value-web_filter').selectOption(filterId);
  await page.getByTestId('save').click();
  await expect
    .poll(async () => (await (await admin.get(`/api/v1/admin/groups/${groupId}`)).json()).settings?.web_filter)
    .toBe(filterId);

  // In use: deleting the filter is refused with an explanation.
  await page.goto('/admin/network/web-filters');
  await page.getByTestId('row').and(page.locator(`[data-id="${filterId}"]`)).getByTestId('web-filter-delete').click();
  await page.getByTestId('confirm-delete').click();
  await expect(page.getByRole('dialog').getByRole('alert')).toBeVisible();
});

test('an admin adds a proxy egress gateway, checks it and deletes it', async ({ page }) => {
  const name = `e2e-proxy-${suffix}`;
  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/network/gateways');
  await page.getByTestId('gateway-create').click();
  await page.getByTestId('gw-kind').selectOption('proxy');
  await page.getByTestId('gw-name').fill(name);
  // Nothing listens there: the check reports the gateway as not healthy.
  await page.getByTestId('gw-proxy-url').fill('socks5://127.0.0.1:9');
  await page.getByTestId('gw-proxy-password').fill('secret');
  await page.getByTestId('save').click();
  await expect(page).toHaveURL(/\/admin\/network\/gateways\/[0-9a-f-]{36}$/);
  const id = page.url().split('/').pop()!;
  cleanup.push(() => admin.delete(`/api/v1/admin/egress-gateways/${id}`));
  await expect(page.getByTestId('gw-proxy-password')).toHaveAttribute('placeholder', 'Unchanged');

  await page.goto('/admin/network/gateways');
  const row = page.getByTestId('row').and(page.locator(`[data-id="${id}"]`));
  await row.getByTestId('gateway-check').click();
  await expect(page.getByTestId('toast-error')).toContainText(name);
  await expect(row).toHaveAttribute('data-status', /^(unhealthy|error)$/);
  await row.getByTestId('gateway-delete').click();
  await page.getByTestId('confirm-delete').click();
  await expect(row).toHaveCount(0);
});

test('an admin adds a log forwarding sink and removes it', async ({ page }) => {
  const name = `e2e-sink-${suffix}`;
  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/log-forwarding');
  await page.getByTestId('sink-create').click();
  await page.getByTestId('sink-name').fill(name);
  await page.getByTestId('sink-kind').selectOption('http');
  await page.getByTestId('sink-url').fill('https://127.0.0.1:9/events');
  await page.getByTestId('sink-auth').selectOption('hmac');
  await page.getByTestId('sink-secret').fill('e2e-hmac-key');
  await page.getByTestId('sink-save').click();
  const row = page.getByTestId('row').and(page.locator(`[data-name="${name}"]`));
  await expect(row).toBeVisible();
  const id = (await row.getAttribute('data-id'))!;
  cleanup.push(() => admin.delete(`/api/v1/admin/siem-sinks/${id}`));

  // Nothing listens there: the test event is reported as failed.
  await row.getByTestId('sink-test').click();
  await expect(page.getByTestId('toast-error')).toContainText(name);

  await row.getByTestId('sink-delete').click();
  await page.getByTestId('confirm-delete').click();
  await expect(row).toHaveCount(0);
});

test('reports show usage and concurrency and export CSV', async ({ page }) => {
  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/reports');
  await expect(page.getByTestId('usage-table')).toBeVisible();
  await page.getByTestId('usage-group-by').selectOption('workspace');
  const csv = await page.getByTestId('usage-csv').getAttribute('href');
  expect(csv).toContain('format=csv');
  const res = await page.request.get(csv!);
  expect(res.status()).toBe(200);
  expect(res.headers()['content-type']).toContain('text/csv');

  await page.getByTestId('tab-concurrency').click();
  await expect(page.getByTestId('concurrency-peak')).toBeVisible();
  await expect(page.getByTestId('concurrency-chart')).toBeVisible();
});

test('recordings and their storage settings open', async ({ page }) => {
  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/recordings');
  await expect(page.getByTestId('nav-admin-recordings')).toHaveAttribute('aria-current', 'page');
  await expect(page.getByTestId('recording-row').or(page.getByText('No recordings yet.')).first()).toBeVisible();
  await page.getByTestId('recordings-tab-storage').click();
  await expect(page.getByTestId('rs-backend')).toBeVisible();
  // Local storage always passes the write/read/delete test.
  if ((await page.getByTestId('rs-backend').inputValue()) === 'local') {
    await page.getByTestId('rs-test').click();
    await expect(page.getByTestId('rs-test-result')).toHaveAttribute('data-ok', 'true');
  }
});
