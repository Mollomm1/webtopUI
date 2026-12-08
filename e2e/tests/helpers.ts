import { createHmac } from 'node:crypto';
import { expect, request, type APIRequestContext, type Frame, type Page } from '@playwright/test';

export const ADMIN_USER = process.env.WEBTOPUI_E2E_USER ?? 'admin';
export const ADMIN_PASSWORD = process.env.WEBTOPUI_E2E_PASSWORD ?? '';
export const WORKSPACE = process.env.WEBTOPUI_E2E_WORKSPACE ?? 'Ubuntu XFCE';
export const REGISTRY_ID = process.env.WEBTOPUI_E2E_REGISTRY_ID ?? 'webtop-ubuntu-xfce';

export function baseURL(): string {
  return process.env.WEBTOPUI_E2E_URL ?? 'https://webtop.localhost:8443';
}

/** Signs in through the login form shown by the SPA. */
export async function login(page: Page, username: string, password: string): Promise<void> {
  await page.goto('/');
  await page.getByTestId('login-username').fill(username);
  await page.getByTestId('login-password').fill(password);
  await page.getByTestId('login-submit').click();
  await expect(page.getByTestId('login-username')).toHaveCount(0);
}

/** An API client signed in as `username`, sending the CSRF token on writes. */
export async function apiAs(username: string, password: string): Promise<APIRequestContext> {
  const anon = await request.newContext({ baseURL: baseURL(), ignoreHTTPSErrors: true });
  const res = await anon.post('/api/v1/auth/login', { data: { username, password } });
  expect(res.status(), await res.text()).toBe(200);
  const me = await res.json();
  const state = await anon.storageState();
  await anon.dispose();
  return request.newContext({
    baseURL: baseURL(),
    ignoreHTTPSErrors: true,
    storageState: state,
    extraHTTPHeaders: { 'X-CSRF-Token': me.csrf_token },
  });
}

/** The Selkies frame inside the embedded session view. */
export async function sessionFrame(page: Page): Promise<Frame> {
  const handle = await page.getByTestId('session-frame').elementHandle();
  const frame = await handle!.contentFrame();
  expect(frame).not.toBeNull();
  return frame!;
}

/**
 * Waits until the desktop is actually being drawn: the Selkies video canvas is
 * on screen and a screenshot of it is not a blank, single-color image (a
 * blank 1400×860 PNG compresses to a few kB; a desktop is far larger).
 */
export async function expectStreaming(target: Page, selector: string): Promise<void> {
  await expect
    .poll(
      async () => {
        const shot = await target.locator(selector).screenshot().catch(() => Buffer.alloc(0));
        return shot.length;
      },
      { timeout: 90_000, intervals: [2_000] },
    )
    .toBeGreaterThan(60_000);
}

/** RFC 6238 code (SHA-1, 6 digits, 30 s) for a base32 secret at `at` ms. */
export function totp(secret: string, at = Date.now()): string {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567';
  let bits = '';
  for (const c of secret.replace(/=+$/, '').toUpperCase()) bits += alphabet.indexOf(c).toString(2).padStart(5, '0');
  const key = Buffer.from(bits.match(/.{8}/g)!.map((b) => parseInt(b, 2)));
  const counter = Buffer.alloc(8);
  counter.writeBigUInt64BE(BigInt(Math.floor(at / 1000 / 30)));
  const mac = createHmac('sha1', key).update(counter).digest();
  const off = mac[mac.length - 1] & 15;
  return String((mac.readUInt32BE(off) & 0x7fffffff) % 1_000_000).padStart(6, '0');
}

/** Creates a user (removed by the returned cleanup), optionally in groups. */
export async function tempUser(
  admin: APIRequestContext,
  prefix: string,
  groupIds: string[] = [],
): Promise<{ id: string; username: string; password: string }> {
  const username = `${prefix}-${Date.now().toString(36)}`;
  const password = 'E2e-Passw0rd-long!';
  const res = await admin.post('/api/v1/admin/users', {
    data: { username, password, role: 'user', must_change_password: false, group_ids: groupIds },
  });
  expect(res.status(), await res.text()).toBe(201);
  return { id: (await res.json()).id, username, password };
}

/** Records the Selkies stream WebSockets a page (or its frames) opens. */
export function trackStreams(page: Page): { open: () => number; closed: () => number } {
  const sockets: { closed: boolean }[] = [];
  page.on('websocket', (ws) => {
    if (!ws.url().includes('/websockets')) return;
    const s = { closed: false };
    sockets.push(s);
    ws.on('close', () => (s.closed = true));
  });
  return { open: () => sockets.filter((s) => !s.closed).length, closed: () => sockets.filter((s) => s.closed).length };
}

/** Waits until a session reaches `state` (through any API context that can read it). */
export async function waitState(api: APIRequestContext, id: string, state: string, timeout = 3 * 60_000): Promise<void> {
  await expect
    .poll(async () => (await (await api.get(`/api/v1/sessions/${id}`)).json()).state, { timeout })
    .toBe(state);
}
