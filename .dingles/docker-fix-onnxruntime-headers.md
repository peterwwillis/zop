# Docker Build: sherpa-onnx ONNX Runtime Header Fix

## Problem

When building sherpa-onnx inside Docker, compilation fails with:

```
/build/sherpa-onnx/sherpa-onnx/csrc/cat.h:9:10: fatal error: onnxruntime_cxx_api.h: No such file or directory
```

58 `.h` files in `csrc/` include `"onnxruntime_cxx_api.h"` — all will fail once the first one is found.

## Root Cause Analysis

### Source Tree Layout

The host sherpa-onnx source is at `internal/tts/_lib/sherpa-onnx/`. It has this structure:

```
internal/tts/_lib/sherpa-onnx/   <-- top-level repo (CMakeLists.txt, csrc/, python/, cmake/, sherpa-onnx/, etc.)
```

The `sherpa-onnx/sherpa-onnx/` subdirectory inside the repo is a Python package subdirectory, NOT the same as the top-level layout. CMake expects the top-level layout with `csrc/`, `python/`, `cmake/` etc. directly under `CMAKE_SOURCE_DIR`.

### Dockerfile Symlink Structure

In Docker, the source is copied to `/build/sherpa-onnx/`. The Dockerfile creates symlinks to make a nested `sherpa-onnx/sherpa-onnx/` layout:

```
/build/sherpa-onnx/                (CMAKE_SOURCE_DIR)
  csrc/      -> actual source
  python/    -> actual source
  cmake/     -> actual source
  sherpa-onnx/
    csrc/     -> /build/sherpa-onnx/csrc/    (symlink)
    python/   -> /build/sherpa-onnx/python/   (symlink)
    scripts/  -> /build/sherpa-onnx/scripts/  (symlink)
    cmake/    -> /build/sherpa-onnx/cmake/    (symlink)
```

### How ONNX Runtime Headers Are Found

sherpa-onnx uses CMake `FetchContent` to download pre-compiled onnxruntime (defined in `cmake/onnxruntime-linux-x86_64-static.cmake`):

1. `FetchContent_Declare(onnxruntime URL ...)` declares the download
2. `FetchContent_Populate(onnxruntime)` downloads/extracts to `${CMAKE_BINARY_DIR}/_deps/onnxruntime-src/`
3. `include_directories(${onnxruntime_SOURCE_DIR}/include)` adds the include path

The key line: `include_directories(${onnxruntime_SOURCE_DIR}/include)` on line 57 of `onnxruntime-linux-x86_64-static.cmake`.

This should add `/build/sherpa-onnx/build/_deps/onnxruntime-src/include` to the compiler include path. But compilation still fails.

### Why It Fails

The `csrc/cat.h` uses `#include "onnxruntime_cxx_api.h"` (quoted include). When the compiler processes this:

1. The compiler sees `cat.cc` at `/build/sherpa-onnx/csrc/cat.cc`
2. `cat.cc` includes `"sherpa-onnx/csrc/cat.h"` (quoted include with project-relative path)
3. The compiler resolves this via the symlink at `/build/sherpa-onnx/sherpa-onnx/csrc/` which is a directory symlink pointing to `/build/sherpa-onnx/csrc/`
4. When `cat.h` does `#include "onnxruntime_cxx_api.h"`, the compiler searches:
   - First: directory of the including file (quotes include behavior)
   - Second: standard `-I` include paths

The onnxruntime cmake module adds `include_directories(${onnxruntime_SOURCE_DIR}/include)` which should resolve to `/build/sherpa-onnx/build/_deps/onnxruntime-src/include`. This should be in the `-I` flags.

**THE ACTUAL BUG**: Docker is caching the cmake configure layer from a previous run that didn't have the CXX_FLAGS or other fixes. The `CACHED` indicator in Docker build output means the new cmake configure step WITH `-DCMAKE_CXX_FLAGS` is NOT being executed — Docker is reusing the old layer.

### What Was Tried

1. **Symlink after build**: `ln -s build/_deps/onnxruntime-src/include sherpa-onnx/sherpa-onnx/include/onnxruntime_headers` — failed because the target dir doesn't exist yet during cmake configure, and `#include "onnxruntime_cxx_api.h"` won't find it in a subdirectory anyway.

