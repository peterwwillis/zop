import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('tools button opens dropdown', async ({ page }) => {
  await page.screenshot({ path: `./screenshots/tools-dropdown--after-login.png`, fullPage: true });

  await page.click('#tools-btn');
  await expect(page.locator('#tools-dropdown')).toBeVisible();
  await page.screenshot({ path: `./screenshots/tools-dropdown--dropdown-open.png`, fullPage: true });
});

test('tools dropdown toggle checkbox exists', async ({ page }) => {
  await page.click('#tools-btn');
  await expect(page.locator('#tools-dropdown')).toBeVisible();
  await expect(page.locator('#tools-dropdown-toggle')).toBeVisible();
});

test('tools dropdown can be closed', async ({ page }) => {
  await page.click('#tools-btn');
  await expect(page.locator('#tools-dropdown')).toBeVisible();

  await page.click('#tools-btn');
  await expect(page.locator('#tools-dropdown')).not.toBeVisible();
  await page.screenshot({ path: `./screenshots/tools-dropdown-close--dropdown-closed.png`, fullPage: true });
});
