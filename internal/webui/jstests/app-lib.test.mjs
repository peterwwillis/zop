// Unit tests for internal/webui/static/app-lib.js (the pure helpers used by
// app.js). Run with: node --test internal/webui/jstests/
//
// No browser, no jsdom, no dependencies: the only DOM surface app-lib.js uses
// is document.createElement('option'), covered by ./dom-stub.mjs.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';

import lib from '../static/app-lib.js';
import { installDomStub } from './dom-stub.mjs';

const {
  escapeHtml,
  renderMarkdown,
  formatAssistantText,
  splitTextForSpeech,
  createSSEParser,
  performSessionMove,
  nextSessionName,
  providerOptions,
  modelOptions,
  manualModelOptions,
  configSelectorState,
  populateSelect,
  formatUsage,
  detectedModelIds,
  renderDetectedModels,
  mergeModelList,
  modelMetadataSummary
} = lib;

// ── escapeHtml ────────────────────────────────────────────────────────────

test('escapeHtml escapes the five HTML-significant characters', () => {
  assert.equal(escapeHtml('a & b'), 'a &amp; b');
  assert.equal(escapeHtml('<b>hi</b>'), '&lt;b&gt;hi&lt;/b&gt;');
  assert.equal(escapeHtml('"quoted"'), '&quot;quoted&quot;');
  assert.equal(escapeHtml("it's"), 'it&#39;s');
});

test('escapeHtml escapes & before the entities it creates', () => {
  // If & were escaped last, "&lt;" would become "&amp;lt;" and render as
  // literal text instead of "<".
  assert.equal(escapeHtml('&lt;'), '&amp;lt;');
  assert.equal(escapeHtml('<&>'), '&lt;&amp;&gt;');
});

test('escapeHtml coerces input and treats null/undefined as empty', () => {
  assert.equal(escapeHtml(null), '');
  assert.equal(escapeHtml(undefined), '');
  assert.equal(escapeHtml(0), '0');
  assert.equal(escapeHtml(false), 'false');
});

// ── renderMarkdown ────────────────────────────────────────────────────────

test('renderMarkdown renders headings at every level', () => {
  assert.equal(renderMarkdown('# one'), '<h1>one</h1>');
  assert.equal(renderMarkdown('## two'), '<h2>two</h2>');
  assert.equal(renderMarkdown('### three'), '<h3>three</h3>');
  assert.equal(renderMarkdown('###### six'), '<h6>six</h6>');
});

test('renderMarkdown renders emphasis, strong and inline code', () => {
  assert.equal(renderMarkdown('a **b** c'), 'a <strong>b</strong> c');
  assert.equal(renderMarkdown('a __b__ c'), 'a <strong>b</strong> c');
  assert.equal(renderMarkdown('a *b* c'), 'a <em>b</em> c');
  assert.equal(renderMarkdown('a _b_ c'), 'a <em>b</em> c');
  assert.equal(renderMarkdown('a `code` b'), 'a <code>code</code> b');
});

test('renderMarkdown renders blockquotes and bullet/numbered lists', () => {
  assert.equal(renderMarkdown('> quoted'), '<blockquote>quoted</blockquote>');
  assert.equal(renderMarkdown('- a\n- b'), '<ul><li>a</li><li>b</li></ul>');
  assert.equal(renderMarkdown('1. a\n2. b'), '<ul><li>a</li><li>b</li></ul>');
});

test('renderMarkdown joins single newlines with <br>', () => {
  assert.equal(renderMarkdown('line one\nline two'), 'line one<br>line two');
  // A blank line does not produce two <br>.
  assert.equal(renderMarkdown('a\n\nb'), 'a<br>b');
});

test('renderMarkdown keeps fenced code verbatim and escaped', () => {
  // The fenced block is a single placeholder: no <br>, no <strong>, and the
  // fence markers themselves are removed. The newline that preceded the
  // closing fence belongs to the fence and is trimmed, so no blank line is
  // rendered at the end of the block.
  assert.equal(
    renderMarkdown('```js\nconst a = 1 < 2 && 3 > 2;\n```'),
    '<pre><code>const a = 1 &lt; 2 &amp;&amp; 3 &gt; 2;</code></pre>'
  );
  assert.equal(renderMarkdown('```\n# not a heading\n```'), '<pre><code># not a heading</code></pre>');
});

test('renderMarkdown trims exactly one trailing newline from a fenced block', () => {
  // One newline is the fence separator; a second one is an intentional blank
  // line in the code and must survive.
  assert.equal(renderMarkdown('```\na\n\n```'), '<pre><code>a\n</code></pre>');
  assert.equal(renderMarkdown('```\na\n```'), '<pre><code>a</code></pre>');
  // An unclosed fence ending in a newline is trimmed the same way.
  assert.equal(renderMarkdown('```\na\n'), '<pre><code>a</code></pre>');
  // A one-line block has no separator to trim.
  assert.equal(renderMarkdown('```\na```'), '<pre><code>a</code></pre>');
});

