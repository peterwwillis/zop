#!/usr/bin/env bash
# Lower-level helper: changelog section, release commit and annotated tag for
# everything since the highest version tag. Never pushes, never publishes.
#
# scripts/publish.sh is the normal entry point — it does this and then gates,
# builds and publishes. This stays for the "cut now, publish later" case.
#
# Usage: scripts/bump.sh
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
# shellcheck source=scripts/lib/publish-common.sh
. scripts/lib/publish-common.sh

[ $# -eq 0 ] || { printf 'usage: scripts/bump.sh\n' >&2 ; exit 1 ; }

pr_require_clean_main
pr_sync

version="$(pr_cut_release)"
printf 'Bumped to %s. Nothing pushed; push with: git push origin main "refs/tags/%s"\n' \
    "$version" "$version"
