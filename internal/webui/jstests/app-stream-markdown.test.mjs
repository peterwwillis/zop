// Regression tests for ding-0dee6bab: streamed markdown collapsed into one
// paragraph until the session was reopened.
//
// The stored reply text was always correct; only the live streaming path lost
// the paragraph breaks. Streaming LLMs send a newline as its own delta chunk
// ("\n", "\n\n"). sseWriter.WriteEvent turns that into empty `data:` lines and
// createSSEParser used to drop a leading empty line, so every paragraph break
// vanished while streaming and reappeared after GET /api/chat/messages.
//
// These tests drive the same path the browser uses: Go's SSE frame format ->
// createSSEParser -> the accumulate rule of processSSEEvent -> formatAssistant
// Text, and assert the streamed HTML equals the HTML of the full saved text.
//
// Run with: node --test internal/webui/jstests/

import assert from 'node:assert/strict';
import { test } from 'node:test';

import lib from '../static/app-lib.js';
import core from '../static/app-core.js';

const { formatAssistantText, createSSEParser } = lib;
const { sse, chat } = core;

// writeEvent mirrors sseWriter.WriteEvent in internal/webui/respond.go: one
// `data:` line per "\n"-separated line of the chunk, then a blank line. A
// newline-only chunk therefore becomes empty `data:` lines.
function writeEvent(event, data) {
  let out = '';
  if (event) out += 'event: ' + event + '\n';
  for (const line of data.split('\n')) out += 'data: ' + line + '\n';
  return out + '\n';
}

// The full reply the provider would save in the transcript.
const FULL_REPLY = [
  'Here are two paragraphs.',
  '',
  'The second one starts after a blank line.',
  '',
  'And a list:',
  '',
  '- first item',
  '- second item',
  '',
  'Some code:',
  '',
  '```go',
  'fmt.Println("hi")',
  '```',
  '',
  'End.'
].join('\n');

// Token-sized deltas as a streaming LLM sends them: newlines (including blank
// lines and leading newlines) arrive as their own chunks.
const DELTAS = [
  'Here are', ' two', ' paragraphs', '.', '\n', '\n',
  'The second', ' one', ' starts', ' after', ' a', ' blank', ' line', '.',
  '\n\n',
  'And a list', ':',
  '\n', '\n',
  '- first', ' item',
  '\n- second', ' item',
  '\n\n',
  'Some code:',
  '\n\n',
  '```go',
  '\n', 'fmt.Println(', '"hi")',
  '\n```',
  '\n\n',
  'End', '.'
];

// fullReplyText is the concatenation of the deltas, which is what the server
// accumulates into the saved transcript.
const STREAM_TEXT = DELTAS.join('');

// frames builds the raw SSE stream the server sends for those deltas.
function frames(deltas) {
  let raw = '';
  for (const d of deltas) raw += writeEvent('chunk', d);
  raw += writeEvent('usage', '{"input":1,"output":2}');
  raw += writeEvent('done', '');
  return raw;
}

// streamEvents runs the raw SSE text through the real parser in fixed-size
// byte slices, so event and data lines are split across reader chunks.
function streamEvents(raw, sliceSize) {
  const events = [];
  const parser = createSSEParser((name, data) => events.push([name, data]));
  const bytes = new TextEncoder().encode(raw);
  const size = sliceSize || 7;
  const decoder = new TextDecoder();
  for (let i = 0; i < bytes.length; i += size) {
    parser.push(decoder.decode(bytes.slice(i, i + size), { stream: true }));
  }
  parser.push(decoder.decode());
  parser.flush();
  return events;
}

// accumulateChunks follows the rule processSSEEvent uses in app-core.js:
// ignore empty data and append every other chunk to the assistant text.
function accumulateChunks(events) {
  let text = '';
  for (const [name, data] of events) {
    if (name !== 'chunk') continue;
    if (!data) continue;
    text += data;
  }
  return text;
}

test('streamed deltas reassemble into the full saved reply text', () => {
  const events = streamEvents(frames(DELTAS));
  assert.equal(STREAM_TEXT, FULL_REPLY, 'the fixture deltas must add up to the saved text');
  assert.equal(accumulateChunks(events), FULL_REPLY,
    'streaming must not lose newline-only chunks');
});

