import { expect, test } from '@playwright/test';
import {
  ADMIN_PASSWORD,
  ADMIN_USER,
  apiAs,
  baseURL,
  expectStreaming,
  login,
  REGISTRY_ID,
  sessionFrame,
  WORKSPACE,
} from './helpers';

/*
 * Phase 1 exit criterion: login → launch → stream → policy lock visible →
 * delete, plus resume from another device and per-user isolation.
 */
test.describe.configure({ mode: 'serial' });

test.beforeAll(async () => {
  expect(ADMIN_PASSWORD, 'set WEBTOPUI_E2E_PASSWORD').not.toBe('');
  // Start below the per-user session limit.
  const api = await apiAs(ADMIN_USER, ADMIN_PASSWORD);
  for (const s of await (await api.get('/api/v1/sessions')).json()) {
    await api.delete(`/api/v1/sessions/${s.id}`);
  }
  await api.dispose();
});

test('admin installs a workspace and blocks copying out of it', async ({ page }) => {
  await login(page, ADMIN_USER, ADMIN_PASSWORD);

  await page.goto('/admin/workspaces/registry');
  const entry = page.getByTestId('registry-item').filter({ hasText: WORKSPACE }).first();
  await expect(entry).toBeVisible();
  if ((await entry.getByTestId('registry-installed').count()) === 0) {
    await entry.getByTestId('registry-install').click();
  }

  await page.goto('/admin/workspaces');
  const row = page.getByTestId('row').filter({ hasText: WORKSPACE }).first();
  await expect(row).toContainText('Ready', { timeout: 15 * 60_000 }); // first pull can be slow

  await row.getByTestId('workspace-edit').click();
  const set = page.getByTestId('policy-set-clipboard_down');
  if (!(await set.isChecked())) await set.check();
  const value = page.getByTestId('policy-value-clipboard_down');
  if ((await value.getAttribute('aria-checked')) === 'true') await value.click();
  await expect(value).toHaveAttribute('aria-checked', 'false');
  await page.getByTestId('save').click();
  await expect(page.getByTestId('toast-success')).toContainText('saved');

  const api = await apiAs(ADMIN_USER, ADMIN_PASSWORD);
  const list = await (await api.get('/api/v1/admin/workspaces')).json();
  const ws = list.find((w: { registry_id?: string; name: string }) => w.registry_id === REGISTRY_ID || w.name === WORKSPACE);
  expect(ws.settings.clipboard_down).toBe(false);
  await api.dispose();
});

test('user launches, streams, sees the lock, resumes elsewhere and deletes', async ({ page, browser }) => {
  await login(page, ADMIN_USER, ADMIN_PASSWORD);

  // Launch from the dashboard; the launcher opens the embedded view when ready.
  await page.locator(`[data-testid="catalog-item"][data-workspace-name="${WORKSPACE}"]`).getByTestId('launch').click();
  await expect(page.getByTestId('launch-progress')).toBeVisible();
  await page.waitForURL(/\/sessions\/[a-z2-7]{16}$/, { timeout: 5 * 60_000 });
  const id = new URL(page.url()).pathname.split('/').pop()!;

  // The desktop is served from the session's own origin and is streaming.
  const frame = await sessionFrame(page);
  await expect.poll(() => new URL(frame.url()).hostname).toBe(`${id}.${new URL(baseURL()).hostname}`);
  await expectStreaming(page, '[data-testid="session-frame"]');

  // The browser's language and time zone were passed to the session.
  const api = await apiAs(ADMIN_USER, ADMIN_PASSWORD);
  const sess = await (await api.get(`/api/v1/sessions/${id}`)).json();
  expect(sess.state).toBe('ready');
  expect(sess.language).toBe('fr_FR.UTF-8');
  expect(sess.timezone).toBe('Pacific/Auckland');

  // Policy lock visible: in the Selkies toolbar's clipboard panel the user can
  // still send to the session, but "receive from session" is gone entirely.
  await frame.locator('.toggle-handle').click();
  await frame.locator('button.sidebar-section-header[aria-controls="clipboard-content"]').click();
  await expect(frame.locator('#clipboardUpToggle')).toHaveAttribute('aria-checked', 'true');
  await expect(frame.locator('#clipboardDownToggle')).toHaveCount(0);
  await page.screenshot({ path: test.info().outputPath('policy-lock.png') });

  // Resume from another device: a fresh browser context opens it in a tab.
  const other = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1280, height: 800 } });
  const otherPage = await other.newPage();
  await login(otherPage, ADMIN_USER, ADMIN_PASSWORD);
  const card = otherPage.locator(`[data-testid="session-card"][data-session-id="${id}"]`);
  await expect(card).toHaveAttribute('data-state', 'ready');
  const [tab] = await Promise.all([other.waitForEvent('page'), card.getByTestId('session-open-tab').click()]);
  await tab.waitForURL((u) => u.hostname === `${id}.${new URL(baseURL()).hostname}` && u.pathname === '/');
  await expectStreaming(tab, 'body');
  // Since v0.2 (secure mode, ADR 0014) the second device joins beside the
  // first instead of taking the stream from it: both keep streaming.
  await expect(frame.getByText(/new primary client connected/i)).toHaveCount(0);
  await expectStreaming(page, '[data-testid="session-frame"]');
  await other.close();

  // Delete from the embedded view.
  await page.getByTestId('session-view-delete').click();
  await page.getByTestId('confirm-delete').click();
  await page.waitForURL((u) => u.pathname === '/');
  // Ended sessions leave the user's list; reading one says why it ended.
  await expect
    .poll(async () => (await (await api.get(`/api/v1/sessions/${id}`)).json()).state, { timeout: 60_000 })
    .toBe('terminated');
  expect((await (await api.get(`/api/v1/sessions/${id}`)).json()).end_reason).toBeTruthy();
  expect((await (await api.get('/api/v1/sessions')).json()).map((s: { id: string }) => s.id)).not.toContain(id);
  await expect(page.locator(`[data-testid="session-card"][data-session-id="${id}"]`)).toHaveCount(0);

  // The session origin no longer serves anything.
  const gone = await page.request.get(`${new URL(baseURL()).protocol}//${id}.${new URL(baseURL()).host}/`, {
    maxRedirects: 0,
  });
  expect(gone.status()).toBeGreaterThanOrEqual(400);
  await api.dispose();
});

