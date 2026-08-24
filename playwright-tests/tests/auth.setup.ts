import { test as setup, expect } from '@playwright/test';
import { TEST_USER, TEST_PASS } from '../fixtures';

// Authenticate once and persist the session cookie. All other tests run with
// this storageState so the webui sees a single logged-in session (and thus a
// single per-user controller) regardless of how many tests execute.
setup('authenticate', async ({ page }) => {
  await page.goto('/');

  await page.fill('#login-user', TEST_USER);
  await page.fill('#login-pass', TEST_PASS);
  await page.click('#login-form button[type="submit"]');

  await expect(page.locator('#chat-title')).toBeVisible();

  await page.context().storageState({ path: '.auth/user.json' });
});
