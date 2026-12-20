import { test, expect, Page } from '@playwright/test';
import { commitTitle, persistSession, waitForAppReady } from '../fixtures';

// Regression coverage for ding-7be19635: switching sessions restores the
// session's agent/provider/model in the header selectors, and a model chosen
// during a session persists when switching away and back and after a reload.

const DEFAULT_MODEL = 'unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL';
const ALT_AGENT = 'alt';
const ALT_MODEL = 'alt-model';

async function ensureAgentMode(page: Page) {
  if (await page.locator('#agent-select').isVisible()) return;
  await page.click('#mode-toggle');
  await expect(page.locator('#agent-select')).toBeVisible();
}

async function ensureManualMode(page: Page) {
  if (await page.locator('#manual-controls').isVisible()) return;
  await page.click('#mode-toggle');
  await expect(page.locator('#manual-controls')).toBeVisible();
}

async function selectAgent(page: Page, agent: string) {
  await ensureAgentMode(page);
  if (await page.locator('#agent-select').inputValue() === agent) return;
  const resp = page.waitForResponse(
    r => r.request().method() === 'POST' && r.url().endsWith('/api/agent/switch')
  );
  const configResp = page.waitForResponse(
    r => r.request().method() === 'GET' && r.url().endsWith('/api/config')
  );
  await page.locator('#agent-select').selectOption(agent);
  await resp;
  await configResp;
}

async function selectModel(page: Page, model: string) {
  await ensureManualMode(page);
  if (await page.locator('#model-select').inputValue() === model) return;
  const resp = page.waitForResponse(
    r => r.request().method() === 'POST' && r.url().endsWith('/api/model/switch')
  );
  await page.locator('#model-select').selectOption(model);
  await resp;
}

async function clickSession(page: Page, sessionName: string) {
  const switched = page.waitForResponse(
    r => r.request().method() === 'POST' && r.url().endsWith('/switch')
  );
  // switchSession reloads /api/config after a successful switch so the
  // header selectors show the session's values.
  const configResp = page.waitForResponse(
    r => r.request().method() === 'GET' && r.url().endsWith('/api/config')
  );
  await page.locator(`.chat-item:has-text("${sessionName}")`).click();
  await switched;
  await configResp;
}

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
  await waitForAppReady(page);
});

test('sessions restore their own agent and model across switches and reload', async ({ page }) => {
  // Session A: default agent and default model.
  await selectAgent(page, 'default');
  await selectModel(page, DEFAULT_MODEL);
  await page.click('#new-chat-btn');
  await page.waitForTimeout(500);
  const createdA = await commitTitle(page, 'sel-a');
  expect(createdA.status()).toBe(200);
  await persistSession(page);
  const sessionA = await page.evaluate(() =>
    fetch('/api/sessions').then(r => r.json()).then(d => d.current));
  expect(sessionA).toContain('sel-a');

  // Session B: alternate agent with its own model.
  await page.click('#new-chat-btn');
  await page.waitForTimeout(500);
  await selectAgent(page, ALT_AGENT);
  await selectModel(page, ALT_MODEL);
  const createdB = await commitTitle(page, 'sel-b');
  expect(createdB.status()).toBe(200);
  await persistSession(page);
  const sessionB = await page.evaluate(() =>
    fetch('/api/sessions').then(r => r.json()).then(d => d.current));
  expect(sessionB).toContain('sel-b');
  expect(sessionB).toContain(ALT_AGENT);

  await expect(page.locator(`.chat-item:has-text("${sessionA}")`)).toBeVisible();
  await expect(page.locator(`.chat-item:has-text("${sessionB}")`)).toBeVisible();

  // Reload: the last active session (B) is restored with its own selectors.
  await page.reload();
  await waitForAppReady(page);
  await expect(page.locator('#agent-select')).toHaveValue(ALT_AGENT);
  await expect(page.locator('#model-select')).toHaveValue(ALT_MODEL);

  // Switching to A restores A's agent and model.
  await clickSession(page, sessionA);
  await expect(page.locator('#agent-select')).toHaveValue('default');
  await expect(page.locator('#model-select')).toHaveValue(DEFAULT_MODEL);

  // Switching back to B restores the model chosen while in B.
  await clickSession(page, sessionB);
  await expect(page.locator('#agent-select')).toHaveValue(ALT_AGENT);
  await expect(page.locator('#model-select')).toHaveValue(ALT_MODEL);
});
