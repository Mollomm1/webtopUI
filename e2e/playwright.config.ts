import { defineConfig, devices } from '@playwright/test';

/*
 * End-to-end tests against a running webtopUI stack (see README.md).
 *
 *   WEBTOPUI_E2E_URL       dashboard URL   (default https://webtop.localhost:8443)
 *   WEBTOPUI_E2E_USER      admin username  (default admin)
 *   WEBTOPUI_E2E_PASSWORD  admin password  (required)
 *
 * *.localhost resolves to 127.0.0.1 in Chromium, so per-session subdomains
 * work without DNS setup.
 */
export default defineConfig({
  testDir: './tests',
  timeout: 6 * 60_000,
  expect: { timeout: 30_000 },
  fullyParallel: false,
  workers: 1,
  retries: 0,
  reporter: [['list'], ['html', { open: 'never' }]],
  use: {
    ...devices['Desktop Chrome'],
    baseURL: process.env.WEBTOPUI_E2E_URL ?? 'https://webtop.localhost:8443',
    ignoreHTTPSErrors: true, // the default install uses a self-signed CA
    viewport: { width: 1400, height: 900 },
    locale: 'fr-FR',
    timezoneId: 'Pacific/Auckland',
    actionTimeout: 30_000,
    trace: 'retain-on-failure',
    screenshot: 'only-on-failure',
    video: 'retain-on-failure',
  },
});
