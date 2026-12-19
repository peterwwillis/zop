# Agent Guidelines

## Before Finishing Any Task

1. **Always make sure there are tests to cover every use case you are asked to implement**
2. **Always run ALL tests before finalizing changes**: `make test-unit` (plus `make test-cli` and `make test-js` when relevant)
3. **Always build the binary**: `make build` or `make build-bin`
4. **Verify the changes work** by testing the specific functionality that was modified

## After Finishing Any Task
- Commit landed changes

## Testing and Development

- **Do NOT run tests on the host machine** - even during development, run tests in Docker
- **Do NOT write temporary files to `/tmp/`** - use `mktemp -d .tmp.XXXXXXXXXX` in the project directory instead
- **Use Docker for building binaries**: `make build-bin` (uses the Dockerfile which has all build dependencies)

See the Makefile for available test targets (`test-unit`, `test-integration`, `test-e2e`, `test`, `test-host`). Prefer `test-host` only if whisper.cpp and sherpa-onnx are already built locally.


<!-- BEGIN DINGLES INTEGRATION -->

## Issue Tracking

This project uses **dingles** for issue tracking. Read [.dingles/README.md](.dingles/README.md) for full instructions.

**IMPORTANT**: Do NOT use markdown TODOs, task lists, or external issue trackers.

<!-- END DINGLES INTEGRATION -->
