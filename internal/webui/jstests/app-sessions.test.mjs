// Unit tests for internal/webui/static/app-sessions.js with a hand-rolled
// minimal DOM and a fake fetch. Run with: node --test internal/webui/jstests/
//
// Covers the folder controls added for ding-3e98fc83: the "Add chat" button on
// a folder and clicking a folder to select it for the main new-chat button.

import assert from 'node:assert/strict';
import { test } from 'node:test';

import sessionsModule from '../static/app-sessions.js';
import lib from '../static/app-lib.js';

// ── minimal DOM ───────────────────────────────────────────────────────────

function makeEl(tag) {
  const el = {
    tagName: String(tag).toUpperCase(),
    className: '',
    children: [],
    listeners: {},
    attrs: {},
    style: {},
    title: '',
    textContent: '',
    value: '',
    classList: {
      add(name) {
        const set = new Set(el.className.split(/\s+/).filter(Boolean));
        set.add(name);
        el.className = Array.from(set).join(' ');
      },
      contains(name) {
        return el.className.split(/\s+/).includes(name);
      }
    },
    appendChild(child) {
      el.children.push(child);
      return child;
    },
    addEventListener(type, fn) {
      (el.listeners[type] = el.listeners[type] || []).push(fn);
    },
    setAttribute(name, value) {
      el.attrs[name] = String(value);
    },
    get innerHTML() {
      return '';
    },
    set innerHTML(v) {
      if (v === '') el.children = [];
    }
  };
  return el;
}

// trigger runs every listener for the event and waits for async handlers.
async function trigger(el, type) {
  const fns = el.listeners[type] || [];
  for (const fn of fns) {
    await fn({ stopPropagation() {} });
  }
}

// findAll returns every descendant matching pred, in document order.
function findAll(root, pred, out = []) {
  for (const child of root.children || []) {
    if (pred(child)) out.push(child);
    findAll(child, pred, out);
  }
  return out;
}

const hasClass = (name) => (el) => el.className.split(/\s+/).includes(name);

// ── harness ───────────────────────────────────────────────────────────────

function jsonRes(body, status = 200) {
  return {
    ok: status >= 200 && status < 300,
    status,
    json: async () => body
  };
}

// setup builds the module context and installs a fake fetch that records every
// request. folders is the folder listing GET /api/sessions answers with.
// opts.confirm sets the confirm() answer (default true), opts.deleteStatus
// makes DELETE /api/folders/... fail with that status.
function setup(folders, current = 'mobile-default', opts = {}) {
  const dom = {
    folderList: makeEl('div'),
    newFolderBtn: makeEl('button'),
    newChatBtn: makeEl('button'),
    chatTitle: makeEl('input'),
    sidebar: makeEl('aside'),
    sidebarToggle: makeEl('button')
  };
  dom.chatTitle.value = 'New chat';
  const requests = [];
  const statuses = [];
  const confirmations = [];
  let cleared = 0;
  let configLoads = 0;
  let messagesLoaded = 0;
  let listing = folders;
  const previousConfirm = globalThis.confirm;
  globalThis.confirm = (message) => {
    confirmations.push(String(message));
    return opts.confirm !== undefined ? opts.confirm : true;
  };
  globalThis.document = { createElement: makeEl };

  const previousFetch = globalThis.fetch;
  globalThis.fetch = async (url, init) => {
    const method = (init && init.method) || 'GET';
    const body = init && init.body ? JSON.parse(init.body) : null;
    requests.push({ url, method, body });
    if (url === '/api/sessions' && method === 'GET') {
      return jsonRes({ sessions: [], current, folders: listing });
    }
    if (url === '/api/sessions' && method === 'POST') {
      return jsonRes({ status: 'ok', session: (body && body.name ? body.name : 'chat') + '-default' });
    }
    if (url.startsWith('/api/sessions/') && url.endsWith('/switch') && method === 'POST') {
      return jsonRes({ status: 'ok', session: (body && body.name) || '' });
    }
    if (url === '/api/chat/clear' && method === 'POST') {
      return jsonRes({ status: 'ok' });
    }
    if (url.startsWith('/api/folders/') && method === 'DELETE') {
      if (opts.deleteStatus && opts.deleteStatus >= 400) {
        return jsonRes({ error: 'delete failed' }, opts.deleteStatus);
      }
      const name = decodeURIComponent(url.slice('/api/folders/'.length));
      const next = [];
      let ungrouped = [];
      for (const f of listing) {
        if (f.name === name) ungrouped = ungrouped.concat(f.sessions || []);
        else if (f.name === '') ungrouped = ungrouped.concat(f.sessions || []);
        else next.push(f);
      }
      if (ungrouped.length) next.push({ name: '', sessions: ungrouped });
      listing = next;
      return jsonRes({ status: 'ok' });
    }
    throw new Error('unexpected request: ' + method + ' ' + url);
  };

  const ctx = {
    dom,
    lib,
    util: {
      setStatus: (text, kind) => statuses.push({ text, kind }),
      apiError: async (res, fallback) => fallback
    },
    chat: {
      isSending: () => false,
      clearMessages: () => { cleared++; },
      loadMessages: () => { messagesLoaded++; },
      loadUsage: () => {},
      loadConfig: () => { configLoads++; }
    }
  };
  const sessions = sessionsModule.init(ctx);

  function cleanup() {
    globalThis.fetch = previousFetch;
    delete globalThis.document;
    if (previousConfirm === undefined) delete globalThis.confirm;
    else globalThis.confirm = previousConfirm;
  }

  return {
    dom, ctx, sessions, requests, statuses, confirmations, cleanup,
    clearedCount: () => cleared,
    configLoadCount: () => configLoads,
    messagesLoadedCount: () => messagesLoaded
  };
}

