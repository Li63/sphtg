#!/usr/bin/env python3
"""Report disk pressure and safely reclaim disposable development artifacts."""

from __future__ import annotations

import argparse
import fcntl
import json
import os
import shutil
import subprocess
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path


GIB = 1024**3
RETENTION = timedelta(days=7)
REPO = Path(__file__).resolve().parent.parent
HOME = Path.home()
STATE_DIR = HOME / "Library/Application Support/geo-system-disk-maintenance"
LOG_DIR = HOME / "Library/Logs/geo-system-disk-maintenance"


def run(args: list[str], *, cwd: Path | None = None) -> subprocess.CompletedProcess[str]:
    return subprocess.run(args, cwd=cwd, text=True, capture_output=True)


def when(value: str) -> datetime:
    return datetime.fromisoformat(value.replace("Z", "+00:00")).astimezone(timezone.utc)


def old_enough(value: str, now: datetime) -> bool:
    return now - when(value) >= RETENTION


def container_candidates(items: list[dict], now: datetime) -> list[dict]:
    candidates = []
    for item in items:
        state = item.get("State", {})
        finished = state.get("FinishedAt", "")
        if state.get("Status") != "exited" or not finished or finished.startswith("0001-"):
            continue
        if old_enough(finished, now):
            candidates.append({"id": item["Id"], "name": item.get("Name", "").lstrip("/"), "finished_at": finished})
    return sorted(candidates, key=lambda item: item["finished_at"])


def image_candidates(images: list[dict], containers: list[dict], now: datetime) -> list[dict]:
    referenced = {item.get("Image") for item in containers}
    candidates = []
    for item in images:
        created = item.get("Created", "")
        if item.get("Id") not in referenced and created and old_enough(created, now):
            candidates.append({"id": item["Id"], "tags": item.get("RepoTags") or [], "created_at": created})
    return sorted(candidates, key=lambda item: item["created_at"])


def directory_bytes(path: Path) -> int | None:
    if not path.exists():
        return None
    result = run(["du", "-sk", str(path)])
    return int(result.stdout.split()[0]) * 1024 if result.returncode == 0 else None


def disk_free() -> int:
    return shutil.disk_usage("/System/Volumes/Data").free


def docker_inspect(kind: str, ids: list[str]) -> list[dict]:
    if not ids:
        return []
    result = run(["docker", kind, "inspect", *ids])
    if result.returncode:
        raise RuntimeError(f"Docker {kind} inspect: {result.stderr.strip()}")
    return json.loads(result.stdout)


def docker_inventory(now: datetime) -> dict:
    context = run(["docker", "context", "show"])
    if context.returncode:
        raise RuntimeError(f"Docker unavailable: {context.stderr.strip()}")
    info: dict = {"context": context.stdout.strip()}
    usage = run(["docker", "system", "df", "--format", "{{json .}}"])
    if usage.returncode:
        raise RuntimeError(f"Docker disk usage: {usage.stderr.strip()}")
    info["usage"] = [json.loads(line) for line in usage.stdout.splitlines() if line.strip()]
    ps = run(["docker", "ps", "-a", "-q", "--no-trunc"])
    if ps.returncode:
        raise RuntimeError(f"Docker containers: {ps.stderr.strip()}")
    containers = docker_inspect("container", ps.stdout.split())
    images_result = run(["docker", "image", "ls", "-q", "--no-trunc"])
    if images_result.returncode:
        raise RuntimeError(f"Docker images: {images_result.stderr.strip()}")
    images = docker_inspect("image", sorted(set(images_result.stdout.split())))
    info["containers_total"] = len(containers)
    info["images_total"] = len(images)
    info["container_candidates"] = container_candidates(containers, now)
    info["image_candidates"] = image_candidates(images, containers, now)
    vm = run(["colima", "ssh", "--", "df", "-k", "/var/lib/docker"])
    info["vm_docker_df_k"] = vm.stdout.strip() if vm.returncode == 0 else vm.stderr.strip()
    return info


def snapshot(now: datetime, errors: list[str]) -> dict:
    result: dict = {"host_free_bytes": disk_free()}
    paths = {
        "colima_disk": HOME / ".colima/_lima/_disks/colima/datadisk",
        "codex_worktrees": HOME / ".codex/worktrees",
        "codex_sessions": HOME / ".codex/sessions",
        "git_tmp_packs": REPO / ".git/objects/pack",
    }
    result["sizes_bytes"] = {name: directory_bytes(path) for name, path in paths.items() if name != "git_tmp_packs"}
    git_pack_dir = Path(run(["git", "rev-parse", "--path-format=absolute", "--git-common-dir"], cwd=REPO).stdout.strip()) / "objects/pack"
    result["sizes_bytes"]["git_tmp_packs"] = sum(path.stat().st_size for path in git_pack_dir.glob("tmp_pack_*") if path.is_file())
    go = run(["go", "env", "GOCACHE"])
    result["go_cache_path"] = go.stdout.strip() if go.returncode == 0 else None
    result["sizes_bytes"]["go_cache"] = directory_bytes(Path(result["go_cache_path"])) if result["go_cache_path"] else None
    try:
        result["docker"] = docker_inventory(now)
    except (OSError, RuntimeError, ValueError, json.JSONDecodeError) as exc:
        errors.append(str(exc))
        result["docker"] = None
    return result


