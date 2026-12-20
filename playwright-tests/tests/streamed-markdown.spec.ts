import { test, expect } from '@playwright/test';
import { waitForAppReady, waitForReady } from '../fixtures';

// Regression coverage for ding-0dee6bab: while an assistant reply streamed,
// markdown rendered as one smushed paragraph; switching sessions and back
// (GET /api/chat/messages) rendered the same text correctly. The SSE data
// lines for a newline-only delta chunk were dropped by the client parser, so
// every paragraph break vanished from the live render only.
//
// The mock LLM (playwright-tests/mock-llm/server.js) streams MARKDOWN_REPLY
// when the prompt mentions "markdown": two blank-line-separated paragraphs, a
// two-item list and a code fence. Its tokenizer sends "\n\n" as its own delta,
// which is exactly the chunk shape that used to be lost.

test.beforeEach(async ({ page }) => {
  // Same reset as chat.spec.ts: one shared server-side session across specs,
  // so clear both the server transcript and the DOM before each test.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
  await waitForAppReady(page);
  await page.click('#new-chat-btn');
  await expect(page.locator('.message')).toHaveCount(0);
});

test('streamed markdown keeps paragraphs, list and code fence before reload', async ({ page }) => {
  await page.fill('#message-input', 'Please answer with markdown');
  await page.click('#send-btn');

  // Wait for the turn to finish. The page is NOT reloaded: everything checked
  // here comes from the live streaming render path.
  await expect(page.locator('.message.assistant')).toBeVisible({ timeout: 60000 });
  await waitForReady(page);

  const content = page.locator('.message.assistant').last().locator('.message-content');

  // Paragraphs: renderMarkdown separates them with <br>. A collapsed reply
  // would have no <br> at all (only one paragraph of text).
  await expect(content.locator('br')).toHaveCount(3);
  await expect(content).toContainText('Here are two paragraphs.');
  await expect(content).toContainText('The second one starts after a blank line.');

  // List items must be real <li> elements before any reload.
  await expect(content.locator('li')).toHaveCount(2);
  await expect(content.locator('li').nth(0)).toHaveText('first item');
  await expect(content.locator('li').nth(1)).toHaveText('second item');

  // The fenced code block renders as a <pre><code> block.
  await expect(content.locator('pre code')).toHaveText('code line');

  // The reload path must produce the exact same HTML afterwards.
  const streamedHTML = await content.innerHTML();
  await page.reload();
  await waitForAppReady(page);
  const reloadedHTML = await page
    .locator('.message.assistant')
    .last()
    .locator('.message-content')
    .innerHTML();
  expect(reloadedHTML).toBe(streamedHTML);
});
