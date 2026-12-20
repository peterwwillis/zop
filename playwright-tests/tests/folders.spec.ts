import { test, expect } from '@playwright/test';
import { commitTitle, persistSession, sessionActionButtons, waitForAppReady } from '../fixtures';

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

// Regression for ding-3e98fc83: a chat created from a folder must belong to
// that folder — in the sidebar at once, after a message, and after a reload
// (which rebuilds the server-side controller from disk).
test('add chat from a folder keeps the session in that folder after reload', async ({ page, context }) => {
  await waitForAppReady(page);
  const folder = 'add-chat-folder';

  page.once('dialog', async (dialog) => {
    expect(dialog.type()).toBe('prompt');
    await dialog.accept(folder);
  });
  await page.click('#new-folder-btn');

  const folderRow = page.locator(`.folder:has(.folder-name:has-text("${folder}"))`);
  await expect(folderRow.locator('.folder-name')).toBeVisible({ timeout: 10000 });

  // Each folder carries its own Add chat control.
  const addBtn = folderRow.locator('.folder-add');
  await expect(addBtn).toBeVisible();

  const created = page.waitForResponse(
    r => r.request().method() === 'POST' && r.url().endsWith('/api/sessions')
  );
  await addBtn.click();
  const resp = await created;
  expect(resp.status()).toBe(200);
  const sessionName = (await resp.json()).session;
  expect(sessionName).toBeTruthy();

  // The new chat is listed under the folder, and is the active chat.
  await expect(folderRow.locator(`.chat-item:has-text("${sessionName}")`)).toBeVisible({ timeout: 10000 });
  expect(await page.locator('#chat-title').inputValue()).toBe(sessionName);

  // Give the chat a transcript so it is a real session file on disk.
  await persistSession(page);
  await expect(folderRow.locator(`.chat-item:has-text("${sessionName}")`)).toBeVisible({ timeout: 10000 });

  await page.screenshot({ path: './screenshots/folders-add-chat--in-folder.png', fullPage: true });

  // --- Reload with a fresh server-side controller ---
  await context.clearCookies();
  await page.reload();
  await page.fill('#login-pass', 'e2e-test-password!2025');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#chat-title')).toBeVisible({ timeout: 10000 });
  await waitForAppReady(page);

  const reloadedFolder = page.locator(`.folder:has(.folder-name:has-text("${folder}"))`);
  await expect(reloadedFolder.locator(`.chat-item:has-text("${sessionName}")`)).toBeVisible({ timeout: 10000 });
  // Only under the folder, never duplicated in the ungrouped bucket at the bottom.
  const ungroupedMatch = page
    .locator('.folder')
    .filter({ hasNot: page.locator('.folder-name') })
    .locator(`.chat-item:has-text("${sessionName}")`);
  await expect(ungroupedMatch).toHaveCount(0);

  await page.screenshot({ path: './screenshots/folders-add-chat--after-reload.png', fullPage: true });
});

// ding-2ea951eb: deleting a folder through the UI removes it from the sidebar
// without a reload and keeps its sessions, ungrouped, including after reload
// (which rebuilds the server-side controller from disk).
test('delete folder keeps its session ungrouped after reload', async ({ page, context }) => {
  await waitForAppReady(page);
  const folder = 'delete-folder';

  page.once('dialog', async (dialog) => {
    expect(dialog.type()).toBe('prompt');
    await dialog.accept(folder);
  });
  await page.click('#new-folder-btn');

  const folderRow = page.locator(`.folder:has(.folder-name:has-text("${folder}"))`);
  await expect(folderRow.locator('.folder-name')).toBeVisible({ timeout: 10000 });

  // Create a chat in the folder and persist a transcript so it is a real
  // session file on disk.
  const created = page.waitForResponse(
    r => r.request().method() === 'POST' && r.url().endsWith('/api/sessions')
  );
  await folderRow.locator('.folder-add').click();
  const resp = await created;
  expect(resp.status()).toBe(200);
  const sessionName = (await resp.json()).session;
  expect(sessionName).toBeTruthy();
  await expect(folderRow.locator(`.chat-item:has-text("${sessionName}")`)).toBeVisible({ timeout: 10000 });

  await persistSession(page);
  await expect(folderRow.locator(`.chat-item:has-text("${sessionName}")`)).toBeVisible({ timeout: 10000 });
  await page.screenshot({ path: './screenshots/folders-delete--before.png', fullPage: true });

  page.once('dialog', async (dialog) => {
    expect(dialog.type()).toBe('confirm');
    expect(dialog.message()).toContain(folder);
    await dialog.accept();
  });
  const deleted = page.waitForResponse(
    r => r.request().method() === 'DELETE' && r.url().endsWith(`/api/folders/${encodeURIComponent(folder)}`)
  );
  await folderRow.locator('.folder-delete').click();
  expect((await deleted).status()).toBe(200);

  // The folder row is gone without a reload; its session is still listed in
  // the ungrouped bucket.
  await expect(folderRow).toHaveCount(0, { timeout: 10000 });
  const ungroupedRow = page.locator('.folder').filter({ hasNot: page.locator('.folder-name') });
  await expect(ungroupedRow.locator(`.chat-item:has-text("${sessionName}")`)).toBeVisible({ timeout: 10000 });
  await page.screenshot({ path: './screenshots/folders-delete--after.png', fullPage: true });

  // Reload with a fresh server-side controller: the folder stays gone and the
  // session is still present, ungrouped.
  await context.clearCookies();
  await page.reload();
  await page.fill('#login-pass', 'e2e-test-password!2025');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#chat-title')).toBeVisible({ timeout: 10000 });
  await waitForAppReady(page);

  await expect(page.locator(`.folder:has(.folder-name:has-text("${folder}"))`)).toHaveCount(0);
  const reloadedUngrouped = page.locator('.folder').filter({ hasNot: page.locator('.folder-name') });
  await expect(reloadedUngrouped.locator(`.chat-item:has-text("${sessionName}")`)).toBeVisible({ timeout: 10000 });
  await page.screenshot({ path: './screenshots/folders-delete--after-reload.png', fullPage: true });
});
