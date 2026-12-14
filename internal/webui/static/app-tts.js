// app-tts.js — text-to-speech playback: server availability, streaming
// synthesis, batched AudioContext playback, stop, the "read aloud" buttons and
// the auto-read toggle.
//
// Classic script, loaded before app.js; attaches to window.Zop.tts. No DOM
// lookups at load time: init(ctx) receives the elements. Under node the file
// exports the same object (no DOM at import time).
(function (root, factory) {
  'use strict';
  if (typeof module === 'object' && module && module.exports) {
    module.exports = factory();
  } else {
    root.Zop = root.Zop || {};
    root.Zop.tts = factory();
  }
})(typeof globalThis !== 'undefined' ? globalThis : this, function () {
  'use strict';

  return {
    init(ctx) {
      const dom = ctx.dom;
      const lib = ctx.lib;

      // Server-side TTS state
      let ttsAvailable = false;
      let ttsModelName = '';
      let ttsSpeed = 1.0;
      let ttsPrebufferMS = 500;
      let ttsCtx = null;
      let ttsProcessor = null;
      let ttsAbortCtrl = null;
      let ttsCurrentAudio = null;
      let ttsTestBtn = null;
      let ttsAutoEnabled = false;

      // refreshStatus asks the server whether TTS is compiled in and what it
      // is configured to use, then repaints the controls.
      async function refreshStatus() {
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
        updateUI();
      }

      function updateUI() {
        if (dom.ttsStatus) {
          if (ttsAvailable) {
            const name = ttsModelName || 'unknown';
            dom.ttsStatus.textContent = `TTS: ${name} (${ttsSpeed}x)`;
          } else {
            dom.ttsStatus.textContent = 'TTS unavailable (server not compiled with -tags tts)';
          }
        }
        const display = ttsAvailable ? '' : 'none';
        if (dom.ttsBtn) dom.ttsBtn.style.display = display;
        if (dom.ttsAutoBtn) dom.ttsAutoBtn.style.display = display;
        // Also toggle test voice button if it exists
        if (ttsTestBtn) ttsTestBtn.style.display = display;
      }

      // Initialize AudioContext for TTS playback.
      function initAudioContext() {
        if (!ttsCtx) {
          ttsCtx = new AudioContext();
        }
        if (ttsCtx.state === 'suspended') {
          ttsCtx.resume().catch(function(e) {
            console.warn('[TTS] AudioContext resume failed:', e);
          });
        }
      }

      function stopAudioPlayback() {
        if (ttsCurrentAudio) {
          try { ttsCurrentAudio.stop(); } catch (e) {}
          ttsCurrentAudio = null;
        }
        if (ttsProcessor) {
          ttsProcessor.disconnect();
          ttsProcessor = null;
        }
      }

      async function speak(text) {
        if (!ttsAvailable) {
          console.warn('TTS not available');
          return;
        }
        if (!text) return;

        stopSpeech();

        // Token-check after every await: if a newer speak() or stopSpeech()
        // superseded this one, do not start audio (M20).
        const myCtrl = new AbortController();
        ttsAbortCtrl = myCtrl;

        try {
          console.log('[TTS] speaking text, length:', text.length);
          initAudioContext();

          // Batched playback: synthesize small segments and start playing the
          // first one as soon as it decodes while later segments are fetched in
          // the background. Buffering the whole utterance before decoding made
          // long texts sit silent for many seconds.
          const segments = lib.splitTextForSpeech(text);
          if (!segments.length) return;
          let next = fetchTTSSegment(segments[0], myCtrl);
          for (let i = 0; i < segments.length; i++) {
            const audioBuf = await next;
            next = i + 1 < segments.length ? fetchTTSSegment(segments[i + 1], myCtrl) : Promise.resolve(null);
            if (!audioBuf || ttsAbortCtrl !== myCtrl) break;
            await playTTSSegment(audioBuf, myCtrl);
          }
          await next.catch(() => {});
        } catch (e) {
          if (e.name !== 'AbortError') {
            console.error('TTS error:', e);
          }
        } finally {
          if (ttsAbortCtrl === myCtrl) {
            ttsAbortCtrl = null;
          }
        }
      }

      async function fetchTTSSegment(segment, myCtrl) {
        try {
          const res = await fetch('/api/tts/stream', {
            method: 'POST',
            headers: { 'Content-Type': 'application/json' },
            body: JSON.stringify({ text: segment }),
            signal: myCtrl.signal
          });
          if (!res.ok) {
            const data = await res.json().catch(() => ({}));
            console.error('[TTS] fetch failed:', data.error || res.status);
            return null;
          }
          if (ttsAbortCtrl !== myCtrl) return null;
          const buf = await res.arrayBuffer();
          if (ttsAbortCtrl !== myCtrl) return null;
          return await ttsCtx.decodeAudioData(buf);
        } catch (e) {
          if (e.name !== 'AbortError') console.error('[TTS] segment error:', e);
          throw e;
        }
      }

      function playTTSSegment(audioBuf, myCtrl) {
        return new Promise(resolve => {
          if (ttsAbortCtrl !== myCtrl) return resolve();
          const source = ttsCtx.createBufferSource();
          source.buffer = audioBuf;
          source.connect(ttsCtx.destination);
          source.onended = () => {
            if (ttsCurrentAudio === source) ttsCurrentAudio = null;
            resolve();
          };
          ttsCurrentAudio = source;
          source.start();
        });
      }

      function stopSpeech() {
        if (ttsAbortCtrl) {
          ttsAbortCtrl.abort();
          ttsAbortCtrl = null;
        }
        stopAudioPlayback();
      }

      // TTS button - read the current input text aloud
      dom.ttsBtn.addEventListener('click', () => {
        const text = dom.messageInput.value.trim();
        if (!text) return;
        speak(text);
      });

      // TTS auto-read toggle
      dom.ttsAutoBtn.addEventListener('click', () => {
        ttsAutoEnabled = !ttsAutoEnabled;
        dom.ttsAutoBtn.classList.toggle('active', ttsAutoEnabled);
        dom.ttsAutoBtn.title = ttsAutoEnabled ? 'Auto-read responses: ON' : 'Auto-read responses: OFF';
      });

      return {
        refreshStatus,
        updateUI,
        speak,
        stopSpeech,
        isAvailable: () => ttsAvailable,
        isAutoEnabled: () => ttsAutoEnabled,
        // The "Test Voice" button lives in the settings editor, which is
        // rendered by the settings module; it registers the element here so
        // updateUI() can hide it too.
        setTestButton(btn) { ttsTestBtn = btn; }
      };
    }
  };
});
