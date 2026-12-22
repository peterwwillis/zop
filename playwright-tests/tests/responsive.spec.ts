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

// On mobile the sidebar is hidden by translateX(-100%), not display:none, so
// it still has a (off-screen) bounding box: assert geometry, not visibility.
test('sidebar collapses on mobile viewport', async ({ page }) => {
  await page.screenshot({ path: `./screenshots/sidebar-mobile--after-login.png`, fullPage: true });

  await page.setViewportSize({ width: 375, height: 667 });

  const sidebar = page.locator('#sidebar');
  await expect.poll(async () => (await sidebar.boundingBox())?.x).toBeLessThanOrEqual(-1);
  await page.screenshot({ path: `./screenshots/sidebar-mobile--sidebar-hidden.png`, fullPage: true });

  await page.click('#sidebar-toggle');
  await expect.poll(async () => (await sidebar.boundingBox())?.x).toBeGreaterThanOrEqual(0);
  await page.screenshot({ path: `./screenshots/sidebar-mobile--sidebar-open.png`, fullPage: true });

  await page.click('#sidebar-toggle');
  await expect.poll(async () => (await sidebar.boundingBox())?.x).toBeLessThanOrEqual(-1);
});

test('chat area renders on mobile viewport', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 667 });

  const messages = page.locator('#messages');
  const box = await messages.boundingBox();
  expect(box?.width).toBeGreaterThan(300);
});
