import { test, expect } from '@playwright/test';

// Start logged out: this spec exercises the login flow itself.
test.use({ storageState: { cookies: [], origins: [] } });

test('login with default credentials', async ({ page }) => {
  await page.goto('/');

  await expect(page.locator('#login-form')).toBeVisible();
  await page.screenshot({ path: `./screenshots/login-default--login-form.png`, fullPage: true });

  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'e2e-test-password!2025');
  await page.click('#login-form button[type="submit"]');

  await expect(page.locator('#app')).toBeVisible();
  await expect(page.locator('#login-form')).not.toBeVisible();
  await page.screenshot({ path: `./screenshots/login-default--app-visible.png`, fullPage: true });
});

test('login with wrong credentials fails', async ({ page }) => {
  await page.goto('/');

  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'wrongpassword');
  await page.click('#login-form button[type="submit"]');

  await expect(page.locator('#login-form')).toBeVisible();
  await expect(page.locator('#login-error')).toBeVisible();
  await page.screenshot({ path: `./screenshots/login-wrong--error-visible.png`, fullPage: true });
});

test('auth session persists across page reload', async ({ page }) => {
  await page.goto('/');

  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'e2e-test-password!2025');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#app')).toBeVisible();

  await page.reload();

  await expect(page.locator('#chat-title')).toBeVisible({ timeout: 10000 });
});
