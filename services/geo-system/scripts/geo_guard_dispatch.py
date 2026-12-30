#!/usr/bin/env python3
"""Global Codex hook entrypoint; use the primary checkout's current policy."""

import json
import os
import runpy
import sys
from pathlib import Path


def main() -> None:
    home = Path(os.environ.get("CODEX_HOME", str(Path.home() / ".codex")))
    config = json.loads((home / "geo-system-guard.json").read_text())
    primary = Path(config["primary_checkout"])
    latest = primary / "scripts/codex_guard.py"
    fallback = home / "hooks/geo-system-guard-fallback.py"
    sys.argv = [str(latest if latest.is_file() else fallback), *sys.argv[1:]]
    runpy.run_path(sys.argv[0], run_name="__main__")


if __name__ == "__main__":
    try:
        main()
    except Exception as exc:
        if "PreToolUse" in sys.argv:
            print(json.dumps({"hookSpecificOutput": {"hookEventName": "PreToolUse", "permissionDecision": "deny", "permissionDecisionReason": f"geo_system guard unavailable: {exc}"}}))
        else:
            print(json.dumps({"systemMessage": f"geo_system guard unavailable: {exc}"}))
