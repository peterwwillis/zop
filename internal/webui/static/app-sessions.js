// app-sessions.js — the session sidebar: the folder/session list, moving a
// session into a folder, deleting, switching, creating a folder, the sidebar
// toggle, "new chat" and renaming the current chat.
//
// Classic script, loaded before app.js; attaches to window.Zop.sessions. No DOM
// lookups at load time: init(ctx) receives the elements and works only through
// them. Under node the file exports the same object (no DOM at import time).
(function (root, factory) {
  'use strict';
  if (typeof module === 'object' && module && module.exports) {
    module.exports = factory();
  } else {
    root.Zop = root.Zop || {};
    root.Zop.sessions = factory();
  }
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  return {
    init(ctx) {
      const dom = ctx.dom;
      const lib = ctx.lib;
      const setStatus = ctx.util.setStatus;
      const apiError = ctx.util.apiError;

      // Sessions
      async function load() {
        try {
          const res = await fetch('/api/sessions');
          if (!res.ok) {
            setStatus('Error loading sessions: ' + await apiError(res), 'error');
            return;
          }
          const data = await res.json();
          renderSessions(data.folders || [], data.current || '');
        } catch (e) {
          console.error('loadSessions', e);
        }
      }

      function renderSessions(folders, current) {
        dom.folderList.innerHTML = '';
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
          dom.folderList.appendChild(folderEl);
        });
      }

      async function moveSessionToFolder(session, folders) {
        const options = folders.map(f => `[${f}]`).join(' ') + ' [none] [new]';
        const choice = prompt('Move "' + session + '" to folder: ' + options);
        if (!choice) return;
        try {
          setStatus('Moving session...', 'busy');
          // Every response is awaited inside the helper, so a refused move lands
          // in this catch block instead of an unhandled rejection (ding-a300b7dd).
          await lib.performSessionMove(session, choice, { fetch: fetch, describeError: apiError });
          setStatus('Ready', 'idle');
          load();
        } catch (e) {
          console.error('move session', e);
          setStatus('Error moving session: ' + e.message, 'error');
        }
      }

      async function deleteSession(name) {
        try {
          const res = await fetch('/api/sessions/' + encodeURIComponent(name), {
            method: 'DELETE'
          });
          if (!res.ok) {
            setStatus('Error deleting session: ' + await apiError(res), 'error');
          }
          load();
          if (dom.chatTitle.value === name) {
            dom.chatTitle.value = 'New chat';
            ctx.chat.clearMessages();
          }
        } catch (e) {
          console.error('delete session', e);
          setStatus('Error deleting session: ' + e.message, 'error');
        }
      }

      async function switchSession(name) {
        // Switching mid-send would move the controller to another session while
        // the current turn is still streaming; the server refuses it too.
        if (ctx.chat.isSending()) {
          setStatus('Wait for the current response', 'idle');
          return;
        }
        try {
          const res = await fetch('/api/sessions/' + encodeURIComponent(name) + '/switch', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ name })
          });
          // A refused switch (e.g. the server rejects it mid-stream) must not look
          // successful: keep the current title and messages and say why.
          if (!res.ok) {
            setStatus('Error switching session: ' + await apiError(res), 'error');
            return;
          }
          dom.chatTitle.value = name;
          ctx.chat.loadMessages();
          ctx.chat.loadUsage();
          load();
        } catch (e) {
          console.error('switchSession', e);
        }
      }

      async function loadCurrentName() {
        try {
          const res = await fetch('/api/sessions');
          if (!res.ok) return;
          const data = await res.json();
          if (data.current && data.current !== 'mobile' && data.current !== 'New chat') {
            dom.chatTitle.value = data.current;
          }
        } catch (e) {
          console.error('loadCurrentSessionName', e);
        }
      }

      // New folder button
      dom.newFolderBtn.addEventListener('click', async () => {
        const name = prompt('Folder name:');
        if (!name) return;
        try {
          setStatus('Creating folder...', 'busy');
          const res = await fetch('/api/folders', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ name })
          });
          if (!res.ok) {
            throw new Error(await apiError(res, 'Failed to create folder'));
          }
          setStatus('Ready', 'idle');
          load();
        } catch (e) {
          console.error('new folder', e);
          setStatus('Error creating folder: ' + e.message, 'error');
        }
      });

      // Chat title rename
      // Serialize renames: overlapping blurs could each fetch a stale current
      // session name and turn one rename into create+create (duplicate entries).
      let renameInFlight = false;
      dom.chatTitle.addEventListener('keydown', async (e) => {
        if (e.key === 'Enter') {
          e.preventDefault();
          dom.chatTitle.blur();
        }
      });
      dom.chatTitle.addEventListener('blur', async () => {
        if (renameInFlight) return;
        const newName = dom.chatTitle.value.trim();
        if (!newName || newName === 'New chat') return;
        renameInFlight = true;
        try {
          const currentSessionRes = await fetch('/api/sessions');
          if (!currentSessionRes.ok) throw new Error('Failed to load sessions (' + currentSessionRes.status + ')');
          const sessionData = await currentSessionRes.json();
          const currentName = sessionData.current || 'New chat';
          if (currentName === newName) return;
          let res;
          if (currentName === 'New chat' || currentName === 'mobile' || currentName.startsWith('mobile-')) {
            res = await fetch('/api/sessions', {
              method: 'POST',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ name: newName })
            });
          } else {
            res = await fetch('/api/sessions/' + encodeURIComponent(currentName) + '/rename', {
              method: 'POST',
              headers: { 'Content-Type': 'application/json' },
              body: JSON.stringify({ new_name: newName })
            });
          }
          if (!res.ok) {
            const data = await res.json().catch(() => ({}));
            throw new Error(data.error || 'Rename failed (' + res.status + ')');
          }
          dom.chatTitle.value = newName;
          load();
        } catch (e) {
          console.error('rename chat', e);
          setStatus('Error renaming chat: ' + e.message, 'error');
        } finally {
          renameInFlight = false;
        }
      });

      // Sidebar
      dom.sidebarToggle.addEventListener('click', () => dom.sidebar.classList.toggle('open'));
      dom.newChatBtn.addEventListener('click', async () => {
        if (ctx.chat.isSending()) {
          setStatus('Wait for the current response', 'idle');
          return;
        }
        await fetch('/api/chat/clear', { method: 'POST' });
        ctx.chat.clearMessages();
        dom.chatTitle.value = 'New chat';
      });

      return {
        load,
        renderSessions,
        moveSessionToFolder,
        deleteSession,
        switchSession,
        loadCurrentName
      };
    }
  };
});
