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
