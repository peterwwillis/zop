import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('sidebar collapses on mobile viewport', async ({ page }) => {
  await page.screenshot({ path: `./screenshots/sidebar-mobile--after-login.png`, fullPage: true });

  await page.setViewportSize({ width: 375, height: 667 });

  await expect(page.locator('#sidebar')).not.toBeVisible();
  await page.screenshot({ path: `./screenshots/sidebar-mobile--sidebar-hidden.png`, fullPage: true });

  await page.click('#sidebar-toggle');
  await expect(page.locator('#sidebar')).toBeVisible();
  await page.screenshot({ path: `./screenshots/sidebar-mobile--sidebar-open.png`, fullPage: true });

  await page.click('#sidebar-toggle');
  await expect(page.locator('#sidebar')).not.toBeVisible();
});

test('chat area renders on mobile viewport', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 667 });

  const messages = page.locator('#messages');
  const box = await messages.boundingBox();
  expect(box?.width).toBeGreaterThan(300);
});
