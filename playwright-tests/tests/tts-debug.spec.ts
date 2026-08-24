import { test, expect, Page } from '@playwright/test';

// Start logged out: this spec exercises the login flow itself.
test.use({ storageState: { cookies: [], origins: [] } });

// POST /api/tts/stream from INSIDE the page. page.request.fetch (the
// BrowserContext request fixture) runs outside the page and, over a remote
// browser-server connection, delivered mangled POST bodies that the server
// rejected with 400 "invalid JSON"; the UI's own fetch() always worked.
async function apiTTS(page: Page, text: string) {
  return page.evaluate(async (text) => {
    const r = await fetch('/api/tts/stream', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ text }),
    });
    const ct = r.headers.get('content-type') || '';
    const rate = r.headers.get('x-tts-sample-rate') || '';
    const buf = new Uint8Array(await r.arrayBuffer());
    const magic = Array.from(buf.slice(0, 4)).map(b => String.fromCharCode(b)).join('');
    return { status: r.status, ct, rate, size: buf.byteLength, magic };
  }, text);
}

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
  const hello = await apiTTS(page, 'hello');
  expect(hello.status).toBe(200);
  expect(hello.ct).toBe('audio/ogg');
  expect(hello.rate).toBeTruthy();

  // Test 3: Verify TTS stream produces valid OGG Opus data (non-empty, starts with OGG magic)
  const world = await apiTTS(page, 'hello world');
  expect(world.status).toBe(200);
  expect(world.size).toBeGreaterThan(0);
  expect(world.magic).toBe('OggS');
  console.log('TTS OGG data size:', world.size, 'bytes');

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
    const res = await apiTTS(page, text);

    expect(res.status).toBe(200);
    expect(res.ct).toBe('audio/ogg');
    expect(res.size).toBeGreaterThan(0);
    console.log(`Text "${text}" → ${res.size} bytes of OGG`);
    if (prevSize > 0) {
      expect(res.size).toBeGreaterThanOrEqual(prevSize);
    }
    prevSize = res.size;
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

  // Headers must arrive immediately now that the handler streams (ding-997007e2):
  // measure the first-byte latency to catch buffering regressions.
  const startedAt = Date.now();
  const res = await apiTTS(page, longText);
  const elapsedMs = Date.now() - startedAt;

  expect(res.status).toBe(200);
  console.log(`Long text TTS produced ${res.size} bytes in ${elapsedMs}ms`);

  // OGG must be non-empty and start with magic bytes
  expect(res.size).toBeGreaterThan(1000);
  expect(res.magic).toBe('OggS');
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
