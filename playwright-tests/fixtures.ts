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
