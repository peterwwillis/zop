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
const providerSelect = document.getElementById('provider-select');
const modeToggle = document.getElementById('mode-toggle');
const agentControls = document.getElementById('agent-controls');
const manualControls = document.getElementById('manual-controls');
const manualControlsModel = document.getElementById('manual-controls-model');
  const chatTitle = document.getElementById('chat-title');
  const toolsBtn = document.getElementById('tools-btn');
  const toolsDropdown = document.getElementById('tools-dropdown');
  const toolsDropdownToggle = document.getElementById('tools-dropdown-toggle');
  const sttBtn = document.getElementById('stt-btn');
  const ttsBtn = document.getElementById('tts-btn');
  const ttsAutoBtn = document.getElementById('tts-auto-btn');
  const stopBtn = document.getElementById('stop-btn');
  const toolsToggleInSettings = document.getElementById('tools-toggle');
  const ttsStatus = document.getElementById('tts-status');
  const statusBar = document.getElementById('status-bar');
  const statusText = document.getElementById('status-text');
  const statusIndicator = document.getElementById('status-indicator');
  const logModal = document.getElementById('log-modal');
  const logModalClose = document.getElementById('log-modal-close');
  const logOutput = document.getElementById('log-output');

  let currentTheme = 'auto';
  let isSending = false;
  let currentSettings = {};
  let fullConfig = {};
  let activeRec = null;
  let logPollInterval = null;
  let ttsAutoEnabled = false;
  let currentAbortCtrl = null;

  // Server-side TTS state
  let ttsAvailable = false;
  let ttsModelName = '';
  let ttsSpeed = 1.0;
  let ttsPrebufferMS = 500;
  let ttsCtx = null;
  let ttsProcessor = null;
  let ttsAbortCtrl = null;
  let ttsCurrentAudio = null;
  let ttsSrcSampleRate = 22050;
  let ttsTestBtn = null;

  // Ring buffer for PCM samples (in source sample rate)
  // Playback resamples from source rate to AudioContext rate on the fly.
  let ttsRingBuf = null;  // Float32Array ring buffer
  let ttsRingWrite = 0;   // write pointer
  let ttsRingRead = 0;    // read pointer (in source-rate samples)
  let ttsRingCount = 0;   // number of valid samples in ring
  let ttsPlaying = false; // true once prebuffer threshold reached
  let ttsStreamDone = false; // true when fetch stream ended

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

  // Status bar
  function setStatus(text, type) {
    statusText.textContent = text;
    statusIndicator.className = 'indicator ' + (type || 'idle');
  }

  // Log modal
  async function loadLogs() {
    try {
      const res = await fetch('/api/logs');
      if (!res.ok) return;
      const data = await res.json();
      logOutput.textContent = data.lines || '';
      logOutput.scrollTop = logOutput.scrollHeight;
    } catch (e) {
      console.error('loadLogs', e);
    }
  }

  function openLogModal() {
    logModal.classList.remove('hidden');
    loadLogs();
    if (!logPollInterval) {
      logPollInterval = setInterval(loadLogs, 2000);
    }
  }

  function closeLogModal() {
    logModal.classList.add('hidden');
    if (logPollInterval) {
      clearInterval(logPollInterval);
      logPollInterval = null;
    }
  }

  statusBar.addEventListener('click', openLogModal);
  logModalClose.addEventListener('click', closeLogModal);
  logModal.addEventListener('click', (e) => {
    if (e.target === logModal) closeLogModal();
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
    setMode('agent');
    loadConfig();
    loadMessages();
    loadSessions();
    loadCurrentSessionName();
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
    const allFolders = folders.map(f => f.name).filter(Boolean);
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
        const label = document.createElement('span');
        label.textContent = sess;
        label.style.overflow = 'hidden';
        label.style.textOverflow = 'ellipsis';
        label.style.whiteSpace = 'nowrap';
        label.style.flex = '1';
        item.appendChild(label);
        item.title = sess;
        item.addEventListener('click', () => switchSession(sess));

        const actions = document.createElement('div');
        actions.className = 'session-actions';

        const moveBtn = document.createElement('button');
        moveBtn.textContent = 'Move';
        moveBtn.title = 'Move to folder';
        moveBtn.addEventListener('click', (e) => {
          e.stopPropagation();
          moveSessionToFolder(sess, allFolders);
        });
        actions.appendChild(moveBtn);

        const delBtn = document.createElement('button');
        delBtn.textContent = 'Del';
        delBtn.title = 'Delete session';
        delBtn.addEventListener('click', (e) => {
          e.stopPropagation();
          if (confirm('Delete "' + sess + '"?')) {
            deleteSession(sess);
          }
        });
        actions.appendChild(delBtn);

        item.appendChild(actions);
        folderEl.appendChild(item);
      });
      list.appendChild(folderEl);
    });
  }

  async function moveSessionToFolder(session, folders) {
    const options = folders.map(f => `[${f}]`).join(' ') + ' [none] [new]';
    const choice = prompt('Move "' + session + '" to folder: ' + options);
    if (!choice) return;
    const folder = choice.trim();
    try {
      if (folder === 'none' || folder === '') {
        await fetch('/api/sessions/' + encodeURIComponent(session) + '/move', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ folder: '' })
        });
      } else {
        await fetch('/api/folders', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ name: folder })
        });
        await fetch('/api/sessions/' + encodeURIComponent(session) + '/move', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ folder })
        });
      }
      loadSessions();
    } catch (e) {
      console.error('move session', e);
      setStatus('Error moving session: ' + e.message, 'error');
    }
  }

  async function deleteSession(name) {
    try {
      await fetch('/api/sessions/' + encodeURIComponent(name), {
        method: 'DELETE'
      });
      loadSessions();
      if (chatTitle.value === name) {
        chatTitle.value = 'New chat';
        messagesEl.innerHTML = '';
      }
    } catch (e) {
      console.error('delete session', e);
      setStatus('Error deleting session: ' + e.message, 'error');
    }
  }

  // New folder button
  document.getElementById('new-folder-btn').addEventListener('click', async () => {
    const name = prompt('Folder name:');
    if (!name) return;
    try {
      await fetch('/api/folders', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name })
      });
      loadSessions();
    } catch (e) {
      console.error('new folder', e);
      setStatus('Error creating folder: ' + e.message, 'error');
    }
  });

  async function switchSession(name) {
    try {
      await fetch('/api/sessions/' + encodeURIComponent(name) + '/switch', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ name })
      });
      chatTitle.value = name;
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
    } catch (e) {
      console.error('loadSettings', e);
    }

    // Check server TTS availability
    ttsAvailable = false;
    try {
      const res = await fetch('/api/tts/status');
      if (res.ok) {
        const data = await res.json();
        ttsAvailable = data.available;
        ttsModelName = data.model_name || '';
        ttsSpeed = data.speed || 1.0;
        ttsPrebufferMS = data.prebuffer_ms || 500;
      }
    } catch (e) {
      console.warn('TTS status check failed:', e);
    }
    updateTTSUI();
  }

  function updateTTSUI() {
    if (ttsStatus) {
      if (ttsAvailable) {
        const name = ttsModelName || 'unknown';
        ttsStatus.textContent = `TTS: ${name} (${ttsSpeed}x)`;
      } else {
        ttsStatus.textContent = 'TTS unavailable (server not compiled with -tags tts)';
      }
    }
    const display = ttsAvailable ? '' : 'none';
    if (ttsBtn) ttsBtn.style.display = display;
    if (ttsAutoBtn) ttsAutoBtn.style.display = display;
    // Also toggle test voice button if it exists
    if (ttsTestBtn) ttsTestBtn.style.display = display;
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
      system_prompt_file: '', system_prompt_template: '',
      auto_loaded: false, provider: ''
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

      if (containerId === 'providers-editor') {
        const loadBtn = document.createElement('button');
        loadBtn.className = 'config-load-btn';
        loadBtn.textContent = 'Load models';
        loadBtn.title = 'Discover models from this provider';
        loadBtn.addEventListener('click', (e) => {
          e.stopPropagation();
          loadModelsFromProvider(name, loadBtn);
        });
        header.appendChild(loadBtn);
      }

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
      ['speed', 1.0], ['safety_delay_ms', 0], ['prebuffer_ms', 500]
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

    // Test Voice button
    const testRow = document.createElement('div');
    testRow.className = 'config-field';
    const testLabel = document.createElement('label');
    testLabel.textContent = 'Test voice';
    testRow.appendChild(testLabel);
    const testBtn = document.createElement('button');
    testBtn.type = 'button';
    testBtn.textContent = 'Test Voice';
    testBtn.style.marginLeft = '8px';
    ttsTestBtn = testBtn;
    testBtn.addEventListener('click', () => {
      speak('This is a test of the text to speech system.');
    });
    if (!ttsAvailable) testBtn.style.display = 'none';
    testRow.appendChild(testBtn);
    container.appendChild(testRow);

    // Overlay if TTS not available
    if (!ttsAvailable) {
      const overlay = document.createElement('div');
      overlay.style.position = 'absolute';
      overlay.style.top = '0';
      overlay.style.left = '0';
      overlay.style.right = '0';
      overlay.style.bottom = '0';
      overlay.style.background = 'rgba(0,0,0,0.5)';
      overlay.style.display = 'flex';
      overlay.style.alignItems = 'center';
      overlay.style.justifyContent = 'center';
      overlay.style.color = '#fff';
      overlay.style.fontSize = '0.9em';
      overlay.style.textAlign = 'center';
      overlay.style.padding = '16px';
      overlay.textContent = 'TTS unavailable. Server must be built with -tags tts.';
      container.style.position = 'relative';
      container.appendChild(overlay);
    }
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
    setStatus('Saving configuration...', 'busy');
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
      setStatus('Configuration saved', 'idle');
      // Reload TTS status in case config changed
      await loadSettings();
    } catch (e) {
      settingsSaveStatus.textContent = 'Error: ' + e.message;
      settingsSaveStatus.className = 'error';
      setStatus('Error saving configuration: ' + e.message, 'error');
    }
  });

  // Config
  async function loadCurrentSessionName() {
    try {
      const res = await fetch('/api/sessions');
      if (!res.ok) return;
      const data = await res.json();
      if (data.current && data.current !== 'mobile' && data.current !== 'New chat') {
        chatTitle.value = data.current;
      }
    } catch (e) {
      console.error('loadCurrentSessionName', e);
    }
  }

  async function loadConfig() {
    try {
      const res = await fetch('/api/config');
      if (!res.ok) return;
      const data = await res.json();
      populateSelect(agentSelect, data.agents || [], data.active_agent);
      populateSelect(providerSelect, data.providers || [], data.current_provider);
      populateSelect(modelSelect, data.models || [], data.current_model || '');
    } catch (e) {
      console.error('loadConfig', e);
    }
  }

  async function loadModelsForProvider(providerName, currentModel) {
    if (!providerName) return;
    try {
      const res = await fetch('/api/providers/' + encodeURIComponent(providerName) + '/models');
      if (!res.ok) return;
      const data = await res.json();
      const models = (data.models || []).map(m => m.id);
      populateSelect(modelSelect, models, currentModel || '');
    } catch (e) {
      console.error('loadModelsForProvider', e);
    }
  }

  async function loadModelsFromProvider(providerName, btn) {
    if (!providerName) return;
    setStatus('Loading models from ' + providerName + '...', 'busy');
    if (btn) btn.disabled = true;
    try {
      const res = await fetch('/api/providers/' + encodeURIComponent(providerName) + '/models', {
        method: 'POST'
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        throw new Error(data.error || 'Failed to load models');
      }
      const data = await res.json();
      setStatus('Loaded ' + (data.discovered || 0) + ' models from ' + providerName, 'idle');
      if (providerSelect.value === providerName) {
        loadModelsForProvider(providerName, modelSelect.value);
      }
    } catch (e) {
      console.error('loadModelsFromProvider', e);
      setStatus('Error loading models: ' + e.message, 'error');
    } finally {
      if (btn) btn.disabled = false;
    }
  }

  let mode = 'agent'; // 'agent' or 'manual'

  function setMode(newMode) {
    mode = newMode;
    if (mode === 'agent') {
      agentControls.style.display = '';
      manualControls.style.display = 'none';
      manualControlsModel.style.display = 'none';
      modeToggle.textContent = 'Agent';
      modeToggle.classList.remove('manual');
    } else {
      agentControls.style.display = 'none';
      manualControls.style.display = '';
      manualControlsModel.style.display = '';
      modeToggle.textContent = 'Manual';
      modeToggle.classList.add('manual');
    }
  }

  modeToggle.addEventListener('click', () => {
    setMode(mode === 'agent' ? 'manual' : 'agent');
    // Reload dropdowns for the new mode
    loadConfig();
    loadMessages();
  });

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
    } catch (e) {
      console.error('switch agent', e);
    }
  });

  providerSelect.addEventListener('change', async () => {
    const providerName = providerSelect.value;
    if (!providerName) return;
    try {
      await fetch('/api/provider/switch', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ provider: providerName })
      });
      loadModelsForProvider(providerName, modelSelect.value);
    } catch (e) {
      console.error('switch provider', e);
    }
  });

  modelSelect.addEventListener('change', async () => {
    try {
      await fetch('/api/model/switch', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ model: modelSelect.value })
      });
    } catch (e) {
      console.error('switch model', e);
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

  // Ring buffer size in source-rate samples (~5 seconds at 22050 Hz)
  const TTS_RING_SIZE = 110250;

  // Initialize AudioContext for TTS playback.
  // We let the browser choose its native sample rate (44100/48000)
  // and resample from source rate in fillOutputBuffer. This avoids
  // the chipmunk effect that occurs when browsers ignore the requested
  // sampleRate and force a mismatch with the hardware rate.
  function initAudioContext() {
    if (ttsCtx) {
      if (ttsProcessor) { ttsProcessor.disconnect(); ttsProcessor = null; }
      ttsCtx.close();
      ttsCtx = null;
    }
    ttsCtx = new AudioContext();
    ttsCtx.resume().catch(function(e) {
      console.warn('[TTS] AudioContext resume failed:', e);
    });
    console.log('[TTS] AudioContext created, sample rate:', ttsCtx.sampleRate);
  }

  // Resample from source rate to AudioContext rate using linear interpolation.
  // srcBuf: Float32Array of source-rate samples
  // srcRate: source sample rate (e.g. 22050)
  // dstRate: destination sample rate (e.g. 44100)
  // srcPos: starting position in srcBuf (fractional, for continuity across calls)
  // dstOut: Float32Array to fill with destination-rate samples
  // Returns the new srcPos after consuming samples.
  function resample(srcBuf, srcRate, dstRate, srcPos, dstOut) {
    if (srcBuf.length === 0) {
      dstOut.fill(0);
      return srcPos;
    }
    const ratio = srcRate / dstRate;
    for (let i = 0; i < dstOut.length; i++) {
      const pos = srcPos + i * ratio;
      const idx = Math.floor(pos);
      const frac = pos - idx;
      if (idx + 1 < srcBuf.length) {
        dstOut[i] = srcBuf[idx] * (1 - frac) + srcBuf[idx + 1] * frac;
      } else if (idx < srcBuf.length) {
        dstOut[i] = srcBuf[idx];
      } else {
        dstOut[i] = 0;
      }
    }
    const consumed = dstOut.length * ratio;
    return srcPos + consumed;
  }

  // Drain samples from the ring buffer, resample to AudioContext rate, and fill output.
  function fillOutputBuffer(output) {
    const srcRate = ttsSrcSampleRate;
    const dstRate = ttsCtx.sampleRate;
    const ratio = srcRate / dstRate;

    if (ratio === 1.0) {
      // No resampling needed — direct copy from ring buffer.
      for (let i = 0; i < output.length; i++) {
        if (ttsRingCount > 0) {
          output[i] = ttsRingBuf[ttsRingRead];
          ttsRingRead = (ttsRingRead + 1) % ttsRingBuf.length;
          ttsRingCount--;
        } else {
          output[i] = 0;
        }
      }
      return;
    }

    // We need to produce output.length destination samples, which requires
    // consuming output.length * ratio source samples from the ring buffer.
    // We'll extract as many source samples as needed into a temporary array,
    // then resample in one pass.
    const srcNeeded = Math.ceil(output.length * ratio) + 2; // +2 for interpolation
    const srcAvailable = new Float32Array(Math.min(srcNeeded, ttsRingCount));
    for (let i = 0; i < srcAvailable.length; i++) {
      srcAvailable[i] = ttsRingBuf[ttsRingRead];
      ttsRingRead = (ttsRingRead + 1) % ttsRingBuf.length;
      ttsRingCount--;
    }

    // Resample
    const frac = ratio;
    for (let i = 0; i < output.length; i++) {
      const srcPos = i * frac;
      const idx = Math.floor(srcPos);
      if (idx + 1 < srcAvailable.length) {
        const f = srcPos - idx;
        output[i] = srcAvailable[idx] * (1 - f) + srcAvailable[idx + 1] * f;
      } else if (idx < srcAvailable.length) {
        output[i] = srcAvailable[idx];
      } else {
        output[i] = 0;
      }
    }
  }

  // Check if enough source samples are buffered to start playback.
  function checkStartPlayback() {
    if (ttsPlaying || !ttsCtx) return;
    const samplesNeeded = Math.ceil(ttsSrcSampleRate * (ttsPrebufferMS / 1000));
    if (ttsRingCount >= samplesNeeded) {
      ttsPlaying = true;
      console.log('[TTS] prebuffer met, starting playback (samples:', ttsRingCount, ')');
    }
  }

  async function speak(text) {
    stopSpeech();
    if (!ttsAvailable) {
      console.warn('TTS not available');
      return;
    }
    if (!text) return;

    ttsAbortCtrl = new AbortController();
    ttsRingBuf = new Float32Array(TTS_RING_SIZE);
    ttsRingWrite = 0;
    ttsRingRead = 0;
    ttsRingCount = 0;
    ttsPlaying = false;
    ttsStreamDone = false;

    console.log('[TTS] starting stream, text length:', text.length);

    try {
      const res = await fetch('/api/tts/stream', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ text }),
        signal: ttsAbortCtrl.signal
      });

      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        console.error('[TTS] stream fetch failed:', data.error || res.status);
        return;
      }

      const sampleRate = parseInt(res.headers.get('X-TTS-Sample-Rate')) || 22050;
      console.log('[TTS] response ok, sample rate:', sampleRate,
        'content-type:', res.headers.get('Content-Type'));
      ttsSrcSampleRate = sampleRate;
      initAudioContext();

      // Create ScriptProcessor for playback
      const bufferSize = 4096;
      ttsProcessor = ttsCtx.createScriptProcessor(bufferSize, 0, 1);
      ttsProcessor.onaudioprocess = function(e) {
        const output = e.outputBuffer.getChannelData(0);
        if (!ttsPlaying) {
          // Not playing yet — still prebuffering
          output.fill(0);
          checkStartPlayback();
          return;
        }
        fillOutputBuffer(output);
        // If stream is done and ring buffer is empty, stop playback
        if (ttsStreamDone && ttsRingCount === 0) {
          console.log('[TTS] playback finished, draining');
          // Schedule disconnect after a short delay to avoid click
          setTimeout(function() {
            if (ttsProcessor) {
              ttsProcessor.disconnect();
              ttsProcessor = null;
            }
          }, 50);
        }
      };
      ttsProcessor.connect(ttsCtx.destination);

      let totalBytes = 0;
      const reader = res.body.getReader();
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        if (value && value.length > 0) {
          totalBytes += value.length;

          // Parse incoming bytes as little-endian float32 PCM samples
          // and write them into the ring buffer.
          const bytes = value;
          const numFloats = Math.floor(bytes.length / 4);
          const dv = new DataView(bytes.buffer, bytes.byteOffset, bytes.byteLength);
          for (let i = 0; i < numFloats; i++) {
            if (ttsRingCount >= ttsRingBuf.length) {
              console.warn('[TTS] ring buffer overflow, dropping samples');
              break;
            }
            ttsRingBuf[ttsRingWrite] = dv.getFloat32(i * 4, true);
            ttsRingWrite = (ttsRingWrite + 1) % ttsRingBuf.length;
            ttsRingCount++;
          }
          checkStartPlayback();
        }
      }

      ttsStreamDone = true;
      console.log('[TTS] stream complete, received', totalBytes, 'bytes, ring count:', ttsRingCount);
    } catch (e) {
      if (e.name !== 'AbortError') {
        console.error('TTS error:', e);
      }
    }
  }

  function stopSpeech() {
    if (ttsAbortCtrl) {
      ttsAbortCtrl.abort();
      ttsAbortCtrl = null;
    }
    if (ttsProcessor) {
      ttsProcessor.disconnect();
      ttsProcessor = null;
    }
    if (ttsCtx) {
      ttsCtx.close();
      ttsCtx = null;
    }
    ttsRingBuf = null;
    ttsRingWrite = 0;
    ttsRingRead = 0;
    ttsRingCount = 0;
    ttsPlaying = false;
    ttsStreamDone = false;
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
    sendBtn.classList.add('hidden');
    stopBtn.classList.remove('hidden');
    appendMessage('user', text);
    messageInput.value = '';
    messageInput.rows = 1;
    setStatus('Sending message to LLM...', 'busy');

    const assistantMsg = appendMessage('assistant', '');
    let fullText = '';
    currentAbortCtrl = new AbortController();

    try {
      const res = await fetch('/api/chat/send', {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ prompt: text }),
        signal: currentAbortCtrl.signal
      });
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        assistantMsg.textContent = 'Error: ' + (data.error || res.statusText);
        setStatus('Error sending message', 'error');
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
      setStatus('Ready', 'idle');
      // Refresh session list and update title so sessions appear in sidebar
      loadSessions();
      loadCurrentSessionName();
      if (ttsAutoEnabled && assistantMsg) {
        const txt = assistantMsg.querySelector('.message-content')?.innerText || '';
        if (txt) speak(txt);
      }
    } catch (e) {
      if (e.name === 'AbortError') {
        assistantMsg.textContent += '\n[stopped]';
        setStatus('Response stopped', 'idle');
      } else {
        assistantMsg.textContent = 'Error: ' + e.message;
        setStatus('Error: ' + e.message, 'error');
      }
    } finally {
      isSending = false;
      sendBtn.classList.remove('hidden');
      stopBtn.classList.add('hidden');
      currentAbortCtrl = null;
    }
  }

  function stopGeneration() {
    stopSpeech();
    if (currentAbortCtrl) {
      currentAbortCtrl.abort();
    }
    if (isSending) {
      setStatus('Stopping...', 'idle');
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

  // TTS button - read the current input text aloud
  ttsBtn.addEventListener('click', () => {
    const text = messageInput.value.trim();
    if (!text) return;
    speak(text);
  });

  // TTS auto-read toggle
  ttsAutoBtn.addEventListener('click', () => {
    ttsAutoEnabled = !ttsAutoEnabled;
    ttsAutoBtn.classList.toggle('active', ttsAutoEnabled);
    ttsAutoBtn.title = ttsAutoEnabled ? 'Auto-read responses: ON' : 'Auto-read responses: OFF';
  });

  sendBtn.addEventListener('click', sendMessage);
  stopBtn.addEventListener('click', stopGeneration);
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

  // Global Escape key stops generation and speech
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') {
      stopGeneration();
    }
  });

  // Chat title rename
  chatTitle.addEventListener('keydown', async (e) => {
    if (e.key === 'Enter') {
      e.preventDefault();
      chatTitle.blur();
    }
  });
  chatTitle.addEventListener('blur', async () => {
    const newName = chatTitle.value.trim();
    if (!newName || newName === 'New chat') return;
    try {
      const currentSessionRes = await fetch('/api/sessions');
      const sessionData = await currentSessionRes.json();
      const currentName = sessionData.current || 'New chat';
      if (currentName === newName) return;
      if (currentName === 'New chat' || currentName === 'mobile' || currentName.startsWith('mobile-')) {
        await fetch('/api/sessions', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ name: newName })
        });
      } else {
        await fetch('/api/sessions/' + encodeURIComponent(currentName) + '/rename', {
          method: 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ new_name: newName })
        });
      }
      chatTitle.value = newName;
      loadSessions();
    } catch (e) {
      console.error('rename chat', e);
      setStatus('Error renaming chat: ' + e.message, 'error');
    }
  });

  // Sidebar
  sidebarToggle.addEventListener('click', () => sidebar.classList.toggle('open'));
  newChatBtn.addEventListener('click', async () => {
    await fetch('/api/chat/clear', { method: 'POST' });
    messagesEl.innerHTML = '';
    chatTitle.value = 'New chat';
  });

  // Speech-to-text via MediaRecorder + backend transcription
  let mediaRecorder = null;
  let recordedChunks = [];

  function stopRecording() {
    if (mediaRecorder && mediaRecorder.state !== 'inactive') {
      try { mediaRecorder.stop(); } catch (e) {}
    }
    mediaRecorder = null;
    sttBtn.classList.remove('recording');
    sttBtn.title = 'Speech to text';
  }

  sttBtn.addEventListener('click', async () => {
    if (mediaRecorder && mediaRecorder.state !== 'inactive') {
      stopRecording();
      return;
    }

    if (!window.isSecureContext) {
      alert('Speech recognition requires a secure context (HTTPS or localhost).');
      return;
    }

    if (!navigator.mediaDevices || !window.MediaRecorder) {
      alert('Your browser does not support audio recording. Please use a modern browser like Chrome, Firefox, or Edge.');
      return;
    }

    let stream;
    try {
      stream = await navigator.mediaDevices.getUserMedia({ audio: true });
    } catch (e) {
      alert('Microphone access denied. Please allow microphone permission in your browser settings.');
      return;
    }

    recordedChunks = [];
    const mimeType = MediaRecorder.isTypeSupported('audio/webm') ? 'audio/webm' :
                     MediaRecorder.isTypeSupported('audio/mp4') ? 'audio/mp4' :
                     MediaRecorder.isTypeSupported('audio/ogg') ? 'audio/ogg' : '';
    if (!mimeType) {
      alert('No supported audio MIME type found for recording.');
      stream.getTracks().forEach(t => t.stop());
      return;
    }

    mediaRecorder = new MediaRecorder(stream, { mimeType });
    mediaRecorder.ondataavailable = (e) => {
      if (e.data.size > 0) recordedChunks.push(e.data);
    };
    mediaRecorder.onstop = async () => {
      stream.getTracks().forEach(t => t.stop());
      sttBtn.classList.remove('recording');
      sttBtn.title = 'Speech to text';
      if (recordedChunks.length === 0) {
        setStatus('Ready', 'idle');
        return;
      }
      setStatus('Transcribing audio...', 'busy');
      const blob = new Blob(recordedChunks, { type: mimeType });
      const formData = new FormData();
      formData.append('audio', blob, 'recording.webm');
      try {
        const res = await fetch('/api/transcribe', {
          method: 'POST',
          body: formData
        });
        if (!res.ok) {
          const data = await res.json().catch(() => ({}));
          throw new Error(data.error || 'Transcription failed');
        }
        const data = await res.json();
        if (data.text) {
          messageInput.value += (messageInput.value ? ' ' : '') + data.text;
        }
        setStatus('Ready', 'idle');
      } catch (e) {
        console.error('transcribe', e);
        setStatus('Transcription failed: ' + e.message, 'error');
        alert('Transcription failed: ' + e.message);
      }
    };

    mediaRecorder.onerror = (e) => {
      console.error('MediaRecorder error:', e);
      setStatus('Recording error: ' + e.message, 'error');
      alert('Recording error: ' + e.message);
      stopRecording();
    };

    sttBtn.classList.add('recording');
    sttBtn.title = 'Stop recording';
    setStatus('Recording audio... click mic to stop', 'recording');
    mediaRecorder.start();
  });

  // Check if already logged in (by trying config endpoint)
  fetch('/api/config').then(r => {
    if (r.ok) showApp();
  }).catch(() => {});
})();
