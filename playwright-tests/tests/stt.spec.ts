import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.click('#login-form button[type="submit"]');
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
