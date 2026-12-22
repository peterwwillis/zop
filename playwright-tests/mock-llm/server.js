#!/usr/bin/env node
// Mock OpenAI-compatible LLM endpoint for the Playwright suite.
//
// Only the two calls the web UI makes are implemented:
//
//   GET  /v1/models           one model entry (provider model discovery)
//   POST /v1/chat/completions  a fixed streamed (SSE) reply
//
// No dependencies, no model, no GPU: the endpoint answers in milliseconds, so
// the browser specs that send a prompt can run in CI. Point a provider's
// base_url at http://127.0.0.1:${MOCK_LLM_PORT}/v1 (see render-config.sh).
//
// Environment:
//   MOCK_LLM_PORT     listen port            (default 18080)
//   MOCK_LLM_HOST     listen address         (default 127.0.0.1)
//   MOCK_LLM_MODEL    model id served        (default the id in test-config.toml)
//   MOCK_LLM_REPLY    text streamed back     (default a fixed sentence)
//                     A prompt containing the word "markdown" streams
//                     MARKDOWN_REPLY instead (paragraphs, list, code fence).
//   MOCK_LLM_DELAY_MS delay between chunks   (default 10)
//   MOCK_LLM_LOG      "1" logs every request (default off)

'use strict';

const http = require('http');

const PORT = Number(process.env.MOCK_LLM_PORT || 18080);
const HOST = process.env.MOCK_LLM_HOST || '127.0.0.1';
const MODEL_ID =
  process.env.MOCK_LLM_MODEL || 'unsloth_Llama-3.2-1B-Instruct-GGUF_UD-Q4_K_XL';
const REPLY =
  process.env.MOCK_LLM_REPLY ||
  'This is a fixed reply from the mock LLM endpoint.';
const CHUNK_DELAY_MS = Number(process.env.MOCK_LLM_DELAY_MS || 10);
const LOG_REQUESTS = process.env.MOCK_LLM_LOG === '1';

// MARKDOWN_REPLY answers a prompt that mentions "markdown". Blank lines, a
// list and a code fence make the live streaming render observable: with
// newlines lost the whole reply collapses into one paragraph
// (ding-0dee6bab).
const MARKDOWN_REPLY = [
  'Here are two paragraphs.',
  '',
  'The second one starts after a blank line.',
  '',
  '- first item',
  '- second item',
  '',
  '```',
  'code line',
  '```',
].join('\n');

/**
 * Split a reply into small deltas so the UI sees a real stream. Whitespace
 * runs (including "\n" and "\n\n") are their own deltas, the way a real
 * tokenizer sends paragraph breaks.
 */
function splitIntoChunks(text) {
  return text.match(/\S+|\s+/g) || [text];
}

/**
 * pickReply returns the reply text for one chat request: the markdown fixture
 * when the last user message mentions "markdown", otherwise the fixed REPLY.
 */
function pickReply(request) {
  const messages = Array.isArray(request.messages) ? request.messages : [];
  const lastUser = [...messages].reverse().find(m => m && m.role === 'user');
  let content = '';
  if (lastUser) {
    if (typeof lastUser.content === 'string') content = lastUser.content;
    else if (Array.isArray(lastUser.content)) {
      content = lastUser.content
        .map(part => (part && typeof part.text === 'string' ? part.text : ''))
        .join(' ');
    }
  }
  if (content.toLowerCase().includes('markdown')) return MARKDOWN_REPLY;
  return REPLY;
}

/** Write one SSE event. */
function writeEvent(res, payload) {
  res.write(`data: ${payload}\n\n`);
}

/** One chat.completion.chunk carrying a piece of the assistant text. */
function chunkPayload(delta, finishReason) {
  return JSON.stringify({
    id: 'chatcmpl-mock',
    object: 'chat.completion.chunk',
    created: Math.floor(Date.now() / 1000),
    model: MODEL_ID,
    choices: [
      {
        index: 0,
        delta,
        finish_reason: finishReason || null,
      },
    ],
  });
}

