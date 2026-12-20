// Unit tests for the chat header's manual mode pickers in
// internal/webui/static/app-core.js (ding-23c8adc9): entering manual mode and
// selecting a provider must populate the model dropdown with the configured
// models plus the detected models for that provider.
//
// Run with: node --test internal/webui/jstests/
//
// No browser, no jsdom: a hand-rolled fake DOM (same style as
// app-sessions.test.mjs) and a fake fetch drive Zop.chat.init().

import assert from 'node:assert/strict';
import { test } from 'node:test';

import lib from '../static/app-lib.js';
import core from '../static/app-core.js';

const MOCK_MODEL_ID = 'unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL';

// ── minimal DOM ───────────────────────────────────────────────────────────

function makeEl(tag) {
  const el = {
    tagName: String(tag).toUpperCase(),
    className: '',
    children: [],
    listeners: {},
    style: {},
    textContent: '',
    _value: '',
    classList: {
      add(name) {
        const set = new Set(el.className.split(/\s+/).filter(Boolean));
        set.add(name);
        el.className = Array.from(set).join(' ');
      },
      remove(name) {
        const set = new Set(el.className.split(/\s+/).filter(Boolean));
        set.delete(name);
        el.className = Array.from(set).join(' ');
      },
      contains(name) {
        return el.className.split(/\s+/).includes(name);
      }
    },
    addEventListener(type, fn) {
      (el.listeners[type] = el.listeners[type] || []).push(fn);
    },
    appendChild(child) {
      el.children.push(child);
      return child;
    },
    querySelector() {
      return null;
    }
  };
  Object.defineProperty(el, 'value', {
    get() {
      if (el.tagName === 'SELECT') {
        const picked = el.children.find(c => c.selected);
        return picked ? picked.value : el._value;
      }
      return el._value;
    },
    set(v) {
      if (el.tagName === 'SELECT') {
        const str = String(v);
        let matched = false;
        for (const c of el.children) {
          c.selected = c.value === str;
          if (c.selected) matched = true;
        }
        if (!matched) el._value = str;
        return;
      }
      el._value = String(v);
    }
  });
  Object.defineProperty(el, 'innerHTML', {
    get() { return ''; },
    set(v) { if (v === '') el.children = []; }
  });
  return el;
}

// trigger runs every listener for the event, awaiting async handlers.
async function trigger(el, type) {
  const fns = el.listeners[type] || [];
  for (const fn of fns) await fn({ stopPropagation() {}, target: el });
}

// flush lets unawaited promise chains (loadConfig, loadMessages) settle.
async function flush() {
  for (let i = 0; i < 5; i++) await new Promise(r => setTimeout(r, 0));
}

function optionValues(select) {
  return select.children.map(o => o.value);
}

function jsonRes(body, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    statusText: status === 200 ? 'OK' : 'Error',
    json: async () => body
  };
}

// ── harness ───────────────────────────────────────────────────────────────

// setup installs the fake DOM and fetch, then inits Zop.chat. config is the
// GET /api/config payload; providerModels maps a provider to its detected
// model list (returned by GET /api/providers/<name>/models).
function setup(config, providerModels) {
  const dom = {
    agentControls: makeEl('div'),
    manualControls: makeEl('div'),
    manualControlsModel: makeEl('div'),
    modeToggle: makeEl('button'),
    agentSelect: makeEl('select'),
    providerSelect: makeEl('select'),
    modelSelect: makeEl('select'),
    messages: makeEl('div'),
    messageInput: makeEl('textarea'),
    sendBtn: makeEl('button'),
    stopBtn: makeEl('button'),
    sttBtn: makeEl('button'),
    usageText: makeEl('span')
  };
  const requests = [];
  const statuses = [];
  globalThis.document = {
    createElement: makeEl,
    addEventListener() {},
    querySelectorAll() { return []; }
  };
  const previousFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    const method = (init && init.method) || 'GET';
    const body = init && init.body ? JSON.parse(init.body) : null;
    requests.push({ url, method, body });
    if (url === '/api/config' && method === 'GET') return jsonRes(config);
    if (url === '/api/chat/messages' && method === 'GET') return jsonRes({ messages: [] });
    if (url === '/api/provider/switch' && method === 'POST') return jsonRes({ status: 'ok' });
    if (url === '/api/model/switch' && method === 'POST') return jsonRes({ status: 'ok' });
    const modelsMatch = url.match(/^\/api\/providers\/([^/]+)\/models$/);
    if (modelsMatch) {
      const name = decodeURIComponent(modelsMatch[1]);
      if (!(name in providerModels)) throw new Error('unexpected provider: ' + name);
      const entry = providerModels[name];
      if (entry && entry.error) return jsonRes({ error: entry.error }, 502);
      if (method === 'POST') return jsonRes({ status: 'ok', discovered: entry.length, models: entry });
      return jsonRes({ models: entry });
    }
    throw new Error('unexpected request: ' + method + ' ' + url);
  };

  const ctx = {
    dom,
    lib,
    util: { setStatus: (text, kind) => statuses.push({ text, kind }) },
    tts: { speak() {}, stopSpeech() {}, isAutoEnabled: () => false },
    sessions: { load() {}, loadCurrentName() {} }
  };
  const chat = core.chat.init(ctx);

  function cleanup() {
    globalThis.fetch = previousFetch;
    delete globalThis.document;
  }

  return { dom, chat, requests, statuses, cleanup };
}