// ── folder controls ───────────────────────────────────────────────────────

test('every named folder renders an Add chat button', async () => {
  const h = setup([
    { name: 'work', sessions: [] },
    { name: '', sessions: ['mobile-default'] }
  ]);
  try {
    await h.sessions.load();
    const adds = findAll(h.dom.folderList, hasClass('folder-add'));
    assert.equal(adds.length, 1, 'only the named folder gets an Add chat control');
    assert.equal(adds[0].textContent, '+ Chat');
    assert.equal(adds[0].title, 'New chat in work');
    assert.equal(adds[0].attrs['aria-label'], 'New chat in work');
    // The ungrouped bucket has no folder header at all.
    const names = findAll(h.dom.folderList, hasClass('folder-name'));
    assert.deepEqual(names.map(n => n.textContent), ['work']);
  } finally {
    h.cleanup();
  }
});

test('Add chat creates a session filed in that folder', async () => {
  const h = setup([{ name: 'work', sessions: [] }]);
  try {
    await h.sessions.load();
    const addBtn = findAll(h.dom.folderList, hasClass('folder-add'))[0];
    await trigger(addBtn, 'click');

    const post = h.requests.find(r => r.method === 'POST' && r.url === '/api/sessions');
    assert.ok(post, 'the Add chat button must POST /api/sessions');
    assert.equal(post.body.folder, 'work');
    assert.equal(post.body.name, 'chat', 'first chat in a folder is named chat');
    // The title shows the stored name the server returned and the chat area is
    // cleared without calling /api/chat/clear (which would save the old one).
    assert.equal(h.dom.chatTitle.value, 'chat-default');
    assert.equal(h.clearedCount(), 1);
    assert.equal(h.requests.some(r => r.url === '/api/chat/clear'), false);
  } finally {
    h.cleanup();
  }
});

test('Add chat picks a name that does not clash with an existing session', async () => {
  const h = setup([
    { name: 'work', sessions: ['chat-default'] },
    { name: '', sessions: ['other-default'] }
  ]);
  try {
    await h.sessions.load();
    const addBtn = findAll(h.dom.folderList, hasClass('folder-add'))[0];
    await trigger(addBtn, 'click');
    const post = h.requests.find(r => r.method === 'POST' && r.url === '/api/sessions');
    assert.equal(post.body.name, 'chat-2');
    assert.equal(post.body.folder, 'work');
  } finally {
    h.cleanup();
  }
});

