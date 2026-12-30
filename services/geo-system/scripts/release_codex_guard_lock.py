#!/usr/bin/env python3
"""Explicitly remove a stale worktree session lock after checking its owner."""

import json
import os
import sys
from pathlib import Path

from codex_guard import context, session_lock


def main() -> int:
    ctx = context(Path.cwd())
    if ctx is None:
        print("Not inside a Git worktree", file=sys.stderr)
        return 1
    root, common, _ = ctx
    path = session_lock(common, root)
    if not path.exists():
        print("No session lock for this worktree")
        return 0
    try:
        owner = json.loads(path.read_text())["session_id"]
    except (OSError, ValueError, KeyError):
        print(f"Damaged lock: {path}; inspect it manually", file=sys.stderr)
        return 1
    print(f"Lock owner: {owner}; worktree: {root}")
    response = input("Type the exact session ID to release this abandoned lock: ").strip()
    if response != owner:
        print("Session ID did not match; lock retained", file=sys.stderr)
        return 1
    path.unlink()
    print("Released session lock")
    return 0


if __name__ == "__main__":
    sys.exit(main())
