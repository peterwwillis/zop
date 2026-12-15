import { Page, expect } from '@playwright/test';

export const TEST_USER = 'admin';
export const TEST_PASS = 'e2e-test-password!2025';

/** Log in with the default test credentials and wait for the app to load. */
export async function login(page: Page) {
  await page.fill('#login-user', TEST_USER);
  await page.fill('#login-pass', TEST_PASS);
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#chat-title')).toBeVisible({ timeout: 10000 });
}

/** Wait for the status bar to show 'Ready'. */
export async function waitForReady(page: Page, timeout = 60000) {
  await expect(page.locator('#status-text')).toContainText('Ready', { timeout });
}

/** Send a prompt and wait for the response to complete. */
export async function sendPrompt(page: Page, prompt: string) {
  await page.fill('#message-input', prompt);
  await page.click('#send-btn');
  await waitForReady(page);
}

/**
 * Persist the current session by completing one turn.
 *
 * The sidebar lists sessions from the transcript files on disk, and an empty
 * session has no file yet: a session that was only switched to (or renamed)
 * does not appear in the list until a turn is saved. Assertions on a session's
 * sidebar row must therefore come after this, or they only pass when an
 * earlier spec happened to leave a transcript behind.
 */
export async function persistSession(page: Page, prompt = 'Reply with just: ok') {
  await page.fill('#message-input', prompt);
  await page.click('#send-btn');
  // The bubble appears with the first streamed chunk; the status text only
  // returns to 'Ready' once the turn is finished and saved.
  await expect(page.locator('.message.assistant').last()).toBeVisible({ timeout: 60000 });
  await waitForReady(page);
}

/**
 * Wait until the app finished its initial data loads (config, messages,
 * sessions, settings). showApp() flips body[data-app-ready] once they settle;
 * without this, assertions race against slow per-user controller creation.
 */
export async function waitForAppReady(page: Page, timeout = 30000) {
  await expect(page.locator('body[data-app-ready="true"]')).toHaveCount(1, { timeout });
}

/**
 * Session action buttons (.session-actions) are hidden until their
 * .chat-item row is hovered; hover the row first, then interact.
 */
export async function sessionActionButtons(page: Page, sessionName: string) {
  const item = page.locator(`.chat-item:has-text("${sessionName}")`);
  await expect(item).toBeVisible();
  await item.hover();
  return item.locator('.session-actions button');
}

/**
 * Commit a chat-title rename/create (fill + blur) and wait for the resulting
 * POST /api/sessions... call to complete. Replaces fixed sleeps that raced
 * the async blur handler.
 */
export async function commitTitle(page: Page, name: string) {
  const respPromise = page.waitForResponse(
    r => r.request().method() === 'POST' && r.url().includes('/api/sessions')
  );
  await page.fill('#chat-title', name);
  await page.locator('#chat-title').blur();
  const resp = await respPromise;
  // The handler reloads the session list after the POST; wait for that too.
  await page.waitForResponse(r => r.request().method() === 'GET' && r.url().endsWith('/api/sessions'));
  return resp;
}
