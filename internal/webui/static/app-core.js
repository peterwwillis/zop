// app-core.js — core of the web UI: shared helpers (Zop.util), the pure chat
// send state machine (Zop.sse) and the chat view (Zop.chat: messages, streamed
// assistant text, header pickers, text input, speech to text).
//
// Classic script, loaded before app.js. It attaches to the single window.Zop
// namespace (app-lib.js keeps window.ZopLib) and, under node, exports the same
// objects so the pure helpers can be unit tested by internal/webui/jstests/
// without a browser.
//
// There are NO DOM lookups at load time: every element arrives through the ctx
// object that init() receives from the entry point (app.js).
(function (root, factory) {
  'use strict';
  if (typeof module === 'object' && module && module.exports) {
    module.exports = factory();
  } else {
    root.Zop = root.Zop || {};
    const mod = factory();
    root.Zop.util = mod.util;
    root.Zop.sse = mod.sse;
    root.Zop.chat = mod.chat;
  }
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  // ── Zop.util — status bar, error text, theme, log modal ────────────────

  // createStatusWriter binds the status bar elements once and returns the
  // setStatus(text, type) function the rest of the UI calls.
  function createStatusWriter(statusTextEl, statusIndicatorEl) {
    return function setStatus(text, type) {
      statusTextEl.textContent = text;
      statusIndicatorEl.className = 'indicator ' + (type || 'idle');
    };
  }

  // apiError extracts a server-provided message from a failed response so
  // backend errors are visible in the UI instead of silently ignored.
  async function apiError(res, fallback) {
    const data = await res.json().catch(() => ({}));
    return data.error || fallback || ('Request failed (' + res.status + ')');
  }

  // nextTheme cycles auto -> dark -> light -> auto (the theme button).
  function nextTheme(current) {
    return current === 'auto' ? 'dark' : current === 'dark' ? 'light' : 'auto';
  }

  // applyTheme sets (or clears, for "auto") the data-theme attribute the CSS
  // keys off. The document is a parameter so this stays testable.
  function applyTheme(doc, theme) {
    if (theme === 'dark') doc.documentElement.setAttribute('data-theme', 'dark');
    else if (theme === 'light') doc.documentElement.setAttribute('data-theme', 'light');
    else doc.documentElement.removeAttribute('data-theme');
  }

  const util = {
    createStatusWriter,
    apiError,
    nextTheme,
    applyTheme,

    // init wires the theme button and the log modal and returns the shared
    // helpers the other modules use.
    init(ctx) {
      const dom = ctx.dom;
      const setStatus = createStatusWriter(dom.statusText, dom.statusIndicator);

      // Theme
      let currentTheme = 'auto';
      function setTheme(theme) {
        currentTheme = theme;
        applyTheme(document, theme);
      }
      setTheme(localStorage.getItem('zop-theme') || 'auto');

      dom.themeBtn.addEventListener('click', () => {
        const next = nextTheme(currentTheme);
        setTheme(next);
        localStorage.setItem('zop-theme', next);
      });

      // Log modal
      let logPollInterval = null;

      async function loadLogs() {
        try {
          const res = await fetch('/api/logs');
          if (!res.ok) return;
          const data = await res.json();
          dom.logOutput.textContent = data.lines || '';
          dom.logOutput.scrollTop = dom.logOutput.scrollHeight;
        } catch (e) {
          console.error('loadLogs', e);
        }
      }

      function openLogModal() {
        dom.logModal.classList.remove('hidden');
        loadLogs();
        if (!logPollInterval) {
          logPollInterval = setInterval(loadLogs, 2000);
        }
      }

      function closeLogModal() {
        dom.logModal.classList.add('hidden');
        if (logPollInterval) {
          clearInterval(logPollInterval);
          logPollInterval = null;
        }
      }

      dom.statusBar.addEventListener('click', openLogModal);
      dom.logModalClose.addEventListener('click', closeLogModal);
      dom.logModal.addEventListener('click', (e) => {
        if (e.target === dom.logModal) closeLogModal();
      });

      return { setStatus, apiError, nextTheme, applyTheme, openLogModal, closeLogModal };
    }
  };

  // ── Zop.sse — chat send state machine (no DOM, injected fetch) ─────────

  // buildChatSendRequest is the POST the chat stream uses. Kept separate so a
  // test can pin the endpoint, headers, body shape and abort signal.
  function buildChatSendRequest(prompt, signal) {
    return {
      url: '/api/chat/send',
      init: {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify({ prompt: prompt }),
        signal: signal
      }
    };
  }

  // streamChatSend performs the send + SSE read loop and reports what
  // happened. It never touches the DOM: fetch, the parser factory and the
  // event sink are injected, so the whole loop (request, chunk handling,
  // abort, stream end) is testable under node.
  //
  // Returns one of:
  //   { status: 'ok', chunks }
  //   { status: 'http-error', error, statusText }  (server refused / refused text)
  //   { status: 'aborted', chunks }                (user hit stop)
  //   { status: 'error', error, chunks }           (network or reader failure)
  async function streamChatSend(opts) {
    const fetchImpl = opts.fetch;
    const createParser = opts.createParser;
    const onEvent = opts.onEvent;
    const request = buildChatSendRequest(opts.prompt, opts.signal);
    let chunks = 0;
    try {
      const res = await fetchImpl(request.url, request.init);
      if (!res.ok) {
        const data = await res.json().catch(() => ({}));
        return { status: 'http-error', error: data.error, statusText: res.statusText };
      }
      const reader = res.body.getReader();
      const decoder = new TextDecoder();
      // SSE events are separated by blank lines; the parser is unit tested in
      // internal/webui/jstests/app-lib.test.mjs. flush() dispatches whatever
      // the stream left buffered.
      const parser = createParser((name, data) => onEvent(name, data));
      while (true) {
        const { done, value } = await reader.read();
        if (done) break;
        chunks++;
        parser.push(decoder.decode(value, { stream: true }));
      }
      parser.flush();
      return { status: 'ok', chunks };
    } catch (e) {
      if (e && e.name === 'AbortError') {
        return { status: 'aborted', chunks };
      }
      return { status: 'error', error: (e && e.message) || String(e), chunks };
    }
  }

  // describeSendResult turns a streamChatSend() result into the UI outcome:
  // the text to put on the assistant message (append or replace), the status
  // bar entry and whether the session list must be refreshed.
  //
  // sseError is true when the stream already delivered an `error` event, in
  // which case the server's message is on screen and the catch path must stay
  // silent (no second [Error: ...] notice, no status overwrite).
  function describeSendResult(result, sseError) {
    if (!result || result.status === 'ok') {
      return { action: 'none', text: '', status: 'Ready', statusType: 'idle', reloadSessions: true };
    }
    if (result.status === 'aborted') {
      return { action: 'append', text: '\n[stopped]', status: 'Response stopped', statusType: 'idle', reloadSessions: false };
    }
    if (result.status === 'http-error') {
      // The refused send replaced the bubble earlier, so the error text must
      // replace it too (never append to a stale partial answer).
      return {
        action: 'replace',
        text: 'Error: ' + (result.error || result.statusText),
        status: 'Error sending message',
        statusType: 'error',
        reloadSessions: false
      };
    }
    if (sseError) {
      return { action: 'none', text: '', status: null, statusType: null, reloadSessions: false };
    }
    return {
      action: 'append',
      text: '\n[Error: ' + result.error + ']',
      status: 'Error: ' + result.error,
      statusType: 'error',
      reloadSessions: false
    };
  }

  const sse = { buildChatSendRequest, streamChatSend, describeSendResult };

  // ── Zop.chat — messages, streamed text, header pickers, input ──────────

  const chat = {
    init(ctx) {
      const dom = ctx.dom;
      const lib = ctx.lib;
      const setStatus = ctx.util.setStatus;

      let isSending = false;
      let currentAbortCtrl = null;
      let mode = 'agent'; // 'agent' or 'manual'

      // Models known to the manual mode pickers: the configured model names
      // from GET /api/config plus the detected model ids last fetched for each
      // provider from GET /api/providers/<name>/models. The cache lets a
      // config reload keep the detected options visible until the refresh
      // request answers (ding-23c8adc9).
      let configuredModels = [];
      const detectedByProvider = {};

      // Markdown rendering (optional, off switch in Settings → Tools)

      function renderMarkdownEnabled() {
        return localStorage.getItem('zop-render-markdown') !== '0';
      }

      function setRenderMarkdownEnabled(on) {
        localStorage.setItem('zop-render-markdown', on ? '1' : '0');
        // Re-render any already-displayed assistant messages from raw text.
        document.querySelectorAll('#messages .message.assistant').forEach(el => {
          if (typeof el._fullText !== 'string') return;
          const content = el.querySelector('.message-content');
          if (content) content.innerHTML = formatAssistantText(el._fullText);
        });
      }

      function formatAssistantText(text) {
        return lib.formatAssistantText(text, renderMarkdownEnabled());
      }

      // Messages
      async function loadMessages() {
        try {
          const res = await fetch('/api/chat/messages');
          if (!res.ok) return;
          const data = await res.json();
          dom.messages.innerHTML = '';
          // Only real conversation turns are user-facing: the backend filters too,
          // this is belt-and-braces against system/tool roles being rendered.
          (data.messages || [])
            .filter(m => m.role === 'user' || m.role === 'assistant')
            .forEach(m => appendMessage(m.role, m.content));
        } catch (e) {
          console.error('loadMessages', e);
        }
      }

      function clearMessages() {
        dom.messages.innerHTML = '';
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
            ctx.tts.speak(txt);
          });
          actions.appendChild(ttsBtnEl);
          div.appendChild(actions);
        } else {
          div.textContent = text;
        }
        dom.messages.appendChild(div);
        dom.messages.scrollTop = dom.messages.scrollHeight;
        return div;
      }

      function appendToAssistant(el, text) {
        const content = el.querySelector('.message-content');
        if (content) {
          content.innerHTML = formatAssistantText((el._fullText || '') + text);
          el._fullText = (el._fullText || '') + text;
        } else {
          el.textContent += text;
        }
        dom.messages.scrollTop = dom.messages.scrollHeight;
      }

      function setUsage(u) {
        if (!dom.usageText) return;
        const text = u ? lib.formatUsage(u.input, u.output) : '';
        dom.usageText.textContent = text;
      }

      async function loadUsage() {
        try {
          const res = await fetch('/api/usage');
          if (!res.ok) return;
          setUsage(await res.json());
        } catch (e) {
          console.error('loadUsage', e);
        }
      }

      function processSSEEvent(event, data, el) {
        if (event === 'usage') {
          try { setUsage(JSON.parse(data)); } catch (e) { /* ignore malformed */ }
          return;
        }
        if (event === 'status') {
          // Transient progress (e.g. a tool round). Shown in the status bar only:
          // never appended to the assistant text, never read aloud by auto-TTS.
          if (data) setStatus(data === 'tool round' ? 'Using tools\u2026' : data, 'busy');
          return;
        }
        if (event === 'error') {
          el._sseError = true;
          appendToAssistant(el, '\n[Error: ' + data + ']');
          setStatus('Error: ' + data, 'error');
          return;
        }
        if (event === 'done' && data === '') return;
        if (!data) return;
        if (!el._fullText) el._fullText = '';
        el._fullText += data;
        const content = el.querySelector('.message-content');
        if (content) {
          content.innerHTML = formatAssistantText(el._fullText);
        } else {
          el.innerHTML = formatAssistantText(el._fullText);
        }
        dom.messages.scrollTop = dom.messages.scrollHeight;
      }

      // Send message with SSE
      async function sendMessage() {
        const text = dom.messageInput.value.trim();
        if (!text || isSending) return;
        isSending = true;
        dom.sendBtn.classList.add('hidden');
        dom.stopBtn.classList.remove('hidden');
        appendMessage('user', text);
        dom.messageInput.value = '';
        dom.messageInput.rows = 1;
        setStatus('Sending message to LLM...', 'busy');

        const assistantMsg = appendMessage('assistant', '');
        currentAbortCtrl = new AbortController();

        try {
          const result = await sse.streamChatSend({
            fetch: fetch,
            prompt: text,
            signal: currentAbortCtrl.signal,
            createParser: lib.createSSEParser,
            onEvent: (name, data) => processSSEEvent(name, data, assistantMsg)
          });
          const outcome = sse.describeSendResult(result, !!assistantMsg._sseError);
          if (outcome.action === 'replace') {
            assistantMsg.textContent = outcome.text;
          } else if (outcome.action === 'append') {
            // Keep already-streamed text; only append the notice.
            appendToAssistant(assistantMsg, outcome.text);
          }
          if (outcome.status) setStatus(outcome.status, outcome.statusType);
          if (outcome.reloadSessions) {
            // Refresh session list and update title so sessions appear in sidebar
            ctx.sessions.load();
            ctx.sessions.loadCurrentName();
            if (ctx.tts.isAutoEnabled() && assistantMsg) {
              const txt = assistantMsg.querySelector('.message-content')?.innerText || '';
              if (txt) ctx.tts.speak(txt);
            }
          }
        } finally {
          isSending = false;
          dom.sendBtn.classList.remove('hidden');
          dom.stopBtn.classList.add('hidden');
          currentAbortCtrl = null;
        }
      }

      function stopGeneration() {
        ctx.tts.stopSpeech();
        if (currentAbortCtrl) {
          currentAbortCtrl.abort();
        }
        if (isSending) {
          setStatus('Stopping...', 'idle');
        }
      }

      // Chat header: agent/manual mode and the provider/model pickers

      // manualModelItems merges the configured models with the detected models
      // cached for the provider and keeps the current selection when valid.
      function manualModelItems(providerName, current) {
        return lib.manualModelOptions(
          configuredModels,
          providerName ? detectedByProvider[providerName] : [],
          current
        );
      }

      async function setMode(newMode) {
        mode = newMode;
        if (mode === 'agent') {
          dom.agentControls.style.display = '';
          dom.manualControls.style.display = 'none';
          dom.manualControlsModel.style.display = 'none';
          dom.modeToggle.textContent = 'Agent';
          dom.modeToggle.classList.remove('manual');
        } else {
          dom.agentControls.style.display = 'none';
          dom.manualControls.style.display = '';
          dom.manualControlsModel.style.display = '';
          dom.modeToggle.textContent = 'Manual';
          dom.modeToggle.classList.add('manual');
          // Fill the model dropdown for the current provider right away; do
          // not wait for the user to pick the provider again (ding-23c8adc9).
          await loadModelsForProvider(dom.providerSelect.value, dom.modelSelect.value);
        }
      }

      dom.modeToggle.addEventListener('click', async () => {
        if (isSending) {
          setStatus('Wait for the current response', 'idle');
          return;
        }
        await setMode(mode === 'agent' ? 'manual' : 'agent');
        // Reload dropdowns for the new mode
        loadConfig();
        loadMessages();
      });

      async function loadConfig() {
        try {
          const res = await fetch('/api/config');
          if (!res.ok) {
            setStatus('Error loading config: ' + await util.apiError(res), 'error');
            return;
          }
          const data = await res.json();
          const state = lib.configSelectorState(data);
          configuredModels = state.models.items;
          lib.populateSelect(dom.agentSelect, state.agents.items, state.agents.selected);
          lib.populateSelect(dom.providerSelect, state.providers.items, state.providers.selected);
          const providerName = state.providers.selected || dom.providerSelect.value;
          const model = state.models.selected;
          lib.populateSelect(dom.modelSelect, manualModelItems(providerName, model), model);
          // In manual mode the detected models for the selected provider must
          // be present too; fetch them when this provider has nothing cached.
          if (mode === 'manual' && providerName && !detectedByProvider[providerName]) {
            loadModelsForProvider(providerName, dom.modelSelect.value);
          }
        } catch (e) {
          console.error('loadConfig', e);
        }
      }

      async function loadModelsForProvider(providerName, currentModel) {
        if (!providerName) return;
        const current = currentModel === undefined || currentModel === null
          ? dom.modelSelect.value : currentModel;
        try {
          const res = await fetch('/api/providers/' + encodeURIComponent(providerName) + '/models');
          if (!res.ok) {
            setStatus('Error loading models: ' + await util.apiError(res), 'error');
            if (dom.providerSelect.value === providerName) {
              lib.populateSelect(dom.modelSelect, manualModelItems(providerName, current), current);
            }
            return;
          }
          const data = await res.json();
          detectedByProvider[providerName] = lib.detectedModelIds(data.models || []);
          // A slower answer for a provider the user already left must not
          // overwrite the dropdown of the newly selected provider.
          if (dom.providerSelect.value && dom.providerSelect.value !== providerName) return;
          lib.populateSelect(dom.modelSelect, manualModelItems(providerName, current), current);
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
          const models = data.models || [];
          setStatus('Loaded ' + (data.discovered || 0) + ' models from ' + providerName, 'idle');
          detectedByProvider[providerName] = lib.detectedModelIds(models);
          if (dom.providerSelect.value === providerName) {
            const current = dom.modelSelect.value;
            lib.populateSelect(dom.modelSelect, manualModelItems(providerName, current), current);
          }
          return models;
        } catch (e) {
          console.error('loadModelsFromProvider', e);
          setStatus('Error loading models: ' + e.message, 'error');
          return null;
        } finally {
          if (btn) btn.disabled = false;
        }
      }

      dom.agentSelect.addEventListener('change', async () => {
        if (isSending) {
          setStatus('Wait for the current response', 'idle');
          // Snap the dropdown back to the agent the server is still using.
          loadConfig();
          return;
        }
        try {
          await fetch('/api/agent/switch', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ agent: dom.agentSelect.value })
          });
          loadConfig();
          loadMessages();
        } catch (e) {
          console.error('switch agent', e);
        }
      });

      dom.providerSelect.addEventListener('change', async () => {
        const providerName = dom.providerSelect.value;
        if (!providerName) return;
        try {
          await fetch('/api/provider/switch', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ provider: providerName })
          });
          await loadModelsForProvider(providerName, dom.modelSelect.value);
        } catch (e) {
          console.error('switch provider', e);
        }
      });

      dom.modelSelect.addEventListener('change', async () => {
        try {
          await fetch('/api/model/switch', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ model: dom.modelSelect.value })
          });
        } catch (e) {
          console.error('switch model', e);
        }
      });

      // Input area
      dom.sendBtn.addEventListener('click', sendMessage);
      dom.stopBtn.addEventListener('click', stopGeneration);
      dom.messageInput.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' && !e.shiftKey) {
          e.preventDefault();
          sendMessage();
        }
      });
      dom.messageInput.addEventListener('input', () => {
        dom.messageInput.rows = 1;
        const rows = Math.min(5, Math.ceil(dom.messageInput.scrollHeight / 24));
        dom.messageInput.rows = rows;
      });

      // Global Escape key stops generation and speech
      document.addEventListener('keydown', (e) => {
        if (e.key === 'Escape') {
          stopGeneration();
        }
      });

      // Speech-to-text via MediaRecorder + backend transcription
      let mediaRecorder = null;
      let recordedChunks = [];

      function stopRecording() {
        if (mediaRecorder && mediaRecorder.state !== 'inactive') {
          try { mediaRecorder.stop(); } catch (e) {}
        }
        mediaRecorder = null;
        dom.sttBtn.classList.remove('recording');
        dom.sttBtn.title = 'Speech to text';
      }

      dom.sttBtn.addEventListener('click', async () => {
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
          dom.sttBtn.classList.remove('recording');
          dom.sttBtn.title = 'Speech to text';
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
              dom.messageInput.value += (dom.messageInput.value ? ' ' : '') + data.text;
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

        dom.sttBtn.classList.add('recording');
        dom.sttBtn.title = 'Stop recording';
        setStatus('Recording audio... click mic to stop', 'recording');
        mediaRecorder.start();
      });

      return {
        loadMessages,
        loadUsage,
        clearMessages,
        appendMessage,
        setMode,
        loadConfig,
        loadModelsForProvider,
        loadModelsFromProvider,
        sendMessage,
        stopGeneration,
        isSending: () => isSending,
        renderMarkdownEnabled,
        setRenderMarkdownEnabled
      };
    }
  };

  return { util, sse, chat };
});
