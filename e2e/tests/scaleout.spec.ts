import { expect, test, type APIRequestContext } from '@playwright/test';
import { ADMIN_PASSWORD, ADMIN_USER, WORKSPACE, apiAs, login, tempUser, waitState } from './helpers';

/*
 * Phase 4 console: hosts (drain and back), join tokens, zones, a staging
 * pool and a launch served from it (the "staged session in under 3 s" exit
 * criterion), storage providers and mappings, roaming-profile settings and
 * autoscaling. Works on a single-host stack (the manager's own Docker host is
 * the host "local"); the multi-host exit criteria were checked on a 3-host
 * cluster (docs/testing.md). Everything created is deleted afterwards.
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

test('hosts are listed with their status and can be drained and reactivated', async ({ page }) => {
  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/hosts');
  await expect(page.getByTestId('cluster-card')).toBeVisible();
  const online = page.locator('[data-testid="row"][data-online="true"][data-state="active"]');
  await expect(online.first()).toBeVisible();
  const hostId = (await online.first().getAttribute('data-id'))!;

  await page.goto(`/admin/hosts/${hostId}`);
  await expect(page.getByTestId('host-status')).toBeVisible();
  await page.getByTestId('host-state-select').selectOption('draining');
  await page.getByTestId('save').click();
  cleanup.push(() => admin.patch(`/api/v1/admin/hosts/${hostId}`, { data: { state: 'active' } }));
  await expect.poll(async () => (await (await admin.get(`/api/v1/admin/hosts/${hostId}`)).json()).host.state).toBe('draining');

  await page.getByTestId('host-state-select').selectOption('active');
  await page.getByTestId('save').click();
  await expect.poll(async () => (await (await admin.get(`/api/v1/admin/hosts/${hostId}`)).json()).host.state).toBe('active');
  await page.goto('/admin/hosts');
  await expect(page.locator(`[data-testid="row"][data-id="${hostId}"]`)).toHaveAttribute('data-state', 'active');
});

test('an admin creates a join token, sees the agent command once, and deletes it', async ({ page }) => {
  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/hosts/join-tokens');
  await page.getByTestId('join-token-create').click();
  await page.getByTestId('jt-description').fill(`e2e token ${suffix}`);
  await page.getByTestId('jt-uses').fill('1');
  await page.getByTestId('jt-hours').fill('2');
  await page.getByTestId('jt-save').click();
  const command = page.getByTestId('jt-command');
  await expect(command).toContainText('WEBTOPUI_AGENT_JOIN_TOKEN=wtj1.');
  await expect(command).toContainText('WEBTOPUI_AGENT_MANAGER=');
  await page.getByTestId('jt-done').click();

  const tokens = await (await admin.get('/api/v1/admin/join-tokens')).json();
  const mine = tokens.find((t: { description: string }) => t.description === `e2e token ${suffix}`);
  expect(mine, 'the token is listed').toBeTruthy();
  cleanup.push(() => admin.delete(`/api/v1/admin/join-tokens/${mine.id}`));
  const row = page.locator(`[data-testid="row"][data-id="${mine.id}"]`);
  await row.getByTestId('join-token-delete').click();
  await page.getByTestId('confirm-delete').click();
  await expect(row).toHaveCount(0);
});

test('an admin creates, edits and deletes a zone', async ({ page }) => {
  const name = `e2e-zone-${suffix}`;
  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/hosts/zones');
  await page.getByTestId('zone-create').click();
  await page.getByTestId('zone-name').fill(name);
  await page.getByTestId('zone-description').fill('created by the e2e suite');
  await page.getByTestId('zone-public-url').fill('https://eu.webtop.example');
  await page.getByTestId('zone-save').click();
  const row = page.locator(`[data-testid="row"][data-name="${name}"]`);
  await expect(row).toBeVisible();
  const zoneId = (await row.getAttribute('data-id'))!;
  cleanup.push(() => admin.delete(`/api/v1/admin/zones/${zoneId}`));
  await expect(row).toHaveAttribute('data-default', 'false');

  await row.getByTestId('zone-edit').click();
  await page.getByTestId('zone-prepull').selectOption('none');
  await page.getByTestId('zone-save').click();
  await expect.poll(async () => {
    const zones = await (await admin.get('/api/v1/admin/zones')).json();
    return zones.find((z: { id: string }) => z.id === zoneId)?.image_prepull;
  }).toBe('none');

  await row.getByTestId('zone-delete').click();
  await page.getByTestId('confirm-delete').click();
  await expect(row).toHaveCount(0);
});

test('a staging pool pre-warms a session that a launch takes over in under 3 s', async ({ page }) => {
  const list = await (await admin.get('/api/v1/admin/workspaces')).json();
  const ws = list.find((w: { name: string }) => w.name === WORKSPACE);
  test.skip(!ws || ws.image_status !== 'ready', `workspace ${WORKSPACE} is not installed`);
  const existing = await (await admin.get('/api/v1/admin/staging')).json();
  test.skip(
    existing.some((c: { workspace_id: string; zone_id: string | null }) => c.workspace_id === ws.id && !c.zone_id),
    'the workspace already has a staging pool',
  );

  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/workspaces/staging');
  await page.getByTestId('staging-create').click();
  await page.getByTestId('stg-workspace').selectOption(ws.id);
  await page.getByTestId('stg-sessions').fill('1');
  await page.getByTestId('stg-save').click();
  const row = page.locator(`[data-testid="row"][data-workspace="${WORKSPACE}"]`);
  await expect(row).toBeVisible();
  const configId = (await row.getAttribute('data-id'))!;
  cleanup.push(() => admin.delete(`/api/v1/admin/staging/${configId}`));
  await expect(row).toHaveAttribute('data-staged', '1', { timeout: 3 * 60_000 });

  const user = await tempUser(admin, 'e2e-staged');
  cleanup.push(() => admin.delete(`/api/v1/admin/users/${user.id}`));
  const api = await apiAs(user.username, user.password);
  try {
    const start = Date.now();
    const res = await api.post('/api/v1/sessions', { data: { workspace_id: ws.id } });
    expect(res.status(), await res.text()).toBe(202);
    const s = await res.json();
    await waitState(api, s.id, 'ready', 10_000);
    const took = Date.now() - start;
    const connect = await api.post(`/api/v1/sessions/${s.id}/connect`, { data: {} });
    expect(connect.status()).toBe(200);
    expect(took, `ready after ${took} ms`).toBeLessThan(3000);
    const events = await (await admin.get(`/api/v1/admin/sessions/${s.id}`)).json();
    expect(events.events.map((e: { type: string }) => e.type)).toContain('staged');
    await api.delete(`/api/v1/sessions/${s.id}`);
  } finally {
    await api.dispose();
  }
});

test('an admin adds a WebDAV provider and a group mapping, then removes them', async ({ page }) => {
  const providerName = `e2e-dav-${suffix}`;
  const mappingName = `e2e-share-${suffix}`;
  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/storage');
  await page.getByTestId('storage-provider-create').click();
  await page.getByTestId('sp-kind').selectOption('webdav');
  await page.getByTestId('sp-name').fill(providerName);
  await page.getByTestId('sp-url').fill('https://dav.webtop.example/remote.php/dav/files/{username}');
  await page.getByTestId('sp-save').click();
  const provRow = page.locator(`[data-testid="row"][data-name="${providerName}"]`);
  await expect(provRow).toBeVisible();
  const providerId = (await provRow.getAttribute('data-id'))!;
  cleanup.push(() => admin.delete(`/api/v1/admin/storage/providers/${providerId}`));

  const groups = await (await admin.get('/api/v1/admin/groups')).json();
  await page.getByTestId('tab-storage-mappings').click();
  await page.getByTestId('storage-mapping-create').click();
  await page.getByTestId('sm-provider').selectOption(providerId);
  await page.getByTestId('sm-name').fill(mappingName);
  await page.getByTestId('sm-scope').selectOption('group');
  await page.getByTestId('sm-scope-id').selectOption(groups[0].id);
  await page.getByTestId('sm-target').fill('/config/Shared');
  await page.getByTestId('sm-read-only').click();
  await page.getByTestId('sm-save').click();
  const mapRow = page.locator(`[data-testid="row"][data-name="${mappingName}"]`);
  await expect(mapRow).toHaveAttribute('data-scope', 'group');
  const mappingId = (await mapRow.getAttribute('data-id'))!;
  cleanup.push(() => admin.delete(`/api/v1/admin/storage/mappings/${mappingId}`));
  const mappings = await (await admin.get('/api/v1/admin/storage/mappings')).json();
  const mapping = mappings.find((m: { id: string }) => m.id === mappingId);
  expect(mapping.read_only).toBe(true);
  expect(mapping.target).toBe('/config/Shared');

  await mapRow.getByTestId('storage-mapping-delete').click();
  await page.getByTestId('confirm-delete').click();
  await expect(mapRow).toHaveCount(0);
  await page.getByTestId('tab-storage-providers').click();
  await provRow.getByTestId('storage-provider-delete').click();
  await page.getByTestId('confirm-delete').click();
  await expect(provRow).toHaveCount(0);
});

test('the roaming profile settings test their bucket', async ({ page }) => {
  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/settings');
  await page.getByRole('tab', { name: /roaming/i }).click();
  await expect(page.getByTestId('ps-bucket')).toBeVisible();
  const configured = (await page.getByTestId('ps-bucket').inputValue()) !== '';
  test.skip(!configured, 'no roaming profile storage configured');
  await page.getByTestId('ps-test').click();
  await expect(page.getByTestId('ps-test-result')).toBeVisible();
});

test('an autoscaling config previews its decision without touching a cloud', async ({ page }) => {
  const providerName = `e2e-hcloud-${suffix}`;
  const configName = `e2e-scale-${suffix}`;
  await login(page, ADMIN_USER, ADMIN_PASSWORD);
  await page.goto('/admin/hosts/autoscaling');
  await page.getByTestId('autoscale-provider-create').click();
  await page.getByTestId('asp-kind').selectOption('hetzner');
  await page.getByTestId('asp-name').fill(providerName);
  await page.getByTestId('asp-token').fill('e2e-not-a-real-token');
  await page.getByTestId('asp-server_type').fill('cx32');
  await page.getByTestId('asp-location').fill('fsn1');
  // A closed local port: the preview fails fast and nothing leaves the machine.
  await page.getByTestId('asp-api_url').fill('http://127.0.0.1:9/v1');
  await page.getByTestId('asp-save').click();
  const provRow = page.getByTestId('autoscale-providers').locator(`[data-testid="row"][data-name="${providerName}"]`);
  await expect(provRow).toBeVisible();
  const providerId = (await provRow.getAttribute('data-id'))!;
  cleanup.push(() => admin.delete(`/api/v1/admin/autoscale/providers/${providerId}`));

  await page.getByTestId('autoscale-config-create').click();
  await page.getByTestId('asc-name').fill(configName);
  await page.getByTestId('asc-provider').selectOption(providerId);
  await page.getByTestId('asc-save').click();
  const cfgRow = page.getByTestId('autoscale-configs').locator(`[data-testid="row"][data-name="${configName}"]`);
  await expect(cfgRow).toHaveAttribute('data-enabled', 'false');
  const configId = (await cfgRow.getAttribute('data-id'))!;
  cleanup.push(() => admin.delete(`/api/v1/admin/autoscale/configs/${configId}`));

  await cfgRow.getByTestId('autoscale-preview').click();
  await expect(page.getByTestId('autoscale-preview-result')).toBeVisible();
  await expect(page.getByTestId('autoscale-preview-result')).toContainText(/127\.0\.0\.1|refused|connect/i);
});