test('renderMarkdown escapes inline code content', () => {
  assert.equal(renderMarkdown('`<b>`'), '<code>&lt;b&gt;</code>');
  assert.equal(renderMarkdown('`a & b`'), '<code>a &amp; b</code>');
});

test('renderMarkdown leaves inline code unformatted', () => {
  // Regression: the emphasis passes ran after the <code> wrapper was built,
  // so the source `a *b* c` rendered <em> inside the code span.
  assert.equal(renderMarkdown('a `b *c* d` e'), 'a <code>b *c* d</code> e');
  assert.equal(renderMarkdown('`**x**`'), '<code>**x**</code>');
  assert.equal(renderMarkdown('`__x__`'), '<code>__x__</code>');
  assert.equal(renderMarkdown('`_x_`'), '<code>_x_</code>');
  // Headings, list bullets and quotes inside inline code stay literal text.
  assert.equal(renderMarkdown('`# not a heading`'), '<code># not a heading</code>');
  assert.equal(renderMarkdown('run `-v -x` now'), 'run <code>-v -x</code> now');
});

test('renderMarkdown does not build links or emphasis across code spans', () => {
  const link = renderMarkdown('`[x](https://example.com)`');
  assert.equal(link, '<code>[x](https://example.com)</code>');
  // Code on both sides of real emphasis still formats the emphasis.
  assert.equal(renderMarkdown('`a *b*` and *c*'), '<code>a *b*</code> and <em>c</em>');
});

test('renderMarkdown escapes raw HTML from assistant output', () => {
  const html = renderMarkdown('<img src=x onerror=alert(1)>');
  assert.ok(!html.includes('<img'), html);
  assert.ok(html.includes('&lt;img'), html);
});

test('renderMarkdown links only http(s) targets', () => {
  assert.equal(
    renderMarkdown('[docs](https://example.com/a?b=1)'),
    '<a href="https://example.com/a?b=1" target="_blank" rel="noopener noreferrer">docs</a>'
  );
  // Non-http schemes and attribute-breaking targets are not turned into links.
  const js = renderMarkdown('[x](javascript:alert(1))');
  assert.ok(!js.includes('<a '), js);
  const quoted = renderMarkdown('[x](https://example.com/"onmouseover=alert(1))');
  assert.ok(!/href="[^"]*"[^ >]/.test(quoted), 'no raw quote may escape the href attribute: ' + quoted);
});

// ── formatAssistantText ───────────────────────────────────────────────────

test('formatAssistantText with markdown off escapes and formats code spans', () => {
  const html = formatAssistantText('a <b> `c` ```d```\ne', false);
  assert.equal(html, 'a &lt;b&gt; <code>c</code> <pre><code>d</code></pre><br>e');
});

test('formatAssistantText with markdown on defers to renderMarkdown', () => {
  assert.equal(formatAssistantText('# t', true), renderMarkdown('# t'));
  assert.equal(formatAssistantText('# t', true), '<h1>t</h1>');
});

// ── splitTextForSpeech ────────────────────────────────────────────────────

test('splitTextForSpeech keeps short text in one segment', () => {
  assert.deepEqual(splitTextForSpeech('Hello there. How are you?'), ['Hello there. How are you?']);
});

test('splitTextForSpeech returns nothing for empty/whitespace input', () => {
  assert.deepEqual(splitTextForSpeech(''), []);
  assert.deepEqual(splitTextForSpeech('   \n  '), []);
  assert.deepEqual(splitTextForSpeech('\n\n\n'), []);
});

test('splitTextForSpeech packs sentences up to the segment limit', () => {
  assert.deepEqual(splitTextForSpeech('Aaa. Bbb. Ccc.', 4), ['Aaa.', 'Bbb.', 'Ccc.']);
});

test('splitTextForSpeech hard-splits runs without sentence boundaries', () => {
  const text = 'x'.repeat(100);
  const segments = splitTextForSpeech(text, 10);
  assert.equal(segments.length, 10);
  assert.equal(segments.join(''), text);
  for (const s of segments) assert.equal(s.length, 10);
});

test('splitTextForSpeech never returns empty segments or trailing spaces', () => {
  const segments = splitTextForSpeech('One. Two.   Three.   ', 5);
  for (const s of segments) {
    assert.notEqual(s, '');
    assert.equal(s, s.trim());
  }
});

// ── createSSEParser ───────────────────────────────────────────────────────

function collect() {
  const events = [];
  const parser = createSSEParser((name, data) => events.push([name, data]));
  return { events, parser };
}

test('createSSEParser parses one named event', () => {
  const { events, parser } = collect();
  parser.push('event: chunk\ndata: hello\n\n');
  parser.flush();
  assert.deepEqual(events, [['chunk', 'hello']]);
});

