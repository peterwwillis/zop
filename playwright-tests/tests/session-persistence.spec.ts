import { test, expect } from '@playwright/test';
import { commitTitle, sendPrompt, waitForAppReady } from '../fixtures';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
  await waitForAppReady(page);
});

// Regression test for ding-c5dbadfc (chat sessions not persisting conversations).
// Verifies: page opens to last session, messages persist across reload,
// session name shown in title and sidebar.
test('session persists conversation across page reload', async ({ page, context }) => {
  await page.screenshot({ path: './screenshots/session-persistence--after-login.png', fullPage: true });

  // Isolate this test from shared state: name the current session uniquely so
  // the messages we count belong to THIS transcript, not to whatever earlier
  // specs left in the shared controller.
  const sessionName = 'persist-check';
  const created = await commitTitle(page, sessionName);
  expect(created.status()).toBe(200);

  // Send a message
  const prompt = 'What is 2+2? Answer with just the number.';
  await sendPrompt(page, prompt);

  // Verify messages are displayed
  const messages = page.locator('#messages .message');
  await expect(messages.first()).toBeVisible();
  const messageCount = await messages.count();
  expect(messageCount).toBeGreaterThan(0);

  // Verify the session appears in the sidebar
  await expect(page.locator(`.chat-item:has-text("${sessionName}")`)).toBeVisible();

  await page.screenshot({ path: './screenshots/session-persistence--messages-visible.png', fullPage: true });

  // --- Reload the page ---
  // Clear cookies so the server's in-memory session is gone and we get the login form
  await context.clearCookies();
  await page.reload();
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'e2e-test-password!2025');
  await page.click('#login-form button[type=submit]');
  await expect(page.locator('#chat-title')).toBeVisible({ timeout: 10000 });
  await waitForAppReady(page);

  // Verify messages are still displayed after reload
  const dbg = await page.evaluate(async () => {
    const [sess, msgs] = await Promise.all([
      fetch('/api/sessions').then(r => r.json()),
      fetch('/api/chat/messages').then(r => r.json()),
    ]);
    return {
      current: sess.current,
      sessions: sess.sessions,
      folders: (sess.folders || []).map(f => ({ name: f.name, sessions: f.sessions })),
      roles: (msgs.messages || []).map(m => m.role),
    };
  });
  console.log('DBG post-reload state:', JSON.stringify(dbg));
  const messagesAfterReload = page.locator('#messages .message');
  await expect(messagesAfterReload.first()).toBeVisible();
  const messageCountAfterReload = await messagesAfterReload.count();
  console.log(`DBG counts: pre=${messageCount} post=${messageCountAfterReload}`);
  expect(messageCountAfterReload).toBeGreaterThanOrEqual(messageCount);

  await page.screenshot({ path: './screenshots/session-persistence--messages-restored.png', fullPage: true });

  // Verify the chat title still shows the session name
  const titleAfterReload = await page.locator('#chat-title').inputValue();
  expect(titleAfterReload).toContain(sessionName);
});

test('new chat saves current session and starts fresh', async ({ page }) => {
  await page.waitForTimeout(1000);

  await page.screenshot({ path: './screenshots/new-chat-session--after-login.png', fullPage: true });

  // Send a message first
  await page.fill('#message-input', 'Hello, what is the capital of France?');
  await page.click('#send-btn');
  await expect(page.locator('#status-text')).toContainText('Ready', { timeout: 60000 });

  // Get the session name and message count
  const sessionName = await page.locator('#chat-title').inputValue();
  const messagesBeforeClear = await page.locator('#messages .message').count();
  expect(messagesBeforeClear).toBeGreaterThan(0);

  // Click "New Chat" (+ button in sidebar)
  await page.click('#new-chat-btn');

  // Wait for the clear to complete
  await page.waitForTimeout(500);

  // Verify chat area is empty
  const messagesAfterClear = await page.locator('#messages .message').count();
  expect(messagesAfterClear).toBe(0);

  // Verify chat title shows "New chat"
  const titleAfterClear = await page.locator('#chat-title').inputValue();
  expect(titleAfterClear).toBe('New chat');

  await page.screenshot({ path: './screenshots/new-chat-session--empty-messages.png', fullPage: true });

  // Verify the old session still exists in the sidebar
  if (sessionName && sessionName !== 'New chat') {
    await expect(page.locator(`.chat-item:has-text("${sessionName}")`)).toBeVisible();
  }
});

test('switching sessions preserves history', async ({ page, context }) => {
  await page.waitForTimeout(1000);

  await page.screenshot({ path: './screenshots/switch-sessions--after-login.png', fullPage: true });

  // Create first session by sending a message
  await page.fill('#message-input', 'Message in session A');
  await page.click('#send-btn');
  await expect(page.locator('#status-text')).toContainText('Ready', { timeout: 60000 });

  // Wait a moment for the sidebar to refresh
  await page.waitForTimeout(500);

  // Get current session name and rename it for clarity
  const sessionA = 'test-session-a';
  await page.locator('#chat-title').fill(sessionA);
  await page.locator('#chat-title').blur();
  await page.waitForTimeout(500);

  // Now send a message in session A to have some content
  await page.fill('#message-input', 'This is session A');
  await page.click('#send-btn');
  await expect(page.locator('#status-text')).toContainText('Ready', { timeout: 60000 });
  await page.waitForTimeout(500);

  // Create session B via New Chat
  await page.click('#new-chat-btn');
  await page.waitForTimeout(500);

  // Send a message in session B
  await page.fill('#message-input', 'This is session B');
  await page.click('#send-btn');
  await expect(page.locator('#status-text')).toContainText('Ready', { timeout: 60000 });
  await page.waitForTimeout(500);

  const sessionB = 'test-session-b';
  await page.locator('#chat-title').fill(sessionB);
  await page.locator('#chat-title').blur();
  await page.waitForTimeout(500);

  // Verify session B messages are shown
  await expect(page.locator('#messages .message')).not.toHaveCount(0);

  // Switch back to session A by clicking it in the sidebar
  await page.click(`.chat-item:has-text("${sessionA}")`);
  await page.waitForTimeout(500);

  // Verify session A messages are shown (should have at least the "Message in session A" prompt)
  const sessionAMessages = await page.locator('#messages .message').count();
  expect(sessionAMessages).toBeGreaterThan(0);

  await page.screenshot({ path: './screenshots/switch-sessions--session-a-messages.png', fullPage: true });

  // Verify the chat title shows session A
  const title = await page.locator('#chat-title').inputValue();
  expect(title).toContain(sessionA);

  // --- Reload and verify session A is restored ---
  await context.clearCookies();
  await page.reload();
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'e2e-test-password!2025');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#chat-title')).toBeVisible({ timeout: 10000 });
  await waitForAppReady(page);

  // Should still be on session A (the last active session)
  const titleAfterReload = await page.locator('#chat-title').inputValue();
  expect(titleAfterReload).toContain(sessionA);

  // Messages should be restored
  const messagesAfterReload = await page.locator('#messages .message').count();
  expect(messagesAfterReload).toBe(sessionAMessages);
});