2. **Symlink in csrc/**: `ln -s build/_deps/onnxruntime-src/include csrc/onnxruntime_headers` — `#include "onnxruntime_cxx_api.h"` searches `csrc/` (the directory of the source file), not `csrc/onnxruntime_headers/`.

3. **`-DCMAKE_CXX_FLAGS="-I/build/sherpa-onnx/build/_deps/onnxruntime-src/include"`**: Added to cmake configure, but Docker caches the old cmake layer so this flag was never actually applied to a fresh build.

## Solution Approach

Two things must happen:

### 1. Force Docker cache invalidation

The sherpa-builder stage's cmake configure step MUST be re-run. Add a trivial change to the RUN command (e.g., a comment or echo) to invalidate the Docker layer cache so the new CXX_FLAGS are picked up.

### 2. Verify include path works

After cache invalidation, verify that `-DCMAKE_CXX_FLAGS="-I/build/sherpa-onnx/build/_deps/onnxruntime-src/include"` actually gets passed to the compiler during `cmake --build`.

If `CMAKE_CXX_FLAGS` doesn't work (because CMake might not apply it correctly with `include_directories()`), an alternative is to copy the onnxruntime headers directly into the `csrc/` directory after cmake configure but before cmake build:

```dockerfile
RUN cmake --build /build/sherpa-onnx/build --target sherpa-onnx-c-api
```

Change to:

```dockerfile
RUN cp /build/sherpa-onnx/build/_deps/onnxruntime-src/include/onnxruntime_cxx_api.h \
      /build/sherpa-onnx/csrc/ && \
    cmake --build /build/sherpa-onnx/build --target sherpa-onnx-c-api
```

This works because `#include "onnxruntime_cxx_api.h"` searches the directory of the source file first (i.e., `csrc/`).

### Alternative: List all onnxruntime headers

The `include/` directory has more than just `onnxruntime_cxx_api.h`. Copy ALL headers:

```dockerfile
RUN cp /build/sherpa-onnx/build/_deps/onnxruntime-src/include/*.h \
      /build/sherpa-onnx/csrc/ && \
    cmake --build /build/sherpa-onnx/build --target sherpa-onnx-c-api
```

### Alternative: Set SHERPA_ONNXRUNTIME_INCLUDE_DIR

From `cmake/onnxruntime.cmake`, sherpa-onnx supports `SHERPA_ONNXRUNTIME_INCLUDE_DIR` env var:

```cmake
if(DEFINED ENV{SHERPA_ONNXRUNTIME_INCLUDE_DIR})
  message(STATUS "Using SHERPA_ONNXRUNTIME_INCLUDE_DIR: $ENV{SHERPA_ONNXRUNTIME_INCLUDE_DIR}")
  include_directories($ENV{SHERPA_ONNXRUNTIME_INCLUDE_DIR})
endif()
```

Try passing the path via environment variable during cmake configure:

```dockerfile
ENV SHERPA_ONNXRUNTIME_INCLUDE_DIR=/build/sherpa-onnx/build/_deps/onnxruntime-src/include
```

Or via cmake cache:

```dockerfile
RUN ... cmake ... -DSHERPA_ONNXRUNTIME_INCLUDE_DIR=/build/sherpa-onnx/build/_deps/onnxruntime-src/include
```

### Alternative: Use SHERPA_ONNX_USE_PRE_INSTALLED_ONNXRUNTIME_IF_AVAILABLE=OFF

This disables the "use pre-installed" path and forces FetchContent. May help if the issue is the pre-installed path being taken but finding nothing. Add:

```dockerfile
-DSHERPA_ONNX_USE_PRE_INSTALLED_ONNXRUNTIME_IF_AVAILABLE=OFF
```

## Current Dockerfile State

Current state of sherpa-builder stage (lines 34-67):

```dockerfile
FROM debian:bookworm-slim AS sherpa-builder

RUN apt-get update && apt-get install -y --no-install-recommends \
    git cmake build-essential ca-certificates \
    && rm -rf /var/lib/apt/lists/* \
    && update-ca-certificates

COPY internal/tts/_lib/sherpa-onnx /build/sherpa-onnx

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
    -DCMAKE_CXX_FLAGS="-I/build/sherpa-onnx/build/_deps/onnxruntime-src/include"

RUN cmake --build /build/sherpa-onnx/build --target sherpa-onnx-c-api
```

## Key Files

- `Dockerfile` — main file to edit (sherpa-builder stage, lines 34-67)
- `internal/tts/_lib/sherpa-onnx/cmake/onnxruntime-linux-x86_64-static.cmake` — defines how onnxruntime is fetched and include dirs are set
- `internal/tts/_lib/sherpa-onnx/cmake/onnxruntime.cmake` — defines `SHERPA_ONNXRUNTIME_INCLUDE_DIR` env var support
- `internal/tts/_lib/sherpa-onnx/csrc/CMakeLists.txt` — sherpa-onnx-core target definition (611 lines)
- `internal/tts/_lib/sherpa-onnx/csrc/cat.h` — line 9: `#include "onnxruntime_cxx_api.h"` (first failure point, 58 total files with this include)

## Debugging Tips

1. To invalidate Docker cache, add `--no-cache` to docker build, or add a trivial change to the RUN command
2. To see the actual compiler command, add `VERBOSE=1` to cmake build:
   ```
   RUN cmake --build /build/sherpa-onnx/build --target sherpa-onnx-c-api -- VERBOSE=1
   ```
   This will print the full g++ command including all `-I` flags
3. Check if `include_directories(${onnxruntime_SOURCE_DIR}/include)` is actually being evaluated by adding `message(STATUS "onnxruntime_SOURCE_DIR: ${onnxruntime_SOURCE_DIR}")` to the cmake module

## Verification Steps

After fixing the Docker build:

1. `make test` — must pass (Docker image builds + Go tests pass)
2. `go build ./...` — must compile without errors
3. `go test ./...` — all tests must pass
4. Verify the built binary `zop` is in the Docker image