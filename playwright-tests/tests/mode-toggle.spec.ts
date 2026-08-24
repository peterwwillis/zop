import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('agent mode shows agent controls by default', async ({ page }) => {
  await expect(page.locator('#agent-controls')).toBeVisible();
  await expect(page.locator('#agent-select')).toBeVisible();
  await page.screenshot({ path: `./screenshots/agent-mode-default--agent-mode.png`, fullPage: true });
});

test('mode toggle switches to manual mode', async ({ page }) => {
  await page.click('#mode-toggle');

  await expect(page.locator('#manual-controls')).toBeVisible();
  await expect(page.locator('#provider-select')).toBeVisible();
  await expect(page.locator('#model-select')).toBeVisible();
  await expect(page.locator('#agent-controls')).not.toBeVisible();
  await page.screenshot({ path: `./screenshots/mode-toggle-manual--manual-mode.png`, fullPage: true });
});

test('mode toggle switches back to agent mode', async ({ page }) => {
  await page.click('#mode-toggle');
  await expect(page.locator('#manual-controls')).toBeVisible();

  await page.click('#mode-toggle');
  await expect(page.locator('#agent-controls')).toBeVisible();
  await expect(page.locator('#manual-controls')).not.toBeVisible();
  await page.screenshot({ path: `./screenshots/mode-toggle-back-agent--agent-mode.png`, fullPage: true });
});
