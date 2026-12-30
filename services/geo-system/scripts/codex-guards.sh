#!/usr/bin/env bash
set -Eeuo pipefail

repo_root="$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)"
if [[ "${1:-}" != release-stale || $# -ne 1 ]]; then
  echo 'Usage: scripts/codex-guards.sh release-stale' >&2
  exit 2
fi
exec python3 "$repo_root/scripts/release_codex_guard_lock.py"