const BASE_CONFIG = {
  agents: ['default'],
  active_agent: 'default',
  providers: ['llamaswap'],
  current_provider: 'llamaswap',
  models: ['configured-model'],
  current_model_key: 'configured-model',
  current_model: 'configured-model-id'
};

// ── entering manual mode ──────────────────────────────────────────────────

test('entering manual mode loads detected models for the current provider', async () => {
  const h = setup(BASE_CONFIG, { llamaswap: [{ id: MOCK_MODEL_ID }] });
  try {
    await h.chat.loadConfig();
    assert.deepEqual(optionValues(h.dom.modelSelect), ['configured-model']);

    // Only the mode toggle is clicked: the provider select is not touched.
    await trigger(h.dom.modeToggle, 'click');
    await flush();

    assert.ok(
      h.requests.some(r => r.method === 'GET' && r.url === '/api/providers/llamaswap/models'),
      'entering manual mode must fetch the models of the current provider'
    );
    assert.deepEqual(optionValues(h.dom.modelSelect), ['configured-model', MOCK_MODEL_ID]);
    assert.equal(h.dom.modelSelect.value, 'configured-model');
  } finally {
    h.cleanup();
  }
});

test('setMode("manual") loads detected models and keeps the visible controls', async () => {
  const h = setup(BASE_CONFIG, { llamaswap: [{ id: MOCK_MODEL_ID }] });
  try {
    await h.chat.loadConfig();
    await h.chat.setMode('manual');

    assert.equal(h.dom.manualControls.style.display, '');
    assert.equal(h.dom.manualControlsModel.style.display, '');
    assert.equal(h.dom.agentControls.style.display, 'none');
    assert.deepEqual(optionValues(h.dom.modelSelect), ['configured-model', MOCK_MODEL_ID]);
  } finally {
    h.cleanup();
  }
});

test('a config reload in manual mode keeps the detected models in the dropdown', async () => {
  const h = setup(BASE_CONFIG, { llamaswap: [{ id: MOCK_MODEL_ID }] });
  try {
    await h.chat.loadConfig();
    await h.chat.setMode('manual');
    await h.chat.loadConfig();

    assert.deepEqual(optionValues(h.dom.modelSelect), ['configured-model', MOCK_MODEL_ID]);
  } finally {
    h.cleanup();
  }
});

// ── selecting a provider ──────────────────────────────────────────────────

test('choosing a provider shows configured plus detected models in one step', async () => {
  const config = {
    ...BASE_CONFIG,
    providers: ['llamaswap', 'other'],
    current_model_key: 'configured-model'
  };
  const h = setup(config, {
    llamaswap: [{ id: MOCK_MODEL_ID }],
    other: [{ id: 'other-detected-model' }]
  });
  try {
    await h.chat.loadConfig();
    await h.chat.setMode('manual');

    h.dom.providerSelect.value = 'other';
    await trigger(h.dom.providerSelect, 'change');
    await flush();

    const post = h.requests.find(r => r.method === 'POST' && r.url === '/api/provider/switch');
    assert.ok(post, 'changing the provider must switch it server-side');
    assert.equal(post.body.provider, 'other');
    assert.ok(
      h.requests.some(r => r.method === 'GET' && r.url === '/api/providers/other/models'),
      'the newly selected provider must have its models loaded'
    );
    assert.deepEqual(
      optionValues(h.dom.modelSelect),
      ['configured-model', 'other-detected-model']
    );
    assert.equal(h.dom.modelSelect.value, 'configured-model',
      'the current selection stays when it is still in the list');
  } finally {
    h.cleanup();
  }
});

test('a selected detected model stays selected after the provider load answers', async () => {
  const h = setup(BASE_CONFIG, { llamaswap: [{ id: MOCK_MODEL_ID }] });
  try {
    await h.chat.loadConfig();
    await h.chat.setMode('manual');

    h.dom.modelSelect.value = MOCK_MODEL_ID;
    await trigger(h.dom.modelSelect, 'change');

    h.dom.providerSelect.value = 'llamaswap';
    await trigger(h.dom.providerSelect, 'change');
    await flush();

    assert.equal(h.dom.modelSelect.value, MOCK_MODEL_ID);
  } finally {
    h.cleanup();
  }
});

// ── Load models and failures ──────────────────────────────────────────────

test('Load models refreshes the manual dropdown with configured plus detected', async () => {
  const h = setup(BASE_CONFIG, { llamaswap: [{ id: MOCK_MODEL_ID }] });
  try {
    await h.chat.loadConfig();
    await h.chat.setMode('manual');

    const models = await h.chat.loadModelsFromProvider('llamaswap');
    assert.equal(models.length, 1);
    assert.deepEqual(optionValues(h.dom.modelSelect), ['configured-model', MOCK_MODEL_ID]);
  } finally {
    h.cleanup();
  }
});

test('a failed model fetch still shows configured models and reports the error', async () => {
  const h = setup(BASE_CONFIG, { llamaswap: { error: 'provider unreachable' } });
  try {
    await h.chat.loadConfig();
    await h.chat.setMode('manual');

    assert.deepEqual(optionValues(h.dom.modelSelect), ['configured-model']);
    assert.ok(h.statuses.some(s => s.kind === 'error' && /provider unreachable/.test(s.text)));
  } finally {
    h.cleanup();
  }
});
