(function () {
  'use strict';

  // DOM refs
  const loginScreen = document.getElementById('login-screen');
  const loginForm = document.getElementById('login-form');
  const loginError = document.getElementById('login-error');
  const app = document.getElementById('app');
  const sidebar = document.getElementById('sidebar');
  const sidebarToggle = document.getElementById('sidebar-toggle');
  const newChatBtn = document.getElementById('new-chat-btn');
  const logoutBtn = document.getElementById('logout-btn');
  const themeBtn = document.getElementById('theme-btn');
  const settingsBtn = document.getElementById('settings-btn');
  const settingsModal = document.getElementById('settings-modal');
  const settingsClose = settingsModal.querySelector('.modal-close');
  const messageInput = document.getElementById('message-input');
  const sendBtn = document.getElementById('send-btn');
  const messagesEl = document.getElementById('messages');
  const agentSelect = document.getElementById('agent-select');
  const modelSelect = document.getElementById('model-select');
  const chatTitle = document.getElementById('chat-title');
  const toolsBtn = document.getElementById('tools-btn');
  const toolsDropdown = document.getElementById('tools-dropdown');
  const toolsDropdownToggle = document.getElementById('tools-dropdown-toggle');
  const sttBtn = document.getElementById('stt-btn');
  const toolsToggleInSettings = document.getElementById('tools-toggle');
  const ttsStatus = document.getElementById('tts-status');

  let currentTheme = 'auto';
  let isSending = false;
  let currentSettings = {};

  // Theme
  function applyTheme(theme) {
    currentTheme = theme;
    if (theme === 'dark') document.documentElement.setAttribute('data-theme', 'dark');
    else if (theme === 'light') document.documentElement.setAttribute('data-theme', 'light');
    else document.documentElement.removeAttribute('data-theme');
  }
  const savedTheme = localStorage.getItem('zop-theme') || 'auto';
  applyTheme(savedTheme);

  themeBtn.addEventListener('click', () => {
    const next = currentTheme === 'auto' ? 'dark' : currentTheme === 'dark' ? 'light' : 'auto';
    applyTheme(next);
    localStorage.setItem('zop-theme', next);
  });

  // Login
  loginForm.addEventListener('submit', async (e) => {
    e.preventDefault();
    loginError.textContent = '';
    const username = document.getElementById('login-user').value;
    const password = document.getElementById('login-pass').value;
    try {
      const res = await fetch('/api/login', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ username, password })
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || 'Login failed');
      }
      showApp();
    } catch (err) {
      loginError.textContent = err.message;
    }
  });

  // Logout
  logoutBtn.addEventListener('click', async () => {
    await fetch('/api/logout', { method: 'POST' });
    location.reload();
  });

  function showApp() {
    loginScreen.classList.add('hidden');
    app.classList.remove('hidden');
    loadConfig();
    loadMessages();
    loadSessions();
    loadSettings();
  }

  // Sessions
  async function loadSessions() {
    try {
      const res = await fetch('/api/sessions');
      if (!res.ok) return;
      const data = await res.json();
      renderSessions(data.folders || [], data.current || '');
    } catch (e) {
      console.error('loadSessions', e);
    }
  }

  function renderSessions(folders, current) {
    const list = document.getElementById('folder-list');
    list.innerHTML = '';
    folders.forEach(folder => {
      const folderEl = document.createElement('div');
      folderEl.className = 'folder';
      if (folder.name) {
        const nameEl = document.createElement('div');
        nameEl.className = 'folder-name';
        nameEl.textContent = folder.name;
        folderEl.appendChild(nameEl);
      }
      (folder.sessions || []).forEach(sess => {
        const item = document.createElement('div');
        item.className = 'chat-item' + (sess === current ? ' active' : '');
        item.textContent = sess;
        item.title = sess;
        item.addEventListener('click', () => switchSession(sess));
        folderEl.appendChild(item);
      });
      list.appendChild(folderEl);
    });
  }

  async function switchSession(name) {
    try {
      await fetch('/api/sessions/' + encodeURIComponent(name) + '/switch', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name })
      });
      chatTitle.textContent = name;
      loadMessages();
      loadSessions();
    } catch (e) {
      console.error('switchSession', e);
    }
  }

  // Settings
  async function loadSettings() {
    try {
      const res = await fetch('/api/settings');
      if (!res.ok) return;
      currentSettings = await res.json();
      const enabled = !!currentSettings.tools_enabled;
      toolsDropdownToggle.checked = enabled;
      if (toolsToggleInSettings) toolsToggleInSettings.checked = enabled;
      if (ttsStatus && currentSettings.tts) {
        const tts = currentSettings.tts;
        if (tts.provider) {
          ttsStatus.textContent = `Provider: ${tts.provider}, Speed: ${tts.speed || 1}x`;
        } else {
          ttsStatus.textContent = 'TTS not configured';
        }
      }
    } catch (e) {
      console.error('loadSettings', e);
    }
  }

  async function setToolsEnabled(enabled) {
    try {
      const res = await fetch('/api/tools/toggle', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ enabled })
      });
      if (!res.ok) return;
      const data = await res.json();
      currentSettings.tools_enabled = data.tools_enabled;
      toolsDropdownToggle.checked = !!data.tools_enabled;
      if (toolsToggleInSettings) toolsToggleInSettings.checked = !!data.tools_enabled;
    } catch (e) {
      console.error('setToolsEnabled', e);
    }
  }

  toolsDropdownToggle.addEventListener('change', () => setToolsEnabled(toolsDropdownToggle.checked));
  if (toolsToggleInSettings) {
    toolsToggleInSettings.addEventListener('change', () => setToolsEnabled(toolsToggleInSettings.checked));
  }

  toolsBtn.addEventListener('click', (e) => {
    e.stopPropagation();
    toolsDropdown.classList.toggle('hidden');
  });
  document.addEventListener('click', (e) => {
    if (!toolsDropdown.contains(e.target) && e.target !== toolsBtn) {
      toolsDropdown.classList.add('hidden');
    }
  });

  // Config
  async function loadConfig() {
    try {
      const res = await fetch('/api/config');
      if (!res.ok) return;
      const data = await res.json();
      populateSelect(agentSelect, data.agents || [], data.active_agent);
      loadModels();
    } catch (e) {
      console.error('loadConfig', e);
    }
  }

  async function loadModels() {
    try {
      const res = await fetch('/api/models');
      if (!res.ok) return;
      const data = await res.json();
      const models = (data.models || []).map(m => m.id);
      populateSelect(modelSelect, models, '');
    } catch (e) {
      console.error('loadModels', e);
    }
  }

  function populateSelect(select, items, selected) {
    const old = select.value;
    select.innerHTML = '';
    items.forEach(item => {
      const opt = document.createElement('option');
      opt.value = item;
      opt.textContent = item;
      select.appendChild(opt);
    });
    if (selected && items.includes(selected)) select.value = selected;
    else if (old && items.includes(old)) select.value = old;
  }

  agentSelect.addEventListener('change', async () => {
    try {
      await fetch('/api/agent/switch', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ agent: agentSelect.value })
      });
      loadMessages();
      loadModels();
    } catch (e) {
      console.error('switch agent', e);
    }
  });

  // Messages
  async function loadMessages() {
    try {
      const res = await fetch('/api/chat/messages');
      if (!res.ok) return;
      const data = await res.json();
      messagesEl.innerHTML = '';
      (data.messages || []).forEach(m => appendMessage(m.role, m.content));
    } catch (e) {
      console.error('loadMessages', e);
    }
  }

  function appendMessage(role, text) {
    const div = document.createElement('div');
    div.className = 'message ' + role;
    if (role === 'assistant') {
      const content = document.createElement('div');
      content.className = 'message-content';
      content.innerHTML = formatAssistantText(text);
      div.appendChild(content);
      const actions = document.createElement('div');
      actions.className = 'message-actions';
      const ttsBtn = document.createElement('button');
      ttsBtn.textContent = 'Read aloud';
      ttsBtn.addEventListener('click', () => {
        const txt = div.querySelector('.message-content')?.innerText || text;
        speak(txt);
      });
      actions.appendChild(ttsBtn);
      div.appendChild(actions);
    } else {
      div.textContent = text;
    }
    messagesEl.appendChild(div);
    messagesEl.scrollTop = messagesEl.scrollHeight;
    return div;
  }

  function formatAssistantText(text) {
    return escapeHtml(text)
      .replace(/```([\s\S]*?)```/g, '<pre><code>$1</code></pre>')
      .replace(/`([^`]+)`/g, '<code>$1</code>')
      .replace(/\n/g, '<br>');
  }

  async function speak(text) {
    try {
      await fetch('/api/tts', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text })
      });
    } catch (e) {
      console.error('speak', e);
    }
  }

  function escapeHtml(text) {
    const div = document.createElement('div');
    div.textContent = text;
    return div.innerHTML;
  }

  // Send message with SSE
  async function sendMessage() {
    const text = messageInput.value.trim();
    if (!text || isSending) return;
    isSending = true;
    sendBtn.disabled = true;
    appendMessage('user', text);
    messageInput.value = '';
    messageInput.rows = 1;

    const assistantMsg = appendMessage('assistant', '');
    let fullText = '';

    try {
      const res = await fetch('/api/chat/send', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ prompt: text })
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        assistantMsg.textContent = 'Error: ' + (data.error || res.statusText);
        return;
      }
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      let buffer = '';
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        buffer += decoder.decode(value, { stream: true });
        const lines = buffer.split('\n');
        buffer = lines.pop();
        for (const line of lines) {
          processSSELine(line, assistantMsg, fullText);
        }
      }
      if (buffer) {
        for (const line of buffer.split('\n')) {
          processSSELine(line, assistantMsg, fullText);
        }
      }
    } catch (e) {
      assistantMsg.textContent = 'Error: ' + e.message;
    } finally {
      isSending = false;
      sendBtn.disabled = false;
    }
  }

  function processSSELine(line, el, fullTextRef) {
    if (!line.startsWith('data: ')) return;
    const data = line.slice(6);
    // We need to track fullText across calls; use a property on el
    if (!el._fullText) el._fullText = '';
    el._fullText += data;
    const content = el.querySelector('.message-content');
    if (content) {
      content.innerHTML = formatAssistantText(el._fullText);
    } else {
      el.innerHTML = formatAssistantText(el._fullText);
    }
    messagesEl.scrollTop = messagesEl.scrollHeight;
  }

  sendBtn.addEventListener('click', sendMessage);
  messageInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      sendMessage();
    }
  });
  messageInput.addEventListener('input', () => {
    messageInput.rows = 1;
    const rows = Math.min(5, Math.ceil(messageInput.scrollHeight / 24));
    messageInput.rows = rows;
  });

  // Sidebar
  sidebarToggle.addEventListener('click', () => sidebar.classList.toggle('open'));
  newChatBtn.addEventListener('click', async () => {
    await fetch('/api/chat/clear', { method: 'POST' });
    messagesEl.innerHTML = '';
    chatTitle.textContent = 'New chat';
  });

  // Settings modal
  settingsBtn.addEventListener('click', () => settingsModal.classList.remove('hidden'));
  settingsClose.addEventListener('click', () => settingsModal.classList.add('hidden'));
  settingsModal.addEventListener('click', (e) => {
    if (e.target === settingsModal) settingsModal.classList.add('hidden');
  });

  // Speech-to-text
  sttBtn.addEventListener('click', () => {
    if (!('webkitSpeechRecognition' in window) && !('SpeechRecognition' in window)) {
      alert('Speech recognition not supported in this browser');
      return;
    }
    const SpeechRecognition = window.SpeechRecognition || window.webkitSpeechRecognition;
    const rec = new SpeechRecognition();
    rec.lang = 'en-US';
    rec.interimResults = false;
    rec.maxAlternatives = 1;
    rec.onresult = (e) => {
      const transcript = e.results[0][0].transcript;
      messageInput.value += (messageInput.value ? ' ' : '') + transcript;
    };
    rec.start();
  });

  // Check if already logged in (by trying config endpoint)
  fetch('/api/config').then(r => {
    if (r.ok) showApp();
  }).catch(() => {});
})();
