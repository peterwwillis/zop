import { test, expect } from '@playwright/test';
import { waitForAppReady } from '../fixtures';

// Regression coverage for ding-6fb254eb: the agent provider field is a select
// listing the configured [providers.*] names, not a free-text input.

test('agent provider is a select of configured providers and refreshes without reload', async ({ page }) => {
  await page.goto('/');
  await waitForAppReady(page);

  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('.settings-tab[data-tab="agents"]');

  const defaultAgent = page.locator('#agents-editor .config-section-body[data-name="default"]');
  const provider = defaultAgent.locator('select[data-field="provider"]');
  await expect(provider).toBeVisible();
  await expect(provider).toHaveValue('llamaswap');

  const options = await provider.locator('option').evaluateAll(opts => opts.map(o => o.value));
  expect(options).toContain('llamaswap');

  // Adding a provider in the Providers panel must update the agent dropdown
  // in place, without reloading the page.
  await page.click('.settings-tab[data-tab="providers"]');
  page.once('dialog', dialog => dialog.accept('addedprovider'));
  await page.click('#providers-editor .config-add-btn');
  await expect(page.locator('#providers-editor .config-section', { hasText: 'addedprovider' })).toBeVisible();

  await page.click('.settings-tab[data-tab="agents"]');
  await expect(provider).toBeVisible();
  await expect(provider.locator('option[value="addedprovider"]')).toHaveCount(1);
  await expect(provider.locator('option[value="llamaswap"]')).toHaveCount(1);
  await expect(provider).toHaveValue('llamaswap');
});

test('agent provider keeps an existing unknown value visible and selected', async ({ page }) => {
  // An invalid config can still be opened for repair through the raw-config
  // fallback. Serve one whose agent points at a provider not in [providers].
  await page.route('**/api/config/full', async route => {
    const response = await route.fetch();
    const body = await response.json();
    body.agents = body.agents || {};
    body.agents.default = body.agents.default || {};
    body.agents.default.provider = 'ghost-provider';
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(body)
    });
  });

  await page.goto('/');
  await waitForAppReady(page);

  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('.settings-tab[data-tab="agents"]');

  const defaultAgent = page.locator('#agents-editor .config-section-body[data-name="default"]');
  const provider = defaultAgent.locator('select[data-field="provider"]');
  await expect(provider).toBeVisible();
  await expect(provider).toHaveValue('ghost-provider');
  await expect(provider.locator('option[value="ghost-provider"]')).toHaveCount(1);
  await expect(provider.locator('option[value="llamaswap"]')).toHaveCount(1);
});
