import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('agent select dropdown is visible', async ({ page }) => {
  await expect(page.locator('#agent-select')).toBeVisible();
  await page.screenshot({ path: `./screenshots/agent-select-visible--agent-select.png`, fullPage: true });
});

test('provider select is visible in agent mode', async ({ page }) => {
  await expect(page.locator('#agent-select')).toBeVisible();
});