test('createSSEParser handles events split across arbitrary chunk boundaries', () => {
  const { events, parser } = collect();
  parser.push('event: chu');
  parser.push('nk\ndata: hel');
  parser.push('lo\n');
  parser.push('\nevent: done\ndata: \n\n');
  parser.flush();
  assert.deepEqual(events, [['chunk', 'hello'], ['done', '']]);
});

test('createSSEParser accepts CRLF line endings', () => {
  const { events, parser } = collect();
  parser.push('event: chunk\r\ndata: hi\r\n\r\n');
  parser.flush();
  assert.deepEqual(events, [['chunk', 'hi']]);
});

test('createSSEParser joins multiple data lines with newlines', () => {
  const { events, parser } = collect();
  parser.push('event: chunk\ndata: one\ndata: two\n\n');
  parser.flush();
  assert.deepEqual(events, [['chunk', 'one\ntwo']]);
});

test('createSSEParser strips one leading space from data and trims event names', () => {
  const { events, parser } = collect();
  parser.push('event:  chunk  \ndata:   padded\n\ndata:nospace\n\n');
  parser.flush();
  assert.deepEqual(events, [['chunk', '  padded'], ['', 'nospace']]);
});

test('createSSEParser treats ":" lines as keepalive comments', () => {
  const { events, parser } = collect();
  parser.push(': keepalive\n\n: ping\n\nevent: chunk\ndata: x\n\n');
  parser.flush();
  assert.deepEqual(events, [['chunk', 'x']]);
});

test('createSSEParser does not dispatch empty events', () => {
  const { events, parser } = collect();
  parser.push('\n\n\n');
  parser.flush();
  assert.deepEqual(events, []);
});

test('createSSEParser drops a partial final line before flush (documented contract)', () => {
  // push() only processes complete lines. A stream that stops mid-line leaves
  // that line in the buffer, so flush() dispatches the event accumulated so
  // far without it. The Go server always ends an event with a blank line
  // (sseWriter.WriteEvent), so a real stream never ends mid-line; this test
  // pins the behaviour on purpose instead of leaving it implicit.
  const { events, parser } = collect();
  parser.push('event: chunk\ndata: tail');
  parser.flush();
  assert.deepEqual(events, [['chunk', '']]);

  // Same line with the closing newline: parsed, nothing is lost.
  const withNewline = collect();
  withNewline.parser.push('event: chunk\ndata: tail\n');
  withNewline.parser.flush();
  assert.deepEqual(withNewline.events, [['chunk', 'tail']]);
});

test('createSSEParser flush dispatches a complete last line with no blank line', () => {
  const { events, parser } = collect();
  parser.push('event: chunk\ndata: tail\n');
  parser.flush();
  assert.deepEqual(events, [['chunk', 'tail']]);
});

test('createSSEParser parses several events from one chunk in order', () => {
  const { events, parser } = collect();
  parser.push('event: status\ndata: tool round\n\nevent: chunk\ndata: a\n\nevent: done\ndata: \n\n');
  parser.flush();
  assert.deepEqual(events, [['status', 'tool round'], ['chunk', 'a'], ['done', '']]);
});

test('createSSEParser keeps leading empty data lines (newline-only chunk)', () => {
  // A streamed chunk that is only a newline is sent as empty data: lines
  // (`data: \ndata: \n`). Counting data lines instead of testing the
  // accumulated text keeps the leading newline: the old check dropped it and
  // every paragraph break in a streamed reply vanished (ding-0dee6bab).
  const { events, parser } = collect();
  parser.push('event: chunk\ndata: \ndata: \n\n');
  parser.flush();
  assert.deepEqual(events, [['chunk', '\n']]);

  const blank = collect();
  blank.parser.push('event: chunk\ndata: \ndata: \ndata: \n\n');
  blank.parser.flush();
  assert.deepEqual(blank.events, [['chunk', '\n\n']]);

  const leading = collect();
  leading.parser.push('event: chunk\ndata: \ndata: after\n\n');
  leading.parser.flush();
  assert.deepEqual(leading.events, [['chunk', '\nafter']]);
});

test('createSSEParser keeps an empty data line-only event alongside a named one', () => {
  // Event names still dispatch with empty data, and the data counter resets
  // between events so a later event is not joined to the previous one.
  const { events, parser } = collect();
  parser.push('event: chunk\ndata: a\n\nevent: chunk\ndata: \ndata: \ndata: b\n\nevent: done\ndata: \n\n');
  parser.flush();
  assert.deepEqual(events, [['chunk', 'a'], ['chunk', '\n\nb'], ['done', '']]);
});

test('createSSEParser keeps the SSE contract used by Go sse_contract_test.go', () => {
  // internal/webui/sse_contract_test.go parses the server output with these
  // same rules; a real server frame must produce exactly one chunk event.
  const { events, parser } = collect();
  parser.push('event: chunk\ndata: hello world\n\n');
  parser.flush();
  assert.equal(events.length, 1);
  assert.deepEqual(events[0], ['chunk', 'hello world']);
});