test('clicking a folder selects it as the target of the new-chat button', async () => {
  const h = setup([{ name: 'work', sessions: [] }]);
  try {
    await h.sessions.load();
    const nameEl = findAll(h.dom.folderList, hasClass('folder-name'))[0];
    await trigger(nameEl, 'click');

    const folderEl = findAll(h.dom.folderList, hasClass('folder'))[0];
    assert.ok(folderEl.classList.contains('selected'), 'the selected folder is marked');

    // The main new-chat button now creates a chat in the selected folder.
    await trigger(h.dom.newChatBtn, 'click');
    const post = h.requests.find(r => r.method === 'POST' && r.url === '/api/sessions');
    assert.ok(post, 'new chat with a folder selected creates the session there');
    assert.equal(post.body.folder, 'work');
    assert.equal(h.requests.some(r => r.url === '/api/chat/clear'), false);
  } finally {
    h.cleanup();
  }
});

test('clicking the selected folder again deselects it for the new-chat button', async () => {
  const h = setup([{ name: 'work', sessions: [] }]);
  try {
    await h.sessions.load();
    await trigger(findAll(h.dom.folderList, hasClass('folder-name'))[0], 'click');
    await trigger(findAll(h.dom.folderList, hasClass('folder-name'))[0], 'click');
    const folderEl = findAll(h.dom.folderList, hasClass('folder'))[0];
    assert.equal(folderEl.classList.contains('selected'), false);

    await trigger(h.dom.newChatBtn, 'click');
    assert.ok(h.requests.some(r => r.url === '/api/chat/clear'),
      'with no folder selected the new-chat button clears the chat');
    assert.equal(h.requests.some(r => r.method === 'POST' && r.url === '/api/sessions'), false);
  } finally {
    h.cleanup();
  }
});

test('a selected folder that no longer exists is forgotten on reload', async () => {
  const h = setup([{ name: 'work', sessions: [] }]);
  try {
    await h.sessions.load();
    await trigger(findAll(h.dom.folderList, hasClass('folder-name'))[0], 'click');
    // The folder was deleted elsewhere: the next listing has no such folder.
    h.dom.folderList.children = [];
    h.sessions.renderSessions([{ name: '', sessions: [] }], '');
    await trigger(h.dom.newChatBtn, 'click');
    assert.ok(h.requests.some(r => r.url === '/api/chat/clear'),
      'a deleted folder must not receive the next chat');
  } finally {
    h.cleanup();
  }
});

// ding-7be19635: the header selectors are per session, so switching sessions
// must reload /api/config (not just the title and messages).
test('switching sessions reloads the config selectors', async () => {
  const h = setup([
    { name: 'work', sessions: [] },
    { name: '', sessions: ['one-default', 'two-default'] }
  ]);
  try {
    await h.sessions.load();
    await h.sessions.switchSession('two-default');

    const sw = h.requests.find(r => r.method === 'POST' && r.url === '/api/sessions/two-default/switch');
    assert.ok(sw, 'switchSession must POST the switch endpoint');
    assert.equal(h.configLoadCount(), 1, 'switchSession must reload /api/config for the header selectors');
    assert.equal(h.messagesLoadedCount(), 1, 'switchSession must load the session messages');
    assert.equal(h.dom.chatTitle.value, 'two-default');
  } finally {
    h.cleanup();
  }
});

// ── folder delete (ding-2ea951eb) ────────────────────────────────────────

test('each named folder renders a delete button but the ungrouped bucket does not', async () => {
  const h = setup([
    { name: 'work', sessions: [] },
    { name: '', sessions: ['mobile-default'] }
  ]);
  try {
    await h.sessions.load();
    const dels = findAll(h.dom.folderList, hasClass('folder-delete'));
    assert.equal(dels.length, 1, 'only the named folder gets a delete control');
    assert.equal(dels[0].textContent, 'Del');
    assert.equal(dels[0].title, 'Delete folder');
    assert.equal(dels[0].attrs['aria-label'], 'Delete folder work');
  } finally {
    h.cleanup();
  }
});

