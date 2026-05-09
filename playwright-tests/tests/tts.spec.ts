import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#username', 'admin');
  await page.fill('#password', 'admin');
  await page.click('#login-button');
  await expect(page.locator('#chat-container')).toBeVisible();
});

test('TTS button triggers speech synthesis', async ({ page }) => {
  // Type a message
  await page.fill('#chat-input', 'Hello world');

  // Click TTS button
  await page.click('#tts-button');

  // Should trigger speech synthesis (we can't verify audio output in tests,
  // but we can verify the button state changes)
  await expect(page.locator('#tts-button')).toHaveClass(/active/);
});

test('auto-read toggle appears when TTS is available', async ({ page }) => {
  await expect(page.locator('#auto-read-toggle')).toBeVisible();
});
