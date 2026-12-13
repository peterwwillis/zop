import { test, expect, Page } from '@playwright/test';
import { commitTitle, waitForAppReady } from '../fixtures';

// Regression coverage for the web-UI config/session/log fixes:
//
// 1. Saving a config whose agent references a deleted provider must be
//    REJECTED with a visible error and must NOT brick the app.
// 2. Session names with spaces ("The roman republic") must be accepted.
// 3. The Logs window must show actual server log lines.
// 4. Assistant output must render markdown when the toggle is on.

test.describe('config save validation', () => {
  test('deleting the provider an agent references shows an error and keeps a working UI', async ({ page }) => {
    await page.goto('/');
    await waitForAppReady(page);

    await page.click('#settings-btn');
    await expect(page.locator('#settings-modal')).toBeVisible();

    // Delete the "llamaswap" provider that agents.default references.
    await page.click('.settings-tab[data-tab="providers"]');
    const provSection = page.locator('#providers-editor .config-section', { hasText: 'llamaswap' });
    await expect(provSection).toBeVisible();
    // confirm() must be accepted or the delete is silently canceled.
    page.once('dialog', d => d.accept());
    await provSection.locator('.config-delete-btn').click();
    await expect(provSection).toHaveCount(0);

    // Save must fail with the validation error, not corrupt config.toml.
    await page.click('#settings-save');
    await expect(page.locator('#settings-save-status')).toContainText(/Error.*undefined provider/i, { timeout: 15000 });

    // The app must still work: reload, log in again, open settings — the
    // config was NOT written, so everything still loads.
    await page.reload();
    await expect(page.locator('#chat-title')).toBeVisible({ timeout: 15000 });
    await page.click('#settings-btn');
    await expect(page.locator('#settings-modal')).toBeVisible();
    await page.click('.settings-tab[data-tab="providers"]');
    await expect(page.locator('#providers-editor .config-section', { hasText: 'llamaswap' })).toBeVisible();
  });

  test('a valid trimmed-down config still saves', async ({ page }) => {
    await page.goto('/');
    await waitForAppReady(page);

    await page.click('#settings-btn');
    await page.click('#settings-save'); // unchanged config round-trips
    await expect(page.locator('#settings-save-status')).toHaveText(/Saved/);
  });
});

test.describe('session naming', () => {
  test('chat title with spaces is accepted end-to-end', async ({ page }) => {
    await page.goto('/');
    await waitForAppReady(page);

    const resp = await commitTitle(page, 'The roman republic');
    expect(resp.status()).toBe(200);

    // Persist the transcript (a fresh session only lists once it has
    // messages on disk) and verify it shows up in the sidebar.
    await page.fill('#message-input', 'Reply with just: ok');
    await page.click('#send-btn');
    await expect(page.locator('.chat-item', { hasText: 'The roman republic' })).toBeVisible({ timeout: 15000 });

    // The name sticks after a full reload (agent suffix allowed).
    await page.reload();
    await waitForAppReady(page);
    await expect(page.locator('#chat-title')).toHaveValue(/The roman republic/);
  });
});

test.describe('logs window', () => {
  test('shows real server log lines without --log-file', async ({ page }) => {
    await page.goto('/');
    await waitForAppReady(page);

    await page.click('#status-bar');
    await expect(page.locator('#log-modal')).toBeVisible();
    await expect(page.locator('#log-output')).not.toBeEmpty({ timeout: 10000 });
    await expect(page.locator('#log-output')).toContainText('[webui]', { timeout: 10000 });
  });
});

test.describe('markdown rendering', () => {
  test('assistant markdown renders as HTML; toggle switches back to plain text', async ({ page }) => {
    await page.route('**/api/chat/send*', route => {
      // Fake an SSE assistant reply containing markdown.
      const body = [
        'event: chunk',
        'data: # Heading One',
        '',
        'data: ',
        '',
        'data: This has **bold** and `inline code`.',
        '',
        'event: done',
        'data: ',
        '',
        ''
      ].join('\n');
      route.fulfill({
        status: 200,
        headers: { 'Content-Type': 'text/event-stream' },
        body
      });
    });

    await page.goto('/');
    await waitForAppReady(page);

    // Toggle is on by default: send a message and check rendered HTML.
    await page.fill('#message-input', 'hello');
    await page.click('#send-btn');

    const content = page.locator('#messages .message.assistant .message-content').last();
    await expect(content.locator('h1', { hasText: 'Heading One' })).toBeVisible();
    await expect(content.locator('strong', { hasText: 'bold' })).toBeVisible();
    await expect(content.locator('code', { hasText: 'inline code' })).toBeVisible();

    // Turn rendering off via Settings → Tools; existing messages re-render
    // as plain (escaped) text.
    await page.click('#settings-btn');
    await page.click('.settings-tab[data-tab="tools"]');
    await page.uncheck('#render-markdown-toggle');
    await page.keyboard.press('Escape');
    await page.click('.modal-close');

    await expect(content.locator('h1')).toHaveCount(0);
    await expect(content).toContainText('# Heading One');

    // Restore default for subsequent tests (localStorage persists per origin).
    await page.evaluate(() => localStorage.setItem('zop-render-markdown', '1'));
  });
});

