import { test, expect } from '@playwright/test';
import { waitForAppReady } from '../fixtures';

// Regression coverage for ding-5949b6a8: models discovered by "Load models"
// must appear under the provider that loaded them, without a page reload.
const MOCK_MODEL_ID = 'unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL';

test('Load models shows detected models nested under the provider', async ({ page }) => {
  await page.goto('/');
  await waitForAppReady(page);

  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('.settings-tab[data-tab="providers"]');

  // The checked-in test config's provider already points at the mock LLM
  // (render-config.sh rewrites its base_url). Reuse that endpoint for a newly
  // added provider so this spec does not depend on a hard-coded host address.
  const llamaswap = page.locator('#providers-editor .config-section', { hasText: 'llamaswap' });
  await expect(llamaswap).toBeVisible();
  const mockBaseURL = await llamaswap.locator('input[data-field="base_url"]').inputValue();
  expect(mockBaseURL).not.toBe('');

  // Add a provider pointing at the same mock LLM endpoint.
  page.once('dialog', dialog => dialog.accept('mockload'));
  await page.click('#providers-editor .config-add-btn');
  const newProvider = page.locator('#providers-editor .config-section', { hasText: 'mockload' });
  await expect(newProvider).toBeVisible();
  await newProvider.locator('.config-section-header').click();
  await newProvider.locator('input[data-field="engine"]').fill('openai');
  await newProvider.locator('input[data-field="base_url"]').fill(mockBaseURL);

  await page.click('#settings-save');
  await expect(page.locator('#settings-save-status')).toHaveText(/Saved/);

  // Reload so the newly saved provider is served by the rebuilt controller.
  await page.reload();
  await waitForAppReady(page);
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('.settings-tab[data-tab="providers"]');

  const mockProvider = page.locator('#providers-editor .config-section', { hasText: 'mockload' });
  await expect(mockProvider).toBeVisible();

  const loadResponse = page.waitForResponse(
    r => r.request().method() === 'POST' && r.url().includes('/api/providers/mockload/models')
  );
  await mockProvider.locator('.config-load-btn').click();
  const resp = await loadResponse;
  expect(resp.status()).toBe(200);

  // The detected model id is visible under that provider immediately, without
  // expanding the provider section or reloading the page.
  const detected = mockProvider.locator('.provider-detected-models');
  await expect(detected).toBeVisible();
  await expect(detected.locator('.detected-model', { hasText: MOCK_MODEL_ID })).toBeVisible({ timeout: 10000 });

  // It stays visible when Settings is reopened because the list is persisted
  // server-side and served in /api/config/full.
  await page.click('.modal-close');
  await page.click('#settings-btn');
  await page.click('.settings-tab[data-tab="providers"]');
  const reopened = page.locator('#providers-editor .config-section', { hasText: 'mockload' });
  await expect(reopened.locator('.provider-detected-models')).toContainText(MOCK_MODEL_ID, { timeout: 10000 });
});
