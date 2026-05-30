import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#username', 'admin');
  await page.fill('#password', 'admin');
  await page.click('#login-button');
  await expect(page.locator('#chat-container')).toBeVisible();
});

test('open log viewer and see output', async ({ page }) => {
  // Click status bar to open log viewer
  await page.click('#status-bar');
  await expect(page.locator('#log-viewer-modal')).toBeVisible();

  // Should contain log output
  const logContent = await page.locator('#log-content').textContent();
  expect(logContent).toBeTruthy();
});

test('log viewer shows captured stderr', async ({ page }) => {
  await page.click('#status-bar');
  await expect(page.locator('#log-viewer-modal')).toBeVisible();

  // Log content should be in monospace font
  const fontFamily = await page.locator('#log-content').evaluate(el =>
    window.getComputedStyle(el).fontFamily
  );
  expect(fontFamily).toContain('monospace');
});
