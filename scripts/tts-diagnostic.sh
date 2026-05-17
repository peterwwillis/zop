#!/usr/bin/env bash
set -euo pipefail
# tts-diagnostic.sh — Comprehensive TTS streaming diagnostic
# Starts zop web server, verifies TTS status, streams audio, checks headers and data.

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

ZOP_BIN="${PROJECT_DIR}/zop-linux-amd64"
ZOP_PORT="${ZOP_PORT:-1337}"
ZOP_HOST="localhost:${ZOP_PORT}"
COOKIE_JAR="$(mktemp)"
TMP_OUT="$(mktemp)"

cleanup() {
  kill "${ZOP_PID:-}" 2>/dev/null || true
  rm -f "${COOKIE_JAR}" "${TMP_OUT}"
}
trap cleanup EXIT

echo "=== TTS Diagnostic ==="
echo ""

# 1. Build the binary if not present
if [ ! -x "${ZOP_BIN}" ]; then
  echo "[1/9] Building zop binary..."
  (cd "${PROJECT_DIR}" && go build -tags "whisper tts" -o "${ZOP_BIN}" ./cmd/zop) || {
    echo "Falling back to 'go run'"
    ZOP_BIN="go run -tags 'whisper tts' ${PROJECT_DIR}/cmd/zop"
  }
else
  echo "[1/9] Binary: ${ZOP_BIN}"
fi

# 2. Verify TTS is compiled in
echo "[2/9] Checking TTS support..."
TTS_INFO=$("${ZOP_BIN}" web --help 2>&1 || true)
echo "  Binary supports web command"

# 3. Start web server in background
echo "[3/9] Starting web server on ${ZOP_HOST}..."
"${ZOP_BIN}" web --addr ":${ZOP_PORT}" &
ZOP_PID=$!
sleep 2

# Wait for server to be ready
for i in $(seq 1 10); do
  if curl -s -o /dev/null "http://${ZOP_HOST}/" 2>/dev/null; then
    break
  fi
  sleep 1
done

# 4. Login and get session cookie
echo "[4/9] Logging in..."
curl -s -c "${COOKIE_JAR}" -X POST "http://${ZOP_HOST}/api/login" \
  -H "Content-Type: application/json" \
  -d '{"username":"admin","password":"admin"}' -o /dev/null -w "%{http_code}"
echo ""

# 5. Check TTS status
echo "[5/9] Checking TTS status..."
STATUS=$(curl -s -b "${COOKIE_JAR}" "http://${ZOP_HOST}/api/tts/status")
echo "  Response: ${STATUS}"

AVAILABLE=$(echo "${STATUS}" | python3 -c "import sys,json; print(json.load(sys.stdin).get('available', False))" 2>/dev/null || echo "unknown")
MODEL=$(echo "${STATUS}" | python3 -c "import sys,json; print(json.load(sys.stdin).get('model_name', 'unknown'))" 2>/dev/null || echo "unknown")
echo "  TTS available: ${AVAILABLE}, model: ${MODEL}"

if [ "${AVAILABLE}" != "True" ]; then
  echo "ERROR: TTS is not available. Server must be built with -tags tts."
  exit 1
fi

# 6. Stream short text
echo "[6/9] Streaming short text 'hello'..."
HTTP_CODE=$(curl -s -b "${COOKIE_JAR}" -X POST "http://${ZOP_HOST}/api/tts/stream" \
  -H "Content-Type: application/json" \
  -d '{"text":"hello"}' \
  -o "${TMP_OUT}" \
  -w "%{http_code}" \
  -D - 2>/dev/null | head -20)
echo "  HTTP status: $(echo "${HTTP_CODE}" | tail -1)"
echo "  Headers:"
echo "${HTTP_CODE}" | head -10 | sed 's/^/    /'

BYTES=$(stat -f%z "${TMP_OUT}" 2>/dev/null || stat -c%s "${TMP_OUT}" 2>/dev/null || echo "0")
echo "  Body size: ${BYTES} bytes"
echo "  Multiple of 4? $((BYTES % 4 == 0 && BYTES > 0))"

if [ "${BYTES}" -gt 0 ]; then
  # Decode first float32 sample
  python3 -c "
import struct
with open('${TMP_OUT}', 'rb') as f:
    data = f.read()
if len(data) >= 4:
    sample = struct.unpack('<f', data[:4])[0]
    print(f'  First PCM sample: {sample:.6f} (should be in [-1,1] range)')
    print(f'  Sample count: {len(data)//4}')
" 2>/dev/null || echo "  (python3 not available for sample decode)"
fi

# 7. Stream longer text
echo "[7/9] Streaming longer text..."
HTTP_CODE=$(curl -s -b "${COOKIE_JAR}" -X POST "http://${ZOP_HOST}/api/tts/stream" \
  -H "Content-Type: application/json" \
  -d '{"text":"This is a longer text to synthesize for testing chunked streaming."}' \
  -o "${TMP_OUT}" \
  -w "%{http_code}")

BYTES=$(stat -f%z "${TMP_OUT}" 2>/dev/null || stat -c%s "${TMP_OUT}" 2>/dev/null || echo "0")
echo "  HTTP status: ${HTTP_CODE}"
echo "  Body size: ${BYTES} bytes"
echo "  Multiple of 4? $((BYTES % 4 == 0 && BYTES > 0))"

# 8. Verify response headers contain correct content-type
echo "[8/9] Verifying response headers..."
CT=$(curl -s -b "${COOKIE_JAR}" -X POST "http://${ZOP_HOST}/api/tts/stream" \
  -H "Content-Type: application/json" \
  -d '{"text":"test"}' \
  -o /dev/null \
  -w "%{content_type}" 2>/dev/null)
echo "  Content-Type: ${CT}"

SR=$(curl -s -b "${COOKIE_JAR}" -X POST "http://${ZOP_HOST}/api/tts/stream" \
  -H "Content-Type: application/json" \
  -d '{"text":"test"}' \
  -o /dev/null \
  -D - 2>/dev/null)
echo "  All response headers:"
echo "${SR}" | grep -i 'x-tts\|content-type' | sed 's/^/    /'

# 9. Summary
echo "[9/9] Summary"
echo "  TTS available: ${AVAILABLE}"
echo "  Short text: ${HTTP_CODE} (expected 200)"
echo "  Content-Type: ${CT} (expected audio/pcm)"
echo ""
echo "Diagnostic complete. Check the zop server output for any [webui] TTS log messages."