test('every prefix of the stream is a prefix of the saved text', () => {
  // Step through the deltas one by one: at no point may the accumulated text
  // differ from the saved text truncated to the same length.
  let raw = '';
  let expected = '';
  for (const delta of DELTAS) {
    raw += writeEvent('chunk', delta);
    expected += delta;
    const got = accumulateChunks(streamEvents(raw));
    assert.equal(got, expected, 'accumulated text drifted after chunk ' + JSON.stringify(delta));
  }
});

test('streamed markdown renders the same HTML as the reloaded saved text', () => {
  const streamed = accumulateChunks(streamEvents(frames(DELTAS)));

  const streamedHTML = formatAssistantText(streamed, true);
  const reloadedHTML = formatAssistantText(FULL_REPLY, true);
  assert.equal(streamedHTML, reloadedHTML,
    'streamed render must match the reload render (ding-0dee6bab)');

  // Pin the structures that used to disappear while streaming.
  assert.match(streamedHTML, /Here are two paragraphs\.<br>The second one/,
    'paragraphs are separated');
  assert.match(streamedHTML, /<ul><li>first item<\/li><li>second item<\/li><\/ul>/,
    'list items render as a list');
  assert.match(streamedHTML, /<pre><code>fmt\.Println\(&quot;hi&quot;\)<\/code><\/pre>/,
    'fenced code renders as a code block');
});

test('streamed render matches reload with markdown rendering disabled too', () => {
  const streamed = accumulateChunks(streamEvents(frames(DELTAS)));
  assert.equal(formatAssistantText(streamed, false), formatAssistantText(FULL_REPLY, false));
});

test('stream containing only newline chunks still renders every paragraph', () => {
  // The minimal case: paragraphs sent as "\n\n" deltas with no other loss.
  const deltas = ['one', '\n\n', 'two', '\n\n', 'three'];
  const streamed = accumulateChunks(streamEvents(frames(deltas)));
  assert.equal(streamed, 'one\n\ntwo\n\nthree');
  assert.equal(formatAssistantText(streamed, true), formatAssistantText('one\n\ntwo\n\nthree', true));
  assert.equal(formatAssistantText(streamed, true), 'one<br>two<br>three');
});

test('chunks starting with a newline keep that newline on the wire', () => {
  // "\nthird" arrives as an empty data line followed by a text line; the
  // empty data line used to be swallowed together with the newline.
  const streamed = accumulateChunks(streamEvents(frames(['first', '\nsecond', '\n\nthird'])));
  assert.equal(streamed, 'first\nsecond\n\nthird');
});

// ── the real chat.sendMessage path ────────────────────────────────────────

// fakeElement is the DOM surface app-core.js touches for a streamed chat turn.
function fakeElement(tag) {
  const el = {
    tagName: String(tag || 'div').toUpperCase(),
    className: '',
    children: [],
    style: {},
    rows: 1,
    value: '',
    disabled: false,
    textContent: '',
    innerHTMLValue: '',
    scrollTop: 0,
    scrollHeight: 0,
    listeners: {},
    classList: {
      add(name) {
        const classes = el.className.split(/\s+/).filter(Boolean);
        if (!classes.includes(name)) classes.push(name);
        el.className = classes.join(' ');
      },
      remove(name) {
        el.className = el.className.split(/\s+/).filter(c => c && c !== name).join(' ');
      }
    },
    addEventListener(type, fn) {
      (el.listeners[type] = el.listeners[type] || []).push(fn);
    },
    appendChild(child) {
      el.children.push(child);
      return child;
    },
    querySelector(sel) {
      if (sel === '.message-content') {
        return el.children.find(c => c.className.split(/\s+/).includes('message-content')) || null;
      }
      return null;
    }
  };
  Object.defineProperty(el, 'innerHTML', {
    get() { return el.innerHTMLValue; },
    set(v) {
      el.innerHTMLValue = String(v);
      if (v === '') el.children = [];
    }
  });
  return el;
}