test('deleting a folder confirms, calls DELETE, refreshes, and keeps sessions ungrouped', async () => {
  const h = setup([
    { name: 'work', sessions: ['chat-default'] },
    { name: '', sessions: ['other-default'] }
  ]);
  try {
    await h.sessions.load();
    await trigger(findAll(h.dom.folderList, hasClass('folder-delete'))[0], 'click');

    assert.equal(h.confirmations.length, 1, 'clicking delete must ask for confirmation');
    assert.match(h.confirmations[0], /Delete folder "work"/);
    assert.match(h.confirmations[0], /ungrouped/, 'the prompt must say sessions are kept');

    const delIdx = h.requests.findIndex(r => r.method === 'DELETE' && r.url === '/api/folders/work');
    assert.ok(delIdx >= 0, 'the delete button must DELETE /api/folders/{name}');
    assert.ok(
      h.requests.slice(delIdx + 1).some(r => r.method === 'GET' && r.url === '/api/sessions'),
      'the sidebar must refresh after deleting the folder'
    );

    assert.deepEqual(findAll(h.dom.folderList, hasClass('folder-name')), [],
      'the deleted folder header must be gone without a reload');
    const buckets = findAll(h.dom.folderList, hasClass('folder'));
    assert.equal(buckets.length, 1, 'only the ungrouped bucket remains');
    assert.equal(findAll(buckets[0], hasClass('folder-name')).length, 0);
    const labels = findAll(buckets[0], el => el.tagName === 'SPAN').map(el => el.textContent);
    assert.deepEqual(labels.sort(), ['chat-default', 'other-default'],
      'sessions from the deleted folder must remain, ungrouped');
  } finally {
    h.cleanup();
  }
});

test('cancelling the folder delete confirmation makes no request', async () => {
  const h = setup([{ name: 'work', sessions: [] }], 'mobile-default', { confirm: false });
  try {
    await h.sessions.load();
    await trigger(findAll(h.dom.folderList, hasClass('folder-delete'))[0], 'click');
    assert.equal(h.confirmations.length, 1);
    assert.equal(h.requests.some(r => r.method === 'DELETE'), false);
    assert.equal(findAll(h.dom.folderList, hasClass('folder-name')).length, 1,
      'the folder stays after cancelling');
  } finally {
    h.cleanup();
  }
});

test('deleting a folder URL-encodes its name', async () => {
  const h = setup([{ name: 'my folder/slash', sessions: [] }]);
  try {
    await h.sessions.load();
    await trigger(findAll(h.dom.folderList, hasClass('folder-delete'))[0], 'click');
    assert.ok(
      h.requests.some(r => r.method === 'DELETE' && r.url === '/api/folders/my%20folder%2Fslash'),
      'special characters in a folder name must be encoded in the URL'
    );
  } finally {
    h.cleanup();
  }
});

test('deleting the selected folder clears the new-chat target', async () => {
  const h = setup([{ name: 'work', sessions: [] }]);
  try {
    await h.sessions.load();
    await trigger(findAll(h.dom.folderList, hasClass('folder-name'))[0], 'click');
    assert.ok(findAll(h.dom.folderList, hasClass('folder'))[0].classList.contains('selected'));

    await trigger(findAll(h.dom.folderList, hasClass('folder-delete'))[0], 'click');
    await trigger(h.dom.newChatBtn, 'click');

    assert.ok(h.requests.some(r => r.method === 'POST' && r.url === '/api/chat/clear'),
      'the next new chat must not try to use the deleted folder');
    assert.equal(h.requests.some(r => r.method === 'POST' && r.url === '/api/sessions'), false);
  } finally {
    h.cleanup();
  }
});

test('a failed folder delete reports an error and keeps the folder', async () => {
  const h = setup([{ name: 'work', sessions: [] }], 'mobile-default', {
    confirm: true,
    deleteStatus: 500
  });
  try {
    await h.sessions.load();
    await trigger(findAll(h.dom.folderList, hasClass('folder-delete'))[0], 'click');

    const err = h.statuses.find(s => s.kind === 'error');
    assert.ok(err, 'a failed delete must set an error status');
    assert.match(err.text, /Error deleting folder: Failed to delete folder/);
    assert.equal(findAll(h.dom.folderList, hasClass('folder-name')).length, 1,
      'the folder stays listed when the delete fails');
    const delIdx = h.requests.findIndex(r => r.method === 'DELETE');
    assert.ok(delIdx >= 0);
    assert.equal(
      h.requests.slice(delIdx + 1).some(r => r.method === 'GET' && r.url === '/api/sessions'),
      false,
      'a failed delete must not reload the listing'
    );
  } finally {
    h.cleanup();
  }
});
