import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('create and switch session', async ({ page }) => {
  await page.screenshot({ path: './screenshots/create-session--after-login.png', fullPage: true });
  await page.fill('#chat-title', 'test-session');
  await page.locator('#chat-title').blur();
  await page.waitForTimeout(500);

  await expect(page.locator('.chat-item:has-text("test-session")')).toBeVisible();

  await page.screenshot({ path: './screenshots/create-session--session-created.png', fullPage: true });

  await page.click('.chat-item:has-text("test-session")');
  await expect(page.locator('#chat-title')).toHaveValue('test-session');
});

test('rename session via chat title', async ({ page }) => {
  await page.screenshot({ path: './screenshots/rename-session--after-login.png', fullPage: true });
  await page.fill('#chat-title', 'old-name');
  await page.locator('#chat-title').blur();
  await page.waitForTimeout(500);

  await expect(page.locator('.chat-item:has-text("old-name")')).toBeVisible();

  await page.fill('#chat-title', 'new-name');
  await page.locator('#chat-title').blur();
  await page.waitForTimeout(500);

  await expect(page.locator('.chat-item:has-text("new-name")')).toBeVisible();
  await expect(page.locator('.chat-item:has-text("old-name")')).not.toBeVisible();

  await page.screenshot({ path: './screenshots/rename-session--renamed.png', fullPage: true });
});

test('delete session via confirm dialog', async ({ page }) => {
  await page.screenshot({ path: './screenshots/delete-session--after-login.png', fullPage: true });
  await page.fill('#chat-title', 'to-delete');
  await page.locator('#chat-title').blur();
  await page.waitForTimeout(500);

  page.once('dialog', async (dialog) => {
    await dialog.accept();
  });

  await page.locator('.chat-item:has-text("to-delete") .session-actions button').last().click();
  await page.waitForTimeout(300);

  await expect(page.locator('.chat-item:has-text("to-delete")')).not.toBeVisible();

  await page.screenshot({ path: './screenshots/delete-session--session-deleted.png', fullPage: true });
});