// initChat wires Zop.chat.init against a fake DOM and a fake SSE fetch, the way
// app.js does in the browser. Returns the chat API plus the messages element
// and the fetch calls made.
function initChat(options) {
  const opts = options || {};
  const messages = fakeElement('div');
  const dom = {
    messages,
    messageInput: fakeElement('textarea'),
    sendBtn: fakeElement('button'),
    stopBtn: fakeElement('button'),
    modeToggle: fakeElement('button'),
    agentControls: fakeElement('div'),
    manualControls: fakeElement('div'),
    manualControlsModel: fakeElement('div'),
    agentSelect: fakeElement('select'),
    providerSelect: fakeElement('select'),
    modelSelect: fakeElement('select'),
    sttBtn: fakeElement('button')
  };
  const storage = { 'zop-render-markdown': opts.markdown === false ? '0' : '1' };
  globalThis.localStorage = {
    getItem(key) { return Object.prototype.hasOwnProperty.call(storage, key) ? storage[key] : null; },
    setItem(key, value) { storage[key] = String(value); }
  };
  globalThis.document = {
    createElement: tag => fakeElement(tag),
    addEventListener() {},
    querySelectorAll() { return []; }
  };

  const raw = frames(DELTAS);
  const bytes = new TextEncoder().encode(raw);
  const fetchCalls = [];
  const fetchStub = async (url, init) => {
    fetchCalls.push({ url, init });
    let i = 0;
    return {
      ok: true,
      body: {
        getReader() {
          return {
            async read() {
              if (i >= bytes.length) return { done: true, value: undefined };
              const slice = bytes.slice(i, i + 9);
              i += 9;
              return { done: false, value: slice };
            }
          };
        }
      }
    };
  };

  const api = chat.init({
    dom,
    lib,
    util: { setStatus() {} },
    tts: { speak() {}, stopSpeech() {}, isAutoEnabled() { return false; } },
    sessions: { load() {}, loadCurrentName() {} }
  });

  return { api, dom, messages, fetchCalls, fetchStub };
}

test('sendMessage renders streamed markdown like the reloaded transcript', async () => {
  const { api, dom, messages, fetchCalls, fetchStub } = initChat();
  const realFetch = globalThis.fetch;
  const realAbort = globalThis.AbortController;
  globalThis.fetch = fetchStub;
  try {
    dom.messageInput.value = 'tell me about markdown';
    await api.sendMessage();
  } finally {
    globalThis.fetch = realFetch;
    globalThis.AbortController = realAbort;
  }

  assert.equal(fetchCalls.length, 1);
  assert.equal(fetchCalls[0].url, '/api/chat/send');

  // The streamed assistant bubble (second message: user, then assistant).
  const assistant = messages.children[1];
  const streamedHTML = assistant.querySelector('.message-content').innerHTML;

  // The reload path: appendMessage('assistant', fullText) on a fresh container.
  const reloaded = fakeElement('div');
  const reloadDom = { ...dom, messages: reloaded };
  const reloadChat = chat.init({
    dom: reloadDom,
    lib,
    util: { setStatus() {} },
    tts: { speak() {}, stopSpeech() {}, isAutoEnabled() { return false; } },
    sessions: { load() {}, loadCurrentName() {} }
  });
  reloadChat.appendMessage('assistant', FULL_REPLY);
  const reloadedHTML = reloaded.children[0].querySelector('.message-content').innerHTML;

  assert.equal(streamedHTML, reloadedHTML,
    'the streamed bubble must match a reload of the saved transcript');
  assert.match(streamedHTML, /<ul><li>first item<\/li><li>second item<\/li><\/ul>/);
  assert.match(streamedHTML, /<pre><code>fmt\.Println\(&quot;hi&quot;\)<\/code><\/pre>/);
  assert.match(streamedHTML, /two paragraphs\.<br>The second one/);
});

test('sendMessage with markdown disabled still keeps the streamed newlines', async () => {
  const { api, dom, messages, fetchStub } = initChat({ markdown: false });
  const realFetch = globalThis.fetch;
  globalThis.fetch = fetchStub;
  try {
    dom.messageInput.value = 'plain text please';
    await api.sendMessage();
  } finally {
    globalThis.fetch = realFetch;
  }
  const streamedHTML = messages.children[1].querySelector('.message-content').innerHTML;
  assert.equal(streamedHTML, formatAssistantText(FULL_REPLY, false));
  assert.match(streamedHTML, /two paragraphs\.<br><br>The second one/);
});

test('sse helpers used by the stream tests are the exported ones', () => {
  assert.equal(typeof sse.streamChatSend, 'function');
  assert.equal(typeof createSSEParser, 'function');
});
