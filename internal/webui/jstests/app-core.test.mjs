// Unit tests for internal/webui/static/app-core.js: the chat send state
// machine (Zop.sse), the outcome mapping that turns a send result into UI
// state (describeSendResult) and the small shared helpers in Zop.util.
//
// Run with: node --test internal/webui/jstests/
//
// No browser, no jsdom, no dependencies: fetch, the SSE parser and the event
// sink are all injected, which is exactly the seam app-core.js was split on.

import assert from 'node:assert/strict';
import { test } from 'node:test';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import vm from 'node:vm';

import lib from '../static/app-lib.js';
import core from '../static/app-core.js';

const { util, sse } = core;
const { buildChatSendRequest, streamChatSend, describeSendResult } = sse;

const STATIC_DIR = fileURLToPath(new URL('../static/', import.meta.url));

function source(name) {
  return readFileSync(STATIC_DIR + name, 'utf8');
}

// encodeStream turns a list of string chunks into the Uint8Array chunks a
// streaming reader hands out.
function encodeStream(chunks) {
  const enc = new TextEncoder();
  return chunks.map(c => (typeof c === 'string' ? enc.encode(c) : c));
}

// streamBody builds the `res` a fetch stub returns for a successful SSE send.
function streamBody(byteChunks) {
  let i = 0;
  return {
    getReader() {
      return {
        async read() {
          if (i >= byteChunks.length) return { done: true, value: undefined };
          return { done: false, value: byteChunks[i++] };
        }
      };
    }
  };
}

// runSend performs one streamChatSend against a stubbed fetch and collects the
// events it dispatched.
async function runSend(byteChunks, options) {
  options = options || {};
  const events = [];
  const calls = [];
  const fetchStub = async (url, init) => {
    calls.push({ url, init });
    if (options.fetchThrows) throw options.fetchThrows;
    if (options.response) return options.response;
    return { ok: true, body: streamBody(encodeStream(byteChunks)) };
  };
  const result = await streamChatSend({
    fetch: fetchStub,
    prompt: options.prompt || 'hi',
    signal: options.signal,
    createParser: lib.createSSEParser,
    onEvent: (name, data) => events.push([name, data])
  });
  return { result, events, calls };
}

// ── request building ──────────────────────────────────────────────────────

test('buildChatSendRequest pins the endpoint, method, headers and body', () => {
  const signal = { aborted: false };
  const req = buildChatSendRequest('hello there', signal);
  assert.equal(req.url, '/api/chat/send');
  assert.equal(req.init.method, 'POST');
  assert.equal(req.init.headers['Content-Type'], 'application/json');
  assert.equal(req.init.body, JSON.stringify({ prompt: 'hello there' }));
  assert.deepEqual(Object.keys(JSON.parse(req.init.body)), ['prompt']);
});

test('buildChatSendRequest passes the abort signal and the prompt verbatim', () => {
  const signal = { aborted: false };
  const req = buildChatSendRequest('  spaced *text*\n', signal);
  // The caller trims before calling; the request must not silently change it.
  assert.equal(JSON.parse(req.init.body).prompt, '  spaced *text*\n');
  assert.equal(req.init.signal, signal);
});

test('streamChatSend posts through the injected fetch exactly once', async () => {
  const { calls } = await runSend(['event: chunk\ndata: x\n\n']);
  assert.equal(calls.length, 1);
  assert.equal(calls[0].url, '/api/chat/send');
  assert.equal(calls[0].init.method, 'POST');
  assert.equal(JSON.parse(calls[0].init.body).prompt, 'hi');
});

// ── chunk handling ────────────────────────────────────────────────────────

test('streamChatSend dispatches events split across arbitrary chunks', async () => {
  const { result, events } = await runSend([
    'event: chunk\ndata: hel',
    'lo\n\nevent: status\nda',
    'ta: tool round\n\n'
  ]);
  assert.equal(result.status, 'ok');
  assert.deepEqual(events, [['chunk', 'hello'], ['status', 'tool round']]);
  assert.equal(result.chunks, 3);
});

test('streamChatSend flushes an event the stream left buffered', async () => {
  // A server that closes without the trailing blank line: flush() must still
  // deliver the accumulated chunk event.
  const { result, events } = await runSend(['event: chunk\ndata: tail\n']);
  assert.equal(result.status, 'ok');
  assert.deepEqual(events, [['chunk', 'tail']]);
});

test('streamChatSend decodes multi-byte characters split across chunks', async () => {
  const enc = new TextEncoder();
  const bytes = enc.encode('event: chunk\ndata: a\u{1F600}b\n\n');
  // Cut inside the 4-byte emoji so the decoder has to keep state between reads.
  const cut = bytes.indexOf(0xf0) + 2;
  const { events } = await runSend([bytes.slice(0, cut), bytes.slice(cut)]);
  assert.deepEqual(events, [['chunk', 'a\u{1F600}b']]);
});

