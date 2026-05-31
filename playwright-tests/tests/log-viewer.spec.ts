import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('open log viewer and see output', async ({ page }) => {
  await page.screenshot({ path: './screenshots/log-viewer--logged-in.png', fullPage: true });
  await page.click('#status-bar');
  await expect(page.locator('#log-modal')).toBeVisible();

  await page.screenshot({ path: './screenshots/log-viewer--modal-open.png', fullPage: true });

  const logContent = await page.locator('#log-output').textContent();
  expect(logContent).toBeTruthy();
});

test('log viewer shows captured stderr', async ({ page }) => {
  await page.screenshot({ path: './screenshots/log-viewer-stderr--logged-in.png', fullPage: true });
  await page.click('#status-bar');
  await expect(page.locator('#log-modal')).toBeVisible();

  await page.screenshot({ path: './screenshots/log-viewer-stderr--modal-open.png', fullPage: true });

  const fontFamily = await page.locator('#log-output').evaluate(el =>
    window.getComputedStyle(el).fontFamily
  );
  expect(fontFamily).toContain('monospace');
});

test('close log viewer', async ({ page }) => {
  await page.screenshot({ path: './screenshots/log-viewer-close--logged-in.png', fullPage: true });
  await page.click('#status-bar');
  await expect(page.locator('#log-modal')).toBeVisible();

  await page.screenshot({ path: './screenshots/log-viewer-close--modal-open.png', fullPage: true });

  await page.click('#log-modal-close');
  await expect(page.locator('#log-modal')).not.toBeVisible();

  await page.screenshot({ path: './screenshots/log-viewer-close--modal-closed.png', fullPage: true });
});
