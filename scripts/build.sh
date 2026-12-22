#!/usr/bin/env bash
# build.sh — Build the zop binary in Docker and copy it to the local directory
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PROJECT_DIR="$(cd "${SCRIPT_DIR}/.." && pwd)"

# Variables the caller (Makefile, CI, or a shell) may set explicitly. They are
# snapshotted before .env is loaded so that a value in .env/.env.local cannot
# silently override an explicit setting (that is how release artifacts ended up
# built with the wrong tags/version).
_PASS_VARS="BINARY STATIC ZOP_DOCKER_CONTEXT ZOP_BUILD_IMAGE GOOS GOARCH GOARM BUILD_TAGS VERSION CGO_ENABLED"

_save_pass_vars() {
  local name
  for name in ${_PASS_VARS}; do
    if eval "[ -n \"\${${name}+set}\" ]"; then
      eval "_SAVED_SET_${name}=1"
      eval "_SAVED_VAL_${name}=\"\${${name}}\""
    fi
  done
}

_restore_pass_vars() {
  local name
  for name in ${_PASS_VARS}; do
    if eval "[ -n \"\${_SAVED_SET_${name}-}\" ]"; then
      eval "export ${name}=\"\${_SAVED_VAL_${name}}\""
    fi
  done
}

_save_pass_vars

# Load .env if present
if [ -f "${PROJECT_DIR}/.env" ]; then
  set -a
  source "${PROJECT_DIR}/.env"
  set +a
fi
# Allow .env.local overrides
if [ -f "${PROJECT_DIR}/.env.local" ]; then
  set -a
  source "${PROJECT_DIR}/.env.local"
  set +a
fi

# Explicit caller values win over .env/.env.local
_restore_pass_vars

CONTEXT="${ZOP_DOCKER_CONTEXT:-}"
IMAGE="${ZOP_BUILD_IMAGE:-zop-build:local}"
BINARY_OUT="${BINARY:-zop}"

# Target platform and build configuration forwarded to the Docker go-builder
# stage. Empty GOOS/GOARCH/GOARM means "build for the container platform".
GOOS_TARGET="${GOOS:-}"
GOARCH_TARGET="${GOARCH:-}"
GOARM_TARGET="${GOARM:-}"
BUILD_TAGS="${BUILD_TAGS-whisper tts}"
VERSION="${VERSION:-dev}"
CGO="${CGO_ENABLED:-1}"

# STATIC=1 builds a fully static binary (no dynamic glibc/libstdc++ dependencies)
STATIC="${STATIC:-}"
GO_LDFLAGS="-s -w"
if [ "${STATIC}" = "1" ]; then
  GO_LDFLAGS='-s -w -extldflags "-static"'
  # Keep the -static suffix even if BINARY was overridden via env or .env.local
  case "${BINARY_OUT}" in
    *-static) ;;
    *) BINARY_OUT="${BINARY_OUT}-static" ;;
  esac
fi

if [ -n "${CONTEXT}" ]; then
  DOCKER="docker --context ${CONTEXT}"
else
  DOCKER="docker"
fi

echo "=== Building zop binary in Docker ==="
echo "    GOOS=${GOOS_TARGET:-<container>} GOARCH=${GOARCH_TARGET:-<container>} GOARM=${GOARM_TARGET:-<none>}"
echo "    BUILD_TAGS='${BUILD_TAGS}' CGO_ENABLED=${CGO} VERSION=${VERSION}"
echo "    GO_LDFLAGS='${GO_LDFLAGS}'"

# Build the go-builder stage
$DOCKER build --target go-builder \
  --build-arg GO_LDFLAGS="${GO_LDFLAGS}" \
  --build-arg BUILD_TAGS="${BUILD_TAGS}" \
  --build-arg GOOS="${GOOS_TARGET}" \
  --build-arg GOARCH="${GOARCH_TARGET}" \
  --build-arg GOARM="${GOARM_TARGET}" \
  --build-arg CGO_ENABLED="${CGO}" \
  --build-arg VERSION="${VERSION}" \
  -t "${IMAGE}" "${PROJECT_DIR}"

# Create a temporary container to extract the binary
CID="$($DOCKER create "${IMAGE}")"
$DOCKER cp "${CID}:/build/zop" "${PROJECT_DIR}/${BINARY_OUT}"
$DOCKER rm "${CID}" >/dev/null

echo "Binary built: ${PROJECT_DIR}/${BINARY_OUT}"
if [ -n "${GOOS_TARGET}" ] && [ -n "${GOARCH_TARGET}" ]; then
  echo "    (built for ${GOOS_TARGET}/${GOARCH_TARGET}${GOARM_TARGET:+v${GOARM_TARGET}})"
fi
