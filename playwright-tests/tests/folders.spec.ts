import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('create folder via prompt dialog', async ({ page }) => {
  await page.screenshot({ path: './screenshots/folders-create--logged-in.png', fullPage: true });

  page.once('dialog', async (dialog) => {
    expect(dialog.type()).toBe('prompt');
    await dialog.accept('my-folder');
  });

  await page.click('#new-folder-btn');
  await page.waitForTimeout(300);

  await expect(page.locator('.folder-name:has-text("my-folder")')).toBeVisible();

  await page.screenshot({ path: './screenshots/folders-create--folder-created.png', fullPage: true });
});

test('move session to folder via prompt', async ({ page }) => {
  await page.screenshot({ path: './screenshots/folders-move--logged-in.png', fullPage: true });

  page.once('dialog', async (dialog) => {
    expect(dialog.type()).toBe('prompt');
    await dialog.accept('work');
  });
  await page.click('#new-folder-btn');
  await page.waitForTimeout(300);

  await page.fill('#chat-title', 'standup');
  await page.locator('#chat-title').blur();
  await page.waitForTimeout(500);

  page.once('dialog', async (dialog) => {
    await dialog.accept('work');
  });
  await page.locator('.chat-item:has-text("standup") .session-actions button').first().click();
  await page.waitForTimeout(300);

  await page.screenshot({ path: './screenshots/folders-move--session-moved.png', fullPage: true });
});
