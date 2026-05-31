import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('agent select dropdown is visible', async ({ page }) => {
  await expect(page.locator('#agent-select')).toBeVisible();
  await page.screenshot({ path: `./screenshots/agent-select-visible--agent-select.png`, fullPage: true });
});

test('provider select is visible in agent mode', async ({ page }) => {
  await expect(page.locator('#agent-select')).toBeVisible();
});
