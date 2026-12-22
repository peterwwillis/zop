// app-settings.js — the settings dialog and the config editors it hosts:
// tools toggle, markdown toggle, the tab strip, and the agents / providers /
// models / templates / TTS / MCP / tool-policy editors with their save path.
//
// Classic script, loaded before app.js; attaches to window.Zop.settings. No DOM
// lookups at load time: init(ctx) receives the elements. Under node the file
// exports the same object (no DOM at import time).
(function (root, factory) {
  'use strict';
  if (typeof module === 'object' && module && module.exports) {
    module.exports = factory();
  } else {
    root.Zop = root.Zop || {};
    root.Zop.settings = factory();
  }
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  return {
    init(ctx) {
      const dom = ctx.dom;
      const lib = ctx.lib;
      const escapeHtml = lib.escapeHtml;
      const setStatus = ctx.util.setStatus;
      const apiError = ctx.util.apiError;

      let currentSettings = {};
      let fullConfig = {};
      // providerModels maps provider name -> detected model list returned by
      // /api/config/full (provider_models) and by Load models.
      let providerModels = {};

      // Settings
      async function loadSettings() {
        try {
          const res = await fetch('/api/settings');
          if (!res.ok) {
            setStatus('Error loading settings: ' + await apiError(res), 'error');
            return;
          }
          currentSettings = await res.json();
          const enabled = !!currentSettings.tools_enabled;
          dom.toolsDropdownToggle.checked = enabled;
          if (dom.toolsToggleInSettings) dom.toolsToggleInSettings.checked = enabled;
        } catch (e) {
          console.error('loadSettings', e);
        }

        // Check server TTS availability and repaint the TTS controls.
        await ctx.tts.refreshStatus();
      }

      async function setToolsEnabled(enabled) {
        try {
          const res = await fetch('/api/tools/toggle', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ enabled })
          });
          if (!res.ok) {
            // The checkbox already shows the new state, so a silent return would
            // claim tools were toggled when the server refused. Put it back.
            setStatus('Error updating tools: ' + await apiError(res), 'error');
            dom.toolsDropdownToggle.checked = !enabled;
            if (dom.toolsToggleInSettings) dom.toolsToggleInSettings.checked = !enabled;
            return;
          }
          const data = await res.json();
          currentSettings.tools_enabled = data.tools_enabled;
          dom.toolsDropdownToggle.checked = !!data.tools_enabled;
          if (dom.toolsToggleInSettings) dom.toolsToggleInSettings.checked = !!data.tools_enabled;
          // Keep the settings editor's "Disable tools globally" checkbox in step:
          // saving the config form posts that checkbox, so a stale value would
          // write the previous setting back and undo the toggle.
          const disableCb = document.getElementById('disable-tools-config');
          if (disableCb) disableCb.checked = !data.tools_enabled;
        } catch (e) {
          console.error('setToolsEnabled', e);
          setStatus('Error updating tools: ' + e.message, 'error');
        }
      }

      dom.toolsDropdownToggle.addEventListener('change', () => setToolsEnabled(dom.toolsDropdownToggle.checked));
      if (dom.toolsToggleInSettings) {
        dom.toolsToggleInSettings.addEventListener('change', () => setToolsEnabled(dom.toolsToggleInSettings.checked));
      }

      // Markdown rendering toggle (persisted per browser)
      if (dom.renderMarkdownToggle) {
        dom.renderMarkdownToggle.checked = ctx.chat.renderMarkdownEnabled();
        dom.renderMarkdownToggle.addEventListener('change', () => {
          ctx.chat.setRenderMarkdownEnabled(dom.renderMarkdownToggle.checked);
        });
      }

      dom.toolsBtn.addEventListener('click', (e) => {
        e.stopPropagation();
        dom.toolsDropdown.classList.toggle('hidden');
      });
      document.addEventListener('click', (e) => {
        if (!dom.toolsDropdown.contains(e.target) && e.target !== dom.toolsBtn) {
          dom.toolsDropdown.classList.add('hidden');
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

      dom.settingsBtn.addEventListener('click', async () => {
        dom.settingsModal.classList.remove('hidden');
        await loadFullConfig();
      });
      dom.settingsClose.addEventListener('click', () => dom.settingsModal.classList.add('hidden'));
      dom.settingsModal.addEventListener('click', (e) => {
        if (e.target === dom.settingsModal) dom.settingsModal.classList.add('hidden');
      });

      // Full config editor
      async function loadFullConfig() {
        try {
          const res = await fetch('/api/config/full');
          if (!res.ok) {
            dom.settingsSaveStatus.textContent = 'Error loading config: ' + await apiError(res);
            dom.settingsSaveStatus.className = 'error';
            return;
          }
          fullConfig = await res.json();
          providerModels = fullConfig.provider_models || {};
          renderConfigEditors();
        } catch (e) {
          console.error('loadFullConfig', e);
          dom.settingsSaveStatus.textContent = 'Error loading config: ' + e.message;
          dom.settingsSaveStatus.className = 'error';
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
        renderMapEditor('models-editor', fullConfig.models || {}, modelDefaults());
        renderModelsAll();
        renderMapEditor('templates-editor', fullConfig.templates || {}, {
          system_prompt: '', system_prompt_file: '', prompt: '', prompt_file: '', aliases: []
        });
        renderTTSEditor();
        renderMCPEditor();
        renderToolPolicyEditor();
      }

      function modelDefaults() {
        return {
          model_id: '', match_mode: 'glob', max_tokens: 4096, temperature: 1.0,
          top_p: 1.0, top_k: 0, repeat_penalty: 0, system_prompt: '',
          system_prompt_file: '', system_prompt_template: '',
          auto_loaded: false, provider: ''
        };
      }

      // renderModelsAll paints the combined Models view: every manually
      // configured [models.*] entry and every detected model from the
      // provider_models store, with provider mapping and metadata. Manual
      // entries remain editable in #models-editor below; detected entries get
      // an Add to config button so they can be used without copying ids.
      function renderModelsAll() {
        const container = document.getElementById('models-all');
        if (!container) return;
        const entries = lib.mergeModelList(
          fullConfig.models || {},
          providerModels,
          fullConfig.providers || {}
        );
        container.innerHTML = '';

        const label = document.createElement('div');
        label.className = 'models-all-label';
        label.textContent = 'All models (' + entries.length + ')';
        container.appendChild(label);
        if (!entries.length) return;

        const list = document.createElement('div');
        list.className = 'models-all-list';
        entries.forEach(entry => {
          const row = document.createElement('div');
          row.className = 'model-list-entry';
          row.dataset.source = entry.source;
          row.dataset.model = entry.model_id;
          row.dataset.providers = (entry.providers || []).join(',');

          const head = document.createElement('div');
          head.className = 'model-entry-head';
          const id = document.createElement('span');
          id.className = 'model-id';
          id.textContent = entry.model_id;
          const source = document.createElement('span');
          source.className = 'model-source';
          source.textContent = entry.source === 'detected' ? 'Detected' : 'Manual';
          head.appendChild(id);
          head.appendChild(source);
          row.appendChild(head);

          if (entry.source === 'manual' && entry.name && entry.name !== entry.model_id) {
            const configName = document.createElement('div');
            configName.className = 'model-meta';
            configName.textContent = 'config: ' + entry.name;
            row.appendChild(configName);
          }

          const providers = document.createElement('div');
          providers.className = 'model-providers';
          providers.textContent = 'provider: ' + ((entry.providers || []).join(', ') || '(none)');
          row.appendChild(providers);

          const metaText = lib.modelMetadataSummary(entry);
          if (metaText) {
            const meta = document.createElement('div');
            meta.className = 'model-meta';
            meta.textContent = metaText;
            row.appendChild(meta);
          }

          if (entry.source === 'detected') {
            const addBtn = document.createElement('button');
            addBtn.type = 'button';
            addBtn.className = 'config-add-btn add-detected-model-btn';
            addBtn.textContent = 'Add to config';
            addBtn.addEventListener('click', () => addDetectedModelToConfig(entry));
            row.appendChild(addBtn);
          }
          list.appendChild(row);
        });
        container.appendChild(list);
      }

      function addDetectedModelToConfig(entry) {
        const models = fullConfig.models = fullConfig.models || {};
        let key = entry.model_id;
        let suffix = 2;
        while (Object.prototype.hasOwnProperty.call(models, key)) {
          key = entry.model_id + '_' + suffix;
          suffix++;
        }
        const fields = modelDefaults();
        fields.model_id = entry.model_id;
        fields.provider = entry.provider || '';
        if (entry.max_tokens) fields.max_tokens = entry.max_tokens;
        if (entry.temperature) fields.temperature = entry.temperature;
        models[key] = fields;
        renderMapEditor('models-editor', models, modelDefaults());
        renderModelsAll();
      }

      function paintDetectedModels(el, models) {
        if (!el) return;
        const html = lib.renderDetectedModels(models);
        el.innerHTML = html;
        el.style.display = html ? '' : 'none';
      }

      function labelProviderSelect(select) {
        Array.prototype.forEach.call(select.options || [], opt => {
          if (opt.value === '') opt.textContent = '(none)';
        });
      }

      function fillProviderSelect(select, current) {
        const value = current === null || current === undefined ? '' : String(current);
        lib.populateSelect(select, lib.providerOptions(fullConfig.providers, value), value);
        labelProviderSelect(select);
      }

      // fillModelSelect lists the models known for the agent's provider: the
      // configured [models] entries plus the detected provider_models. The
      // empty option is labelled so an agent with no known models still shows
      // a usable placeholder instead of an empty select.
      function fillModelSelect(select, provider, current) {
        const value = current === null || current === undefined ? '' : String(current);
        const items = lib.modelOptions(fullConfig.models || {}, providerModels, provider, value);
        lib.populateSelect(select, items, value);
        const emptyLabel = items.length === 1 ? '(no models known)' : '(none)';
        Array.prototype.forEach.call(select.options || [], opt => {
          if (opt.value === '') opt.textContent = emptyLabel;
        });
      }

      // Refresh agent model dropdowns in place when the models known for a
      // provider change (Load models), keeping each agent's own provider.
      function refreshAgentModelSelects(provider) {
        const container = document.getElementById('agents-editor');
        if (!container) return;
        container.querySelectorAll('select[data-field="provider"]').forEach(provSelect => {
          if (provider !== undefined && provSelect.value !== provider) return;
          const body = provSelect.closest && provSelect.closest('.config-section-body');
          const modelSelect = body && body.querySelector('select[data-field="model"]');
          if (modelSelect) fillModelSelect(modelSelect, provSelect.value, modelSelect.value);
        });
      }

      // Refresh agent provider dropdowns in place when a provider is added or
      // deleted in the Providers panel. Re-rendering the agents editor would
      // discard unsaved edits in its open inputs.
      function refreshAgentProviderSelects() {
        const container = document.getElementById('agents-editor');
        if (!container) return;
        container.querySelectorAll('select[data-field="provider"]').forEach(select => {
          fillProviderSelect(select, select.value);
        });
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
            if (containerId === 'providers-editor') refreshAgentProviderSelects();
            if (containerId === 'models-editor') renderModelsAll();
          }
        });
        container.appendChild(addBtn);

        Object.entries(data).forEach(([name, fields]) => {
          const section = document.createElement('div');
          section.className = 'config-section';

          const header = document.createElement('div');
          header.className = 'config-section-header';
          header.innerHTML = `<span>${escapeHtml(name)}</span>`;

          let detectedEl = null;
          if (containerId === 'providers-editor') {
            const loadBtn = document.createElement('button');
            loadBtn.className = 'config-load-btn';
            loadBtn.textContent = 'Load models';
            loadBtn.title = 'Discover models from this provider';
            loadBtn.addEventListener('click', async (e) => {
              e.stopPropagation();
              const models = await ctx.chat.loadModelsFromProvider(name, loadBtn);
              if (Array.isArray(models)) {
                providerModels[name] = models;
                paintDetectedModels(detectedEl, models);
                refreshAgentModelSelects(name);
                renderModelsAll();
              }
            });
            header.appendChild(loadBtn);

            // Detected models sit outside the collapsible body so they are
            // visible immediately after Load models without expanding the
            // provider section.
            detectedEl = document.createElement('div');
            detectedEl.className = 'provider-detected-models';
            detectedEl.dataset.provider = name;
            paintDetectedModels(detectedEl, providerModels[name]);
          }

          const delBtn = document.createElement('button');
          delBtn.className = 'config-delete-btn';
          delBtn.textContent = 'Delete';
          delBtn.addEventListener('click', (e) => {
            e.stopPropagation();
            if (confirm(`Delete "${name}"?`)) {
              delete data[name];
              renderMapEditor(containerId, data, defaults);
              if (containerId === 'providers-editor') refreshAgentProviderSelects();
              if (containerId === 'models-editor') renderModelsAll();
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
            if (containerId === 'agents-editor' && field === 'provider') {
              input = document.createElement('select');
              input.dataset.field = field;
              fillProviderSelect(input, val);
              // Changing the provider must refresh the model options in the
              // same agent section (the model select is added after this one).
              input.addEventListener('change', () => {
                const bodyEl = input.closest && input.closest('.config-section-body');
                const modelSelect = bodyEl && bodyEl.querySelector('select[data-field="model"]');
                if (modelSelect) fillModelSelect(modelSelect, input.value, modelSelect.value);
              });
            } else if (containerId === 'agents-editor' && field === 'model') {
              input = document.createElement('select');
              input.dataset.field = field;
              fillModelSelect(input, fields.provider, val);
            } else if (typeof defaultVal === 'boolean') {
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
          if (detectedEl) section.appendChild(detectedEl);
          section.appendChild(body);
          container.appendChild(section);
        });
      }

      function renderTTSEditor() {
        const container = document.getElementById('tts-editor');
        if (!container) return;
        const ttsAvailable = ctx.tts.isAvailable();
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
        ctx.tts.setTestButton(testBtn);
        testBtn.addEventListener('click', () => {
          ctx.tts.speak('This is a test of the text to speech system.');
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
        // provider_models is derived server data for display only; sending it
        // back would write a bogus [provider_models] section to config.toml.
        delete result.provider_models;

        // Collect map editors. Section -> editor container id (note: the MCP
        // container is "mcp-editor", not a mechanical transform of the section
        // name; a bad lookup here would silently skip a whole section on save).
        const sectionEditors = {
          agents: 'agents-editor',
          providers: 'providers-editor',
          models: 'models-editor',
          templates: 'templates-editor',
          mcp_servers: 'mcp-editor'
        };
        Object.keys(sectionEditors).forEach(section => {
          const container = document.getElementById(sectionEditors[section]);
          if (!container) return;
          result[section] = {};
          container.querySelectorAll('.config-section-body').forEach(body => {
            const name = body.dataset.name;
            if (!name) return;
            // Start from the existing entry so fields the editor does not render
            // (agent stream/tool_policy, model provider tags, etc.) survive a
            // save instead of being erased from config.toml (M19).
            const fields = JSON.parse(JSON.stringify((fullConfig[section] || {})[name] || {}));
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

        // Tool-policy allow-list edits: read the rendered inputs back into the
        // policy entries (M19).
        const tpContainer = document.getElementById('toolpolicy-editor');
        if (tpContainer && Array.isArray((result.tool_policy || {}).allow_list)) {
          tpContainer.querySelectorAll('input[data-entry][data-list="allow"][data-field]').forEach(input => {
            const idx = parseInt(input.dataset.entry, 10);
            const entry = result.tool_policy.allow_list[idx];
            if (!entry) return;
            entry[input.dataset.field] = input.value.trim();
          });
        }

        return result;
      }

      dom.settingsSaveBtn.addEventListener('click', async () => {
        dom.settingsSaveStatus.textContent = '';
        dom.settingsSaveStatus.className = '';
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
          dom.settingsSaveStatus.textContent = 'Saved successfully';
          dom.settingsSaveStatus.className = 'success';
          setStatus('Configuration saved', 'idle');
          // Refresh the header agent/provider/model selectors from the saved
          // config, and reload TTS status in case config changed. Both run
          // even if the other fails: a saved config must never leave the
          // header selectors showing the old list.
          await Promise.allSettled([ctx.chat.loadConfig(), loadSettings()]);
        } catch (e) {
          dom.settingsSaveStatus.textContent = 'Error: ' + e.message;
          dom.settingsSaveStatus.className = 'error';
          setStatus('Error saving configuration: ' + e.message, 'error');
        }
      });

      return {
        loadSettings,
        loadFullConfig,
        setToolsEnabled,
        renderConfigEditors,
        collectConfigFromEditors
      };
    }
  };
});
