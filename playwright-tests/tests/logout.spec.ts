import { test, expect } from '@playwright/test';

test('login and logout flow', async ({ page, context }) => {
  await page.goto('/');

  await expect(page.locator('#login-screen')).toBeVisible();

  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#app')).toBeVisible();

  await page.click('#logout-btn');
  await page.waitForTimeout(500);

  await expect(page.locator('#login-screen')).toBeVisible();
  await expect(page.locator('#app')).not.toBeVisible();

  const cookies = await context.cookies();
  const sessionCookie = cookies.find(c => c.name === 'zop_session');
  expect(sessionCookie).toBeFalsy();
});
