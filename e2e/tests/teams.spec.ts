import { expect, request, test, type APIRequestContext } from '@playwright/test';
import {
  ADMIN_PASSWORD,
  ADMIN_USER,
  apiAs,
  baseURL,
  expectStreaming,
  login,
  REGISTRY_ID,
  sessionFrame,
  tempUser,
  totp,
  trackStreams,
  waitState,
  WORKSPACE,
} from './helpers';

/*
 * Phase 2 exit criteria in real browsers: sharing across two users with
 * revocation (and a guest link), second factors, an external app launching
 * and destroying sessions with an API key, and input-idle disconnect. Runs
 * after session.spec.ts, which installs the workspace.
 */
test.describe.configure({ mode: 'serial' });

let admin: APIRequestContext;
let workspaceId: string;
let groupId: string;
const cleanup: (() => Promise<unknown>)[] = [];

test.beforeAll(async () => {
  expect(ADMIN_PASSWORD, 'set WEBTOPUI_E2E_PASSWORD').not.toBe('');
  admin = await apiAs(ADMIN_USER, ADMIN_PASSWORD);
  const list = await (await admin.get('/api/v1/admin/workspaces')).json();
  const ws = list.find((w: { registry_id?: string; name: string }) => w.registry_id === REGISTRY_ID || w.name === WORKSPACE);
  expect(ws, `workspace ${WORKSPACE} installed (run session.spec.ts first)`).toBeTruthy();
  workspaceId = ws.id;
  // A team whose members may share with view and control, by user and by link.
  const res = await admin.post('/api/v1/admin/groups', {
    data: {
      name: `e2e-team-${Date.now().toString(36)}`,
      priority: 50,
      workspace_ids: [workspaceId],
      settings: { sharing: 'control', sharing_links: true, sharing_guest_links: true },
    },
  });
  expect(res.status(), await res.text()).toBe(201);
  groupId = (await res.json()).id;
});

test.afterAll(async () => {
  for (const fn of cleanup.reverse()) await fn().catch(() => undefined);
  await admin.delete(`/api/v1/admin/groups/${groupId}`);
  await admin.dispose();
});

