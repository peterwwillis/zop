import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('toggle theme cycles auto->dark->light->auto', async ({ page }) => {
  await page.screenshot({ path: `./screenshots/theme-cycle--after-login.png`, fullPage: true });

  await page.evaluate(() => localStorage.removeItem('zop-theme'));

  const themeBtn = page.locator('#theme-btn');

  await themeBtn.click();
  await page.waitForTimeout(200);
  const theme1 = await page.evaluate(() => document.documentElement.getAttribute('data-theme'));
  expect(theme1).toBe('dark');
  await page.screenshot({ path: `./screenshots/theme-cycle--dark.png`, fullPage: true });

  await themeBtn.click();
  await page.waitForTimeout(200);
  const theme2 = await page.evaluate(() => document.documentElement.getAttribute('data-theme'));
  expect(theme2).toBe('light');
  await page.screenshot({ path: `./screenshots/theme-cycle--light.png`, fullPage: true });

  await themeBtn.click();
  await page.waitForTimeout(200);
  const theme3 = await page.evaluate(() => document.documentElement.getAttribute('data-theme'));
  expect(theme3).toBeNull();
  await page.screenshot({ path: `./screenshots/theme-cycle--auto.png`, fullPage: true });
});
