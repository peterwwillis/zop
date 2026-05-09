import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#username', 'admin');
  await page.fill('#password', 'admin');
  await page.click('#login-button');
  await expect(page.locator('#chat-container')).toBeVisible();
});

test('sidebar collapses on mobile viewport', async ({ page }) => {
  // Set mobile viewport
  await page.setViewportSize({ width: 375, height: 667 });

  // Sidebar should be hidden
  await expect(page.locator('#sidebar')).not.toBeVisible();

  // Open hamburger menu
  await page.click('#menu-toggle');
  await expect(page.locator('#sidebar')).toBeVisible();

  // Close menu
  await page.click('#menu-toggle');
  await expect(page.locator('#sidebar')).not.toBeVisible();
});

test('chat area is full width on mobile', async ({ page }) => {
  await page.setViewportSize({ width: 375, height: 667 });

  const chatArea = page.locator('#chat-area');
  const box = await chatArea.boundingBox();
  expect(box?.width).toBeGreaterThan(300);
});
