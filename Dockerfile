# Multi-stage Dockerfile for building and testing zop
# Usage:
#   docker build --target build -t zop-build .
#   docker build --target test -t zop-test .
#   docker run --rm --device /dev/snd --group-add audio zop-test

# ==============================================================
# Global build args (declared before the first FROM, so every stage can inherit
# them by redeclaring the same ARG name without a default value).
# ==============================================================

# Go build tags compiled into the binary, and the default tag set the test
# stage runs. One definition on purpose: go-builder and test used to carry
# separate copies of this string that could drift (ding-65de9540).
# Empty means a cgo-free (-novoice) build.
ARG BUILD_TAGS="whisper tts"

# ==============================================================
# Stage 1: Build whisper.cpp from source
# ==============================================================
FROM debian:unstable-slim AS whisper-builder

RUN apt-get update && apt-get install -y --no-install-recommends \
    git cmake build-essential ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && update-ca-certificates

COPY internal/whisper/whisper.cpp /build/internal/whisper/whisper.cpp

RUN rm -rf /build/internal/whisper/whisper.cpp/build && \
    cmake \
    -S /build/internal/whisper/whisper.cpp \
    -B /build/internal/whisper/whisper.cpp/build \
    -DCMAKE_BUILD_TYPE=Release \
    -DBUILD_SHARED_LIBS=OFF \
    -DWHISPER_BUILD_TESTS=OFF \
    -DWHISPER_BUILD_EXAMPLES=OFF \
    -DWHISPER_BUILD_SERVER=OFF

RUN cmake --build /build/internal/whisper/whisper.cpp/build --target whisper

# ==============================================================
# Stage 2: Build sherpa-onnx from source
# ==============================================================
FROM debian:unstable-slim AS sherpa-builder

RUN apt-get update && apt-get install -y --no-install-recommends \
    git cmake build-essential ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && update-ca-certificates

ARG SHERPA_ONNX_VERSION=v1.10.43

RUN git clone --depth 1 --branch ${SHERPA_ONNX_VERSION} \
    https://github.com/k2-fsa/sherpa-onnx /build/sherpa-onnx

RUN rm -rf /build/sherpa-onnx/build && \
    mkdir -p /build/sherpa-onnx/sherpa-onnx && \
    ln -s /build/sherpa-onnx/csrc /build/sherpa-onnx/sherpa-onnx/csrc && \
    ln -s /build/sherpa-onnx/python /build/sherpa-onnx/sherpa-onnx/python && \
    ln -s /build/sherpa-onnx/scripts /build/sherpa-onnx/sherpa-onnx/scripts && \
    ln -s /build/sherpa-onnx/cmake /build/sherpa-onnx/sherpa-onnx/cmake && \
    cmake \
    -S /build/sherpa-onnx \
    -B /build/sherpa-onnx/build \
    -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_POLICY_VERSION_MINIMUM=3.5 \
    -DBUILD_SHARED_LIBS=OFF \
    -DSHERPA_ONNX_ENABLE_PYTHON=OFF \
    -DSHERPA_ONNX_ENABLE_TESTS=OFF \
    -DSHERPA_ONNX_ENABLE_CHECK=OFF \
    -DSHERPA_ONNX_ENABLE_C_API=ON \
    -DSHERPA_ONNX_ENABLE_WASM=OFF \
    -DSHERPA_ONNX_ENABLE_BINARY=OFF \
    -DSHERPA_ONNX_ENABLE_GPU=OFF \
    -DSHERPA_ONNX_ENABLE_SPEAKER_DIARIZATION=OFF \
    -DSHERPA_ONNX_ENABLE_PORTAUDIO=OFF \
    -DSHERPA_ONNX_ENABLE_WEBSOCKET=OFF

RUN cmake --build /build/sherpa-onnx/build --target sherpa-onnx-c-api

# ==============================================================
# Stage 3: Go builder (compiles the zop binary)
# ==============================================================
FROM debian:unstable-slim AS go-builder

