import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#username', 'admin');
  await page.fill('#password', 'admin');
  await page.click('#login-button');
  await expect(page.locator('#chat-container')).toBeVisible();
});

test('create and switch session', async ({ page }) => {
  // Create a new session
  await page.click('#new-chat-button');
  await page.fill('#session-name-input', 'test-session');
  await page.click('#create-session-button');

  // Should appear in sidebar
  await expect(page.locator('.session-item:has-text("test-session")')).toBeVisible();

  // Switch to session
  await page.click('.session-item:has-text("test-session")');
  await expect(page.locator('#chat-title')).toHaveValue('test-session');
});

test('rename session', async ({ page }) => {
  // Create session
  await page.click('#new-chat-button');
  await page.fill('#session-name-input', 'old-name');
  await page.click('#create-session-button');

  // Rename
  await page.hover('.session-item:has-text("old-name")');
  await page.click('.session-item:has-text("old-name") .rename-button');
  await page.fill('#rename-input', 'new-name');
  await page.click('#confirm-rename');

  await expect(page.locator('.session-item:has-text("new-name")')).toBeVisible();
});

test('delete session', async ({ page }) => {
  // Create session
  await page.click('#new-chat-button');
  await page.fill('#session-name-input', 'to-delete');
  await page.click('#create-session-button');

  // Delete
  await page.hover('.session-item:has-text("to-delete")');
  await page.click('.session-item:has-text("to-delete") .delete-button');
  await page.click('#confirm-delete');

  await expect(page.locator('.session-item:has-text("to-delete")')).not.toBeVisible();
});
