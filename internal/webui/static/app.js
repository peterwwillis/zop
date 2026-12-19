// app.js — entry point of the web UI. Everything of substance lives in the
// modules that are loaded before this file (classic scripts, one namespace:
// window.Zop, plus the pure helpers in window.ZopLib):
//
//   app-lib.js       ZopLib    pure helpers (markdown, SSE parser, ...)
//   app-core.js      Zop.util  status bar / errors / theme / log modal
//                    Zop.sse   chat send state machine (pure, injected fetch)
//                    Zop.chat  messages, streamed text, header pickers, input
//   app-sessions.js  Zop.sessions  sidebar, folders, rename, new chat
//   app-settings.js  Zop.settings  settings dialog and config editors
//   app-tts.js       Zop.tts       speech playback and controls
//   app-auth.js      Zop.auth      login, password change, app bootstrap
//
// This file only collects the DOM elements once, hands them to each module's
// init() and starts the session check. Keep it wiring only: no behaviour here.
(function () {
  'use strict';

  const Zop = window.Zop;
  const lib = window.ZopLib;

  function byId(id) {
    return document.getElementById(id);
  }

  // Every element the modules touch, collected in one place so no module has
  // to look anything up at load time.
  const dom = {
    // auth
    loginScreen: byId('login-screen'),
    loginForm: byId('login-form'),
    loginError: byId('login-error'),
    loginPass: byId('login-pass'),
    changePasswordForm: byId('change-password-form'),
    changePasswordError: byId('change-password-error'),
    newPass: byId('new-pass'),
    newPassConfirm: byId('new-pass-confirm'),
    logoutBtn: byId('logout-btn'),
    app: byId('app'),
    // chrome
    sidebar: byId('sidebar'),
    sidebarToggle: byId('sidebar-toggle'),
    newChatBtn: byId('new-chat-btn'),
    newFolderBtn: byId('new-folder-btn'),
    folderList: byId('folder-list'),
    themeBtn: byId('theme-btn'),
    settingsBtn: byId('settings-btn'),
    statusBar: byId('status-bar'),
    statusText: byId('status-text'),
    usageText: byId('usage-text'),
    statusIndicator: byId('status-indicator'),
    logModal: byId('log-modal'),
    logModalClose: byId('log-modal-close'),
    logOutput: byId('log-output'),
    // chat
    chatTitle: byId('chat-title'),
    messages: byId('messages'),
    messageInput: byId('message-input'),
    sendBtn: byId('send-btn'),
    stopBtn: byId('stop-btn'),
    modeToggle: byId('mode-toggle'),
    agentControls: byId('agent-controls'),
    manualControls: byId('manual-controls'),
    manualControlsModel: byId('manual-controls-model'),
    agentSelect: byId('agent-select'),
    providerSelect: byId('provider-select'),
    modelSelect: byId('model-select'),
    toolsBtn: byId('tools-btn'),
    toolsDropdown: byId('tools-dropdown'),
    toolsDropdownToggle: byId('tools-dropdown-toggle'),
    sttBtn: byId('stt-btn'),
    ttsBtn: byId('tts-btn'),
    ttsAutoBtn: byId('tts-auto-btn'),
    // settings
    settingsModal: byId('settings-modal'),
    settingsClose: byId('settings-modal').querySelector('.modal-close'),
    settingsSaveBtn: byId('settings-save'),
    settingsSaveStatus: byId('settings-save-status'),
    toolsToggleInSettings: byId('tools-toggle'),
    renderMarkdownToggle: byId('render-markdown-toggle'),
    ttsStatus: byId('tts-status')
  };

  // Modules resolve each other through ctx at call time, so init order only
  // has to satisfy what an init() itself uses.
  const ctx = { lib: lib, dom: dom };
  ctx.util = Zop.util.init(ctx);
  ctx.tts = Zop.tts.init(ctx);
  ctx.chat = Zop.chat.init(ctx);
  ctx.sessions = Zop.sessions.init(ctx);
  ctx.settings = Zop.settings.init(ctx);
  ctx.auth = Zop.auth.init(ctx);

  ctx.auth.checkSession();
})();