// ── performSessionMove ────────────────────────────────────────────────────

// fakeFetch records every call and replays scripted responses in order. An
// unexpected extra request throws, so a wrong call count cannot pass silently.
function fakeFetch(responses) {
  const calls = [];
  const impl = async (url, init) => {
    calls.push({ url, init, body: init && init.body ? JSON.parse(init.body) : null });
    const next = responses.shift();
    if (!next) throw new Error('unexpected extra request: ' + url);
    return next;
  };
  return { impl, calls };
}

const okResponse = () => ({ ok: true, status: 200, json: async () => ({ status: 'ok' }) });
const failResponse = (status, error) => ({ ok: false, status, json: async () => ({ error }) });

// Mirrors app.js apiError(): prefer the server message, fall back to the
// caller's description of the failed step.
const describeError = async (res, fallback) => {
  const data = await res.json().catch(() => ({}));
  return data.error || fallback;
};

test('performSessionMove rejects when the server refuses the move', async () => {
  // Regression for ding-a300b7dd: the response check used to be started
  // without `await`, so this promise resolved (UI says success) and the error
  // escaped as an unhandled rejection.
  const f = fakeFetch([failResponse(500, 'disk on fire')]);
  await assert.rejects(
    () => performSessionMove('chat1', 'none', { fetch: f.impl, describeError }),
    /disk on fire/
  );
  assert.equal(f.calls.length, 1, 'exactly one request is sent before failing');
});

test('performSessionMove stops at a failed folder creation', async () => {
  const f = fakeFetch([failResponse(400, 'folder name required')]);
  await assert.rejects(
    () => performSessionMove('chat1', 'work', { fetch: f.impl, describeError }),
    /folder name required/
  );
  // The move must not be attempted when the folder could not be created.
  assert.deepEqual(f.calls.map(c => c.url), ['/api/folders']);
});

test('performSessionMove creates the folder then moves the session', async () => {
  const f = fakeFetch([okResponse(), okResponse()]);
  await performSessionMove('chat 1', 'work', { fetch: f.impl, describeError });
  assert.deepEqual(f.calls.map(c => c.url), [
    '/api/folders',
    '/api/sessions/chat%201/move'
  ]);
  assert.deepEqual(f.calls.map(c => c.body), [{ name: 'work' }, { folder: 'work' }]);
  assert.equal(f.calls[0].init.method, 'POST');
  assert.equal(f.calls[0].init.headers['Content-Type'], 'application/json');
});

test('performSessionMove unfiles for a blank or "none" choice', async () => {
  for (const choice of ['none', '  ', 'NONE', '', null, undefined]) {
    const f = fakeFetch([okResponse()]);
    await performSessionMove('chat1', choice, { fetch: f.impl, describeError });
    assert.deepEqual(f.calls.map(c => c.url), ['/api/sessions/chat1/move'], 'choice ' + JSON.stringify(choice));
    assert.deepEqual(f.calls.map(c => c.body), [{ folder: '' }], 'choice ' + JSON.stringify(choice));
  }
});

test('performSessionMove accepts the bracketed option the prompt displays', async () => {
  // The prompt offers "[work] [none] [new]"; typing "[work]" verbatim must
  // move into "work", not create a folder named "[work]" (ding-57ccaa3a d).
  const bracketed = fakeFetch([okResponse(), okResponse()]);
  await performSessionMove('chat1', '[work]', { fetch: bracketed.impl, describeError });
  assert.deepEqual(bracketed.calls.map(c => c.body), [{ name: 'work' }, { folder: 'work' }]);

  const none = fakeFetch([okResponse()]);
  await performSessionMove('chat1', ' [none] ', { fetch: none.impl, describeError });
  assert.deepEqual(none.calls.map(c => c.body), [{ folder: '' }]);
});

test('performSessionMove falls back to the step description without a server message', async () => {
  const f = fakeFetch([{ ok: false, status: 503, json: async () => ({}) }]);
  await assert.rejects(
    () => performSessionMove('chat1', 'none', { fetch: f.impl, describeError }),
    /Move failed \(503\)/
  );
  // Without an injected describeError the plain status message is used.
  const g = fakeFetch([failResponse(503, 'ignored')]);
  await assert.rejects(
    () => performSessionMove('chat1', 'none', { fetch: g.impl }),
    /Move failed \(503\)/
  );
});

// ── nextSessionName ───────────────────────────────────────────────────────

test('nextSessionName returns the base name when nothing clashes', () => {
  assert.equal(nextSessionName([], 'chat'), 'chat');
  assert.equal(nextSessionName(['other-default', 'work-2-default'], 'chat'), 'chat');
  assert.equal(nextSessionName(undefined, 'chat'), 'chat');
  assert.equal(nextSessionName(null, ''), 'chat');
});

