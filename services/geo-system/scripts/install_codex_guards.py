#!/usr/bin/env python3
"""Idempotently install geo_system's global Codex guidance and hooks."""

from __future__ import annotations

import json
import os
import re
import shlex
import shutil
import sys
import tomllib
from datetime import datetime
from pathlib import Path

from codex_guard import context


START = "<!-- geo-system-guard:start -->"
END = "<!-- geo-system-guard:end -->"
GUIDANCE = f"""{START}
For this geo_system repository, independent coding chats must use separate Git worktrees.
The primary checkout is read-only for feature work. Prefer Codex-managed worktrees;
use scripts/new-task-worktree.sh for CLI fallback. Use scripts/dev-runtime.sh for
state-changing Compose and heavy Docker commands. If a hook creates a worktree,
retry the denied edit with that path as the working directory. Never delete a
session or runtime lock merely because it is old; inspect its owner first.
{END}
"""


def save(path: Path, content: bytes) -> bool:
    if path.exists() and path.read_bytes() == content:
        return False
    path.parent.mkdir(parents=True, exist_ok=True)
    if path.exists():
        stamp = datetime.now().strftime("%Y%m%d-%H%M%S-%f")
        backup = path.with_name(f"{path.name}.bak-{stamp}")
        shutil.copy2(path, backup)
        print(f"Backup: {backup}")
    temporary = path.with_name(f".{path.name}.geo-guard-{os.getpid()}")
    temporary.write_bytes(content)
    temporary.replace(path)
    print(f"Updated: {path}")
    return True


def update_guidance(path: Path) -> None:
    prior = path.read_text() if path.exists() else ""
    if START in prior or END in prior:
        if prior.count(START) != 1 or prior.count(END) != 1 or prior.index(START) > prior.index(END):
            raise ValueError(f"Malformed geo guard markers in {path}")
        begin = prior.index(START)
        finish = prior.index(END) + len(END)
        output = prior[:begin] + GUIDANCE.rstrip() + prior[finish:]
    else:
        output = prior.rstrip() + ("\n\n" if prior.strip() else "") + GUIDANCE
    save(path, output.encode())


def update_hooks(path: Path, dispatcher: Path) -> None:
    current = json.loads(path.read_text()) if path.exists() else {}
    if not isinstance(current, dict) or not isinstance(current.get("hooks", {}), dict):
        raise ValueError(f"Invalid hooks.json: {path}")
    hooks = current.setdefault("hooks", {})
    command = f"python3 {shlex.quote(str(dispatcher))}"
    desired = {
        "SessionStart": {"matcher": "startup|resume|clear|compact", "hooks": [{"type": "command", "command": f"{command} SessionStart", "timeout": 5, "additionalContextLimit": 1200}]},
        "PreToolUse": {"matcher": "Bash|apply_patch|Edit|Write", "hooks": [{"type": "command", "command": f"{command} PreToolUse", "timeout": 120}]},
        "SessionEnd": {"hooks": [{"type": "command", "command": f"{command} SessionEnd", "timeout": 3}]},
    }
    for event, entry in desired.items():
        old = hooks.setdefault(event, [])
        if not isinstance(old, list):
            raise ValueError(f"Invalid {event} hooks in {path}")
        # Replace only geo_system's own entry; preserve unrelated hooks and their order.
        old[:] = [item for item in old if not any("geo_guard_dispatch.py" in handler.get("command", "") for handler in item.get("hooks", []) if isinstance(handler, dict))]
        old.append(entry)
    save(path, (json.dumps(current, indent=2, ensure_ascii=False) + "\n").encode())


def update_config(path: Path) -> None:
    prior = path.read_text() if path.exists() else ""
    parsed = tomllib.loads(prior)
    features = parsed.get("features", {})
    if features.get("hooks") is True:
        return
    lines = prior.splitlines(keepends=True)
    section_start = next((i for i, line in enumerate(lines) if re.fullmatch(r"\s*\[features\]\s*(?:#.*)?\n?", line)), None)
    if section_start is None:
        output = prior.rstrip() + ("\n\n" if prior.strip() else "") + "[features]\nhooks = true\n"
    else:
        section_end = next((i for i in range(section_start + 1, len(lines)) if re.match(r"\s*\[", lines[i])), len(lines))
        hook_line = next((i for i in range(section_start + 1, section_end) if re.match(r"\s*hooks\s*=", lines[i])), None)
        if hook_line is None:
            lines.insert(section_start + 1, "hooks = true\n")
        else:
            lines[hook_line] = "hooks = true\n"
        output = "".join(lines)
    tomllib.loads(output)
    save(path, output.encode())


def main() -> int:
    script_root = Path(__file__).resolve().parent.parent
    ctx = context(script_root)
    if ctx is None:
        print("Install from a geo_system Git worktree", file=sys.stderr)
        return 1
    _, common, primary = ctx
    home = Path(os.environ.get("CODEX_HOME", str(Path.home() / ".codex")))
    if (home / "AGENTS.override.md").exists():
        print(f"{home / 'AGENTS.override.md'} overrides AGENTS.md; move the geo-system guidance there manually", file=sys.stderr)
        return 1
    hooks_dir = home / "hooks"
    save(hooks_dir / "geo_guard_dispatch.py", (script_root / "scripts/geo_guard_dispatch.py").read_bytes())
    save(hooks_dir / "geo-system-guard-fallback.py", (script_root / "scripts/codex_guard.py").read_bytes())
    save(home / "geo-system-guard.json", (json.dumps({"primary_checkout": str(primary), "common_dir": str(common)}, indent=2) + "\n").encode())
    update_guidance(home / "AGENTS.md")
    update_hooks(home / "hooks.json", hooks_dir / "geo_guard_dispatch.py")
    update_config(home / "config.toml")
    print("Installed. Open /hooks in Codex and trust the new hook definitions; changed hook definitions require trust again.")
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except (OSError, ValueError, KeyError, TypeError) as exc:
        print(f"install-codex-guards: {exc}", file=sys.stderr)
        sys.exit(1)