// Regression coverage for ding-6c48b908: a markdown link target is attacker
// controlled (it comes from streamed model output), so it must never be able
// to close the `href` attribute of the anchor renderMarkdown builds. The old
// escaper left `"` and `'` raw, so `[x](https://a"onpointerover=alert(1))`
// produced a live onpointerover handler.
test.describe('markdown link attribute injection (XSS)', () => {
  /** Fake an SSE assistant reply that streams the given payload in two chunks. */
  async function mockHostileReply(page: Page, payload: string) {
    const half = Math.ceil(payload.length / 2);
    const body = [
      'event: chunk',
      `data: ${payload.slice(0, half)}`,
      '',
      'event: chunk',
      `data: ${payload.slice(half)}`,
      '',
      'event: done',
      'data: ',
      '',
      ''
    ].join('\n');
    await page.route('**/api/chat/send*', route =>
      route.fulfill({
        status: 200,
        headers: { 'Content-Type': 'text/event-stream' },
        body
      })
    );
  }

  /** Send one prompt against the mocked reply and return the last bubble. */
  async function renderPayload(page: Page, payload: string) {
    await page.addInitScript(() => localStorage.setItem('zop-render-markdown', '1'));
    await mockHostileReply(page, payload);
    await page.goto('/');
    await waitForAppReady(page);
    await page.fill('#message-input', 'hello');
    await page.click('#send-btn');
    return page.locator('#messages .message.assistant .message-content').last();
  }

  test('a double quote in a link target cannot add an onpointerover handler', async ({ page }) => {
    const content = await renderPayload(page, '[x](https://a"onpointerover=alert(1))');

    const anchor = content.locator('a').first();
    await expect(anchor).toBeVisible({ timeout: 15000 });

    // No injected handler, and no unexpected attributes at all.
    expect(await anchor.getAttribute('onpointerover')).toBe(null);
    const attrNames = await anchor.evaluate(el =>
      Array.from(el.attributes).map(a => a.name).sort()
    );
    expect(attrNames).toEqual(['href', 'rel', 'target']);

    // The quote survived as DATA inside the href value (entity-encoded in the
    // markup), which is exactly why the attribute cannot be closed early.
    expect(await anchor.getAttribute('href')).toContain('"');

    // Visible text is intact and nothing was parsed as an element.
    await expect(content).toContainText('x');
    await expect(content.locator('img')).toHaveCount(0);
  });

  test('a single quote in a link target cannot add an onpointerover handler', async ({ page }) => {
    const content = await renderPayload(page, "[y](https://b'onpointerover=alert(1))");

    const anchor = content.locator('a').first();
    await expect(anchor).toBeVisible({ timeout: 15000 });

    expect(await anchor.getAttribute('onpointerover')).toBe(null);
    const attrNames = await anchor.evaluate(el =>
      Array.from(el.attributes).map(a => a.name).sort()
    );
    expect(attrNames).toEqual(['href', 'rel', 'target']);
    expect(await anchor.getAttribute('href')).toContain("'");

    await expect(content).toContainText('y');
    await expect(content.locator('img')).toHaveCount(0);
  });

  test('a quote-broken tag in a link target stays plain text', async ({ page }) => {
    const content = await renderPayload(page, '[z](https://c"><img src=x onerror=alert(1)>)');

    // No anchor and no element at all: the whole thing stayed escaped text.
    await expect(content).toContainText('onerror=alert(1)', { timeout: 15000 });
    await expect(content.locator('img')).toHaveCount(0);
    await expect(content.locator('a')).toHaveCount(0);
  });
});