test('nextSessionName skips an agent-suffixed form of the base name', () => {
  // A chat named "chat" is stored as "chat-default"; picking "chat" again
  // would switch to (and re-file) that existing transcript.
  assert.equal(nextSessionName(['chat-default'], 'chat'), 'chat-2');
  assert.equal(nextSessionName(['chat-default', 'chat-2-default'], 'chat'), 'chat-3');
});

test('nextSessionName never returns a listed name', () => {
  const existing = ['chat', 'chat-2', 'chat-3'];
  const name = nextSessionName(existing, 'chat');
  assert.ok(!existing.includes(name), name + ' must not clash');
  assert.equal(name, 'chat-4');
});

// ── providerOptions ───────────────────────────────────────────────────────

test('providerOptions lists configured provider names sorted', () => {
  assert.deepEqual(
    providerOptions({ zeta: {}, alpha: {}, middle: {} }, 'alpha'),
    ['alpha', 'middle', 'zeta']
  );
  assert.deepEqual(providerOptions(['b', 'a', 'b'], 'a'), ['a', 'b']);
});

test('providerOptions keeps an unknown current provider visible and last', () => {
  assert.deepEqual(
    providerOptions({ llamaswap: {}, openai: {} }, 'ghost'),
    ['llamaswap', 'openai', 'ghost']
  );
  // A configured current value is not appended twice.
  assert.deepEqual(
    providerOptions({ llamaswap: {}, openai: {} }, 'openai'),
    ['llamaswap', 'openai']
  );
});

test('providerOptions keeps an empty choice for an unset current provider', () => {
  assert.deepEqual(providerOptions({ llamaswap: {} }, ''), ['', 'llamaswap']);
  assert.deepEqual(providerOptions({ llamaswap: {} }, undefined), ['', 'llamaswap']);
});

test('providerOptions tolerates missing providers and odd values', () => {
  assert.deepEqual(providerOptions(undefined, 'ghost'), ['ghost']);
  assert.deepEqual(providerOptions(null, null), ['']);
  assert.deepEqual(providerOptions({ a: {}, '': {}, b: {} }, ''), ['', 'a', 'b']);
});

// ── modelOptions ──────────────────────────────────────────────────────────

test('modelOptions lists configured models for the provider sorted', () => {
  const models = {
    gpt4o: { model_id: 'gpt-4o', provider: 'openai' },
    claude: { model_id: 'claude-3-5-sonnet', provider: 'anthropic' },
    gpt35: { model_id: 'gpt-3.5-turbo', provider: 'openai' }
  };
  // Models tagged for another provider are excluded; the option values are
  // the config entry names the agent's model field refers to.
  assert.deepEqual(modelOptions(models, {}, 'openai', 'gpt4o'), ['gpt35', 'gpt4o']);
});

test('modelOptions includes untagged manual models for any provider', () => {
  // Manually configured [models] entries usually carry no provider tag and
  // are global, so they are offered for the selected provider.
  const models = {
    mock: { model_id: 'mock-model' },
    other: { model_id: 'other-model', provider: 'elsewhere' }
  };
  assert.deepEqual(modelOptions(models, {}, 'llamaswap', ''), ['', 'mock']);
});

test('modelOptions adds detected provider models deduplicated and sorted', () => {
  const models = {
    mock: { model_id: 'mock-model', provider: 'llamaswap' }
  };
  const providerModels = {
    llamaswap: [{ id: 'mock-model' }, { id: 'zeta-model' }, 'alpha-model', { name: 'named-model' }],
    openai: [{ id: 'gpt-4o' }]
  };
  assert.deepEqual(
    modelOptions(models, providerModels, 'llamaswap', 'mock'),
    ['alpha-model', 'mock', 'mock-model', 'named-model', 'zeta-model']
  );
  // Another provider's detected models are not offered, and models tagged for
  // a different provider are excluded too.
  assert.deepEqual(
    modelOptions(models, providerModels, 'openai', ''),
    ['', 'gpt-4o']
  );
});

test('modelOptions keeps an unknown current model visible and last', () => {
  const models = { mock: { model_id: 'mock-model', provider: 'llamaswap' } };
  assert.deepEqual(
    modelOptions(models, { llamaswap: ['alpha'] }, 'llamaswap', 'manual-value'),
    ['alpha', 'mock', 'manual-value']
  );
  // A known current value is not appended twice.
  assert.deepEqual(
    modelOptions(models, { llamaswap: ['alpha'] }, 'llamaswap', 'alpha'),
    ['alpha', 'mock']
  );
});

