import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('send a message and receive streaming response', async ({ page }) => {
  await page.screenshot({ path: './screenshots/send-message-streaming--after-login.png', fullPage: true });
  const prompt = 'What is 2+2? Answer with just the number.';

  await page.fill('#message-input', prompt);
  await page.screenshot({ path: './screenshots/send-message-streaming--message-typed.png', fullPage: true });
  await page.click('#send-btn');

  await expect(page.locator('.message.assistant')).toBeVisible({ timeout: 60000 });

  await page.screenshot({ path: './screenshots/send-message-streaming--streaming-response.png', fullPage: true });

  const assistantText = await page.locator('.message.assistant').last().textContent();
  expect(assistantText).toBeTruthy();
});

test('clear chat with new session resets to empty', async ({ page }) => {
  await page.screenshot({ path: './screenshots/clear-chat--after-login.png', fullPage: true });
  await page.fill('#message-input', 'hello');
  await page.click('#send-btn');
  await expect(page.locator('.message.assistant')).toBeVisible({ timeout: 60000 });

  await page.click('#new-chat-btn');

  await expect(page.locator('.message')).toHaveCount(0);

  await page.screenshot({ path: './screenshots/clear-chat--empty-messages.png', fullPage: true });
});

test('stop button cancels streaming', async ({ page }) => {
  await page.screenshot({ path: './screenshots/stop-button--after-login.png', fullPage: true });
  await page.fill('#message-input', 'Write a very long story.');
  await page.click('#send-btn');

  await expect(page.locator('#stop-btn')).toBeVisible();

  await page.screenshot({ path: './screenshots/stop-button--stop-visible.png', fullPage: true });

  await page.click('#stop-btn');

  await expect(page.locator('#send-btn')).toBeVisible();
});