/** GET /v1/models — one entry, the shape the go-openai client expects. */
function handleModels(res) {
  const body = {
    object: 'list',
    data: [
      {
        id: MODEL_ID,
        object: 'model',
        created: 1700000000,
        owned_by: 'zop-mock-llm',
      },
    ],
  };
  const payload = JSON.stringify(body);
  res.writeHead(200, {
    'Content-Type': 'application/json',
    'Content-Length': Buffer.byteLength(payload),
  });
  res.end(payload);
}

/** POST /v1/chat/completions — a fixed SSE reply, with or without stream. */
function handleChatCompletions(req, res) {
  let raw = '';
  req.on('data', (buf) => {
    raw += buf;
  });
  req.on('end', () => {
    let request = {};
    try {
      request = raw ? JSON.parse(raw) : {};
    } catch (err) {
      res.writeHead(400, { 'Content-Type': 'application/json' });
      res.end(JSON.stringify({ error: { message: 'invalid JSON body' } }));
      return;
    }
    const reply = pickReply(request);
    if (request.stream) {
      streamReply(req, res, reply);
    } else {
      completeReply(res, reply);
    }
  });
}

/** Non-streaming reply: the same text in one JSON body. */
function completeReply(res, reply) {
  const payload = JSON.stringify({
    id: 'chatcmpl-mock',
    object: 'chat.completion',
    created: Math.floor(Date.now() / 1000),
    model: MODEL_ID,
    choices: [
      {
        index: 0,
        message: { role: 'assistant', content: reply },
        finish_reason: 'stop',
      },
    ],
  });
  res.writeHead(200, {
    'Content-Type': 'application/json',
    'Content-Length': Buffer.byteLength(payload),
  });
  res.end(payload);
}

/**
 * Stream the fixed reply as OpenAI chat.completion chunks: a role delta, one
 * delta per word, a final chunk with finish_reason, then the [DONE] sentinel.
 * The timer stops writing when the client goes away (the specs abort streams
 * on purpose).
 */
function streamReply(req, res, reply) {
  res.writeHead(200, {
    'Content-Type': 'text/event-stream',
    'Cache-Control': 'no-cache',
    Connection: 'keep-alive',
  });

  const chunks = splitIntoChunks(reply);
  let index = 0;
  let closed = false;
  res.on('close', () => {
    closed = true;
  });

  // The leading role delta matches what real OpenAI-compatible servers send.
  writeEvent(res, chunkPayload({ role: 'assistant', content: '' }));

  const tick = () => {
    if (closed) return;
    if (index < chunks.length) {
      writeEvent(res, chunkPayload({ content: chunks[index] }));
      index += 1;
      setTimeout(tick, CHUNK_DELAY_MS);
      return;
    }
    writeEvent(res, chunkPayload({}, 'stop'));
    writeEvent(res, '[DONE]');
    res.end();
  };
  setTimeout(tick, CHUNK_DELAY_MS);
}

/** Route one request. */
function handleRequest(req, res) {
  const path = (req.url || '').split('?')[0];
  if (LOG_REQUESTS) {
    console.log(`[mock-llm] ${req.method} ${path}`);
  }

  if (path === '/health') {
    res.writeHead(200, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ status: 'ok', model: MODEL_ID }));
    return;
  }
  if (req.method === 'GET' && (path === '/v1/models' || path === '/models')) {
    handleModels(res);
    return;
  }
  if (
    req.method === 'POST' &&
    (path === '/v1/chat/completions' || path === '/chat/completions')
  ) {
    handleChatCompletions(req, res);
    return;
  }
  res.writeHead(404, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify({ error: { message: `mock LLM has no route for ${path}` } }));
}

const server = http.createServer(handleRequest);

server.listen(PORT, HOST, () => {
  console.log(`[mock-llm] listening on http://${HOST}:${PORT}/v1 (model: ${MODEL_ID})`);
});

/** Close the listener so a stopped container/CI step exits immediately. */
function shutdown(signal) {
  console.log(`[mock-llm] ${signal} received, shutting down`);
  server.close(() => process.exit(0));
  // Open keep-alive sockets would otherwise hold the process open.
  setTimeout(() => process.exit(0), 1000).unref();
}

process.on('SIGTERM', () => shutdown('SIGTERM'));
process.on('SIGINT', () => shutdown('SIGINT'));
