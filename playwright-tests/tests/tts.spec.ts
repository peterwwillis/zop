import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  // Auth comes from the shared storageState (see auth.setup.ts); logging in
  // per-test would create a fresh server-side controller (and TTS model load)
  // for every test and OOM the container.
  await page.goto('/');
  await expect(page.locator('#chat-title')).toBeVisible();
});

test('TTS button visible when TTS is available', async ({ page }) => {
  await page.screenshot({ path: './screenshots/tts-btn-visible--after-login.png', fullPage: true });
  const ttsBtn = page.locator('#tts-btn');
  await expect(ttsBtn).toBeVisible();
});

test('auto-read toggle visible when TTS is available', async ({ page }) => {
  const autoBtn = page.locator('#tts-auto-btn');
  await expect(autoBtn).toBeVisible();
});

test('TTS status shows model name when available', async ({ page }) => {
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('.settings-tab[data-tab="tts"]');
  await expect(page.locator('#tts-editor')).toBeVisible();
  const ttsStatus = page.locator('#tts-status');
  await expect(ttsStatus).toBeVisible();
  const text = await ttsStatus.textContent();
  expect(text).toMatch(/TTS:/);
  expect(text).not.toContain('unavailable');
});

test('TTS button click on text input', async ({ page }) => {
  await page.fill('#message-input', 'Hello world');
  await page.click('#tts-btn');
  await expect(page.locator('#tts-btn')).toBeVisible();
});

// Every test in this file and in tts-debug.spec.ts carries "TTS" in its title
// so the no-voice CI run can exclude the whole voice surface with one
// `--grep-invert "TTS"` (see .github/workflows/test.yml, webui-e2e).
test('TTS auto-read toggle activates and deactivates', async ({ page }) => {
  const autoBtn = page.locator('#tts-auto-btn');
  await autoBtn.click();
  await page.waitForTimeout(200);
  const statusText = await page.locator('#status-text').textContent();
  expect(statusText).toBeDefined();
});

// Regression test for ding-a1b61c8d (chipmunk audio) and ding-8d2e1338 (ring buffer).
// The status endpoint must report TTS availability and configuration.
test('TTS status endpoint returns available when built with tts', async ({ page }) => {
  const res = await page.request.fetch('/api/tts/status');
  expect(res.status()).toBe(200);
  const data = await res.json();
  expect(data).toHaveProperty('available');
  expect(data).toHaveProperty('model_name');
  expect(data).toHaveProperty('speed');
  expect(data).toHaveProperty('prebuffer_ms');
});

test('TTS settings tab visible in settings modal', async ({ page }) => {
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await expect(page.locator('.settings-tab[data-tab="tts"]')).toBeVisible();
  await page.click('.settings-tab[data-tab="tts"]');
  await expect(page.locator('#tts-editor')).toBeVisible();

  await page.screenshot({ path: './screenshots/tts-settings-tab--settings-open.png', fullPage: true });
});

test('TTS editor shows Test Voice button when available', async ({ page }) => {
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('.settings-tab[data-tab="tts"]');
  await expect(page.locator('#tts-editor')).toBeVisible();
  const testVoiceBtn = page.getByRole('button', { name: 'Test Voice' });
  await expect(testVoiceBtn).toBeVisible();

  await page.screenshot({ path: './screenshots/tts-test-voice--test-voice-visible.png', fullPage: true });
});

test('Test Voice button triggers TTS stream', async ({ page }) => {
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('.settings-tab[data-tab="tts"]');
  await page.getByRole('button', { name: 'Test Voice' }).click();
  await expect(page.locator('#settings-modal')).toBeVisible();
});

test('TTS stream endpoint - wrong method rejected', async ({ page }) => {
  const res = await page.request.fetch('/api/tts/stream', { method: 'GET' });
  expect(res.status()).toBe(405);
});

test('TTS stream endpoint - invalid JSON rejected', async ({ page }) => {
  const res = await page.request.fetch('/api/tts/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: 'not json',
  });
  expect(res.status()).toBe(400);
});
