import { test, expect } from '@playwright/test';
import { waitForAppReady } from '../fixtures';

// Regression coverage for ding-750bc866: saving a new agent in Settings must
// refresh the chat header agent selector, without toggling the mode or
// reloading the page.
const MOCK_MODEL_ID = 'unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL';

test('a new agent saved in Settings appears in the header agent select', async ({ page }) => {
  await page.goto('/');
  await waitForAppReady(page);

  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('.settings-tab[data-tab="agents"]');

  page.once('dialog', dialog => dialog.accept('headerrefresh'));
  await page.click('#agents-editor .config-add-btn');

  const agent = page.locator('#agents-editor .config-section', {
    has: page.locator('.config-section-body[data-name="headerrefresh"]')
  });
  await expect(agent).toBeVisible();
  await agent.locator('.config-section-header').click();

  await agent.locator('select[data-field="provider"]').selectOption('llamaswap');
  const model = agent.locator('select[data-field="model"]');
  await expect(model.locator(`option[value="${MOCK_MODEL_ID}"]`)).toHaveCount(1);
  await model.selectOption(MOCK_MODEL_ID);

  // The save handler reloads /api/config to repopulate the header selectors.
  const configRefresh = page.waitForResponse(
    r => r.request().method() === 'GET' && r.url().endsWith('/api/config')
  );
  await page.click('#settings-save');
  await expect(page.locator('#settings-save-status')).toHaveText(/Saved/);
  await configRefresh;

  await page.click('#settings-modal .modal-close');
  await expect(page.locator('#settings-modal')).toBeHidden();

  // No mode toggle and no reload: the newly saved agent is already listed.
  await expect(page.locator('#agent-select')).toBeVisible();
  await expect(page.locator('#agent-select option[value="headerrefresh"]')).toHaveCount(1);
});
