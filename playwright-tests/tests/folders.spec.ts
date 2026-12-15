import { test, expect } from '@playwright/test';
import { commitTitle, persistSession, sessionActionButtons } from '../fixtures';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('create folder via prompt dialog', async ({ page }) => {
  await page.screenshot({ path: './screenshots/folders-create--logged-in.png', fullPage: true });

  page.once('dialog', async (dialog) => {
    expect(dialog.type()).toBe('prompt');
    await dialog.accept('my-folder');
  });

  await page.click('#new-folder-btn');
  await page.waitForTimeout(300);

  await expect(page.locator('.folder-name:has-text("my-folder")')).toBeVisible();

  await page.screenshot({ path: './screenshots/folders-create--folder-created.png', fullPage: true });
});

test('move session to folder via prompt', async ({ page }) => {
  await page.screenshot({ path: './screenshots/folders-move--logged-in.png', fullPage: true });

  page.once('dialog', async (dialog) => {
    expect(dialog.type()).toBe('prompt');
    await dialog.accept('work');
  });
  await page.click('#new-folder-btn');
  await page.waitForTimeout(300);

  const created = await commitTitle(page, 'standup');
  expect(created.status()).toBe(200);
  // The session must own a transcript file before it is listed in the sidebar
  // and can be moved into the folder.
  await persistSession(page);

  page.once('dialog', async (dialog) => {
    await dialog.accept('work');
  });
  // Action buttons only render on row hover; hover the row first.
  const moveBtn = (await sessionActionButtons(page, 'standup')).first();
  await moveBtn.click();

  // The session must now live inside the "work" folder.
  await expect(
    page.locator('.folder:has(.folder-name:has-text("work")) .chat-item:has-text("standup")')
  ).toBeVisible({ timeout: 10000 });

  await page.screenshot({ path: './screenshots/folders-move--session-moved.png', fullPage: true });
});
