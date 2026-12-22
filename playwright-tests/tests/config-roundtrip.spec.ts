import { test, expect } from '@playwright/test';
import { waitForAppReady } from '../fixtures';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
  await waitForAppReady(page);
});

test('settings modal opens and shows all tabs', async ({ page }) => {
  await page.screenshot({ path: './screenshots/config-roundtrip--logged-in.png', fullPage: true });
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();

  await page.screenshot({ path: './screenshots/config-roundtrip--modal-open.png', fullPage: true });

  const tabs = [
    'tools', 'agents', 'providers', 'models',
    'templates', 'tts', 'mcp', 'toolpolicy',
  ];
  for (const tab of tabs) {
    await expect(page.locator(`.settings-tab[data-tab="${tab}"]`)).toBeVisible();
  }
});

test('settings save button shows success', async ({ page }) => {
  await page.screenshot({ path: './screenshots/config-save--logged-in.png', fullPage: true });
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();

  await page.screenshot({ path: './screenshots/config-save--modal-open.png', fullPage: true });

  await page.click('#settings-save');
  await expect(page.locator('#settings-save-status')).toHaveText(/Saved/);

  await page.screenshot({ path: './screenshots/config-save--saved.png', fullPage: true });
});

test('all settings tabs have visible content when clicked', async ({ page }) => {
  await page.screenshot({ path: './screenshots/config-tabs--logged-in.png', fullPage: true });
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();

  await page.screenshot({ path: './screenshots/config-tabs--modal-open.png', fullPage: true });

  const tabPanels = [
    { tab: 'tools', panel: '#settings-tools' },
    { tab: 'agents', panel: '#settings-agents' },
    { tab: 'providers', panel: '#settings-providers' },
    { tab: 'models', panel: '#settings-models' },
    { tab: 'templates', panel: '#settings-templates' },
    { tab: 'tts', panel: '#settings-tts' },
    { tab: 'mcp', panel: '#settings-mcp' },
    { tab: 'toolpolicy', panel: '#settings-toolpolicy' },
  ];

  for (const { tab, panel } of tabPanels) {
    await page.click(`.settings-tab[data-tab="${tab}"]`);
    // Panel content renders after the async /api/config/full load; toBeVisible
    // retries until the populated panel has a bounding box.
    await expect(page.locator(panel)).toBeVisible({ timeout: 10000 });
  }
});
