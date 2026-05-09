import { test, expect } from '@playwright/test';

test('login with default credentials', async ({ page }) => {
  await page.goto('/');

  // Should show login form
  await expect(page.locator('#login-form')).toBeVisible();

  // Fill in credentials
  await page.fill('#username', 'admin');
  await page.fill('#password', 'admin');
  await page.click('#login-button');

  // Should redirect to chat page
  await expect(page.locator('#chat-container')).toBeVisible();
  await expect(page.locator('#login-form')).not.toBeVisible();
});

test('login with wrong credentials fails', async ({ page }) => {
  await page.goto('/');

  await page.fill('#username', 'admin');
  await page.fill('#password', 'wrongpassword');
  await page.click('#login-button');

  // Should stay on login page
  await expect(page.locator('#login-form')).toBeVisible();
  await expect(page.locator('#login-error')).toBeVisible();
});