test("another user cannot open someone else's session", async ({ browser }) => {
  const admin = await apiAs(ADMIN_USER, ADMIN_PASSWORD);
  const username = `e2e-${Date.now().toString(36)}`;
  const password = 'E2e-Passw0rd-long!';
  const created = await admin.post('/api/v1/admin/users', {
    data: { username, password, role: 'user', must_change_password: false },
  });
  expect(created.status(), await created.text()).toBe(201);
  const user = await created.json();

  const catalog = await (await admin.get('/api/v1/catalog')).json();
  const ws = catalog.find((c: { name: string }) => c.name === WORKSPACE);
  const launched = await admin.post('/api/v1/sessions', { data: { workspace_id: ws.id } });
  expect(launched.status(), await launched.text()).toBe(202);
  const sess = await launched.json();

  try {
    await expect
      .poll(async () => (await (await admin.get(`/api/v1/sessions/${sess.id}`)).json()).state, { timeout: 3 * 60_000 })
      .toBe('ready');
    const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
    const page = await ctx.newPage();
    await login(page, username, password);
    // Not listed, not readable, not connectable through the API…
    const mine = await (await page.request.get('/api/v1/sessions')).json();
    expect(mine.map((s: { id: string }) => s.id)).not.toContain(sess.id);
    expect((await page.request.get(`/api/v1/sessions/${sess.id}`)).status()).toBe(404);
    // …and the session origin refuses a browser without that user's ticket.
    const direct = await page.goto(`${new URL(baseURL()).protocol}//${sess.id}.${new URL(baseURL()).host}/`);
    expect(direct?.status()).toBe(401);
    await ctx.close();
  } finally {
    await admin.delete(`/api/v1/sessions/${sess.id}`);
    await admin.delete(`/api/v1/admin/users/${user.id}`);
    await admin.dispose();
  }
});

test('a persistent profile is never used by two sessions at once', async ({ page }) => {
  const admin = await apiAs(ADMIN_USER, ADMIN_PASSWORD);
  const list = await (await admin.get('/api/v1/admin/workspaces')).json();
  const ws = list.find((w: { registry_id?: string; name: string }) => w.registry_id === REGISTRY_ID || w.name === WORKSPACE);
  const hadProfile = ws.profile_mode === 'enforced';
  const oldMode: string = ws.profile_mode;
  let sessionId: string | undefined;
  try {
    if (!hadProfile) {
      const res = await admin.patch(`/api/v1/admin/workspaces/${ws.id}`, { data: { profile_mode: 'enforced' } });
      expect(res.status(), await res.text()).toBe(200);
    }
    // Earlier tests' sessions may still be shutting down with the profile mounted.
    await expect
      .poll(async () => (await (await admin.get('/api/v1/sessions')).json()).length, { timeout: 2 * 60_000 })
      .toBe(0);

    const first = await admin.post('/api/v1/sessions', { data: { workspace_id: ws.id } });
    expect(first.status(), await first.text()).toBe(202);
    sessionId = (await first.json()).id;
    const second = await admin.post('/api/v1/sessions', { data: { workspace_id: ws.id } });
    expect(second.status()).toBe(409);
    expect(await second.json()).toMatchObject({ code: 'profile_in_use', session_id: sessionId });

    // Wait until the session's network exists: this browser runs on the Docker
    // host, and Chromium aborts page loads with ERR_NETWORK_CHANGED while
    // Docker adds an interface.
    await expect
      .poll(async () => (await (await admin.get(`/api/v1/sessions/${sessionId}`)).json()).state, {
        timeout: 3 * 60_000,
      })
      .toBe('ready');

    // The dashboard offers to resume the running session instead.
    await login(page, ADMIN_USER, ADMIN_PASSWORD);
    await page.getByTestId('catalog-item').filter({ hasText: WORKSPACE }).first().getByTestId('launch').click();
    await page.getByTestId('launch-resume').click();
    await expect(page).toHaveURL(new RegExp(`/sessions/${sessionId}$`));
  } finally {
    if (sessionId) await admin.delete(`/api/v1/sessions/${sessionId}`);
    if (!hadProfile) await admin.patch(`/api/v1/admin/workspaces/${ws.id}`, { data: { profile_mode: oldMode } });
    await admin.dispose();
  }
});