def should_clean_go(free: int, cache_size: int | None, last_clean: datetime | None, now: datetime) -> bool:
    if cache_size is None or cache_size <= 5 * GIB or free >= 40 * GIB:
        return False
    return free < 10 * GIB or last_clean is None or now - last_clean >= RETENTION


def maintenance(command: list[str], actions: list[dict], errors: list[str]) -> bool:
    full = [str(REPO / "scripts/dev-runtime.sh"), "maintenance", "--", *command]
    result = run(full, cwd=REPO)
    actions.append({"command": command, "returncode": result.returncode, "stdout": result.stdout.strip(), "stderr": result.stderr.strip()})
    if result.returncode:
        errors.append(f"Maintenance skipped or failed: {' '.join(command)}: {result.stderr.strip()}")
    return result.returncode == 0


def apply_docker(inventory: dict | None, actions: list[dict], errors: list[str]) -> None:
    if inventory is None or inventory["context"] != "colima":
        errors.append("Docker cleanup skipped: Docker context is unavailable or is not colima")
        return
    ids = [item["id"].removeprefix("sha256:") for item in inventory["container_candidates"]]
    for start in range(0, len(ids), 100):
        maintenance(["docker", "rm", *ids[start:start + 100]], actions, errors)
    maintenance(["docker", "image", "prune", "-a", "-f", "--filter", "until=168h"], actions, errors)
    maintenance(["docker", "builder", "prune", "-a", "-f", "--filter", "until=168h"], actions, errors)
    maintenance(["colima", "ssh", "--", "sudo", "fstrim", "-v", "/var/lib/docker"], actions, errors)


def apply_go(now: datetime, cache_size: int | None, actions: list[dict], errors: list[str]) -> None:
    marker = STATE_DIR / "go-cache-last-clean.json"
    try:
        last = when(json.loads(marker.read_text())["at"])
    except (FileNotFoundError, ValueError, KeyError, OSError):
        last = None
    if not should_clean_go(disk_free(), cache_size, last, now):
        actions.append({"go_cache": "retained", "host_free_bytes": disk_free()})
        return
    result = run(["go", "clean", "-cache"])
    actions.append({"command": ["go", "clean", "-cache"], "returncode": result.returncode, "stderr": result.stderr.strip()})
    if result.returncode:
        errors.append(f"Go cache cleanup failed: {result.stderr.strip()}")
    else:
        marker.write_text(json.dumps({"at": now.isoformat()}) + "\n")


def save_report(report: dict, now: datetime) -> Path:
    LOG_DIR.mkdir(parents=True, exist_ok=True)
    name = now.astimezone().strftime("%Y%m%d-%H%M%S") + f"-{os.getpid()}.json"
    path = LOG_DIR / name
    path.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n")
    for old in LOG_DIR.glob("*.json"):
        if datetime.fromtimestamp(old.stat().st_mtime, timezone.utc) < now - timedelta(days=30):
            old.unlink()
    return path


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--dry-run", action="store_true", help="inspect without deleting (default)")
    mode.add_argument("--apply", action="store_true", help="perform approved cleanup")
    parser.add_argument("--scheduled", action="store_true", help="skip a missed weekday run if awakened on a weekend")
    args = parser.parse_args()
    now = datetime.now(timezone.utc)
    STATE_DIR.mkdir(parents=True, exist_ok=True)
    with (STATE_DIR / "run.lock").open("a+") as guard:
        try:
            fcntl.flock(guard, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            print("disk-maintenance: another run is active", file=sys.stderr)
            return 0
        errors: list[str] = []
        actions: list[dict] = []
        before = snapshot(now, errors)
        apply = args.apply and (not args.scheduled or now.astimezone().weekday() < 5)
        if args.apply and not apply:
            actions.append({"schedule": "missed weekday run skipped on weekend"})
        if apply:
            apply_docker(before["docker"], actions, errors)
            apply_go(now, before["sizes_bytes"]["go_cache"], actions, errors)
        after = snapshot(datetime.now(timezone.utc), errors) if apply else None
        report = {"at": now.isoformat(), "mode": "apply" if apply else "dry-run", "before": before, "after": after, "actions": actions, "errors": errors}
        path = save_report(report, now)
        print(json.dumps({"report": str(path), "mode": report["mode"], "host_free_before": before["host_free_bytes"],
                          "host_free_after": after["host_free_bytes"] if after else None,
                          "container_candidates": len(before["docker"]["container_candidates"]) if before["docker"] else None,
                          "image_candidates": len(before["docker"]["image_candidates"]) if before["docker"] else None,
                          "errors": errors}, ensure_ascii=False))
        return 1 if errors else 0


if __name__ == "__main__":
    sys.exit(main())