test('an owner shares with a second user and a guest link, then revokes both', async ({ browser }) => {
  const alice = await tempUser(admin, 'e2e-alice', [groupId]);
  const bob = await tempUser(admin, 'e2e-bob', [groupId]);
  cleanup.push(() => admin.delete(`/api/v1/admin/users/${alice.id}`), () => admin.delete(`/api/v1/admin/users/${bob.id}`));

  // Alice launches from her dashboard and streams.
  const aliceCtx = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1400, height: 900 } });
  const page = await aliceCtx.newPage();
  await login(page, alice.username, alice.password);
  await page.locator(`[data-testid="catalog-item"][data-workspace-name="${WORKSPACE}"]`).getByTestId('launch').click();
  await page.waitForURL(/\/sessions\/[a-z2-7]{16}$/, { timeout: 5 * 60_000 });
  const id = new URL(page.url()).pathname.split('/').pop()!;
  cleanup.push(() => admin.delete(`/api/v1/admin/sessions/${id}`));
  await expectStreaming(page, '[data-testid="session-frame"]');

  // Share view-only with Bob by username.
  await page.getByTestId('session-view-share').click();
  const dialog = page.getByTestId('share-dialog');
  await dialog.getByTestId('share-username').fill(bob.username);
  await dialog.getByTestId('share-mode').selectOption('view');
  await dialog.getByTestId('share-create').click();
  await expect(dialog.getByTestId('share-row').filter({ hasText: bob.username })).toHaveAttribute('data-active', 'true');

  // Bob finds it under "Shared with me" and watches it, view-only.
  const bobCtx = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1280, height: 800 } });
  const bobPage = await bobCtx.newPage();
  const bobStreams = trackStreams(bobPage);
  await login(bobPage, bob.username, bob.password);
  const card = bobPage.locator(`[data-testid="shared-session-card"][data-session-id="${id}"]`);
  await expect(card).toHaveAttribute('data-state', 'ready');
  await card.getByTestId('shared-session-open').click();
  await bobPage.waitForURL(new RegExp(`/sessions/${id}$`));
  await expect(bobPage.getByTestId('session-view-only')).toBeVisible();
  await expect(bobPage.getByTestId('session-view-delete')).toHaveCount(0);
  await expectStreaming(bobPage, '[data-testid="session-frame"]');
  // The owner keeps streaming beside the viewer (Selkies sharing, not take-over).
  await expectStreaming(page, '[data-testid="session-frame"]');
  await bobPage.screenshot({ path: test.info().outputPath('shared-viewer.png') });
  // Bob reads it as a viewer but cannot stop, delete or re-share it.
  const bobApi = await apiAs(bob.username, bob.password);
  const seen = await (await bobApi.get(`/api/v1/sessions/${id}`)).json();
  expect(seen.access).toBe('viewer');
  expect(seen.can_share).toBe(false);
  // (management endpoints answer 404 to anyone who may not manage the session)
  expect((await bobApi.post(`/api/v1/sessions/${id}/stop`)).status()).toBe(404);
  expect((await bobApi.delete(`/api/v1/sessions/${id}`)).status()).toBe(404);
  expect((await bobApi.post(`/api/v1/sessions/${id}/shares`, { data: { mode: 'view', link: true } })).status()).toBe(404);

  // Revoking cuts Bob's open stream at once and removes his access.
  expect(bobStreams.open()).toBeGreaterThan(0);
  await dialog.getByTestId('share-row').filter({ hasText: bob.username }).getByTestId('share-revoke').click();
  await expect(dialog.getByTestId('share-row').filter({ hasText: bob.username })).toHaveAttribute('data-active', 'false');
  await expect.poll(() => bobStreams.open(), { timeout: 15_000 }).toBe(0);
  expect((await bobApi.get(`/api/v1/sessions/${id}`)).status()).toBe(404);
  expect((await bobApi.post(`/api/v1/sessions/${id}/connect`)).status()).toBe(404);
  await bobApi.dispose();
  await bobCtx.close();

  // A guest link with control, opened without an account.
  await dialog.getByTestId('share-tab-link').click();
  await dialog.getByTestId('share-label').fill('e2e guest');
  await dialog.getByTestId('share-require-login').uncheck();
  await dialog.getByTestId('share-mode').selectOption('control');
  await dialog.getByTestId('share-create').click();
  const url = (await dialog.getByTestId('share-link-url').textContent())!.trim();
  expect(url).toMatch(/\/share#/);

  const guestCtx = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1280, height: 800 } });
  const guest = await guestCtx.newPage();
  const guestStreams = trackStreams(guest);
  await guest.goto(url);
  await expect(guest.getByTestId('share-page')).toContainText(WORKSPACE);
  await expectStreaming(guest, '[data-testid="share-frame"]');

  await dialog.getByTestId('share-row').filter({ hasText: 'e2e guest' }).getByTestId('share-revoke').click();
  await expect.poll(() => guestStreams.open(), { timeout: 15_000 }).toBe(0);
  await guest.reload();
  await expect(guest.getByText('This link no longer works')).toBeVisible();
  await guestCtx.close();

  // The owner never lost the desktop, and the desktop's own audit events
  // (Selkies webhook) reached the session timeline.
  await expectStreaming(page, '[data-testid="session-frame"]');
  const aliceApi = page.request;
  await expect
    .poll(
      async () => {
        const events: { type: string; data: { role?: string } }[] = await (await aliceApi.get(`/api/v1/sessions/${id}/events`)).json();
        return [...new Set(events.filter((e) => e.type === 'desktop.session.connect').map((e) => e.data.role))].sort();
      },
      { timeout: 30_000 },
    )
    .toEqual(['controller', 'viewer']);
  const events: { type: string }[] = await (await aliceApi.get(`/api/v1/sessions/${id}/events`)).json();
  expect(events.map((e) => e.type)).toEqual(expect.arrayContaining(['share.created', 'share.revoked']));
  await aliceCtx.close();
});

