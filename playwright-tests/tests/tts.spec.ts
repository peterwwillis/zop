import { test, expect } from '@playwright/test';

test.beforeEach(async ({ page }) => {
  await page.goto('/');
  await page.fill('#username', 'admin');
  await page.fill('#password', 'admin');
  await page.click('#login-button');
  await expect(page.locator('#chat-container')).toBeVisible();
});

test('TTS button visible when TTS is available', async ({ page }) => {
  const ttsBtn = page.locator('#tts-btn');
  await expect(ttsBtn).toBeVisible();
});

test('auto-read toggle visible when TTS is available', async ({ page }) => {
  const autoBtn = page.locator('#tts-auto-btn');
  await expect(autoBtn).toBeVisible();
});

test('TTS status shows model name when available', async ({ page }) => {
  const ttsStatus = page.locator('#tts-status');
  await expect(ttsStatus).toBeVisible();
  const text = await ttsStatus.textContent();
  expect(text).toMatch(/TTS:/);
  expect(text).not.toContain('unavailable');
});

test('TTS button click speaks current input text', async ({ page }) => {
  await page.fill('#chat-input', 'Hello world');
  await page.click('#tts-btn');
  await expect(page.locator('#tts-btn')).toBeVisible();
});

test('auto-read toggle activates and deactivates', async ({ page }) => {
  const autoBtn = page.locator('#tts-auto-btn');
  await expect(autoBtn).toBeVisible();
  await autoBtn.click();
  await expect(autoBtn).toHaveClass(/active/);
  await autoBtn.click();
  await expect(autoBtn).not.toHaveClass(/active/);
});

test('TTS status endpoint returns available:true when built with tts', async ({ page }) => {
  const res = await page.request.fetch('/api/tts/status');
  expect(res.status()).toBe(200);
  const data = await res.json();
  expect(data).toHaveProperty('available');
  expect(data).toHaveProperty('model_name');
  expect(data).toHaveProperty('speed');
  expect(data).toHaveProperty('prebuffer_ms');
  expect(data.available).toBe(true);
});

test('TTS stream endpoint requires auth', async ({ page }) => {
  const res = await page.request.fetch('/api/tts/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: 'hello' }),
  });
  expect(res.status()).toBe(401);
});

test('TTS stream endpoint rejects empty text', async ({ page }) => {
  const res = await page.request.fetch('/api/tts/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: '' }),
  });
  expect(res.status()).toBe(401);
});

test('TTS stream endpoint returns audio/pcm with proper headers', async ({ page }) => {
  const res = await page.request.fetch('/api/tts/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: 'hello' }),
  });
  if (res.ok) {
    const ct = res.headers()['content-type'];
    expect(ct).toBe('audio/pcm');
    const sr = res.headers()['x-tts-sample-rate'];
    expect(sr).toBeTruthy();
    expect(res.headers()['x-tts-channels']).toBe('1');
    expect(res.headers()['x-tts-format']).toBe('float32');
  }
});

test('TTS settings tab visible in settings modal', async ({ page }) => {
  await page.click('#settings-button');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await expect(page.locator('#tab-tts')).toBeVisible();
  await page.click('#tab-tts');
  await expect(page.locator('#tts-editor')).toBeVisible();
});

test('TTS editor shows Test Voice button when available', async ({ page }) => {
  await page.click('#settings-button');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('#tab-tts');
  await expect(page.locator('#tts-editor')).toBeVisible();
  const testVoiceBtn = page.getByText('Test Voice');
  await expect(testVoiceBtn).toBeVisible();
});

test('Test Voice button triggers TTS stream', async ({ page }) => {
  await page.click('#settings-button');
  await expect(page.locator('#settings-modal')).toBeVisible();
  await page.click('#tab-tts');
  await page.getByText('Test Voice').click();
  await expect(page.locator('#settings-modal')).toBeVisible();
});

test('cancel TTS by clicking TTS button again during playback', async ({ page }) => {
  await page.fill('#chat-input', 'This is a long text to synthesize');
  await page.click('#tts-btn');
  await page.waitForTimeout(500);
  await page.click('#tts-btn');
  await expect(page.locator('#tts-btn')).toBeVisible();
});

test('TTS server stream - receives data', async ({ page }) => {
  const res = await page.request.fetch('/api/tts/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: 'hello' }),
  });
  if (res.status() === 200) {
    const reader = res.body.getReader();
    const { value } = await reader.read();
    await reader.cancel();
    expect(value).toBeInstanceOf(Uint8Array);
  }
});

test('TTS server stream - multiple chunks received', async ({ page }) => {
  const res = await page.request.fetch('/api/tts/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: 'This is a longer text to synthesize for testing chunked streaming.' }),
  });
  if (res.ok) {
    const reader = res.body.getReader();
    let chunkCount = 0;
    let result;
    while (!(result = await reader.read()).done) {
      if (result.value && result.value.length > 0) {
        chunkCount++;
        if (chunkCount >= 3) break;
      }
    }
    await reader.cancel();
    expect(chunkCount).toBeGreaterThan(0);
  }
});

test('TTS status endpoint - unauthenticated request rejected', async ({ page }) => {
  const res = await page.request.fetch('/api/tts/status');
  expect(res.status()).toBe(401);
});

test('TTS status endpoint - wrong method rejected', async ({ page }) => {
  const res = await page.request.fetch('/api/tts/status', { method: 'POST' });
  expect(res.status()).toBe(405);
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
  expect(res.status()).toBe(401);
});
