// Unit tests for internal/webui/static/app-settings.js: the config save path
// must refresh the chat header selectors (ding-750bc866). Run with:
// node --test internal/webui/jstests/

import assert from 'node:assert/strict';
import { test } from 'node:test';

import settingsModule from '../static/app-settings.js';
import lib from '../static/app-lib.js';

function makeEl(tag) {
  const el = {
    tagName: String(tag).toUpperCase(),
    className: '',
    checked: false,
    textContent: '',
    listeners: {},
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
      toggle(name) {
        if (this.contains(name)) this.remove(name);
        else this.add(name);
      },
      contains(name) {
        return el.className.split(/\s+/).includes(name);
      }
    },
    addEventListener(type, fn) {
      (el.listeners[type] = el.listeners[type] || []).push(fn);
    },
    contains() {
      return false;
    }
  };
  return el;
}

async function trigger(el, type) {
  const fns = el.listeners[type] || [];
  for (const fn of fns) {
    await fn({ stopPropagation() {}, target: el });
  }
}

function jsonRes(body, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => body
  };
}

// setup installs a minimal DOM and fetch and returns helpers for the save flow.
// routes maps a request key ("METHOD url") to a response object or a function.
function setup(routes) {
  const dom = {
    toolsDropdownToggle: makeEl('input'),
    toolsBtn: makeEl('button'),
    toolsDropdown: makeEl('div'),
    settingsBtn: makeEl('button'),
    settingsClose: makeEl('button'),
    settingsModal: makeEl('div'),
    settingsSaveBtn: makeEl('button'),
    settingsSaveStatus: makeEl('span')
  };
  const requests = [];
  const statuses = [];
  const refreshes = [];
  globalThis.document = {
    addEventListener() {},
    querySelectorAll() { return []; },
    getElementById() { return null; },
    createElement: makeEl
  };
  const previousFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    const method = (init && init.method) || 'GET';
    const key = method + ' ' + url;
    requests.push({ url, method, body: init && init.body ? JSON.parse(init.body) : null });
    const route = routes[key];
    if (!route) throw new Error('unexpected request: ' + key);
    return typeof route === 'function' ? route() : route;
  };

  const ctx = {
    dom,
    lib,
    util: {
      setStatus: (text, kind) => statuses.push({ text, kind }),
      apiError: async (res, fallback) => fallback || 'error'
    },
    tts: {
      refreshStatus: async () => {},
      isAvailable: () => false,
      setTestButton() {}
    },
    chat: {
      renderMarkdownEnabled: () => true,
      setRenderMarkdownEnabled() {},
      loadConfig: async () => { refreshes.push('config'); },
      loadModelsFromProvider: async () => null
    }
  };
  const settings = settingsModule.init(ctx);

  function cleanup() {
    globalThis.fetch = previousFetch;
    delete globalThis.document;
  }

  return { dom, ctx, settings, requests, statuses, refreshes, cleanup };
}

test('saving config refreshes the header selectors and reloads settings', async () => {
  const h = setup({
    'POST /api/config/save': jsonRes({ status: 'ok' }),
    'GET /api/settings': jsonRes({ tools_enabled: false })
  });
  try {
    await trigger(h.dom.settingsSaveBtn, 'click');

    assert.equal(h.requests[0].method, 'POST');
    assert.equal(h.requests[0].url, '/api/config/save');
    assert.equal(h.refreshes.length, 1, 'loadConfig must run after a successful save');
    assert.equal(h.dom.settingsSaveStatus.textContent, 'Saved successfully');
    assert.equal(h.dom.settingsSaveStatus.className, 'success');
    assert.ok(h.statuses.some(s => s.text === 'Configuration saved'));
  } finally {
    h.cleanup();
  }
});

test('a failed config save does not refresh the header selectors', async () => {
  const h = setup({
    'POST /api/config/save': jsonRes({ error: 'invalid configuration: agent has no model' }, 400)
  });
  try {
    await trigger(h.dom.settingsSaveBtn, 'click');

    assert.equal(h.refreshes.length, 0, 'a rejected save must not refresh selectors');
    assert.match(h.dom.settingsSaveStatus.textContent, /^Error:/);
    assert.equal(h.dom.settingsSaveStatus.className, 'error');
    assert.ok(h.statuses.some(s => s.kind === 'error'));
  } finally {
    h.cleanup();
  }
});

test('header selectors still refresh when reloading settings fails after a save', async () => {
  const h = setup({
    'POST /api/config/save': jsonRes({ status: 'ok' }),
    'GET /api/settings': jsonRes({ error: 'boom' }, 500)
  });
  try {
    await trigger(h.dom.settingsSaveBtn, 'click');

    assert.equal(h.refreshes.length, 1, 'a settings reload failure must not block the refresh');
    assert.equal(h.dom.settingsSaveStatus.textContent, 'Saved successfully');
  } finally {
    h.cleanup();
  }
});
