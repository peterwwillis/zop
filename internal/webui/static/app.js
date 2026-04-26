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
  const settingsSaveBtn = document.getElementById('settings-save');
  const settingsSaveStatus = document.getElementById('settings-save-status');
  const messageInput = document.getElementById('message-input');
  const sendBtn = document.getElementById('send-btn');
  const messagesEl = document.getElementById('messages');
  const agentSelect = document.getElementById('agent-select');
  const modelSelect = document.getElementById('model-select');
  const providerLabel = document.getElementById('provider-label');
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
  let fullConfig = {};
  let activeRec = null;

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

  // Settings tabs
  document.querySelectorAll('.settings-tab').forEach(tab => {
    tab.addEventListener('click', () => {
      document.querySelectorAll('.settings-tab').forEach(t => t.classList.remove('active'));
      tab.classList.add('active');
      document.querySelectorAll('.settings-panel').forEach(p => p.classList.remove('active'));
      document.getElementById('settings-' + tab.dataset.tab).classList.add('active');
    });
  });

  settingsBtn.addEventListener('click', async () => {
    settingsModal.classList.remove('hidden');
    await loadFullConfig();
  });
  settingsClose.addEventListener('click', () => settingsModal.classList.add('hidden'));
  settingsModal.addEventListener('click', (e) => {
    if (e.target === settingsModal) settingsModal.classList.add('hidden');
  });

  // Full config editor
  async function loadFullConfig() {
    try {
      const res = await fetch('/api/config/full');
      if (!res.ok) return;
      fullConfig = await res.json();
      renderConfigEditors();
    } catch (e) {
      console.error('loadFullConfig', e);
    }
  }

  function renderConfigEditors() {
    renderMapEditor('agents-editor', fullConfig.agents || {}, {
      provider: '', model: '', system_prompt: '', system_prompt_file: '',
      system_prompt_template: '', prompt: '', prompt_file: '', prompt_template: '', disable_tools: false
    });
    renderMapEditor('providers-editor', fullConfig.providers || {}, {
      engine: '', api_key_env: '', base_url: '', api_version: ''
    });
    renderMapEditor('models-editor', fullConfig.models || {}, {
      model_id: '', match_mode: 'glob', max_tokens: 4096, temperature: 1.0,
      top_p: 1.0, top_k: 0, repeat_penalty: 0, system_prompt: '',
      system_prompt_file: '', system_prompt_template: ''
    });
    renderMapEditor('templates-editor', fullConfig.templates || {}, {
      system_prompt: '', system_prompt_file: '', prompt: '', prompt_file: '', aliases: []
    });
    renderTTSEditor();
    renderMCPEditor();
    renderToolPolicyEditor();
  }

  function renderMapEditor(containerId, data, defaults) {
    const container = document.getElementById(containerId);
    if (!container) return;
    container.innerHTML = '';

    const addBtn = document.createElement('button');
    addBtn.className = 'config-add-btn';
    addBtn.textContent = '+ Add entry';
    addBtn.addEventListener('click', () => {
      const name = prompt('Name:');
      if (name) {
        data[name] = JSON.parse(JSON.stringify(defaults));
        renderMapEditor(containerId, data, defaults);
      }
    });
    container.appendChild(addBtn);

    Object.entries(data).forEach(([name, fields]) => {
      const section = document.createElement('div');
      section.className = 'config-section';

      const header = document.createElement('div');
      header.className = 'config-section-header';
      header.innerHTML = `<span>${escapeHtml(name)}</span>`;
      const delBtn = document.createElement('button');
      delBtn.className = 'config-delete-btn';
      delBtn.textContent = 'Delete';
      delBtn.addEventListener('click', (e) => {
        e.stopPropagation();
        if (confirm(`Delete "${name}"?`)) {
          delete data[name];
          renderMapEditor(containerId, data, defaults);
        }
      });
      header.appendChild(delBtn);

      const body = document.createElement('div');
      body.className = 'config-section-body';
      body.dataset.name = name;

      Object.entries(defaults).forEach(([field, defaultVal]) => {
        const val = fields[field];
        const fieldEl = document.createElement('div');
        fieldEl.className = 'config-field';

        const label = document.createElement('label');
        label.textContent = field;
        fieldEl.appendChild(label);

        let input;
        if (typeof defaultVal === 'boolean') {
          input = document.createElement('input');
          input.type = 'checkbox';
          input.checked = !!val;
          input.dataset.field = field;
        } else if (typeof defaultVal === 'number') {
          input = document.createElement('input');
          input.type = 'number';
          input.step = 'any';
          input.value = val !== undefined ? val : defaultVal;
          input.dataset.field = field;
        } else if (Array.isArray(defaultVal)) {
          input = document.createElement('input');
          input.value = Array.isArray(val) ? val.join(', ') : '';
          input.dataset.field = field;
          input.dataset.array = 'true';
        } else {
          input = document.createElement('input');
          input.value = val !== undefined ? val : '';
          input.dataset.field = field;
        }
        fieldEl.appendChild(input);
        body.appendChild(fieldEl);
      });

      header.addEventListener('click', () => body.classList.toggle('open'));
      section.appendChild(header);
      section.appendChild(body);
      container.appendChild(section);
    });
  }

  function renderTTSEditor() {
    const container = document.getElementById('tts-editor');
    if (!container) return;
    const tts = fullConfig.tts || {};
    container.innerHTML = '';
    const fields = [
      ['model_url', ''], ['model_name', ''], ['piper_model', ''],
      ['provider', ''], ['chunk_size', 100], ['sanitize_markdown', false],
      ['speed', 1.0], ['safety_delay_ms', 0]
    ];
    fields.forEach(([field, defaultVal]) => {
      const val = tts[field];
      const fieldEl = document.createElement('div');
      fieldEl.className = 'config-field';
      const label = document.createElement('label');
      label.textContent = field;
      fieldEl.appendChild(label);
      let input;
      if (typeof defaultVal === 'boolean') {
        input = document.createElement('input');
        input.type = 'checkbox';
        input.checked = !!val;
      } else if (typeof defaultVal === 'number') {
        input = document.createElement('input');
        input.type = 'number';
        input.step = 'any';
        input.value = val !== undefined ? val : defaultVal;
      } else {
        input = document.createElement('input');
        input.value = val !== undefined ? val : '';
      }
      input.dataset.field = field;
      input.dataset.section = 'tts';
      fieldEl.appendChild(input);
      container.appendChild(fieldEl);
    });
  }

  function renderMCPEditor() {
    renderMapEditor('mcp-editor', fullConfig.mcp_servers || {}, {
      url: '', command: '', args: []
    });
  }

  function renderToolPolicyEditor() {
    const container = document.getElementById('toolpolicy-editor');
    if (!container) return;
    const tp = fullConfig.tool_policy || {};
    container.innerHTML = '';

    const disableRow = document.createElement('div');
    disableRow.className = 'config-field';
    const disableLabel = document.createElement('label');
    disableLabel.innerHTML = '<input type="checkbox" id="disable-tools-config" ' + (fullConfig.disable_tools ? 'checked' : '') + '> Disable tools globally';
    disableRow.appendChild(disableLabel);
    container.appendChild(disableRow);

    const allowSection = document.createElement('div');
    allowSection.innerHTML = '<h4 style="margin:12px 0 8px">Allow List</h4>';
    const allowList = tp.allow_list || [];
    allowList.forEach((entry, idx) => {
      const row = document.createElement('div');
      row.className = 'config-section';
      const header = document.createElement('div');
      header.className = 'config-section-header';
      header.textContent = entry.tool || `Entry ${idx + 1}`;
      header.addEventListener('click', () => body.classList.toggle('open'));
      const body = document.createElement('div');
      body.className = 'config-section-body';
      ['tool', 'regex'].forEach(field => {
        const f = document.createElement('div');
        f.className = 'config-field';
        const l = document.createElement('label');
        l.textContent = field;
        f.appendChild(l);
        const i = document.createElement('input');
        i.value = entry[field] || '';
        i.dataset.field = field;
        i.dataset.entry = String(idx);
        i.dataset.list = 'allow';
        f.appendChild(i);
        body.appendChild(f);
      });
      row.appendChild(header);
      row.appendChild(body);
      allowSection.appendChild(row);
    });
    container.appendChild(allowSection);
  }

  function collectConfigFromEditors() {
    const result = JSON.parse(JSON.stringify(fullConfig));

    // Collect map editors
    ['agents', 'providers', 'models', 'templates', 'mcp_servers'].forEach(section => {
      const container = document.getElementById(section.replace('_', '-') + '-editor');
      if (!container) return;
      result[section] = {};
      container.querySelectorAll('.config-section-body').forEach(body => {
        const name = body.dataset.name;
        if (!name) return;
        const fields = {};
        body.querySelectorAll('[data-field]').forEach(input => {
          const field = input.dataset.field;
          if (input.type === 'checkbox') {
            fields[field] = input.checked;
          } else if (input.dataset.array === 'true') {
            fields[field] = input.value.split(',').map(s => s.trim()).filter(Boolean);
          } else if (input.type === 'number') {
            fields[field] = parseFloat(input.value) || 0;
          } else {
            fields[field] = input.value;
          }
        });
        result[section][name] = fields;
      });
    });

    // TTS
    const ttsContainer = document.getElementById('tts-editor');
    if (ttsContainer) {
      result.tts = {};
      ttsContainer.querySelectorAll('[data-field]').forEach(input => {
        const field = input.dataset.field;
        if (input.type === 'checkbox') {
          result.tts[field] = input.checked;
        } else if (input.type === 'number') {
          result.tts[field] = parseFloat(input.value) || 0;
        } else {
          result.tts[field] = input.value;
        }
      });
    }

    // disable_tools
    const disableCb = document.getElementById('disable-tools-config');
    if (disableCb) result.disable_tools = disableCb.checked;

    return result;
  }

  settingsSaveBtn.addEventListener('click', async () => {
    settingsSaveStatus.textContent = '';
    settingsSaveStatus.className = '';
    try {
      const payload = collectConfigFromEditors();
      const res = await fetch('/api/config/save', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(payload)
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || 'Save failed');
      }
      settingsSaveStatus.textContent = 'Saved successfully';
      settingsSaveStatus.className = 'success';
    } catch (e) {
      settingsSaveStatus.textContent = 'Error: ' + e.message;
      settingsSaveStatus.className = 'error';
    }
  });

  // Config
  async function loadConfig() {
    try {
      const res = await fetch('/api/config');
      if (!res.ok) return;
      const data = await res.json();
      populateSelect(agentSelect, data.agents || [], data.active_agent);
      if (providerLabel) {
        providerLabel.textContent = data.current_provider || '';
        providerLabel.title = 'Provider: ' + (data.current_provider || 'unknown');
      }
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
      loadConfig();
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
      const ttsBtnEl = document.createElement('button');
      ttsBtnEl.textContent = 'Read aloud';
      ttsBtnEl.addEventListener('click', () => {
        const txt = div.querySelector('.message-content')?.innerText || text;
        speak(txt);
      });
      actions.appendChild(ttsBtnEl);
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
      const res = await fetch('/api/tts', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text })
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        alert('TTS error: ' + (data.error || res.statusText));
      }
    } catch (e) {
      alert('TTS error: ' + e.message);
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

  // Speech-to-text
  function getSpeechRecognition() {
    return window.SpeechRecognition || window.webkitSpeechRecognition || window.mozSpeechRecognition;
  }

  function stopRecording() {
    if (activeRec) {
      try { activeRec.stop(); } catch (e) {}
      activeRec = null;
    }
    sttBtn.classList.remove('recording');
    sttBtn.title = 'Speech to text';
  }

  sttBtn.addEventListener('click', () => {
    if (activeRec) {
      stopRecording();
      return;
    }

    const SpeechRecognition = getSpeechRecognition();
    if (!SpeechRecognition) {
      alert('Speech recognition is not supported in this browser. Firefox 140+ is required for Web Speech API support.');
      return;
    }

    // Check for secure context (required by SpeechRecognition in some browsers)
    if (!window.isSecureContext) {
      alert('Speech recognition requires a secure context (HTTPS or localhost).');
      return;
    }

    const rec = new SpeechRecognition();
    activeRec = rec;
    rec.lang = 'en-US';
    rec.interimResults = false;
    rec.maxAlternatives = 1;

    rec.onstart = () => {
      sttBtn.classList.add('recording');
      sttBtn.title = 'Stop recording';
    };

    rec.onresult = (e) => {
      const transcript = e.results[0][0].transcript;
      messageInput.value += (messageInput.value ? ' ' : '') + transcript;
    };

    rec.onerror = (e) => {
      console.error('Speech recognition error:', e.error);
      let msg = 'Speech recognition error: ' + e.error;
      if (e.error === 'not-allowed') {
        msg = 'Microphone access denied. Please allow microphone permission in your browser settings.';
      } else if (e.error === 'no-speech') {
        msg = 'No speech detected. Please try again.';
      } else if (e.error === 'network') {
        msg = 'Network error during speech recognition. Check your internet connection.';
      } else if (e.error === 'aborted') {
        msg = 'Speech recognition was aborted.';
      }
      alert(msg);
      stopRecording();
    };

    rec.onend = () => {
      stopRecording();
    };

    try {
      rec.start();
    } catch (e) {
      alert('Failed to start speech recognition: ' + e.message);
      stopRecording();
    }
  });

  // Check if already logged in (by trying config endpoint)
  fetch('/api/config').then(r => {
    if (r.ok) showApp();
  }).catch(() => {});
})();
