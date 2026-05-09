import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  // Login before each test
  await page.goto('/');
  await page.fill('#username', 'admin');
  await page.fill('#password', 'admin');
  await page.click('#login-button');
  await expect(page.locator('#chat-container')).toBeVisible();
});

test('send a message and receive streaming response', async ({ page }) => {
  const prompt = 'What is 2+2? Answer with just the number.';

  // Type and send message
  await page.fill('#chat-input', prompt);
  await page.click('#send-button');

  // Wait for streaming to start
  await expect(page.locator('.message.assistant')).toBeVisible({ timeout: 30000 });

  // Wait for streaming to complete
  await expect(page.locator('#send-button')).toBeEnabled({ timeout: 60000 });

  // Verify assistant message contains content
  const assistantText = await page.locator('.message.assistant').last().textContent();
  expect(assistantText).toBeTruthy();
});

test('clear chat resets to empty', async ({ page }) => {
  // Send a message first
  await page.fill('#chat-input', 'hello');
  await page.click('#send-button');
  await expect(page.locator('.message.assistant')).toBeVisible({ timeout: 30000 });

  // Clear chat
  await page.click('#clear-chat-button');

  // Should show empty state
  await expect(page.locator('.message')).toHaveCount(0);
});

test('stop button cancels streaming', async ({ page }) => {
  await page.fill('#chat-input', 'Write a very long story.');
  await page.click('#send-button');

  // Wait for stop button to appear
  await expect(page.locator('#stop-button')).toBeVisible();

  // Click stop
  await page.click('#stop-button');

  // Send button should reappear
  await expect(page.locator('#send-button')).toBeVisible();
});