test('streamChatSend reports an empty stream as ok with no events', async () => {
  const { result, events } = await runSend([]);
  assert.equal(result.status, 'ok');
  assert.equal(result.chunks, 0);
  assert.deepEqual(events, []);
});

// ── abort and error paths ─────────────────────────────────────────────────

test('streamChatSend reports aborted when the reader aborts', async () => {
  const abortError = new Error('aborted');
  abortError.name = 'AbortError';
  const events = [];
  const result = await streamChatSend({
    fetch: async () => ({
      ok: true,
      body: {
        getReader: () => ({
          async read() {
            events.push('read');
            throw abortError;
          }
        })
      }
    }),
    prompt: 'hi',
    signal: { aborted: true },
    createParser: lib.createSSEParser,
    onEvent: (name) => events.push(name)
  });
  assert.equal(result.status, 'aborted');
  assert.equal(result.chunks, 0);
  // The failure came from the read, not from a dispatched server event.
  assert.deepEqual(events, ['read']);
  assert.equal(result.error, undefined);
});

test('streamChatSend reports a reader failure as a stream error', async () => {
  const result = await streamChatSend({
    fetch: async () => ({
      ok: true,
      body: { getReader: () => ({ async read() { throw new Error('socket closed'); } }) }
    }),
    prompt: 'hi',
    createParser: lib.createSSEParser,
    onEvent: () => {}
  });
  assert.equal(result.status, 'error');
  assert.equal(result.error, 'socket closed');
});

test('streamChatSend reports a rejected fetch as a stream error', async () => {
  const { result } = await runSend([], { fetchThrows: new Error('network down') });
  assert.equal(result.status, 'error');
  assert.equal(result.error, 'network down');
});

test('streamChatSend reports a refused send with the server message', async () => {
  const { result, events } = await runSend([], {
    response: { ok: false, statusText: 'Bad Request', json: async () => ({ error: 'no provider configured' }) }
  });
  assert.equal(result.status, 'http-error');
  assert.equal(result.error, 'no provider configured');
  assert.deepEqual(events, [], 'a refused send must not dispatch stream events');
});

test('streamChatSend keeps statusText when the error body is not JSON', async () => {
  const { result } = await runSend([], {
    response: {
      ok: false,
      statusText: 'Internal Server Error',
      json: async () => { throw new Error('not json'); }
    }
  });
  assert.equal(result.status, 'http-error');
  assert.equal(result.error, undefined);
  assert.equal(result.statusText, 'Internal Server Error');
});

// ── outcome mapping (the UI state machine) ────────────────────────────────

test('describeSendResult turns a completed stream into Ready + sidebar reload', () => {
  const outcome = describeSendResult({ status: 'ok', chunks: 3 }, false);
  assert.equal(outcome.action, 'none');
  assert.equal(outcome.status, 'Ready');
  assert.equal(outcome.statusType, 'idle');
  assert.equal(outcome.reloadSessions, true);
});

test('describeSendResult marks a stopped stream and does not reload sessions', () => {
  const outcome = describeSendResult({ status: 'aborted', chunks: 2 }, false);
  assert.equal(outcome.action, 'append');
  assert.equal(outcome.text, '\n[stopped]');
  assert.equal(outcome.status, 'Response stopped');
  assert.equal(outcome.statusType, 'idle');
  assert.equal(outcome.reloadSessions, false);
});

test('describeSendResult replaces the bubble for a refused send', () => {
  const outcome = describeSendResult({ status: 'http-error', error: 'no provider configured' }, false);
  assert.equal(outcome.action, 'replace');
  assert.equal(outcome.text, 'Error: no provider configured');
  assert.equal(outcome.status, 'Error sending message');
  assert.equal(outcome.statusType, 'error');
  assert.equal(outcome.reloadSessions, false);
});

test('describeSendResult falls back to statusText for a refused send', () => {
  const outcome = describeSendResult({ status: 'http-error', statusText: 'Internal Server Error' }, false);
  assert.equal(outcome.text, 'Error: Internal Server Error');
});

test('describeSendResult appends a stream error notice', () => {
  const outcome = describeSendResult({ status: 'error', error: 'socket closed' }, false);
  assert.equal(outcome.action, 'append');
  assert.equal(outcome.text, '\n[Error: socket closed]');
  assert.equal(outcome.status, 'Error: socket closed');
  assert.equal(outcome.statusType, 'error');
});

test('describeSendResult stays silent when the stream already reported the error', () => {
  // The server sent an `error` event, so the bubble and status bar already
  // show it (43f4217): the catch path must not append a second notice.
  const outcome = describeSendResult({ status: 'error', error: 'socket closed' }, true);
  assert.equal(outcome.action, 'none');
  assert.equal(outcome.text, '');
  assert.equal(outcome.status, null);
});

