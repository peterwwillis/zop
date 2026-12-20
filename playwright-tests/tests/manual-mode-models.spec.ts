import { test, expect } from '@playwright/test';
import { waitForAppReady } from '../fixtures';

// Regression coverage for ding-23c8adc9: switching to manual mode and picking
// the provider must fill the model dropdown with the detected models for that
// provider right away, without selecting the provider a second time.
const MOCK_MODEL_ID = 'unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL';

function isProviderModelsResponse(r) {
  return r.request().method() === 'GET' && /\/api\/providers\/llamaswap\/models$/.test(r.url());
}

test('entering manual mode loads the models of the current provider', async ({ page }) => {
  await page.goto('/');
  await waitForAppReady(page);

  const modelsResponse = page.waitForResponse(isProviderModelsResponse);
  await page.click('#mode-toggle');
  await expect(page.locator('#manual-controls')).toBeVisible();
  await expect(page.locator('#model-select')).toBeVisible();

  const resp = await modelsResponse;
  expect(resp.status()).toBe(200);
  await expect(page.locator('#provider-select')).toHaveValue('llamaswap');
  await expect(page.locator(`#model-select option[value="${MOCK_MODEL_ID}"]`)).toHaveCount(1);
});

test('picking the mock provider fills the model dropdown without a second change', async ({ page }) => {
  await page.goto('/');
  await waitForAppReady(page);

  await page.click('#mode-toggle');
  await expect(page.locator('#manual-controls')).toBeVisible();
  await expect(page.locator('#model-select')).toBeVisible();

  const modelsResponse = page.waitForResponse(isProviderModelsResponse);
  await page.locator('#provider-select').selectOption('llamaswap');
  const resp = await modelsResponse;
  expect(resp.status()).toBe(200);

  // No second provider change: the mock model is already in the dropdown.
  await expect(page.locator(`#model-select option[value="${MOCK_MODEL_ID}"]`)).toHaveCount(1);
});
