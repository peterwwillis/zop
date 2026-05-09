import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#username', 'admin');
  await page.fill('#password', 'admin');
  await page.click('#login-button');
  await expect(page.locator('#chat-container')).toBeVisible();
});

test('toggle dark mode', async ({ page }) => {
  // Check initial theme
  const initialTheme = await page.getAttribute('html', 'data-theme');

  // Toggle theme
  await page.click('#theme-toggle');

  // Theme should change
  const newTheme = await page.getAttribute('html', 'data-theme');
  expect(newTheme).not.toEqual(initialTheme);
});

test('toggle light mode', async ({ page }) => {
  // Set to dark first
  await page.evaluate(() => document.documentElement.setAttribute('data-theme', 'dark'));

  await page.click('#theme-toggle');

  const theme = await page.getAttribute('html', 'data-theme');
  expect(theme).toBe('light');
});
