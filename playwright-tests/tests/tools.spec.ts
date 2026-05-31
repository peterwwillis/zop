import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('tools button opens dropdown', async ({ page }) => {
  await page.click('#tools-btn');
  await expect(page.locator('#tools-dropdown')).toBeVisible();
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
});
