// app-lib.js — pure, DOM-light helpers extracted from app.js so they can be
// unit tested with node --test (see internal/webui/jstests/).
//
// Loaded as a classic script before app.js; exports to window.ZopLib in the
// browser and to module.exports under node. Keep this file free of DOM
// lookups at load time: the only DOM API used is document.createElement,
// called at runtime by populateSelect.
(function (root, factory) {
  'use strict';
  if (typeof module === 'object' && module && module.exports) module.exports = factory();
  else root.ZopLib = factory();
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  // escapeHtml makes text safe to insert into HTML text content or into a
  // double-quoted attribute value. Ampersand MUST come first: escaping it
  // later would turn the entities produced by the other replacements into
  // literal text. Quotes are escaped too, because renderMarkdown builds
  // anchors out of assistant output — an unescaped `"` in a link target
  // would close the href attribute and inject an event handler.
  function escapeHtml(text) {
    return String(text === null || text === undefined ? '' : text)
      .replace(/&/g, '&amp;')
      .replace(/</g, '&lt;')
      .replace(/>/g, '&gt;')
      .replace(/"/g, '&quot;')
      .replace(/'/g, '&#39;');
  }

  const mdRenderBlock = '\u0000MDZOPBLOCK';
  const mdInlineCode = '\u0000MDZOPCODE';

  // renderMarkdown converts assistant markdown to safe HTML. All non-code
  // text is HTML-escaped first; link targets are restricted to http(s).
  function renderMarkdown(text) {
    // Pull fenced code blocks out first so their contents are never
    // formatted, then restore them verbatim (escaped) at the end.
    const blocks = [];
    const codeSpans = [];
    text = String(text).replace(/```\w*\n?[\s\S]*?(?:```|$)/g, m => {
      // Exactly one trailing newline belongs to the fence: keeping it left a
      // blank line at the end of every block.
      blocks.push('<pre><code>' + escapeHtml(m.replace(/^```\w*\n?/, '').replace(/```$/, '').replace(/\n$/, '')) + '</code></pre>');
      return mdRenderBlock + (blocks.length - 1) + '\u0000';
    });

    // Inline code spans become placeholders BEFORE escaping so the emphasis
    // and link passes below cannot reach inside them: without this, the
    // source `a *b* c` rendered <em>b</em> inside the <code>. Inline code is
    // escaped here and restored verbatim, the same way fenced blocks are.
    text = text.replace(/`([^`\n]+)`/g, (m, code) => {
      codeSpans.push('<code>' + escapeHtml(code) + '</code>');
      return mdInlineCode + (codeSpans.length - 1) + '\u0000';
    });

    let html = escapeHtml(text)
      .replace(/^######\s+(.+)$/gm, '<h6>$1</h6>')
      .replace(/^#####\s+(.+)$/gm, '<h5>$1</h5>')
      .replace(/^####\s+(.+)$/gm, '<h4>$1</h4>')
      .replace(/^###\s+(.+)$/gm, '<h3>$1</h3>')
      .replace(/^##\s+(.+)$/gm, '<h2>$1</h2>')
      .replace(/^#\s+(.+)$/gm, '<h1>$1</h1>')
      .replace(/^&gt;\s?(.+)$/gm, '<blockquote>$1</blockquote>')
      .replace(/^\s*[-*+]\s+(.+)$/gm, '<li>$1</li>')
      .replace(/^\s*\d+\.\s+(.+)$/gm, '<li>$1</li>')
      .replace(/\*\*([^*\n]+)\*\*/g, '<strong>$1</strong>')
      .replace(/__([^_\n]+)__/g, '<strong>$1</strong>')
      .replace(/(^|[^*\w])\*([^*\n]+)\*/g, '$1<em>$2</em>')
      .replace(/(^|[^_\w])_([^_\n]+)_/g, '$1<em>$2</em>')
      // Link targets are http(s) only and may not contain quotes, angle
      // brackets or backticks. All of those are already escaped by escapeHtml
      // above; excluding them here is defence in depth so a future change to
      // the escaper cannot reopen attribute injection.
      .replace(/\[([^\]]+)\]\((https?:\/\/[^\s)'"`<>]+)\)/g, '<a href="$2" target="_blank" rel="noopener noreferrer">$1</a>');

    // Wrap runs of <li> lines in <ul>.
    const lines = html.split('\n');
    const out = [];
    let inList = false;
    for (const line of lines) {
      const isLi = /^\s*<li>/.test(line);
      if (isLi && !inList) { out.push('<ul>'); inList = true; }
      else if (!isLi && inList) { out.push('</ul>'); inList = false; }
      out.push(line);
    }
    if (inList) out.push('</ul>');
    html = out.join('\n');

    html = html.replace(/\n{2,}/g, '<br>')
      .replace(/\n/g, '<br>')
      // Tidy list internals (newlines between items became <br>).
      .replace(/<\/li><br>/g, '</li>')
      .replace(/<ul><br>/g, '<ul>')
      .replace(/<br><\/ul>/g, '</ul>');

    // Restore the code placeholders last: their content is verbatim and the
    // block content contains newlines that must not become <br>.
    html = html.replace(new RegExp(mdInlineCode + '(\\d+)\\u0000', 'g'), (_, i) => codeSpans[+i]);
    html = html.replace(new RegExp(mdRenderBlock + '(\\d+)\\u0000', 'g'), (_, i) => blocks[+i]);
    return html;
  }

  // formatAssistantText renders assistant text as HTML. markdownEnabled is
  // passed in (instead of read from localStorage) so this stays pure.
  function formatAssistantText(text, markdownEnabled) {
    if (markdownEnabled) {
      return renderMarkdown(text);
    }
    return escapeHtml(text)
      .replace(/```([\s\S]*?)```/g, '<pre><code>$1</code></pre>')
      .replace(/`([^`]+)`/g, '<code>$1</code>')
      .replace(/\n/g, '<br>');
  }

  // splitTextForSpeech splits text into sentence-aligned segments of roughly
  // targetLen characters so synthesis starts fast and streams continuously.
  function splitTextForSpeech(text, targetLen) {
    targetLen = targetLen || 220;
    const maxLen = targetLen * 1.5;
    const sentences = String(text).match(/[^.!?:\n]+[.?!]*[ \s]*|\n+/g) || [String(text)];
    const segments = [];
    let cur = '';
    for (const s of sentences) {
      if (cur && cur.length + s.length > maxLen) {
        segments.push(cur.trim());
        cur = '';
      }
      cur += s;
      // Hard-split pathological runs without sentence boundaries.
      while (cur.length > maxLen) {
        let cut = cur.lastIndexOf(' ', targetLen);
        if (cut <= 0) cut = targetLen;
        segments.push(cur.slice(0, cut).trim());
        cur = cur.slice(cut);
      }
    }
    if (cur.trim()) segments.push(cur.trim());
    return segments.filter(Boolean);
  }

  // createSSEParser implements the SSE line protocol the chat stream uses:
  // events are terminated by a blank line, `data:` lines inside one event
  // join with "\n", `event:` sets the name, `:` lines are comments keepalives.
  // push() takes decoded chunks of any size; flush() dispatches whatever is
  // buffered once the stream ends.
  //
  // EVERY data: line of an event counts, including empty ones: the join uses a
  // data-line counter, not the accumulated text. Checking `eventData` instead
  // dropped the newline of a leading empty data line, so a chunk that was only
  // "\n" or "\n\n" (how streaming LLMs send paragraph breaks) arrived empty
  // and was discarded, collapsing the whole streamed reply into one paragraph
  // until a reload re-rendered the stored text (ding-0dee6bab).
  //
  // Contract, deliberately fixed here rather than changed: push() only acts on
  // COMPLETE lines, so a stream that stops mid-line (no closing "\n") leaves
  // that last line unparsed and flush() dispatches only the event accumulated
  // so far - the partial line is dropped. The Go server always terminates an
  // event with a blank line (sseWriter.WriteEvent writes "event:"/"data:"
  // lines and then a bare "\n"), so a real stream never ends mid-line and the
  // drop cannot lose data. jsdoc: "createSSEParser drops a partial final line"
  // is pinned by a test in jstests/app-lib.test.mjs.
  function createSSEParser(onEvent) {
    let buffer = '';
    let eventName = '';
    let eventData = '';
    let dataLines = 0;

    function dispatch() {
      if (!eventName && dataLines === 0) return;
      onEvent(eventName, eventData);
      eventName = '';
      eventData = '';
      dataLines = 0;
    }

    return {
      push(chunk) {
        buffer += String(chunk);
        let idx;
        while ((idx = buffer.indexOf('\n')) >= 0) {
          const line = buffer.slice(0, idx).replace(/\r$/, '');
          buffer = buffer.slice(idx + 1);
          if (line === '') {
            dispatch();
          } else if (line.startsWith(':')) {
            // SSE comment / keepalive
          } else if (line.startsWith('event:')) {
            eventName = line.slice(6).trim();
          } else if (line.startsWith('data:')) {
            eventData += (dataLines > 0 ? '\n' : '') + line.slice(5).replace(/^ /, '');
            dataLines++;
          }
        }
      },
      flush() {
        dispatch();
      }
    };
  }

  // performSessionMove files a session into a folder. A named folder is
  // created first (the /api/folders POST is idempotent) so filing into a name
  // the user typed always works; a blank choice or the "none" keyword only
  // moves the session, which unfiles it.
  //
  // fetch and describeError are injected to keep this pure and testable.
  // EVERY response is awaited and checked here and the first failure rejects
  // with the server's message. This matters: `checkRes(await fetch(...))`
  // without the `await` resolves the caller's promise, so the UI reports
  // success and the rejection surfaces only as an unhandled promise
  // rejection (ding-a300b7dd). The jstests/ "failed move" cases fail if that
  // await ever goes missing again.
  async function performSessionMove(session, folderChoice, deps) {
    const doFetch = (deps && deps.fetch) || fetch;
    const describeError = (deps && deps.describeError) || ((res, fallback) => fallback);
    // The prompt lists the folders as "[work] [none] [new]"; accept the
    // bracketed form verbatim so typing what the prompt shows does not create
    // a folder literally named "[work]" (ding-57ccaa3a d).
    const name = String(folderChoice === null || folderChoice === undefined ? '' : folderChoice)
      .trim()
      .replace(/^\[(.*)\]$/, '$1')
      .trim();
    const moveURL = '/api/sessions/' + encodeURIComponent(session) + '/move';
    const unfiled = name === '' || name.toLowerCase() === 'none';
    const requests = unfiled
      ? [{ url: moveURL, what: 'Move', body: { folder: '' } }]
      : [
          { url: '/api/folders', what: 'Create folder', body: { name } },
          { url: moveURL, what: 'Move', body: { folder: name } }
        ];
    for (const req of requests) {
      const res = await doFetch(req.url, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(req.body)
      });
      if (!res.ok) {
        throw new Error(await describeError(res, req.what + ' failed (' + res.status + ')'));
      }
    }
  }

  // nextSessionName picks a session name that does not clash with an existing
  // one. It tries base, then base-2, base-3, ... A candidate counts as taken
  // when it is listed itself or when a listed name is its agent-suffixed form
  // ("chat" would be stored as "chat-default", so an existing "chat-default"
  // means "chat" is taken). Without the suffix check, creating a chat in a
  // folder could switch to — and re-file — an existing transcript.
  function nextSessionName(existing, base) {
    const taken = new Set((Array.isArray(existing) ? existing : []).map(String));
    const name = String(base === null || base === undefined || base === '' ? 'chat' : base);
    const isTaken = (candidate) => {
      for (const entry of taken) {
        if (entry === candidate || entry.startsWith(candidate + '-')) return true;
      }
      return false;
    };
    if (!isTaken(name)) return name;
    for (let i = 2; i < 10000; i++) {
      const candidate = name + '-' + i;
      if (!isTaken(candidate)) return candidate;
    }
    return name + '-' + Date.now();
  }

  // providerOptions builds the option values for an agent's provider dropdown.
  // Configured providers are sorted and deduplicated. A non-empty current
  // value that is not configured is appended so an existing unknown provider
  // stays visible and selected instead of silently changing to the first
  // option. An empty current value keeps an empty choice first so a new agent
  // does not silently acquire the first configured provider.
  function providerOptions(providers, current) {
    const names = [];
    function add(value) {
      const name = value === null || value === undefined ? '' : String(value);
      if (name && !names.includes(name)) names.push(name);
    }
    if (Array.isArray(providers)) {
      providers.forEach(add);
    } else if (providers && typeof providers === 'object') {
      Object.keys(providers).forEach(add);
    }
    names.sort();
    const cur = current === null || current === undefined ? '' : String(current);
    if (cur === '') return ['', ...names];
    if (!names.includes(cur)) names.push(cur);
    return names;
  }

  // modelOptions builds the option values for an agent's model dropdown for
  // the selected provider. Configured [models] entries that belong to that
  // provider (tagged with its name) or to no provider (global manual entries)
  // are listed by their config name, which is what agent.model refers to.
  // Detected models stored for the provider (provider_models from
  // /api/config/full) are listed by model id. Entries tagged for a different
  // provider are excluded. The result is sorted and deduplicated; an unknown
  // current value is appended so an existing manual value stays selectable,
  // and an empty current value keeps an empty leading choice. With nothing
  // known the result is just [''] so the select shows a placeholder instead of
  // no options at all.
  function modelOptions(models, providerModels, provider, current) {
    const names = [];
    function add(value) {
      const name = value === null || value === undefined ? '' : String(value).trim();
      if (name && !names.includes(name)) names.push(name);
    }
    const prov = provider === null || provider === undefined ? '' : String(provider).trim();
    if (prov) {
      if (models && typeof models === 'object') {
        Object.keys(models).forEach(name => {
          const entry = models[name] || {};
          const tag = entry.provider === null || entry.provider === undefined
            ? '' : String(entry.provider).trim();
          if (tag && tag !== prov) return;
          add(name);
        });
      }
      if (providerModels && typeof providerModels === 'object') {
        detectedModelIds(providerModels[prov]).forEach(add);
      }
    }
    names.sort();
    const cur = current === null || current === undefined ? '' : String(current).trim();
    if (cur === '') return ['', ...names];
    if (!names.includes(cur)) names.push(cur);
    return names;
  }

  // manualModelOptions builds the option values for the chat header's manual
  // mode model dropdown. Unlike modelOptions (used by the Settings agent
  // editor, which has provider-tagged config entries), the header only knows
  // the flat configured model names from GET /api/config, so those are listed
  // alongside the detected model ids fetched for the selected provider. The
  // result is sorted and deduplicated; an unknown current value is appended so
  // a current selection stays selectable, and an empty current value keeps a
  // leading empty choice.
  function manualModelOptions(configured, detected, current) {
    const names = [];
    function add(value) {
      const name = value === null || value === undefined ? '' : String(value).trim();
      if (name && !names.includes(name)) names.push(name);
    }
    (Array.isArray(configured) ? configured : []).forEach(add);
    detectedModelIds(detected).forEach(add);
    names.sort();
    const cur = current === null || current === undefined ? '' : String(current).trim();
    if (cur === '') return ['', ...names];
    if (!names.includes(cur)) names.push(cur);
    return names;
  }

  // configSelectorState normalises a GET /api/config payload into the item
  // list and selected value for each chat header selector. Missing or
  // malformed lists become empty arrays so a partial payload cannot crash the
  // refresh. The model selection prefers current_model_key because the model
  // selector lists config keys, while current_model is the resolved model id.
  function configSelectorState(data) {
    const d = data && typeof data === 'object' ? data : {};
    const list = v => (Array.isArray(v) ? v : []);
    const str = v => (v === null || v === undefined ? '' : String(v));
    return {
      agents: { items: list(d.agents), selected: str(d.active_agent) },
      providers: { items: list(d.providers), selected: str(d.current_provider) },
      models: {
        items: list(d.models),
        selected: str(d.current_model_key || d.current_model)
      }
    };
  }

  // populateSelect fills a <select> and restores the selection: an explicit
  // selection wins, otherwise the previous value is kept if still present.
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

  // formatUsage renders the session token totals for the status bar. Empty
  // input/output means the provider reported nothing, so it shows nothing.
  function formatUsage(input, output) {
    if (!input && !output) return '';
    return (input || 0) + ' in / ' + (output || 0) + ' out tokens';
  }

  // detectedModelIds normalises a provider's stored model list to id strings.
  // Entries may be full model objects ({id, name}) or bare strings.
  function detectedModelIds(models) {
    return (Array.isArray(models) ? models : [])
      .map(m => {
        if (typeof m === 'string') return m;
        if (!m) return '';
        return m.id || m.name || '';
      })
      .filter(Boolean);
  }

  // renderDetectedModels builds the read-only list shown under a provider in
  // Settings after Load models. Returns '' when nothing is detected so the
  // caller can leave the container empty. Model ids are escaped because they
  // come from an external provider API.
  function renderDetectedModels(models) {
    const ids = detectedModelIds(models);
    if (!ids.length) return '';
    const items = ids.map(id =>
      '<li class="detected-model" data-model="' + escapeHtml(id) + '">' +
      escapeHtml(id) + '</li>'
    ).join('');
    return '<div class="detected-models-label">Detected models</div>' +
      '<ul class="detected-models">' + items + '</ul>';
  }

  // mergeModelList builds the combined Models list from configured [models.*]
  // entries and the detected provider_models store. Manual entries keep their
  // config name and generation settings; detected entries keep provider
  // metadata (description, owned_by, created) from the provider response.
  // Each row carries every provider it belongs to, sorted and deduplicated.
  function mergeModelList(models, providerModels, providers) {
    const out = [];
    const str = v => (v === null || v === undefined ? '' : String(v).trim());
    const num = v => {
      const n = Number(v);
      return Number.isFinite(n) ? n : 0;
    };
    const providerNames = [];
    const addProviderName = v => {
      const name = str(v);
      if (name && !providerNames.includes(name)) providerNames.push(name);
    };
    if (Array.isArray(providers)) providers.forEach(addProviderName);
    else if (providers && typeof providers === 'object') Object.keys(providers).forEach(addProviderName);
    providerNames.sort();

    if (models && typeof models === 'object') {
      Object.keys(models).sort().forEach(name => {
        const m = models[name] || {};
        const tag = str(m.provider);
        const providersFor = tag ? [tag] : providerNames.slice();
        out.push({
          source: 'manual',
          name,
          model_id: str(m.model_id) || name,
          provider: tag,
          providers: providersFor,
          max_tokens: num(m.max_tokens),
          temperature: num(m.temperature),
          top_p: num(m.top_p),
          top_k: num(m.top_k),
          repeat_penalty: num(m.repeat_penalty),
          match_mode: str(m.match_mode),
          auto_loaded: !!m.auto_loaded
        });
      });
    }

    if (providerModels && typeof providerModels === 'object') {
      Object.keys(providerModels).sort().forEach(prov => {
        const list = Array.isArray(providerModels[prov]) ? providerModels[prov] : [];
        const seen = new Set();
        list.forEach(item => {
          let id = '';
          let name = '';
          let description = '';
          let ownedBy = '';
          let created = 0;
          if (typeof item === 'string') {
            id = str(item);
            name = id;
          } else if (item && typeof item === 'object') {
            id = str(item.id || item.name);
            name = str(item.name) || id;
            description = str(item.description);
            ownedBy = str(item.owned_by);
            created = num(item.created);
          }
          if (!id || seen.has(id)) return;
          seen.add(id);
          const owner = str(prov) || str(item && item.provider);
          out.push({
            source: 'detected',
            name: name || id,
            model_id: id,
            provider: owner,
            providers: owner ? [owner] : [],
            description,
            owned_by: ownedBy,
            created
          });
        });
      });
    }
    return out;
  }

  // modelMetadataSummary formats the non-empty metadata of a merged model row
  // for display. Manual generation settings and detected provider metadata
  // are both covered; empty/zero fields are omitted.
  function modelMetadataSummary(entry) {
    if (!entry || typeof entry !== 'object') return '';
    const parts = [];
    if (entry.max_tokens) parts.push('max_tokens=' + entry.max_tokens);
    if (entry.temperature) parts.push('temperature=' + entry.temperature);
    if (entry.top_p) parts.push('top_p=' + entry.top_p);
    if (entry.top_k) parts.push('top_k=' + entry.top_k);
    if (entry.repeat_penalty) parts.push('repeat_penalty=' + entry.repeat_penalty);
    if (entry.match_mode) parts.push('match_mode=' + entry.match_mode);
    if (entry.description) parts.push(entry.description);
    if (entry.owned_by) parts.push('owned_by=' + entry.owned_by);
    if (entry.created) parts.push('created=' + entry.created);
    return parts.join(' · ');
  }

  return {
    escapeHtml,
    renderMarkdown,
    formatAssistantText,
    splitTextForSpeech,
    createSSEParser,
    performSessionMove,
    nextSessionName,
    providerOptions,
    modelOptions,
    manualModelOptions,
    configSelectorState,
    populateSelect,
    formatUsage,
    detectedModelIds,
    renderDetectedModels,
    mergeModelList,
    modelMetadataSummary
  };
});
