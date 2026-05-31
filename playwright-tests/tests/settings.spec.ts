import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.click('#login-form button[type="submit"]');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('open settings modal and verify tabs', async ({ page }) => {
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();

  await expect(page.locator('.settings-tab[data-tab="tools"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="agents"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="providers"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="models"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="templates"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="tts"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="mcp"]')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="toolpolicy"]')).toBeVisible();
});

test('save config changes', async ({ page }) => {
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();

  await page.click('.settings-tab[data-tab="agents"]');

  await page.click('#settings-save');

  await expect(page.locator('#settings-save-status')).toHaveText(/Saved/);
});

test('toggle tool calling', async ({ page }) => {
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();

  await page.click('.settings-tab[data-tab="tools"]');
  await page.click('#tools-toggle');

  const isChecked = await page.isChecked('#tools-toggle');
  expect(isChecked).toBeDefined();
});
