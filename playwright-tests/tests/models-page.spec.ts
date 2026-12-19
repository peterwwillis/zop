import { test, expect } from '@playwright/test';
import { waitForAppReady } from '../fixtures';

// Regression coverage for ding-5f1e38a5: Settings -> Models shows both the
// manually configured [models.*] entries and the models detected from a
// provider, with the detected model mapped to its provider.
const MOCK_MODEL_ID = 'unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL';

test('Models page lists a loaded detected model with its provider name', async ({ page }) => {
  await page.goto('/');
  await waitForAppReady(page);

  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('.settings-tab[data-tab="providers"]');

  // Reuse the checked-in test config's mock LLM endpoint (render-config.sh
  // rewrites its base_url) for a provider added by this spec.
  const llamaswap = page.locator('#providers-editor .config-section', { hasText: 'llamaswap' });
  await expect(llamaswap).toBeVisible();
  const mockBaseURL = await llamaswap.locator('input[data-field="base_url"]').inputValue();
  expect(mockBaseURL).not.toBe('');

  page.once('dialog', dialog => dialog.accept('modelsview'));
  await page.click('#providers-editor .config-add-btn');
  const newProvider = page.locator('#providers-editor .config-section', { hasText: 'modelsview' });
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

  const provider = page.locator('#providers-editor .config-section', { hasText: 'modelsview' });
  await expect(provider).toBeVisible();
  const loadResponse = page.waitForResponse(
    r => r.request().method() === 'POST' && r.url().includes('/api/providers/modelsview/models')
  );
  await provider.locator('.config-load-btn').click();
  const resp = await loadResponse;
  expect(resp.status()).toBe(200);

  await page.click('.settings-tab[data-tab="models"]');
  const detectedRow = page.locator(
    `#models-all .model-list-entry[data-source="detected"][data-model="${MOCK_MODEL_ID}"]`
  );
  await expect(detectedRow).toBeVisible({ timeout: 10000 });
  await expect(detectedRow).toContainText(MOCK_MODEL_ID);
  await expect(detectedRow.locator('.model-providers')).toContainText('modelsview');
});
