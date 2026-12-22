import { test, expect } from '@playwright/test';
import { sendPrompt, waitForAppReady } from '../fixtures';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
  await waitForAppReady(page);

  // Every test shares ONE server-side session (single-login storageState),
  // and app boot renders the persisted transcript (loadMessages). A prior
  // test whose stream fully completed leaves its exchange on the server, so
  // a fresh page can boot with old messages already rendered and break
  // strict-mode locators (.message.assistant resolving to 2 elements).
  // Reset both server transcript and DOM so each test starts known-empty.
  await page.click('#new-chat-btn');
  await expect(page.locator('.message')).toHaveCount(0);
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
  // Wait for the turn to FINISH, not just for the first chunk: "New chat" is
  // refused while a turn is streaming (it would drop the in-flight reply), so
  // clearing too early leaves the messages on screen.
  await sendPrompt(page, 'hello');

  await page.click('#new-chat-btn');

  await expect(page.locator('.message')).toHaveCount(0);

  await page.screenshot({ path: './screenshots/clear-chat--empty-messages.png', fullPage: true });
});

test('stop button cancels streaming', async ({ page }) => {
  await page.screenshot({ path: './screenshots/stop-button--after-login.png', fullPage: true });

  // The e2e LLM answers almost instantly, so the whole stream can finish
  // before Playwright observes the stop button. Delay the response headers
  // to keep the sending window open long enough to click it.
  await page.route('**/api/chat/send', async route => {
    await new Promise(resolve => setTimeout(resolve, 2000));
    await route.continue();
  });

  await page.fill('#message-input', 'Write a very long story.');
  await page.click('#send-btn');

  await expect(page.locator('#stop-btn')).toBeVisible({ timeout: 10000 });

  await page.screenshot({ path: './screenshots/stop-button--stop-visible.png', fullPage: true });

  await page.click('#stop-btn');

  await expect(page.locator('#send-btn')).toBeVisible();
});