test('a user enrols TOTP and a security key and signs in with each', async ({ browser }) => {
  const carol = await tempUser(admin, 'e2e-carol');
  cleanup.push(() => admin.delete(`/api/v1/admin/users/${carol.id}`));
  const ctx = await browser.newContext({ ignoreHTTPSErrors: true });
  const page = await ctx.newPage();
  // A platform authenticator that always verifies the user.
  const cdp = await ctx.newCDPSession(page);
  await cdp.send('WebAuthn.enable');
  await cdp.send('WebAuthn.addVirtualAuthenticator', {
    options: { protocol: 'ctap2', transport: 'internal', hasResidentKey: true, hasUserVerification: true, isUserVerified: true },
  });

  await login(page, carol.username, carol.password);
  await page.goto('/account/security');

  // TOTP: scan (read the secret), confirm a code, keep the recovery codes.
  await page.getByTestId('totp-setup-start').click();
  await expect(page.getByTestId('totp-qr')).toBeVisible();
  const secret = (await page.getByTestId('totp-secret').textContent())!.trim();
  await page.getByTestId('totp-code').fill(totp(secret));
  await page.getByTestId('totp-enable').click();
  const codesText = (await page.getByTestId('recovery-codes').textContent())!;
  const codes = codesText.match(/[a-z0-9]{4}-[a-z0-9]{4}-[a-z0-9]{4}/g)!;
  expect(codes.length).toBe(10);
  await page.getByTestId('recovery-codes-done').click();

  // Security key.
  await page.getByTestId('key-add').click();
  await page.getByTestId('key-name').fill('e2e key');
  await page.getByTestId('key-register').click();
  await expect(page.getByTestId('key-row')).toHaveCount(1);
  await expect(page.getByTestId('key-row')).toContainText('e2e key');

  const signIn = async () => {
    await ctx.clearCookies();
    await page.goto('/');
    await page.getByTestId('login-username').fill(carol.username);
    await page.getByTestId('login-password').fill(carol.password);
    await page.getByTestId('login-submit').click();
    await expect(page.getByTestId('mfa-step')).toBeVisible();
  };
  const signedIn = async () => {
    await expect(page.getByTestId('mfa-step')).toHaveCount(0);
    await expect(page.getByTestId('user-menu')).toBeVisible();
  };

  // 1. Password + authenticator code (a later time step: codes are single use).
  await signIn();
  await page.getByTestId('mfa-code').fill(totp(secret, Date.now() + 30_000));
  await page.getByTestId('mfa-submit').click();
  await signedIn();

  // 2. Password + security key.
  await signIn();
  await page.getByTestId('mfa-use-key').click();
  await signedIn();

  // 3. Password + recovery code, which then stops working.
  await signIn();
  await page.getByTestId('mfa-switch-method').click();
  await page.getByTestId('mfa-code').fill(codes[0]);
  await page.getByTestId('mfa-submit').click();
  await signedIn();
  await signIn();
  await page.getByTestId('mfa-switch-method').click();
  await page.getByTestId('mfa-code').fill(codes[0]);
  await page.getByTestId('mfa-submit').click();
  await expect(page.getByTestId('mfa-error')).toBeVisible();

  // A wrong password never reaches the second step.
  await ctx.clearCookies();
  await page.goto('/');
  await page.getByTestId('login-username').fill(carol.username);
  await page.getByTestId('login-password').fill('wrong-password-123');
  await page.getByTestId('login-submit').click();
  await expect(page.getByTestId('login-error')).toBeVisible();
  await expect(page.getByTestId('mfa-step')).toHaveCount(0);
  await ctx.close();
});

