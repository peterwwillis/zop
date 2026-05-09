import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#username', 'admin');
  await page.fill('#password', 'admin');
  await page.click('#login-button');
  await expect(page.locator('#chat-container')).toBeVisible();
});

test('create and delete folder', async ({ page }) => {
  // Create folder
  await page.click('#new-folder-button');
  await page.fill('#folder-name-input', 'my-folder');
  await page.click('#create-folder-button');

  await expect(page.locator('.folder-name:has-text("my-folder")')).toBeVisible();

  // Delete folder
  await page.click('.folder-name:has-text("my-folder") .delete-folder-button');
  await page.click('#confirm-delete-folder');

  await expect(page.locator('.folder-name:has-text("my-folder")')).not.toBeVisible();
});

test('move session to folder', async ({ page }) => {
  // Create folder and session
  await page.click('#new-folder-button');
  await page.fill('#folder-name-input', 'work');
  await page.click('#create-folder-button');

  await page.click('#new-chat-button');
  await page.fill('#session-name-input', 'standup');
  await page.click('#create-session-button');

  // Move session to folder
  await page.hover('.session-item:has-text("standup")');
  await page.click('.session-item:has-text("standup") .move-button');
  await page.selectOption('#move-folder-select', 'work');
  await page.click('#confirm-move');

  // Session should appear under folder
  await expect(page.locator('.folder-name:has-text("work") + .folder-sessions .session-item:has-text("standup")')).toBeVisible();
});
