import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#username', 'admin');
  await page.fill('#password', 'admin');
  await page.click('#login-button');
  await expect(page.locator('#chat-container')).toBeVisible();
});

test('switch agent from dropdown', async ({ page }) => {
  // Open agent dropdown
  await page.click('#agent-select');
  await page.selectOption('#agent-select', 'claude');

  // Provider and model should update
  await expect(page.locator('#provider-select')).toHaveValue('anthropic');
});

test('switch provider from dropdown', async ({ page }) => {
  await page.click('#provider-select');
  await page.selectOption('#provider-select', 'ollama');

  // Model should be cleared or updated
  const modelValue = await page.inputValue('#model-select');
  expect(modelValue).toBeTruthy();
});
