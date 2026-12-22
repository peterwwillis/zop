#!/usr/bin/env bash
# Install the release hooks into this clone: core.hooksPath=scripts/hooks.
# The hooks are versioned, so this is the only step a fresh clone needs.
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

[ -d scripts/hooks ] || { printf 'Error: scripts/hooks is missing\n' >&2 ; exit 1 ; }
chmod +x scripts/hooks/*

current="$(git config --get core.hooksPath || true)"
if [ "$current" = "scripts/hooks" ]; then
    printf 'Hooks already installed (core.hooksPath=scripts/hooks)\n'
else
    [ -z "$current" ] || printf 'Warning: replacing core.hooksPath=%s\n' "$current" >&2
    git config core.hooksPath scripts/hooks
    printf 'Installed core.hooksPath=scripts/hooks\n'
fi
printf '  commit-msg: rejects subjects the release tooling cannot classify\n'
printf '  pre-push:   warns when main has unpublished commits (never blocks)\n'
