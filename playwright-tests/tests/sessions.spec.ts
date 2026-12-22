import { test, expect } from '@playwright/test';
import { commitTitle, persistSession, sessionActionButtons } from '../fixtures';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('create and switch session', async ({ page }) => {
  const resp = await commitTitle(page, 'my-test-session');
  expect(resp.status()).toBe(200);
  // A switched-to session has no transcript file yet, so the sidebar only
  // lists it after one completed turn.
  await persistSession(page);

  await expect(page.locator('.chat-item:has-text("my-test-session")')).toBeVisible();

  await page.click('.chat-item:has-text("my-test-session")');
  await expect(page.locator('#chat-title')).toHaveValue(/my-test-session/);
});

test('rename session via chat title', async ({ page }) => {
  await page.screenshot({ path: './screenshots/rename-session--after-login.png', fullPage: true });
  const created = await commitTitle(page, 'old-name');
  expect(created.status()).toBe(200);
  await persistSession(page);

  await expect(page.locator('.chat-item:has-text("old-name")')).toBeVisible();

  const renamed = await commitTitle(page, 'new-name');
  expect(renamed.status()).toBe(200);

  await expect(page.locator('.chat-item:has-text("new-name")')).toBeVisible();
  await expect(page.locator('.chat-item:has-text("old-name")')).not.toBeVisible();

  await page.screenshot({ path: './screenshots/rename-session--renamed.png', fullPage: true });
});

test('delete session via confirm dialog', async ({ page }) => {
  const created = await commitTitle(page, 'session-to-delete');
  expect(created.status()).toBe(200);
  await persistSession(page);

  page.once('dialog', async (dialog) => {
    await dialog.accept();
  });

  // Action buttons only render on row hover; scroll the ROW into view first.
  const item = page.locator('.chat-item:has-text("session-to-delete")');
  await item.scrollIntoViewIfNeeded();
  const delBtn = (await sessionActionButtons(page, 'session-to-delete')).last();
  await delBtn.click();

  await expect(page.locator('.chat-item:has-text("session-to-delete")')).not.toBeVisible();

  await page.screenshot({ path: './screenshots/delete-session--session-deleted.png', fullPage: true });
});