// ── Zop.util helpers ──────────────────────────────────────────────────────

test('nextTheme cycles auto -> dark -> light -> auto', () => {
  assert.equal(util.nextTheme('auto'), 'dark');
  assert.equal(util.nextTheme('dark'), 'light');
  assert.equal(util.nextTheme('light'), 'auto');
  assert.equal(util.nextTheme(''), 'auto');
});

test('applyTheme sets data-theme for dark/light and clears it for auto', () => {
  const attrs = {};
  const doc = {
    documentElement: {
      setAttribute: (k, v) => { attrs[k] = v; },
      removeAttribute: (k) => { delete attrs[k]; }
    }
  };
  util.applyTheme(doc, 'dark');
  assert.deepEqual(attrs, { 'data-theme': 'dark' });
  util.applyTheme(doc, 'light');
  assert.deepEqual(attrs, { 'data-theme': 'light' });
  util.applyTheme(doc, 'auto');
  assert.deepEqual(attrs, {});
});

test('createStatusWriter writes the text and the indicator class', () => {
  const text = { textContent: '' };
  const indicator = { className: '' };
  const setStatus = util.createStatusWriter(text, indicator);
  setStatus('Moving session...', 'busy');
  assert.equal(text.textContent, 'Moving session...');
  assert.equal(indicator.className, 'indicator busy');
  setStatus('Ready');
  assert.equal(indicator.className, 'indicator idle');
});

test('apiError prefers the server message, then the fallback, then the status', async () => {
  const jsonRes = (body) => ({ status: 400, json: async () => body });
  assert.equal(await util.apiError(jsonRes({ error: 'nope' }), 'fallback'), 'nope');
  assert.equal(await util.apiError(jsonRes({}), 'fallback'), 'fallback');
  assert.equal(await util.apiError(jsonRes({})), 'Request failed (400)');
  const broken = { status: 500, json: async () => { throw new Error('not json'); } };
  assert.equal(await util.apiError(broken, 'fallback'), 'fallback');
});

// ── module wiring ────────────────────────────────────────────────────────

test('every module file loads in a browser-shaped context without a DOM', () => {
  // The modules must not query the DOM at load time: this sandbox has no
  // document and no localStorage, so any top-level lookup would throw here.
  // Zop.sse is pure (no init): everything else takes its elements from init().
  const expected = {
    'app-core.js': ['util', 'sse', 'chat'],
    'app-sessions.js': ['sessions'],
    'app-settings.js': ['settings'],
    'app-tts.js': ['tts'],
    'app-auth.js': ['auth']
  };
  for (const [file, names] of Object.entries(expected)) {
    const sandbox = {};
    sandbox.window = sandbox;
    sandbox.globalThis = sandbox;
    vm.runInNewContext(source(file), sandbox);
    assert.equal(typeof sandbox.Zop, 'object', file + ' must create window.Zop');
    for (const name of names) {
      assert.equal(typeof sandbox.Zop[name], 'object', file + ' must define Zop.' + name);
      if (name === 'sse') continue;
      assert.equal(typeof sandbox.Zop[name].init, 'function', file + ' Zop.' + name + '.init must be a function');
    }
  }
});

test('the modules share one namespace across files', () => {
  const sandbox = {};
  sandbox.window = sandbox;
  sandbox.globalThis = sandbox;
  for (const file of ['app-core.js', 'app-sessions.js', 'app-settings.js', 'app-tts.js', 'app-auth.js']) {
    vm.runInNewContext(source(file), sandbox);
  }
  // A later module must add to the existing namespace, not replace it.
  assert.deepEqual(
    Object.keys(sandbox.Zop).sort(),
    ['auth', 'chat', 'sessions', 'settings', 'sse', 'tts', 'util']
  );
  assert.equal(typeof sandbox.Zop.sse.streamChatSend, 'function');
  assert.ok(!('Zop' in globalThis), 'loading a module must not leak into the test global');
});

test('index.html loads the modules as classic scripts in dependency order', () => {
  const html = source('index.html');
  const order = [
    'app-lib.js', 'app-core.js', 'app-sessions.js',
    'app-settings.js', 'app-tts.js', 'app-auth.js', 'app.js'
  ];
  let last = -1;
  for (const file of order) {
    const at = html.indexOf('src="' + file + '"');
    assert.ok(at >= 0, 'index.html must load ' + file);
    assert.ok(at > last, file + ' is out of load order in index.html');
    last = at;
  }
  // No ES modules: file:// and the embedded FS must keep working.
  assert.equal(/<script[^>]*type="module"/.test(html), false, 'the UI must stay on classic scripts');
  assert.equal((html.match(/<script\b/g) || []).length, order.length, 'unexpected extra script tag');
});