test('an external app launches, opens and destroys a session with an API key', async ({ page, browser }) => {
  const dave = await tempUser(admin, 'e2e-dave', [groupId]);
  cleanup.push(() => admin.delete(`/api/v1/admin/users/${dave.id}`));

  // The admin creates a key with the built-in "Session broker"-style role
  // that may launch for users (here: the Administrator role, the only system
  // role guaranteed to hold sessions.launch_for_user).
  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/api-keys');
  await page.getByTestId('api-key-create').click();
  const keyName = `e2e-lms-${Date.now().toString(36)}`;
  await page.getByTestId('api-key-name').fill(keyName);
  const roles: { id: string; name: string; permissions: string[] }[] = await (await admin.get('/api/v1/admin/roles')).json();
  const role = roles.find((r) => r.permissions.includes('*'))!;
  await page.getByTestId('api-key-role').selectOption(role.id);
  await page.getByTestId('api-key-submit').click();
  const key = (await page.getByTestId('api-key-secret').textContent())!.trim();
  expect(key).toMatch(/^wtui_/);
  await page.getByTestId('api-key-done').click();
  const row = page.locator(`[data-testid="row"][data-name="${keyName}"]`);
  await expect(row).toBeVisible();

  // The "external app": no cookies, only the bearer key.
  const app = await request.newContext({
    baseURL: baseURL(),
    ignoreHTTPSErrors: true,
    extraHTTPHeaders: { Authorization: `Bearer ${key}` },
  });
  const launched = await app.post('/api/v1/sessions', {
    data: { workspace_id: workspaceId, user_id: dave.id, policy_overrides: { session_time_limit: 1800 } },
  });
  expect(launched.status(), await launched.text()).toBe(202);
  const sess = await launched.json();
  cleanup.push(() => admin.delete(`/api/v1/admin/sessions/${sess.id}`));
  expect(sess.user_id).toBe(dave.id);
  await waitState(app, sess.id, 'ready');

  // The app hands a one-time connect link to the user's browser.
  const connect = await app.post(`/api/v1/sessions/${sess.id}/connect`);
  expect(connect.status(), await connect.text()).toBe(200);
  const { url } = await connect.json();
  const ctx = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1280, height: 800 } });
  const desk = await ctx.newPage();
  await desk.goto(url);
  await desk.waitForURL((u) => u.hostname.startsWith(`${sess.id}.`));
  await expectStreaming(desk, 'body');
  await ctx.close();

  // Dave sees the session on his dashboard.
  const daveApi = await apiAs(dave.username, dave.password);
  const mine: { id: string; time_limit_seconds?: number }[] = await (await daveApi.get('/api/v1/sessions')).json();
  expect(mine.map((s) => s.id)).toContain(sess.id);

  // The app destroys it.
  expect((await app.delete(`/api/v1/sessions/${sess.id}`)).status()).toBe(202);
  await waitState(app, sess.id, 'terminated', 60_000);
  const mineAfter: { id: string }[] = await (await daveApi.get('/api/v1/sessions')).json();
  expect(mineAfter.map((s) => s.id)).not.toContain(sess.id);
  await daveApi.dispose();

  // A revoked key stops working.
  await row.getByTestId('api-key-revoke').click();
  await page.getByTestId('confirm-delete').click();
  await expect(row).toHaveAttribute('data-revoked', 'true');
  expect((await app.get('/api/v1/sessions', { params: { user_id: dave.id } })).status()).toBe(401);
  await app.dispose();
});

test('a browser with no input is disconnected after the idle timeout', async ({ page }) => {
  test.setTimeout(8 * 60_000);
  const erin = await tempUser(admin, 'e2e-erin', [groupId]);
  cleanup.push(() => admin.delete(`/api/v1/admin/users/${erin.id}`));
  const launched = await admin.post('/api/v1/sessions', {
    data: { workspace_id: workspaceId, user_id: erin.id, policy_overrides: { idle_disconnect: 60 } },
  });
  expect(launched.status(), await launched.text()).toBe(202);
  const id = (await launched.json()).id;
  cleanup.push(() => admin.delete(`/api/v1/admin/sessions/${id}`));
  await waitState(admin, id, 'ready');

  const streams = trackStreams(page);
  await login(page, erin.username, erin.password);
  await page.goto(`/sessions/${id}`);
  await expectStreaming(page, '[data-testid="session-frame"]');
  const frame = await sessionFrame(page);
  expect(frame.url()).toContain(id);

  // Nobody touches the keyboard or mouse: within a minute (plus the reaper's
  // interval) the stream is cut and the event recorded. Video keeps flowing
  // until then, so this is input-idle, not connection-idle.
  await expect.poll(() => streams.open(), { timeout: 3 * 60_000, intervals: [5_000] }).toBe(0);
  const events: { type: string }[] = await (await admin.get(`/api/v1/admin/sessions/${id}`).then((r) => r.json())).events;
  expect(events.map((e) => e.type)).toContain('idle_disconnect');
  // The session keeps running, and reopening it reconnects with a fresh link.
  await waitState(admin, id, 'ready', 10_000);
  await page.reload();
  await expectStreaming(page, '[data-testid="session-frame"]');
});