test('modelOptions returns an empty placeholder when nothing is known', () => {
  assert.deepEqual(modelOptions({}, {}, 'llamaswap', ''), ['']);
  assert.deepEqual(modelOptions({}, {}, '', ''), ['']);
  // An existing manual value survives even when no model list is known.
  assert.deepEqual(modelOptions({}, {}, 'llamaswap', 'manual-value'), ['manual-value']);
  // With no provider selected, even detected models are not offered.
  assert.deepEqual(modelOptions({ mock: {} }, { llamaswap: ['alpha'] }, '', ''), ['']);
});

test('modelOptions tolerates missing inputs and odd values', () => {
  assert.deepEqual(modelOptions(undefined, undefined, 'p', ''), ['']);
  assert.deepEqual(modelOptions(null, null, null, null), ['']);
  assert.deepEqual(modelOptions({ '': {}, a: { provider: 'p' } }, { p: null }, 'p', undefined), ['', 'a']);
  assert.deepEqual(modelOptions({ a: { provider: 'p' } }, { p: 'str' }, 'p', 'x'), ['a', 'x']);
});

// ── manualModelOptions ───────────────────────────────────────────────────

test('manualModelOptions merges configured and detected models sorted', () => {
  assert.deepEqual(
    manualModelOptions(['mock'], [{ id: 'zeta' }, 'alpha', { name: 'named' }], 'mock'),
    ['alpha', 'mock', 'named', 'zeta']
  );
});

test('manualModelOptions deduplicates and keeps the current selection', () => {
  assert.deepEqual(
    manualModelOptions(['mock', 'shared'], ['shared', 'detected'], 'shared'),
    ['detected', 'mock', 'shared']
  );
  // An unknown current value is appended so it stays selectable.
  assert.deepEqual(
    manualModelOptions(['mock'], ['detected'], 'manual-value'),
    ['detected', 'mock', 'manual-value']
  );
});

test('manualModelOptions keeps an empty leading choice when current is empty', () => {
  assert.deepEqual(manualModelOptions(['mock'], ['detected'], ''), ['', 'detected', 'mock']);
  assert.deepEqual(manualModelOptions([], [], ''), ['']);
  assert.deepEqual(manualModelOptions([], [], 'manual-value'), ['manual-value']);
});

test('manualModelOptions tolerates missing or odd inputs', () => {
  assert.deepEqual(manualModelOptions(undefined, undefined, undefined), ['']);
  assert.deepEqual(manualModelOptions(null, null, null), ['']);
  assert.deepEqual(manualModelOptions('not-a-list', 'not-a-list', ''), ['']);
  assert.deepEqual(manualModelOptions([' mock '], [{ id: '  ' }, null, ' det '], 'mock'), ['det', 'mock']);
});

// ── configSelectorState ──────────────────────────────────────────────────

test('configSelectorState extracts the header selector items and selections', () => {
  const state = configSelectorState({
    agents: ['default', 'newagent'],
    active_agent: 'default',
    providers: ['llamaswap'],
    current_provider: 'llamaswap',
    models: ['mock'],
    current_model_key: 'mock',
    current_model: 'mock-model-id'
  });
  assert.deepEqual(state.agents, { items: ['default', 'newagent'], selected: 'default' });
  assert.deepEqual(state.providers, { items: ['llamaswap'], selected: 'llamaswap' });
  assert.deepEqual(state.models, { items: ['mock'], selected: 'mock' });
});

test('configSelectorState prefers the model config key over the resolved id', () => {
  const state = configSelectorState({
    models: ['key1', 'key2'],
    current_model_key: 'key2',
    current_model: 'resolved-id'
  });
  assert.equal(state.models.selected, 'key2');
});

test('configSelectorState falls back to current_model when no key is reported', () => {
  const state = configSelectorState({ models: ['resolved-id'], current_model: 'resolved-id' });
  assert.equal(state.models.selected, 'resolved-id');
  assert.equal(configSelectorState({ current_model_key: '', current_model: 'id' }).models.selected, 'id');
});

test('configSelectorState tolerates missing, malformed and odd payloads', () => {
  const blank = {
    agents: { items: [], selected: '' },
    providers: { items: [], selected: '' },
    models: { items: [], selected: '' }
  };
  assert.deepEqual(configSelectorState(undefined), blank);
  assert.deepEqual(configSelectorState(null), blank);
  // Non-array lists are replaced with empty arrays instead of breaking forEach.
  assert.deepEqual(configSelectorState({ agents: 'nope', providers: {}, models: null }), blank);
  // Scalar selections are stringified; null/undefined become empty strings.
  assert.deepEqual(configSelectorState({
    agents: ['a'], active_agent: 0,
    providers: ['p'], current_provider: null,
    models: ['m'], current_model_key: undefined, current_model: 7
  }), {
    agents: { items: ['a'], selected: '0' },
    providers: { items: ['p'], selected: '' },
    models: { items: ['m'], selected: '7' }
  });
});

// ── populateSelect ────────────────────────────────────────────────────────

