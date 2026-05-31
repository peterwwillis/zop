import { test, expect } from '@playwright/test';

test('TTS diagnostic: stream response headers and data integrity', async ({ page }) => {
  // Login via API to get a session, then use page.request for authenticated calls
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.locator('#login-form button[type="submit"]').click();
  await expect(page.locator('#app')).toBeVisible({ timeout: 10000 });

  await page.screenshot({ path: './screenshots/tts-debug--after-login.png', fullPage: true });

  // Collect console errors during the test
  const consoleErrors: string[] = [];
  page.on('console', msg => {
    if (msg.type() === 'error') {
      consoleErrors.push(msg.text());
    }
  });

  // Collect network responses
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
  expect(statusData.available).toBe(true);

  await page.screenshot({ path: './screenshots/tts-debug--status-check.png', fullPage: true });

  // Test 2: Verify TTS stream endpoint produces correct headers
  const streamRes = await page.request.fetch('/api/tts/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: 'hello' }),
  });

  if (streamRes.status() === 200) {
    const headers = streamRes.headers();
    console.log('TTS stream response headers:', JSON.stringify(headers, null, 2));

    expect(headers['content-type']).toBe('audio/pcm');
    expect(headers['x-tts-sample-rate']).toBeTruthy();
    expect(headers['x-tts-channels']).toBe('1');
    expect(headers['x-tts-format']).toBe('float32');
  } else {
    console.log('TTS stream returned status:', streamRes.status());
    try {
      const errBody = await streamRes.json();
      console.log('TTS stream error body:', JSON.stringify(errBody));
    } catch {}
  }

  // Test 3: Verify TTS stream produces valid PCM data
  const dataRes = await page.request.fetch('/api/tts/stream', {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ text: 'hello world' }),
  });

  if (dataRes.status() === 200) {
    const body = await dataRes.body();
    expect(body.byteLength).toBeGreaterThan(0);
    // Must be multiple of 4 bytes (float32)
    expect(body.byteLength % 4).toBe(0);

    // Check first float32 sample is within reasonable range
    const view = new DataView(body.buffer, body.byteOffset, body.byteLength);
    const firstSample = view.getFloat32(0, true);
    console.log('First PCM sample:', firstSample);
    expect(Math.abs(firstSample)).toBeLessThan(10); // audio samples should be in [-1, 1] range
  }

  // Test 4: Trigger "Test Voice" from settings to verify client-side flow
  await page.click('#settings-btn');
  await expect(page.locator('#settings-modal')).toBeVisible({ timeout: 5000 });
  await page.click('.settings-tab[data-tab="tts"]');
  await expect(page.locator('#tts-editor')).toBeVisible();

  const testVoiceBtn = page.getByText('Test Voice');
  await expect(testVoiceBtn).toBeVisible();
  await testVoiceBtn.click();

  // Wait for any network activity to settle
  await page.waitForTimeout(2000);

  // Check network responses
  console.log('TTS stream network responses:', JSON.stringify(networkResponses));
  expect(networkResponses.length).toBeGreaterThan(0);
  for (const resp of networkResponses) {
    expect(resp.status).toBe(200);
  }

  // Check for console errors (should not have aborted errors)
  const ttsErrors = consoleErrors.filter(e =>
    e.includes('TTS') || e.includes('tts') || e.includes('audio') || e.includes('AbortError')
  );
  if (ttsErrors.length > 0) {
    console.log('TTS-related console errors:', JSON.stringify(ttsErrors));
  }
  // After the fix, there should be no AbortError for the TTS stream
  const abortErrors = consoleErrors.filter(e => e.includes('AbortError'));
  expect(abortErrors.length).toBe(0);
});

test('TTS stream: multiple text lengths produce valid data', async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.locator('#login-form button[type="submit"]').click();
  await expect(page.locator('#app')).toBeVisible({ timeout: 10000 });

  await page.screenshot({ path: './screenshots/tts-multi-text--after-login.png', fullPage: true });

  const texts = ['a', 'hello', 'This is a longer test message for TTS streaming.'];

  for (const text of texts) {
    const res = await page.request.fetch('/api/tts/stream', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ text }),
    });

    expect(res.status()).toBe(200);
    const headers = res.headers();
    expect(headers['content-type']).toBe('audio/pcm');
    expect(headers['x-tts-sample-rate']).toBeTruthy();

    const body = await res.body();
    expect(body.byteLength).toBeGreaterThan(0);
    expect(body.byteLength % 4).toBe(0);
    console.log(`Text "${text}" → ${body.byteLength} bytes of PCM`);
  }
});

test('TTS stream: verify no client-side abort on Read Aloud click', async ({ page }) => {
  await page.goto('/');
  await page.fill('#login-user', 'admin');
  await page.fill('#login-pass', 'admin');
  await page.locator('#login-form button[type="submit"]').click();
  await expect(page.locator('#app')).toBeVisible({ timeout: 10000 });

  await page.screenshot({ path: './screenshots/tts-no-abort--after-login.png', fullPage: true });

  // Collect all fetch failures
  const fetchErrors: string[] = [];
  await page.route('**/api/tts/stream', route => {
    route.continue().catch(e => {
      fetchErrors.push(e.message);
    });
  });

  // Type text and click the TTS read-aloud button next to input
  await page.fill('#message-input', 'Hello world');
  await page.click('#tts-btn');

  // Wait for streaming to settle
  await page.waitForTimeout(3000);

  expect(fetchErrors.length).toBe(0);
});
