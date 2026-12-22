#!/usr/bin/env bash
# Lower-level helper: publish one already-cut version. The tag must already be
# on origin; this never pushes. scripts/publish.sh is the normal entry point —
# it cuts, pushes, gates, builds and publishes in one converging run.
#
# Usage: scripts/release.sh vX.Y.Z      (a GitHub token must be available)
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"

case "${1:-}" in
    ""|--help|-h) printf 'usage: scripts/release.sh vX.Y.Z\n' >&2 ; exit "${1:+0}" ;;
esac
[ $# -eq 1 ] || { printf 'usage: scripts/release.sh vX.Y.Z\n' >&2 ; exit 1 ; }

exec scripts/publish.sh --only "$1"