test('populateSelect fills options and selects the requested item', () => {
  const dom = installDomStub();
  try {
    const select = dom.createElement('select');
    populateSelect(select, ['alpha', 'beta'], 'beta');
    assert.deepEqual(select.children.map(o => o.value), ['alpha', 'beta']);
    assert.deepEqual(select.children.map(o => o.textContent), ['alpha', 'beta']);
    assert.equal(select.value, 'beta');
  } finally {
    dom.uninstall();
  }
});

test('populateSelect keeps the previous selection when nothing is requested', () => {
  const dom = installDomStub();
  try {
    const select = dom.createElement('select');
    populateSelect(select, ['a', 'b'], 'b');
    populateSelect(select, ['a', 'b']);
    assert.equal(select.value, 'b');
  } finally {
    dom.uninstall();
  }
});

test('populateSelect prefers the requested over the previous selection', () => {
  const dom = installDomStub();
  try {
    const select = dom.createElement('select');
    populateSelect(select, ['a', 'b'], 'b');
    populateSelect(select, ['a', 'b'], 'a');
    assert.equal(select.value, 'a');
  } finally {
    dom.uninstall();
  }
});

test('populateSelect drops a selection that is no longer offered', () => {
  const dom = installDomStub();
  try {
    const select = dom.createElement('select');
    populateSelect(select, ['a', 'b'], 'b');
    populateSelect(select, ['a'], 'b');
    assert.equal(select.value, '');
  } finally {
    dom.uninstall();
  }
});

test('populateSelect replaces the option list on every call', () => {
  const dom = installDomStub();
  try {
    const select = dom.createElement('select');
    populateSelect(select, ['a', 'b'], 'a');
    populateSelect(select, ['c'], '');
    assert.deepEqual(select.children.map(o => o.value), ['c']);
  } finally {
    dom.uninstall();
  }
});

// ── wiring ────────────────────────────────────────────────────────────────

test('app-lib.js exports window.ZopLib in a browser-shaped context', () => {
  // The browser branch of the UMD wrapper: no `module`, a global object that
  // app.js reads as `window.ZopLib`.
  const src = readFileSync(fileURLToPath(new URL('../static/app-lib.js', import.meta.url)), 'utf8');
  const sandbox = { window: {} };
  sandbox.globalThis = sandbox;
  sandbox.window = sandbox;
  vm.runInNewContext(src, sandbox);
  assert.equal(typeof sandbox.ZopLib, 'object');
  for (const name of ['escapeHtml', 'renderMarkdown', 'formatAssistantText',
    'splitTextForSpeech', 'createSSEParser', 'performSessionMove', 'providerOptions',
    'configSelectorState', 'populateSelect', 'detectedModelIds', 'renderDetectedModels',
    'mergeModelList', 'modelMetadataSummary']) {
    assert.equal(typeof sandbox.ZopLib[name], 'function', name + ' missing from window.ZopLib');
  }
  assert.ok(!('ZopLib' in globalThis), 'loading in the browser context must not leak into the test global');
});

test('index.html gives every icon-only button an accessible name', () => {
  // Icon-only buttons (+, ⚙, 🎤, 🔈, ■, ×) carry only a title attribute,
  // which screen readers do not announce reliably. Every button must have
  // either visible text or an aria-label.
  const here = fileURLToPath(new URL('.', import.meta.url));
  const html = readFileSync(here + '../static/index.html', 'utf8');
  const buttons = [...html.matchAll(/<button\b([^>]*)>([\s\S]*?)<\/button>/g)];
  assert.ok(buttons.length > 5, 'found only ' + buttons.length + ' buttons');
  const unnamed = buttons
    .filter(([, attrs, inner]) => !/aria-label=/.test(attrs) && !/[A-Za-z]/.test(inner.replace(/<[^>]*>/g, '')))
    .map(([, attrs]) => attrs.trim());
  assert.deepEqual(unnamed, [], 'icon-only buttons need an aria-label: ' + JSON.stringify(unnamed));
});

test('index.html loads app-lib.js before app.js', () => {
  const here = fileURLToPath(new URL('.', import.meta.url));
  const html = readFileSync(here + '../static/index.html', 'utf8');
  const libAt = html.indexOf('src="app-lib.js"');
  const appAt = html.indexOf('src="app.js"');
  assert.ok(libAt >= 0, 'index.html must load app-lib.js');
  assert.ok(appAt >= 0, 'index.html must load app.js');
  assert.ok(libAt < appAt, 'app-lib.js must load before app.js (app.js reads window.ZopLib)');
});

test('formatUsage renders token totals and hides a zero total', () => {
  assert.equal(formatUsage(0, 0), '');
  assert.equal(formatUsage(12, 0), '12 in / 0 out tokens');
  assert.equal(formatUsage(1200, 345), '1200 in / 345 out tokens');
});

// ── detected provider models ──────────────────────────────────────────────

