import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#app')).toBeVisible();
});

test('send a message and receive streaming response', async ({ page }) => {
  const prompt = 'What is 2+2? Answer with just the number.';

  await page.fill('#message-input', prompt);
  await page.click('#send-btn');

  await expect(page.locator('.message.assistant')).toBeVisible({ timeout: 60000 });

  const assistantText = await page.locator('.message.assistant').last().textContent();
  expect(assistantText).toBeTruthy();
});

test('clear chat with new session resets to empty', async ({ page }) => {
  await page.fill('#message-input', 'hello');
  await page.click('#send-btn');
  await expect(page.locator('.message.assistant')).toBeVisible({ timeout: 60000 });

  await page.click('#new-chat-btn');

  await expect(page.locator('.message')).toHaveCount(0);
});

test('stop button cancels streaming', async ({ page }) => {
  await page.fill('#message-input', 'Write a very long story.');
  await page.click('#send-btn');

  await expect(page.locator('#stop-btn')).toBeVisible();

  await page.click('#stop-btn');

  await expect(page.locator('#send-btn')).toBeVisible();
});
