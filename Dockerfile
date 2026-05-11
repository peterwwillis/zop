# Multi-stage Dockerfile for building and testing zop
# Usage:
#   docker build --target build -t zop-build .
#   docker build --target test -t zop-test .
#   docker run --rm --device /dev/snd --group-add audio zop-test

# ==============================================================
# Stage 1: whisper.cpp builder
# ==============================================================
FROM debian:bookworm-slim AS whisper-builder

RUN apt-get update && apt-get install -y --no-install-recommends \
    git cmake build-essential \
    && rm -rf /var/lib/apt/lists/*

ARG WHISPER_CPP_VERSION=v1.8.3
ARG WHISPER_CPP_DIR=/whisper.cpp

RUN git clone --depth 1 --branch ${WHISPER_CPP_VERSION} \
    https://github.com/ggerganov/whisper.cpp ${WHISPER_CPP_DIR}

RUN cmake \
    -S ${WHISPER_CPP_DIR} \
    -B ${WHISPER_CPP_DIR}/build \
    -DCMAKE_BUILD_TYPE=Release \
    -DBUILD_SHARED_LIBS=OFF \
    -DWHISPER_BUILD_TESTS=OFF \
    -DWHISPER_BUILD_EXAMPLES=OFF \
    -DWHISPER_BUILD_SERVER=OFF

RUN cmake --build ${WHISPER_CPP_DIR}/build --target whisper

# ==============================================================
# Stage 2: sherpa-onnx builder
# ==============================================================
FROM debian:bookworm-slim AS sherpa-builder

RUN apt-get update && apt-get install -y --no-install-recommends \
    git cmake build-essential \
    && rm -rf /var/lib/apt/lists/*

ARG SHERPA_ONNX_VERSION=v1.10.43
ARG SHERPA_ONNX_DIR=/sherpa-onnx

RUN git clone --depth 1 --branch ${SHERPA_ONNX_VERSION} \
    https://github.com/k2-fsa/sherpa-onnx ${SHERPA_ONNX_DIR}

RUN cmake \
    -S ${SHERPA_ONNX_DIR} \
    -B ${SHERPA_ONNX_DIR}/build \
    -DCMAKE_BUILD_TYPE=Release \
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
    -DSHERPA_ONNX_ENABLE_WEBSOCKET=OFF \
    -DSHERPA_ONNX_BUILD_C_API_EXAMPLES=OFF

RUN cmake --build ${SHERPA_ONNX_DIR}/build --target sherpa-onnx-c-api

RUN mkdir -p ${SHERPA_ONNX_DIR}/include ${SHERPA_ONNX_DIR}/build/lib && \
    cp ${SHERPA_ONNX_DIR}/sherpa-onnx/c-api/c-api.h ${SHERPA_ONNX_DIR}/include/ && \
    find ${SHERPA_ONNX_DIR}/build -name "*.a" -exec cp {} ${SHERPA_ONNX_DIR}/build/lib/ \;

# ==============================================================
# Stage 3: Go builder (downloads modules, builds binary)
# ==============================================================
FROM golang:bookworm AS go-builder

RUN apt-get update && apt-get install -y --no-install-recommends \
    cmake build-essential libasound2-dev ffmpeg pkg-config \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /build

# Copy Go module files first for layer caching
COPY go.mod go.sum ./
RUN go mod download

# Copy C libraries from previous stages
ARG WHISPER_CPP_DIR=/whisper.cpp
ARG SHERPA_ONNX_DIR=/sherpa-onnx

COPY --from=whisper-builder ${WHISPER_CPP_DIR} ${WHISPER_CPP_DIR}
COPY --from=sherpa-builder ${SHERPA_ONNX_DIR} ${SHERPA_ONNX_DIR}

# Set environment for CGO to find the libraries
ENV CGO_ENABLED=1
ENV BUILD_TAGS="whisper tts"
ENV WHISPER_CPP_DIR=${WHISPER_CPP_DIR}
ENV SHERPA_ONNX_DIR=${SHERPA_ONNX_DIR}
ENV CGO_CFLAGS="-I${WHISPER_CPP_DIR}/include -I${SHERPA_ONNX_DIR}/include"
ENV CGO_LDFLAGS="-L${WHISPER_CPP_DIR}/build/src -L${SHERPA_ONNX_DIR}/build/lib"

# Copy source code
COPY . .

# Build the zop binary
RUN go build \
    -tags "${BUILD_TAGS}" \
    -ldflags="-s -w" \
    -o zop \
    ./cmd/zop

# ==============================================================
# Stage 4: Test runner (runs all Go tests + E2E)
# ==============================================================
FROM golang:bookworm AS test

RUN apt-get update && apt-get install -y --no-install-recommends \
    libasound2-dev ffmpeg pkg-config curl nodejs npm \
    && rm -rf /var/lib/apt/lists/*

WORKDIR /test

# Copy Go module files
COPY go.mod go.sum ./
RUN go mod download

# Copy C libraries and headers
ARG WHISPER_CPP_DIR=/whisper.cpp
ARG SHERPA_ONNX_DIR=/sherpa-onnx

COPY --from=whisper-builder ${WHISPER_CPP_DIR}/build/src/libwhisper.a ${WHISPER_CPP_DIR}/build/src/
COPY --from=whisper-builder ${WHISPER_CPP_DIR}/include ${WHISPER_CPP_DIR}/include
COPY --from=sherpa-builder ${SHERPA_ONNX_DIR}/build/lib/*.a ${SHERPA_ONNX_DIR}/build/lib/
COPY --from=sherpa-builder ${SHERPA_ONNX_DIR}/include ${SHERPA_ONNX_DIR}/include

# Set environment for CGO to find the libraries
ENV CGO_ENABLED=1
ENV BUILD_TAGS="whisper tts"
ENV WHISPER_CPP_DIR=${WHISPER_CPP_DIR}
ENV SHERPA_ONNX_DIR=${SHERPA_ONNX_DIR}
ENV CGO_CFLAGS="-I${WHISPER_CPP_DIR}/include -I${SHERPA_ONNX_DIR}/include"
ENV CGO_LDFLAGS="-L${WHISPER_CPP_DIR}/build/src -L${SHERPA_ONNX_DIR}/build/lib"

# Copy built binary
COPY --from=go-builder /build/zop /usr/local/bin/zop

# Copy source + test scripts
COPY . .
COPY playwright-tests /playwright-tests

# Install Playwright test runner (connects to remote browser server)
RUN cd /playwright-tests && npm init -y >/dev/null 2>&1 && npm install @playwright/test@1.58.2 >/dev/null 2>&1

# Copy test orchestration scripts
RUN mkdir -p /playwright
COPY playwright-tests/run.sh /playwright/run.sh
RUN chmod +x /playwright/run.sh
COPY scripts/test-all.sh /test/test-all.sh
RUN chmod +x /test/test-all.sh

# Default: run unit tests
CMD ["go", "test", "-tags", "whisper tts", "./..."]

# ==============================================================
# Stage 5: Final runtime image (minimal, for distribution)
# ==============================================================
FROM debian:bookworm-slim AS runtime

RUN apt-get update && apt-get install -y --no-install-recommends \
    libasound2 ffmpeg \
    && rm -rf /var/lib/apt/lists/*

COPY --from=go-builder /build/zop /usr/local/bin/zop

ENTRYPOINT ["zop"]
CMD ["--help"]
