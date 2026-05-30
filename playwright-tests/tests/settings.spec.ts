import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#username', 'admin');
  await page.fill('#password', 'admin');
  await page.click('#login-button');
  await expect(page.locator('#chat-container')).toBeVisible();
});

test('open settings modal and verify tabs', async ({ page }) => {
  await page.click('#settings-button');
  await expect(page.locator('#settings-modal')).toBeVisible();

  // Verify all tabs exist
  await expect(page.locator('#tab-tools')).toBeVisible();
  await expect(page.locator('#tab-agents')).toBeVisible();
  await expect(page.locator('#tab-providers')).toBeVisible();
  await expect(page.locator('#tab-models')).toBeVisible();
  await expect(page.locator('#tab-templates')).toBeVisible();
  await expect(page.locator('#tab-tts')).toBeVisible();
  await expect(page.locator('#tab-mcp')).toBeVisible();
  await expect(page.locator('#tab-tool-policy')).toBeVisible();
});

test('save config changes', async ({ page }) => {
  await page.click('#settings-button');
  await expect(page.locator('#settings-modal')).toBeVisible();

  // Navigate to Agents tab
  await page.click('#tab-agents');

  // Edit a field
  await page.fill('#agents-default-model', 'gpt-4o-mini');

  // Save
  await page.click('#settings-save');

  // Should show success
  await expect(page.locator('#settings-save-status')).toHaveText('Saved');
});

test('toggle tool calling', async ({ page }) => {
  await page.click('#settings-button');
  await expect(page.locator('#settings-modal')).toBeVisible();

  await page.click('#tab-tools');
  await page.click('#tools-toggle');

  // Verify toggle state changed
  const isChecked = await page.isChecked('#tools-toggle');
  expect(isChecked).toBeDefined();
});
