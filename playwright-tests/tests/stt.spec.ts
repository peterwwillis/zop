import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('STT button is visible in input area', async ({ page }) => {
  await page.screenshot({ path: './screenshots/stt--logged-in.png', fullPage: true });
  await expect(page.locator('#stt-btn')).toBeVisible();
});

test('STT button has correct title', async ({ page }) => {
  await page.screenshot({ path: './screenshots/stt-title--logged-in.png', fullPage: true });
  const sttBtn = page.locator('#stt-btn');
  await expect(sttBtn).toBeVisible();
  const title = await sttBtn.getAttribute('title');
  expect(title).toBe('Speech to text');
});
