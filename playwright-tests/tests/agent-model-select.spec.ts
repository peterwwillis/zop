import { test, expect } from '@playwright/test';
import { waitForAppReady } from '../fixtures';

// Regression coverage for ding-16cc3297: in Settings -> Agents the model field
// is a select of the models known for the agent's provider (configured
// [models] entries plus detected provider models), and changing the provider
// refreshes those options.
const MOCK_MODEL_ID = 'unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL';

test('agent model is a select containing the provider model ids', async ({ page }) => {
  await page.goto('/');
  await waitForAppReady(page);

  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('.settings-tab[data-tab="agents"]');

  const defaultAgent = page.locator('#agents-editor .config-section', {
    has: page.locator('.config-section-body[data-name="default"]')
  });
  await defaultAgent.locator('.config-section-header').click();
  const model = defaultAgent.locator('select[data-field="model"]');
  await expect(model).toBeVisible();
  await expect(model.locator(`option[value="${MOCK_MODEL_ID}"]`)).toHaveCount(1);
  await expect(model).toHaveValue(MOCK_MODEL_ID);
});

test('changing the agent provider refreshes the model options', async ({ page }) => {
  await page.goto('/');
  await waitForAppReady(page);

  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('.settings-tab[data-tab="agents"]');

  // Add an agent: with no provider selected there are no known models, so the
  // model select shows a placeholder option instead of being empty.
  page.once('dialog', dialog => dialog.accept('modeltest'));
  await page.click('#agents-editor .config-add-btn');
  const agent = page.locator('#agents-editor .config-section', {
    has: page.locator('.config-section-body[data-name="modeltest"]')
  });
  await agent.locator('.config-section-header').click();
  await expect(agent).toBeVisible();

  const provider = agent.locator('select[data-field="provider"]');
  const model = agent.locator('select[data-field="model"]');
  await expect(model).toBeVisible();
  const before = await model.locator('option').evaluateAll(opts => opts.map(o => o.value));
  expect(before).toEqual(['']);
  await expect(model.locator('option[value=""]')).toHaveText('(no models known)');

  // Selecting the mock provider fills the model options from the config.
  await provider.selectOption('llamaswap');
  await expect(model.locator(`option[value="${MOCK_MODEL_ID}"]`)).toHaveCount(1);
  await expect(model.locator('option')).not.toHaveCount(1);
});
