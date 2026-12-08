import { expect, test, type BrowserContext, type Page } from '@playwright/test';
import { ADMIN_PASSWORD, ADMIN_USER, apiAs, expectStreaming, login, WORKSPACE } from './helpers';

/*
 * Phase 1 exit criterion: ten concurrent sessions on a reference host.
 * Opt-in (heavy): WEBTOPUI_E2E_LOAD=10 npx playwright test load
 * scripts/load-test.sh runs it and samples `docker stats` meanwhile.
 *
 * One user per session (a workspace with a persistent profile allows one
 * session per user), all launched at once, opened as live streams in their
 * own pages, held for WEBTOPUI_E2E_LOAD_HOLD seconds, re-checked, then
 * deleted.
 */
const N = Number(process.env.WEBTOPUI_E2E_LOAD ?? 0);
const HOLD_S = Number(process.env.WEBTOPUI_E2E_LOAD_HOLD ?? 120);

test.skip(!N, 'set WEBTOPUI_E2E_LOAD=<sessions> to run the load test');

interface Launched {
  id: string;
  user: string;
  ctx: BrowserContext;
  csrf: string;
  readyMs?: number;
  page?: Page;
}

test(`${N} concurrent sessions stay up and streaming`, async ({ browser }) => {
  test.setTimeout((20 + HOLD_S / 60) * 60_000);
  const admin = await apiAs(ADMIN_USER, ADMIN_PASSWORD);
  const run = Date.now().toString(36);
  const password = 'Load-Test-Passw0rd!';
  const users: { id: string; username: string }[] = [];
  const sessions: Launched[] = [];

  try {
    const catalog = await (await admin.get('/api/v1/catalog')).json();
    const ws = catalog.find((c: { name: string }) => c.name === WORKSPACE);
    expect(ws, `workspace ${WORKSPACE} installed`).toBeTruthy();

    for (let i = 0; i < N; i++) {
      const res = await admin.post('/api/v1/admin/users', {
        data: { username: `load-${run}-${i}`, password, role: 'user', must_change_password: false },
      });
      expect(res.status(), await res.text()).toBe(201);
      users.push(await res.json());
    }

    // Every user signs in with a real browser context.
    const contexts = await Promise.all(
      users.map(async (u) => {
        const ctx = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1280, height: 720 } });
        const page = await ctx.newPage();
        await login(page, u.username, password);
        const me = await (await page.request.get('/api/v1/auth/me')).json();
        await page.close();
        return { user: u.username, ctx, csrf: me.csrf_token as string };
      }),
    );

    // Launch all sessions at once.
    const t0 = Date.now();
    const launches = contexts;
    await Promise.all(
      launches.map(async (c) => {
        const res = await c.ctx.request.post('/api/v1/sessions', {
          data: { workspace_id: ws.id, language: 'en-US', timezone: 'UTC' },
          headers: { 'X-CSRF-Token': c.csrf },
        });
        expect(res.status(), await res.text()).toBe(202);
        sessions.push({ id: (await res.json()).id, ...c });
      }),
    );

    await Promise.all(
      sessions.map(async (s) => {
        await expect
          .poll(async () => (await (await s.ctx.request.get(`/api/v1/sessions/${s.id}`)).json()).state, {
            timeout: 10 * 60_000,
            intervals: [1_000],
          })
          .toBe('ready');
        s.readyMs = Date.now() - t0;
      }),
    );

    // Open every desktop as a live stream.
    await Promise.all(
      sessions.map(async (s) => {
        const res = await s.ctx.request.post(`/api/v1/sessions/${s.id}/connect`, {
          headers: { 'X-CSRF-Token': s.csrf },
        });
        expect(res.status(), await res.text()).toBe(200);
        s.page = await s.ctx.newPage();
        await s.page.goto((await res.json()).url);
        await expectStreaming(s.page, 'body');
      }),
    );
    const ready = sessions.map((s) => s.readyMs!).sort((a, b) => a - b);
    console.log(
      `[load] ${N} sessions ready: p50 ${(ready[Math.floor(N / 2)] / 1000).toFixed(1)}s, ` +
        `max ${(ready[N - 1] / 1000).toFixed(1)}s after a simultaneous launch`,
    );

    console.log(`[load] holding ${N} live streams for ${HOLD_S}s`);
    await new Promise((r) => setTimeout(r, HOLD_S * 1000));

    // Still ready, each with its stream connection, and still drawing.
    const live = await (await admin.get('/api/v1/admin/sessions')).json();
    for (const s of sessions) {
      const row = live.find((x: { id: string }) => x.id === s.id);
      expect(row?.state, `session ${s.id}`).toBe('ready');
      expect(row?.connections, `session ${s.id} connections`).toBeGreaterThanOrEqual(1);
    }
    await Promise.all(sessions.map((s) => expectStreaming(s.page!, 'body')));
    console.log(`[load] all ${N} sessions still ready and streaming after ${HOLD_S}s`);
  } finally {
    await Promise.all(sessions.map((s) => admin.delete(`/api/v1/admin/sessions/${s.id}`)));
    // Users can only be deleted once their sessions are gone.
    const ours = new Set(sessions.map((s) => s.id));
    await expect
      .poll(
        async () =>
          (await (await admin.get('/api/v1/admin/sessions')).json()).filter((x: { id: string }) => ours.has(x.id))
            .length,
        { timeout: 120_000 },
      )
      .toBe(0);
    for (const u of users) await admin.delete(`/api/v1/admin/users/${u.id}`);
    await Promise.all(sessions.map((s) => s.ctx.close().catch(() => {})));
    await admin.dispose();
  }
});