test('detectedModelIds accepts model objects and bare strings', () => {
  assert.deepEqual(
    detectedModelIds([{ id: 'gpt-4o' }, { name: 'fallback-name' }, 'bare-id', null, {}]),
    ['gpt-4o', 'fallback-name', 'bare-id']
  );
  assert.deepEqual(detectedModelIds(undefined), []);
});

test('renderDetectedModels lists detected ids read-only, escaped', () => {
  const html = renderDetectedModels([{ id: 'mock-model-1', provider: 'mock' }]);
  assert.ok(html.includes('Detected models'), html);
  assert.ok(html.includes('<li class="detected-model" data-model="mock-model-1">mock-model-1</li>'), html);
});

test('renderDetectedModels escapes provider-supplied model ids', () => {
  const html = renderDetectedModels([{ id: '<img src=x onerror=alert(1)>' }]);
  assert.ok(!html.includes('<img'), html);
  assert.ok(html.includes('&lt;img src=x onerror=alert(1)&gt;'), html);
});

test('renderDetectedModels renders nothing when there are no models', () => {
  assert.equal(renderDetectedModels([]), '');
  assert.equal(renderDetectedModels(undefined), '');
});

// ── mergeModelList ────────────────────────────────────────────────────────

test('mergeModelList combines manual and detected models with provider mapping', () => {
  const models = {
    manual: {
      model_id: 'manual-model',
      provider: 'mock',
      max_tokens: 2048,
      temperature: 0.5,
      top_p: 0.75,
      top_k: 40,
      repeat_penalty: 1.1,
      match_mode: 'glob'
    },
    shared: { model_id: 'shared-model' }
  };
  const providerModels = {
    mock: [
      {
        id: 'detected-model',
        name: 'Detected Model',
        description: 'llama 3 8B',
        owned_by: 'llamacpp',
        created: 1700000000,
        provider: 'mock'
      },
      { id: 'detected-model', name: 'duplicate' },
      { name: 'named-only' },
      'bare-id'
    ],
    other: [{ id: 'other-model' }]
  };

  const merged = mergeModelList(models, providerModels, { mock: {}, other: {} });
  assert.deepEqual(merged.map(m => m.source + ':' + m.model_id), [
    'manual:manual-model',
    'manual:shared-model',
    'detected:detected-model',
    'detected:named-only',
    'detected:bare-id',
    'detected:other-model'
  ]);

  const manual = merged.find(m => m.source === 'manual' && m.name === 'manual');
  assert.equal(manual.provider, 'mock');
  assert.deepEqual(manual.providers, ['mock']);
  assert.equal(manual.max_tokens, 2048);
  assert.equal(manual.temperature, 0.5);
  assert.equal(manual.top_p, 0.75);
  assert.equal(manual.top_k, 40);
  assert.equal(manual.repeat_penalty, 1.1);
  assert.equal(manual.match_mode, 'glob');

  // An untagged manual config entry is global: mapped to all providers.
  const shared = merged.find(m => m.name === 'shared');
  assert.deepEqual(shared.providers, ['mock', 'other']);
  assert.equal(shared.provider, '');

  const detected = merged.find(m => m.model_id === 'detected-model');
  assert.equal(detected.source, 'detected');
  assert.equal(detected.name, 'Detected Model');
  assert.equal(detected.provider, 'mock');
  assert.deepEqual(detected.providers, ['mock']);
  assert.equal(detected.description, 'llama 3 8B');
  assert.equal(detected.owned_by, 'llamacpp');
  assert.equal(detected.created, 1700000000);
});

test('mergeModelList maps detected models to their store key when provider is absent', () => {
  const merged = mergeModelList({}, { local: [{ id: 'm1', owned_by: 'me' }] }, undefined);
  assert.equal(merged.length, 1);
  assert.equal(merged[0].provider, 'local');
  assert.deepEqual(merged[0].providers, ['local']);
  assert.equal(merged[0].owned_by, 'me');
});

test('mergeModelList tolerates missing or odd inputs', () => {
  assert.deepEqual(mergeModelList(undefined, undefined, undefined), []);
  assert.deepEqual(mergeModelList(null, null, null), []);
  const merged = mergeModelList({ a: {} }, { p: null }, ['p']);
  assert.equal(merged.length, 1);
  assert.equal(merged[0].model_id, 'a');
  assert.deepEqual(merged[0].providers, ['p']);
});

test('modelMetadataSummary shows available manual and detected metadata', () => {
  assert.equal(
    modelMetadataSummary({ max_tokens: 2048, temperature: 0.5, match_mode: 'glob' }),
    'max_tokens=2048 · temperature=0.5 · match_mode=glob'
  );
  assert.equal(
    modelMetadataSummary({ description: 'llama 3 8B', owned_by: 'llamacpp', created: 1700000000 }),
    'llama 3 8B · owned_by=llamacpp · created=1700000000'
  );
  assert.equal(modelMetadataSummary({}), '');
  assert.equal(modelMetadataSummary(null), '');
});
