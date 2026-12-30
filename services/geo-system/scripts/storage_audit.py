#!/usr/bin/env python3
"""Read-only capacity inventory; optionally persist a baseline outside the repo."""

from __future__ import annotations

import argparse
import json
import os
import subprocess
from datetime import datetime, timezone
from pathlib import Path


HOME = Path.home()
REPO = Path(__file__).resolve().parent.parent
BASELINE = HOME / ".codex" / "storage-audit.json"
GB = 1_000_000_000


def run(*args: str) -> str:
    return subprocess.check_output(args, text=True, stderr=subprocess.DEVNULL, timeout=90).strip()


def size(path: Path) -> int:
    if not path.exists():
        return 0
    return int(run("du", "-sk", str(path)).split()[0]) * 1024


def inspect() -> dict:
    stat = os.statvfs(HOME)
    free = stat.f_bavail * stat.f_frsize
    managed = HOME / ".codex" / "worktrees"
    try:
        trees = [line[9:] for line in run("git", "-C", str(REPO), "worktree", "list", "--porcelain").splitlines()
                 if line.startswith("worktree ") and line[9:].startswith(str(managed) + "/")]
    except (OSError, subprocess.SubprocessError):
        trees = []
    paths = {
        "colima": HOME / ".colima",
        "managed_worktrees": managed,
        "codex_sessions": HOME / ".codex" / "sessions",
        "go_build_cache": HOME / "Library" / "Caches" / "go-build",
        "uv_cache": HOME / ".cache" / "uv",
        "npm_cache": HOME / ".npm",
        "repo_git": REPO / ".git",
    }
    sizes = {}
    errors = {}
    for name, path in paths.items():
        try:
            sizes[name] = size(path)
        except (OSError, ValueError, subprocess.SubprocessError) as exc:
            errors[name] = str(exc)
    garbage = 0
    try:
        for line in run("git", "-C", str(REPO), "count-objects", "-v").splitlines():
            if line.startswith("size-garbage: "):
                garbage = int(line.split()[1]) * 1024
    except (OSError, ValueError, subprocess.SubprocessError) as exc:
        errors["git_garbage"] = str(exc)
    try:
        docker = run("docker", "system", "df")
    except (OSError, subprocess.SubprocessError) as exc:
        docker = ""
        errors["docker"] = str(exc)
    alerts = []
    if free < 50 * GB:
        alerts.append("free_below_50gb")
    if sizes.get("colima", 0) > 120 * GB:
        alerts.append("colima_above_120gb")
    if len(trees) > 15 or sizes.get("managed_worktrees", 0) > 20 * GB:
        alerts.append("managed_worktrees_above_policy")
    if garbage > GB:
        alerts.append("git_garbage_above_1gb")
    return {"at": datetime.now(timezone.utc).isoformat(), "free_bytes": free,
            "managed_worktree_count": len(trees), "sizes_bytes": sizes,
            "git_garbage_bytes": garbage, "docker_system_df": docker,
            "alerts": alerts, "errors": errors}


def main() -> None:
    parser = argparse.ArgumentParser()
    parser.add_argument("--update-baseline", action="store_true")
    args = parser.parse_args()
    report = inspect()
    try:
        old = json.loads(BASELINE.read_text())
    except (OSError, ValueError):
        old = {}
    report["new_alerts"] = sorted(set(report["alerts"]) - set(old.get("alerts", [])))
    if old.get("free_bytes", 0) - report["free_bytes"] > 10 * GB:
        report["new_alerts"].append("free_space_dropped_over_10gb")
    if args.update_baseline:
        BASELINE.parent.mkdir(parents=True, exist_ok=True)
        temp = BASELINE.with_suffix(f".{os.getpid()}.tmp")
        temp.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
        temp.replace(BASELINE)
    print(json.dumps(report, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()
