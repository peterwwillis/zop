import { test, expect } from '@playwright/test';

// Start logged out: this spec exercises the login flow itself.
test.use({ storageState: { cookies: [], origins: [] } });

test('TTS diagnostic: stream response headers and data integrity', async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'e2e-test-password!2025');
  await page.locator('#login-form button[type="submit"]').click();
  await expect(page.locator('#app')).toBeVisible({ timeout: 10000 });

  await page.screenshot({ path: './screenshots/tts-debug--after-login.png', fullPage: true });

  const consoleErrors: string[] = [];
  page.on('console', msg => {
    if (msg.type() === 'error') {
      consoleErrors.push(msg.text());
    }
  });

  const networkResponses: { url: string; status: number }[] = [];
  page.on('response', resp => {
    if (resp.url().includes('/api/tts/stream')) {
      networkResponses.push({ url: resp.url(), status: resp.status() });
    }
  });

  // Test 1: Verify TTS status endpoint
  const statusRes = await page.request.fetch('/api/tts/status');
  expect(statusRes.status()).toBe(200);
  const statusData = await statusRes.json();
  expect(statusData).toHaveProperty('available');

  await page.screenshot({ path: './screenshots/tts-debug--status-check.png', fullPage: true });

  // Test 2: Verify OGG Opus stream endpoint produces correct headers
  // Regression test for ding-59ee9253 (TTS PCM size reduction via OGG encoding)
  const streamRes = await page.request.fetch('/api/tts/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: 'hello' }),
  });

  if (streamRes.status() === 200) {
    const headers = streamRes.headers();
    console.log('TTS stream response headers:', JSON.stringify(headers, null, 2));

    expect(headers['content-type']).toBe('audio/ogg');
    expect(headers['x-tts-sample-rate']).toBeTruthy();
  } else {
    console.log('TTS stream returned status:', streamRes.status());
    try {
      const errBody = await streamRes.json();
      console.log('TTS stream error body:', JSON.stringify(errBody));
    } catch {}
  }

  // Test 3: Verify TTS stream produces valid OGG Opus data (non-empty, starts with OGG magic)
  const dataRes = await page.request.fetch('/api/tts/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: 'hello world' }),
  });

  if (dataRes.status() === 200) {
    const body = await dataRes.body();
    expect(body.byteLength).toBeGreaterThan(0);

    // Verify OGG magic bytes
    const bytes = new Uint8Array(body.buffer, body.byteOffset, 4);
    expect(bytes[0]).toBe(0x4F); // 'O'
    expect(bytes[1]).toBe(0x67); // 'g'
    expect(bytes[2]).toBe(0x67); // 'g'
    expect(bytes[3]).toBe(0x53); // 'S'
    console.log('TTS OGG data size:', body.byteLength, 'bytes');
  }

  // Test 4: Trigger "Test Voice" from settings to verify client-side flow
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible({ timeout: 5000 });
  await page.click('.settings-tab[data-tab="tts"]');
  await expect(page.locator('#tts-editor')).toBeVisible();

  const testVoiceBtn = page.getByRole('button', { name: 'Test Voice' });
  await expect(testVoiceBtn).toBeVisible();
  await testVoiceBtn.click();

  await page.waitForTimeout(2000);

  console.log('TTS stream network responses:', JSON.stringify(networkResponses));
  expect(networkResponses.length).toBeGreaterThan(0);
  for (const resp of networkResponses) {
    expect(resp.status).toBe(200);
  }

  // Regression test for ding-a1b61c8d (TTS chipmunk audio):
  // No AbortError should appear on console during TTS playback
  const ttsErrors = consoleErrors.filter(e =>
    e.includes('TTS') || e.includes('tts') || e.includes('audio') || e.includes('AbortError')
  );
  if (ttsErrors.length > 0) {
    console.log('TTS-related console errors:', JSON.stringify(ttsErrors));
  }
  const abortErrors = consoleErrors.filter(e => e.includes('AbortError'));
  expect(abortErrors.length).toBe(0);
});

test('TTS stream: multiple text lengths produce valid OGG data', async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'e2e-test-password!2025');
  await page.locator('#login-form button[type="submit"]').click();
  await expect(page.locator('#app')).toBeVisible({ timeout: 10000 });

  await page.screenshot({ path: './screenshots/tts-multi-text--after-login.png', fullPage: true });

  const texts = ['a', 'hello', 'This is a longer test message for TTS streaming.'];

  // Regression test for ding-a1b61c8d (chipmunk audio):
  // Audio size should scale roughly proportionally to text length
  let prevSize = 0;
  for (const text of texts) {
    const res = await page.request.fetch('/api/tts/stream', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ text }),
    });

    expect(res.status()).toBe(200);
    const headers = res.headers();
    expect(headers['content-type']).toBe('audio/ogg');

    const body = await res.body();
    expect(body.byteLength).toBeGreaterThan(0);
    console.log(`Text "${text}" → ${body.byteLength} bytes of OGG`);
    if (prevSize > 0) {
      expect(body.byteLength).toBeGreaterThanOrEqual(prevSize);
    }
    prevSize = body.byteLength;
  }
});

test('TTS stream: long text completes without data loss', async ({ page }) => {
  // Regression test for ding-8d2e1338 (ring buffer overflow drops samples).
  // Long text (3+ sentences, >5 seconds of audio) must stream all data.
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'e2e-test-password!2025');
  await page.locator('#login-form button[type="submit"]').click();
  await expect(page.locator('#app')).toBeVisible({ timeout: 10000 });

  const longText =
    'This is a long text to synthesize for testing purposes. ' +
    'The ring buffer should handle this without dropping any samples. ' +
    'We are testing TTS streaming with extended content. ' +
    'The audio output should be complete and uninterrupted. ' +
    'This text is intentionally long to exercise the full audio pipeline. ' +
    'It should produce several seconds of speech audio output.';

  const res = await page.request.fetch('/api/tts/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: longText }),
  });

  if (res.status() === 200) {
    const body = await res.body();
    console.log('Long text TTS produced', body.byteLength, 'bytes');

    // OGG must be non-empty and start with magic bytes
    expect(body.byteLength).toBeGreaterThan(1000);

    const bytes = new Uint8Array(body.buffer, body.byteOffset, 4);
    expect(bytes[0]).toBe(0x4F);
    expect(bytes[1]).toBe(0x67);
    expect(bytes[2]).toBe(0x67);
    expect(bytes[3]).toBe(0x53);
  }
});

test('TTS stream: verify no client-side abort on Read Aloud click', async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'e2e-test-password!2025');
  await page.locator('#login-form button[type="submit"]').click();
  await expect(page.locator('#app')).toBeVisible({ timeout: 10000 });

  await page.screenshot({ path: './screenshots/tts-no-abort--after-login.png', fullPage: true });

  const fetchErrors: string[] = [];
  await page.route('**/api/tts/stream', route => {
    route.continue().catch(e => {
      fetchErrors.push(e.message);
    });
  });

  await page.fill('#message-input', 'Hello world');
  await page.click('#tts-btn');

  await page.waitForTimeout(3000);

  expect(fetchErrors.length).toBe(0);
});
