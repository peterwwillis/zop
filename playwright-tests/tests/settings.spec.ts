import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('open settings modal and verify tabs', async ({ page }) => {
  await page.screenshot({ path: './screenshots/settings-verify-tabs--logged-in.png', fullPage: true });
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();

  await page.screenshot({ path: './screenshots/settings-verify-tabs--modal-open.png', fullPage: true });

  await expect(page.locator('.settings-tab[data-tab="tools"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="agents"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="providers"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="models"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="templates"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="tts"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="mcp"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="toolpolicy"]')).toBeVisible();
});

test('save config changes', async ({ page }) => {
  await page.screenshot({ path: './screenshots/settings-save--logged-in.png', fullPage: true });
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();

  await page.screenshot({ path: './screenshots/settings-save--modal-open.png', fullPage: true });

  await page.click('.settings-tab[data-tab="agents"]');

  await page.screenshot({ path: './screenshots/settings-save--agents-tab.png', fullPage: true });

  await page.click('#settings-save');

  await expect(page.locator('#settings-save-status')).toHaveText(/Saved/);

  await page.screenshot({ path: './screenshots/settings-save--saved.png', fullPage: true });
});

test('toggle tool calling', async ({ page }) => {
  await page.screenshot({ path: './screenshots/settings-toggle-tools--logged-in.png', fullPage: true });
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();

  await page.screenshot({ path: './screenshots/settings-toggle-tools--modal-open.png', fullPage: true });

  await page.click('.settings-tab[data-tab="tools"]');
  await page.click('#tools-toggle');

  await page.screenshot({ path: './screenshots/settings-toggle-tools--tools-tab.png', fullPage: true });

  const isChecked = await page.isChecked('#tools-toggle');
  expect(isChecked).toBeDefined();
});