RUN apt-get update && apt-get install -y --no-install-recommends \
    cmake build-essential libasound2-dev ffmpeg pkg-config curl ca-certificates golang-go \
    && rm -rf /var/lib/apt/lists/*
ENV GOPATH=/go
ENV GO111MODULE=on

WORKDIR /build

COPY go.mod go.sum ./
COPY .fyne-fork .fyne-fork
RUN go mod download

COPY internal/whisper/whisper.cpp /build/internal/whisper/whisper.cpp
COPY internal/tts/_lib /build/internal/tts/_lib

COPY --from=whisper-builder /build/internal/whisper/whisper.cpp/build/src/libwhisper.a /build/internal/whisper/whisper.cpp/build/src/
COPY --from=whisper-builder /build/internal/whisper/whisper.cpp/include /build/internal/whisper/whisper.cpp/include

COPY --from=sherpa-builder /build/sherpa-onnx/build/lib/*.a /build/internal/tts/_lib/build/lib/
# onnxruntime ships as a prebuilt static lib under _deps, not build/lib.
COPY --from=sherpa-builder /build/sherpa-onnx/build/_deps/onnxruntime-src/lib/libonnxruntime.a /build/internal/tts/_lib/build/lib/
COPY --from=sherpa-builder /build/sherpa-onnx/sherpa-onnx/c-api/c-api.h /build/internal/tts/_lib/include/

# Build tags (inherited from the global ARG above; override with
# --build-arg BUILD_TAGS="" for a -novoice build, or BUILD_TAGS="whisper").
ARG BUILD_TAGS
# Extra go build -ldflags. Override with e.g.
# --build-arg GO_LDFLAGS='-s -w -extldflags "-static"' for a fully static binary.
ARG GO_LDFLAGS="-s -w"
# Target platform. Leave empty to build for the container platform.
# NOTE: cgo (whisper/tts) cannot cross-compile here; GOOS/GOARCH only work for
# targets whose C toolchain matches the container (linux/amd64 in this image),
# or for cgo-free builds (BUILD_TAGS="" CGO_ENABLED=0).
ARG GOOS=""
ARG GOARCH=""
ARG GOARM=""
ARG CGO_ENABLED=1
# Version injected into the binary (go build -ldflags -X ...internal/cli.Version).
ARG VERSION="dev"
ENV CGO_CFLAGS="-I/build/internal/whisper/whisper.cpp/include -I/build/internal/tts/_lib/include"
ENV CGO_LDFLAGS="-L/build/internal/whisper/whisper.cpp/build/src -L/build/internal/tts/_lib/build/lib"

COPY . .

# GOOS/GOARCH/GOARM are only exported when non-empty so that an unset arg keeps
# the Go toolchain default (the container platform) instead of forcing a target.
RUN set -eux; \
    build_env=""; \
    for name in GOOS GOARCH GOARM; do \
      eval "value=\${$name}"; \
      if [ -n "${value}" ]; then \
        build_env="${build_env} ${name}=${value}"; \
      fi; \
    done; \
    env ${build_env} CGO_ENABLED="${CGO_ENABLED}" \
    go build \
    -tags "${BUILD_TAGS}" \
    -ldflags "${GO_LDFLAGS} -X github.com/peterwwillis/zop/internal/cli.Version=${VERSION}" \
    -o zop \
    ./cmd/zop

# ==============================================================
# Stage 4: Test runner (runs all Go tests + E2E)
# ==============================================================
FROM debian:unstable-slim AS test

RUN apt-get update && apt-get install -y --no-install-recommends \
    build-essential libasound2-dev ffmpeg pkg-config curl nodejs npm ca-certificates golang-go git python3 \
    && rm -rf /var/lib/apt/lists/*
ENV GOPATH=/go
ENV GO111MODULE=on

WORKDIR /test

COPY go.mod go.sum ./
COPY .fyne-fork .fyne-fork
RUN go mod download

COPY internal/whisper/whisper.cpp /test/internal/whisper/whisper.cpp
COPY internal/tts/_lib /test/internal/tts/_lib

COPY --from=whisper-builder /build/internal/whisper/whisper.cpp/build/src/libwhisper.a /test/internal/whisper/whisper.cpp/build/src/
COPY --from=whisper-builder /build/internal/whisper/whisper.cpp/include /test/internal/whisper/whisper.cpp/include
COPY --from=sherpa-builder /build/sherpa-onnx/build/lib/*.a /test/internal/tts/_lib/build/lib/
# onnxruntime ships as a prebuilt static lib under _deps, not build/lib.
COPY --from=sherpa-builder /build/sherpa-onnx/build/_deps/onnxruntime-src/lib/libonnxruntime.a /test/internal/tts/_lib/build/lib/
COPY --from=sherpa-builder /build/sherpa-onnx/sherpa-onnx/c-api/c-api.h /test/internal/tts/_lib/include/

ENV CGO_ENABLED=1
# Tags come from the global ARG above (default "whisper tts"), so the test
# stage and the go-builder stage can never disagree about the default.
ARG BUILD_TAGS
ENV BUILD_TAGS="${BUILD_TAGS}"
ENV CGO_CFLAGS="-I/test/internal/whisper/whisper.cpp/include -I/test/internal/tts/_lib/include"
ENV CGO_LDFLAGS="-L/test/internal/whisper/whisper.cpp/build/src -L/test/internal/tts/_lib/build/lib"

COPY --from=go-builder /build/zop /usr/local/bin/zop

COPY . .
COPY playwright-tests /playwright-tests

RUN cd /playwright-tests && npm init -y >/dev/null 2>&1 && npm install @playwright/test@1.58.2 >/dev/null 2>&1

RUN mkdir -p /playwright
COPY playwright-tests/run.sh /playwright/run.sh
RUN chmod +x /playwright/run.sh
COPY scripts/test-all.sh /test/test-all.sh
# test-all.sh's pre-build guard; keep the path in sync with SCRIPT_DIR=/test.
COPY scripts/lib/check-vendored-trees.sh /test/lib/check-vendored-trees.sh
RUN chmod +x /test/test-all.sh

# JSON form (buildkit lint) but still expanded by a shell at run time, so the
# -tags value comes from the BUILD_TAGS env var set above instead of a repeated
# literal. Same default command as before.
CMD ["sh", "-c", "go test -tags \"${BUILD_TAGS}\" ./..."]

# ==============================================================
# Stage 5: Final runtime image (minimal, for distribution)
# ==============================================================
FROM debian:unstable-slim AS runtime

RUN apt-get update && apt-get install -y --no-install-recommends \
    libasound2t64 ffmpeg ca-certificates \
    && rm -rf /var/lib/apt/lists/*

COPY --from=go-builder /build/zop /usr/local/bin/zop

ENTRYPOINT ["zop"]
CMD ["--help"]
