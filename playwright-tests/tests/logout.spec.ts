import { test, expect } from '@playwright/test';

// Start logged out: this spec exercises the login flow itself.
test.use({ storageState: { cookies: [], origins: [] } });

test('login and logout flow', async ({ page, context }) => {
  await page.goto('/');

  await expect(page.locator('#login-screen')).toBeVisible();
  await page.screenshot({ path: `./screenshots/logout-flow--login-screen.png`, fullPage: true });

  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'e2e-test-password!2025');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#app')).toBeVisible();
  await page.screenshot({ path: `./screenshots/logout-flow--app-visible.png`, fullPage: true });

  await page.click('#logout-btn');
  await page.waitForTimeout(500);

  await expect(page.locator('#login-screen')).toBeVisible();
  await page.screenshot({ path: `./screenshots/logout-flow--after-logout.png`, fullPage: true });
  await expect(page.locator('#app')).not.toBeVisible();

  const cookies = await context.cookies();
  const sessionCookie = cookies.find(c => c.name === 'zop_session');
  expect(sessionCookie).toBeFalsy();
});
