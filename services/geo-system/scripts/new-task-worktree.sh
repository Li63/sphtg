#!/usr/bin/env bash
set -Eeuo pipefail

if [[ $# -ne 1 || ! "$1" =~ ^[A-Za-z0-9][A-Za-z0-9._-]*$ ]]; then
  echo 'Usage: scripts/new-task-worktree.sh <task-slug>' >&2
  exit 2
fi

repo_root="$(git -C "$(dirname "${BASH_SOURCE[0]}")" rev-parse --show-toplevel)"
primary="$(git -C "$repo_root" worktree list --porcelain | sed -n '1s/^worktree //p')"
[[ "$repo_root" == "$primary" ]] || { echo 'Run from the primary checkout script.' >&2; exit 1; }
[[ -z "$(git -C "$primary" status --porcelain)" ]] || { echo 'Primary checkout is dirty; resolve it first.' >&2; exit 1; }
git -C "$primary" show-ref --verify --quiet refs/heads/master || { echo 'Missing local master branch.' >&2; exit 1; }

slug="$1"
parent="$(dirname "$primary")/.geo_system-worktrees"
branch="codex/$slug"
target="$parent/$slug"
if [[ -e "$target" ]] || git -C "$primary" show-ref --verify --quiet "refs/heads/$branch"; then
  suffix="$(date +%Y%m%d-%H%M%S)-$$"
  branch="$branch-$suffix"
  target="$target-$suffix"
fi
mkdir -p "$parent"
git -C "$primary" worktree add -b "$branch" "$target" master >&2
printf '%s\n' "$target"
