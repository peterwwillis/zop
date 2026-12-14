// app-auth.js — login, the forced first-login password change, logout, the
// "show the app" bootstrap (initial parallel loads) and the session check that
// decides whether the login screen or the app is shown.
//
// Classic script, loaded before app.js; attaches to window.Zop.auth. No DOM
// lookups at load time: init(ctx) receives the elements. Under node the file
// exports the same object (no DOM at import time).
(function (root, factory) {
  'use strict';
  if (typeof module === 'object' && module && module.exports) {
    module.exports = factory();
  } else {
    root.Zop = root.Zop || {};
    root.Zop.auth = factory();
  }
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  return {
    init(ctx) {
      const dom = ctx.dom;

      let pendingLogin = null; // {username, password} awaiting forced password change

      function showApp() {
        dom.loginScreen.classList.add('hidden');
        dom.app.classList.remove('hidden');
        ctx.chat.setMode('agent');
        // Initial data loads run in parallel; body[data-app-ready] flips once all
        // of them settle so tests (and slow links) can await a deterministic
        // "fully rendered" point instead of sleeping.
        Promise.allSettled([
          ctx.chat.loadConfig(),
          ctx.chat.loadMessages(),
          ctx.sessions.load(),
          ctx.sessions.loadCurrentName(),
          ctx.settings.loadSettings()
        ]).then(() => { document.body.dataset.appReady = 'true'; });
      }

      // Login
      dom.loginForm.addEventListener('submit', async (e) => {
        e.preventDefault();
        dom.loginError.textContent = '';
        const username = dom.loginUser.value;
        const password = dom.loginPass.value;
        try {
          const res = await fetch('/api/login', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ username, password })
          });
          const data = await res.json().catch(() => ({}));
          if (!res.ok) {
            throw new Error(data.error || 'Login failed');
          }
          if (data.must_change_password) {
            // Keep the credentials for the change-password call; the server
            // blocks all other API endpoints until the password is updated.
            pendingLogin = { username, password };
            dom.loginForm.classList.add('hidden');
            dom.changePasswordForm.classList.remove('hidden');
            return;
          }
          showApp();
        } catch (err) {
          dom.loginError.textContent = err.message;
        }
      });

      // Forced first-login password change
      dom.changePasswordForm.addEventListener('submit', async (e) => {
        e.preventDefault();
        dom.changePasswordError.textContent = '';
        const newPass = dom.newPass.value;
        const confirmPass = dom.newPassConfirm.value;
        if (newPass !== confirmPass) {
          dom.changePasswordError.textContent = 'Passwords do not match';
          return;
        }
        try {
          const res = await fetch('/api/password', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ current_password: pendingLogin.password, new_password: newPass })
          });
          const data = await res.json().catch(() => ({}));
          if (!res.ok) throw new Error(data.error || 'Failed to update password');
          showApp();
        } catch (err) {
          dom.changePasswordError.textContent = err.message;
        }
      });

      // Logout
      dom.logoutBtn.addEventListener('click', async () => {
        await fetch('/api/logout', { method: 'POST' });
        location.reload();
      });

      // Check if already logged in. /api/auth/check only validates the session
      // cookie; /api/config would first build a full per-user controller
      // (provider ListModels, MCP connects, TTS model load), hiding the app for
      // many seconds after a reload.
      function checkSession() {
        fetch('/api/auth/check').then(r => r.ok ? r.json() : null).then(data => {
          if (data && data.authenticated && !data.must_change_password) showApp();
        }).catch(() => {});
      }

      return { showApp, checkSession };
    }
  };
});
